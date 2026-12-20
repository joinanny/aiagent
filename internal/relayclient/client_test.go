package relayclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const testID = "abcdefghijklmnopqrstuvwxyz"

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ---- fakes ----

type fakeConn struct {
	in     chan frame
	mu     sync.Mutex
	out    []frame
	closed chan struct{}
	once   sync.Once
	onRead func()
}

type frame struct {
	t MsgType
	b []byte
}

func newFakeConn() *fakeConn {
	return &fakeConn{in: make(chan frame, 256), closed: make(chan struct{})}
}

func (f *fakeConn) Read(ctx context.Context) (MsgType, []byte, error) {
	if f.onRead != nil {
		f.onRead()
	}
	select {
	case fr := <-f.in:
		return fr.t, fr.b, nil
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case <-f.closed:
		return 0, nil, errors.New("closed")
	}
}

func (f *fakeConn) Write(ctx context.Context, t MsgType, b []byte) error {
	select {
	case <-f.closed:
		return errors.New("closed")
	default:
	}
	f.mu.Lock()
	f.out = append(f.out, frame{t, append([]byte(nil), b...)})
	f.mu.Unlock()
	return nil
}

func (f *fakeConn) Close() error { f.once.Do(func() { close(f.closed) }); return nil }

func (f *fakeConn) isClosed() bool {
	select {
	case <-f.closed:
		return true
	default:
		return false
	}
}

func (f *fakeConn) written() []frame {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]frame(nil), f.out...)
}

func (f *fakeConn) waitWritten(t *testing.T, pred func(frame) bool) frame {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, fr := range f.written() {
			if pred(fr) {
				return fr
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("expected frame never written; got %d frames", len(f.written()))
	return frame{}
}

func bin(id uint32, payload string) []byte {
	b := make([]byte, 4, 4+len(payload))
	binary.BigEndian.PutUint32(b, id)
	return append(b, payload...)
}

func ctl(v string) frame { return frame{Text, []byte(v)} }

func isText(s string) func(frame) bool {
	return func(f frame) bool { return f.t == Text && string(f.b) == s }
}

func newTestClient(t *testing.T, d DialFunc) *Client {
	t.Helper()
	return &Client{
		URL:      "ws://127.0.0.1:1",
		ServerID: testID,
		KeyPath:  filepath.Join(t.TempDir(), "relay.key"),
		Dial:     d,
		Sleep:    func(ctx context.Context, d time.Duration) error { <-ctx.Done(); return ctx.Err() },
		// heartbeat never fires unless a test says so
		HeartbeatSleep: func(ctx context.Context, d time.Duration) error { <-ctx.Done(); return ctx.Err() },
	}
}

func runBG(c *Client) (cancel func(), done chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	done = make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	return cancel, done
}

func stop(t *testing.T, cancel func(), done chan error) {
	t.Helper()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func fakeDialer(conns ...*fakeConn) (DialFunc, *[]http.Header) {
	var mu sync.Mutex
	hdrs := &[]http.Header{}
	i := 0
	return func(ctx context.Context, url string, h http.Header) (Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		*hdrs = append(*hdrs, h.Clone())
		if i >= len(conns) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		c := conns[i]
		i++
		return c, nil
	}, hdrs
}

// ---- key file ----

func TestKeyFileCreated0600AndReused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "relay.key")
	k1, err := LoadOrCreateKey(p)
	if err != nil {
		t.Fatal(err)
	}
	if !hex64.MatchString(k1) {
		t.Fatalf("key not 64 lowercase hex: %d chars", len(k1))
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", st.Mode().Perm())
	}
	k2, err := LoadOrCreateKey(p)
	if err != nil || k2 != k1 {
		t.Fatalf("key not reused: %v %q %q", err, k1, k2)
	}
}

func TestKeyFileLooseModeOrGarbageRejected(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k")
	if err := os.WriteFile(p, []byte(strings.Repeat("a", 64)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKey(p); err == nil {
		t.Fatal("0644 key file accepted")
	}
	p2 := filepath.Join(t.TempDir(), "k2")
	if err := os.WriteFile(p2, []byte("not hex"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKey(p2); err == nil {
		t.Fatal("garbage key accepted")
	}
}

// Concurrent first starts must all get the same complete key: a start that
// loses the create race must never read a file the winner is still writing.
func TestKeyFileConcurrentCreateAllAgree(t *testing.T) {
	for round := 0; round < 200; round++ {
		p := filepath.Join(t.TempDir(), "relay.key")
		const n = 8
		keys := make([]string, n)
		errs := make([]error, n)
		var start, done sync.WaitGroup
		start.Add(1)
		for i := 0; i < n; i++ {
			done.Add(1)
			go func(i int) {
				defer done.Done()
				start.Wait()
				keys[i], errs[i] = LoadOrCreateKey(p)
			}(i)
		}
		start.Done()
		done.Wait()
		for i := 0; i < n; i++ {
			if errs[i] != nil {
				t.Fatalf("round %d: start %d failed: %v", round, i, errs[i])
			}
			if keys[i] != keys[0] {
				t.Fatalf("round %d: two different keys were handed out", round)
			}
		}
		entries, err := os.ReadDir(filepath.Dir(p))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Fatalf("round %d: %d files left beside the key, want only the key", round, len(entries)-1)
		}
	}
}

// ---- dial, header, allow ----

func TestDialSendsHeaderPathAndAllow(t *testing.T) {
	type seen struct {
		path, key string
		first     string
	}
	got := make(chan seen, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_, b, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		got <- seen{r.URL.Path, r.Header.Get("X-Relay-Server-Key"), string(b)}
		_, _, _ = ws.Read(r.Context())
	}))
	defer srv.Close()

	dev := strings.Repeat("ab", 32)
	c := &Client{URL: "ws" + strings.TrimPrefix(srv.URL, "http"), ServerID: testID,
		KeyPath: filepath.Join(t.TempDir(), "k"), Allow: []string{dev}}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	select {
	case s := <-got:
		if s.path != "/v0/server/"+testID {
			t.Errorf("path = %q", s.path)
		}
		if !hex64.MatchString(s.key) {
			t.Errorf("header key malformed")
		}
		var m struct {
			Op      string   `json:"op"`
			Devices []string `json:"devices"`
		}
		if err := json.Unmarshal([]byte(s.first), &m); err != nil || m.Op != "allow" || len(m.Devices) != 1 || m.Devices[0] != dev {
			t.Errorf("first message = %s", s.first)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server saw no connection")
	}
}

func TestEmptyAllowIsEmptyArray(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	c := newTestClient(t, d)
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	fc.waitWritten(t, isText(`{"op":"allow","devices":[]}`))
}

func TestKeyHeaderNeverLogged(t *testing.T) {
	fc := newFakeConn()
	d, hdrs := fakeDialer(fc)
	var buf bytes.Buffer
	c := newTestClient(t, d)
	c.Logger = newLogger(&buf)
	cancel, done := runBG(c)
	fc.waitWritten(t, func(frame) bool { return true })
	stop(t, cancel, done)
	k := (*hdrs)[0].Get("X-Relay-Server-Key")
	if !hex64.MatchString(k) {
		t.Fatal("no key header")
	}
	if strings.Contains(buf.String(), k) {
		t.Fatal("key leaked into logs")
	}
}

// ---- backoff ----

func TestBackoffSequenceBoundedAndJittered(t *testing.T) {
	for _, tc := range []struct {
		name string
		rnd  float64
		want []time.Duration
	}{
		{"max", 1, []time.Duration{1, 2, 4, 8, 16, 32, 60, 60, 60}},
		{"min", 0, []time.Duration{1, 1, 1, 1, 1, 1, 1, 1, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var seq []time.Duration
			ctx, cancel := context.WithCancel(context.Background())
			c := newTestClient(t, func(ctx context.Context, url string, h http.Header) (Conn, error) {
				return nil, errors.New("refused")
			})
			c.Rand = func() float64 { return tc.rnd }
			c.Sleep = func(ctx context.Context, d time.Duration) error {
				mu.Lock()
				seq = append(seq, d)
				n := len(seq)
				mu.Unlock()
				if n >= len(tc.want) {
					cancel()
					return ctx.Err()
				}
				return nil
			}
			if err := c.Run(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("Run = %v", err)
			}
			for i, w := range tc.want {
				if seq[i] != w*time.Second {
					t.Errorf("delay[%d] = %v, want %v", i, seq[i], w*time.Second)
				}
			}
		})
	}
}

func TestBackoffDefaultJitterInRange(t *testing.T) {
	c := &Client{}
	c.defaults()
	for attempt := 0; attempt < 12; attempt++ {
		ceil := time.Second << min(attempt, 6)
		if ceil > time.Minute {
			ceil = time.Minute
		}
		for i := 0; i < 200; i++ {
			d := c.backoff(attempt)
			if d < time.Second || d > ceil {
				t.Fatalf("attempt %d: %v outside [1s,%v]", attempt, d, ceil)
			}
		}
	}
}

func TestBackoffResetsAfterLongConnection(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(1_000_000, 0)
	var seq []time.Duration
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	c := newTestClient(t, nil)
	c.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	c.Rand = func() float64 { return 1 }
	c.Dial = func(ctx context.Context, url string, h http.Header) (Conn, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 3 { // a healthy connection that lasts 61 s, then drops
			fc := newFakeConn()
			fc.onRead = func() {
				mu.Lock()
				now = now.Add(61 * time.Second)
				mu.Unlock()
				fc.Close()
			}
			return fc, nil
		}
		return nil, errors.New("refused")
	}
	c.Sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		seq = append(seq, d)
		n := len(seq)
		mu.Unlock()
		if n >= 4 {
			cancel()
			return ctx.Err()
		}
		return nil
	}
	_ = c.Run(ctx)
	want := []time.Duration{1, 2, 1, 2}
	for i, w := range want {
		if seq[i] != w*time.Second {
			t.Fatalf("seq = %v, want 1s,2s,1s,2s (reset after long connection)", seq)
		}
	}
}

// ---- heartbeat ----

func TestHeartbeatPingsThenDropsDeadPeer(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(2_000_000, 0)
	tick := make(chan struct{})
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	c := newTestClient(t, d)
	c.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	c.HeartbeatSleep = func(ctx context.Context, dur time.Duration) error {
		if dur != 30*time.Second {
			t.Errorf("heartbeat interval = %v", dur)
		}
		select {
		case <-tick:
			mu.Lock()
			now = now.Add(dur)
			mu.Unlock()
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	redial := make(chan struct{}, 1)
	c.Sleep = func(ctx context.Context, d time.Duration) error {
		select {
		case redial <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)

	fc.waitWritten(t, isText(`{"op":"allow","devices":[]}`))
	tick <- struct{}{} // t+30: silent 30 s -> ping
	fc.waitWritten(t, isText("ping"))
	fc.in <- frame{Text, []byte("pong")} // traffic at t+30 keeps it alive
	time.Sleep(20 * time.Millisecond)
	tick <- struct{}{} // t+60: 30 s since traffic
	tick <- struct{}{} // t+90: 60 s since traffic
	tick <- struct{}{} // t+120: 90 s since traffic -> dead
	select {
	case <-redial:
	case <-time.After(3 * time.Second):
		t.Fatal("dead peer was not dropped")
	}
	if !fc.isClosed() {
		t.Fatal("dead connection not closed")
	}
}

// ---- framing and control ----

type recHandler struct {
	mu    sync.Mutex
	calls []string
	fn    func(id uint32, p []byte) ([]byte, error)
}

func (h *recHandler) Serve(id uint32, p []byte) ([]byte, error) {
	h.mu.Lock()
	h.calls = append(h.calls, string(bin(id, string(p))))
	h.mu.Unlock()
	if h.fn != nil {
		return h.fn(id, p)
	}
	return nil, nil
}

func (h *recHandler) count() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.calls) }

func TestOpenClosedAndUnknownConnHandling(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	h := &recHandler{}
	c := newTestClient(t, d)
	c.Handler = h
	cancel, done := runBG(c)
	defer stop(t, cancel, done)

	fc.in <- frame{Binary, bin(5, "early")} // before open: dropped
	fc.in <- ctl(`{"op":"open","conn":5,"device":"` + strings.Repeat("a", 64) + `"}`)
	fc.in <- frame{Binary, bin(5, "one")}
	waitFor(t, func() bool { return h.count() == 1 })
	fc.in <- ctl(`{"op":"closed","conn":5}`)
	fc.in <- frame{Binary, bin(5, "late")} // after closed: dropped
	fc.in <- frame{Binary, []byte{1, 2}}   // shorter than the id: dropped
	fc.in <- ctl(`garbage{`)               // bad control: ignored
	fc.in <- ctl(`{"op":"open","conn":6,"device":"x"}`)
	fc.in <- frame{Binary, bin(6, "two")}
	waitFor(t, func() bool { return h.count() == 2 })
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.calls[0] != string(bin(5, "one")) || h.calls[1] != string(bin(6, "two")) {
		t.Fatalf("calls = %q", h.calls)
	}
}

func TestOversizeInboundFrameDropsConnection(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	c := newTestClient(t, d)
	c.Handler = EchoHandler{}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	fc.in <- ctl(`{"op":"open","conn":1,"device":"x"}`)
	fc.in <- frame{Binary, bin(1, strings.Repeat("x", MaxFrame+1))}
	waitFor(t, fc.isClosed)
	for _, fr := range fc.written() {
		if fr.t == Binary {
			t.Fatal("oversize frame was served")
		}
	}
}

func TestOversizeReplyClosesThatConnOnly(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	c := newTestClient(t, d)
	c.Handler = &recHandler{fn: func(id uint32, p []byte) ([]byte, error) {
		if id == 1 {
			return make([]byte, MaxFrame+1), nil
		}
		return p, nil
	}}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	fc.in <- ctl(`{"op":"open","conn":1,"device":"x"}`)
	fc.in <- ctl(`{"op":"open","conn":2,"device":"x"}`)
	fc.in <- frame{Binary, bin(1, "a")}
	fc.waitWritten(t, isText(`{"op":"close","conn":1}`))
	fc.in <- frame{Binary, bin(2, "b")}
	fc.waitWritten(t, func(f frame) bool { return f.t == Binary && bytes.Equal(f.b, bin(2, "b")) })
	if fc.isClosed() {
		t.Fatal("whole connection dropped for one conn's oversize reply")
	}
	for _, fr := range fc.written() {
		if fr.t == Binary && len(fr.b) > MaxFrame+4 {
			t.Fatal("oversize frame sent")
		}
	}
}

func TestSlowConnOverflowDropsOnlyThatConn(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	block := make(chan struct{})
	c := newTestClient(t, d)
	c.QueueLen = 4
	c.Handler = &recHandler{fn: func(id uint32, p []byte) ([]byte, error) {
		if id == 1 {
			<-block
		}
		return p, nil
	}}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	defer close(block) // runs first: a handler stuck in Serve cannot be interrupted
	fc.in <- ctl(`{"op":"open","conn":1,"device":"x"}`)
	fc.in <- ctl(`{"op":"open","conn":2,"device":"x"}`)
	for i := 0; i < 20; i++ {
		fc.in <- frame{Binary, bin(1, "flood")}
	}
	fc.waitWritten(t, isText(`{"op":"close","conn":1}`))
	fc.in <- frame{Binary, bin(2, "ok")}
	fc.waitWritten(t, func(f frame) bool { return f.t == Binary && bytes.Equal(f.b, bin(2, "ok")) })
	if fc.isClosed() {
		t.Fatal("overflow of conn 1 dropped the whole connection")
	}
}

func TestEchoEndToEndOverRealWebSocket(t *testing.T) {
	reply := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		if _, _, err := ws.Read(ctx); err != nil { // allow
			return
		}
		_ = ws.Write(ctx, websocket.MessageText, []byte(`{"op":"open","conn":7,"device":"`+strings.Repeat("c", 64)+`"}`))
		_ = ws.Write(ctx, websocket.MessageBinary, bin(7, "hello"))
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				reply <- b
				return
			}
		}
	}))
	defer srv.Close()
	c := &Client{URL: "ws" + strings.TrimPrefix(srv.URL, "http"), ServerID: testID,
		KeyPath: filepath.Join(t.TempDir(), "k"), Handler: EchoHandler{}}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	select {
	case b := <-reply:
		if !bytes.Equal(b, bin(7, "hello")) {
			t.Fatalf("echo = %v", b)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no echo")
	}
}

func TestReconnectsAfterServerDrop(t *testing.T) {
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		mu.Lock()
		n++
		mu.Unlock()
		ws.CloseNow()
	}))
	defer srv.Close()
	c := &Client{URL: "ws" + strings.TrimPrefix(srv.URL, "http"), ServerID: testID,
		KeyPath: filepath.Join(t.TempDir(), "k"),
		Sleep:   func(ctx context.Context, d time.Duration) error { time.Sleep(5 * time.Millisecond); return ctx.Err() }}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return n >= 3 })
}

// ---- lifecycle ----

func TestCancelStopsWithoutLeakedGoroutines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = ws.Write(r.Context(), websocket.MessageText, []byte(`{"op":"open","conn":1,"device":"x"}`))
		for {
			if _, _, err := ws.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	before := runtime.NumGoroutine()
	c := &Client{URL: "ws" + strings.TrimPrefix(srv.URL, "http"), ServerID: testID,
		KeyPath: filepath.Join(t.TempDir(), "k"), Handler: EchoHandler{}}
	cancel, done := runBG(c)
	time.Sleep(150 * time.Millisecond)
	stop(t, cancel, done)
	srv.CloseClientConnections()
	waitFor(t, func() bool { return runtime.NumGoroutine() <= before })
}

func TestValidateConfig(t *testing.T) {
	okURLs := []string{"wss://relay.example.com", "wss://relay.example.com/base", "ws://127.0.0.1:8787", "ws://localhost:8787", "ws://[::1]:8787"}
	badURLs := []string{"", "http://relay.example.com", "ws://relay.example.com", "ws://127.0.0.1.evil.com", "wss://u:p@relay.example.com",
		"wss://relay.example.com?x=1", "wss://relay.example.com#f", "wss://", "relay.example.com", "ftp://a"}
	for _, u := range okURLs {
		if err := ValidateURL(u); err != nil {
			t.Errorf("ValidateURL(%q) = %v", u, err)
		}
	}
	for _, u := range badURLs {
		if err := ValidateURL(u); err == nil {
			t.Errorf("ValidateURL(%q) accepted", u)
		}
	}
	for _, id := range []string{testID, "234567abcdefghijklmnopqrst"} {
		if err := ValidateServerID(id); err != nil {
			t.Errorf("ValidateServerID(%q) = %v", id, err)
		}
	}
	for _, id := range []string{"", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "abcdefghijklmnopqrstuvwxy", "abcdefghijklmnopqrstuvwxyza", "abcdefghijklmnopqrstuvwxy1", "../../etc/passwd/aaaaaaaaaa"} {
		if err := ValidateServerID(id); err == nil {
			t.Errorf("ValidateServerID(%q) accepted", id)
		}
	}
	bad := &Client{URL: "wss://r.example.com", ServerID: testID, KeyPath: filepath.Join(t.TempDir(), "k"), Allow: []string{"short"}}
	if err := bad.Run(context.Background()); err == nil {
		t.Error("bad allow list accepted")
	}
	many := make([]string, 101)
	for i := range many {
		many[i] = strings.Repeat("a", 64)
	}
	bad.Allow = many
	if err := bad.Run(context.Background()); err == nil {
		t.Error("101 devices accepted")
	}
}

func TestStartIsOffByDefaultAndRejectsBadFlags(t *testing.T) {
	dir := t.TempDir()
	if err := Start(context.Background(), Options{StateDir: dir}); err != nil {
		t.Fatalf("empty options must be a no-op: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFileName)); err == nil {
		t.Fatal("key created while relay is off")
	}
	for _, o := range []Options{
		{URL: "http://x.example.com", ServerID: testID, StateDir: dir},
		{URL: "wss://x.example.com", ServerID: "BAD", StateDir: dir},
		{URL: "wss://x.example.com", StateDir: dir},
		{URL: "wss://x.example.com", ServerID: testID},
	} {
		if err := Start(context.Background(), o); err == nil {
			t.Errorf("Start(%+v) accepted", o)
		}
	}
}

func TestRelayDownDoesNotAffectLocalServing(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer local.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Start's client runs in a goroutine the caller cannot wait for (the
	// service runs it for the life of the process). With no key yet, that
	// goroutine created one in StateDir after the test had returned, racing
	// t.TempDir's RemoveAll ("directory not empty"). The key is made here,
	// before Start, so the client only reads it and writes nothing.
	dir := t.TempDir()
	if _, err := LoadOrCreateKey(filepath.Join(dir, KeyFileName)); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	err := Start(ctx, Options{URL: "ws://127.0.0.1:1", ServerID: testID, StateDir: dir, Echo: true})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(began) > time.Second {
		t.Fatal("Start blocked on an unreachable relay")
	}
	resp, err := http.Get(local.URL)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("local serving affected: %v", err)
	}
	resp.Body.Close()
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

type closerHandler struct {
	recHandler
	cmu    sync.Mutex
	closed []uint32
}

func (h *closerHandler) Closed(id uint32) {
	h.cmu.Lock()
	h.closed = append(h.closed, id)
	h.cmu.Unlock()
}
func (h *closerHandler) closedIDs() []uint32 {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	return append([]uint32(nil), h.closed...)
}

// A handler that implements ConnCloser hears about every end of a relayed
// connection: relay "closed", and the relay connection going away.
func TestConnCloserHearsClosedAndSessionEnd(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	h := &closerHandler{}
	c := newTestClient(t, d)
	c.Handler = h
	cancel, done := runBG(c)

	fc.in <- ctl(`{"op":"open","conn":5,"device":"` + strings.Repeat("a", 64) + `"}`)
	fc.in <- ctl(`{"op":"open","conn":6,"device":"` + strings.Repeat("b", 64) + `"}`)
	fc.in <- ctl(`{"op":"closed","conn":5}`)
	waitFor(t, func() bool { return len(h.closedIDs()) == 1 })
	if got := h.closedIDs(); got[0] != 5 {
		t.Fatalf("closed = %v, want [5]", got)
	}
	stop(t, cancel, done) // the relay connection ends: conn 6 is reported too
	if got := h.closedIDs(); len(got) != 2 || got[1] != 6 {
		t.Fatalf("closed = %v, want [5 6]", got)
	}
}
