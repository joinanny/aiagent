package relayclient

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// ---- control decoding: the relay's denied ack ----

func TestDecodeControlReadsDeviceStrictly(t *testing.T) {
	h := strings.Repeat("ab", 32)
	m, ok := decodeControl([]byte(`{"op":"denied","device":"` + h + `"}`))
	if !ok || m.Op != "denied" || m.Device != h {
		t.Fatalf("got %+v ok=%v", m, ok)
	}
	for _, bad := range []string{
		`{"op":"denied","device":"` + h + `","device":"` + h + `"}`,
		`{"op":"denied","DEVICE":"` + h + `"}`,
		`{"op":"denied","device":"` + h + `","device":"x"}`,
		`{"op":"denied","device":5}`,
	} {
		if _, ok := decodeControl([]byte(bad)); ok {
			t.Errorf("accepted %s", bad)
		}
	}
}

// ---- Client: revocations toward the relay ----

type fakeRevocations struct {
	mu      sync.Mutex
	pending []string
	marked  []string
}

func (f *fakeRevocations) PendingRelayRemovals() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pending...)
}

func (f *fakeRevocations) MarkRelayRemoved(h string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marked = append(f.marked, h)
	out := f.pending[:0:0]
	for _, p := range f.pending {
		if p != h {
			out = append(out, p)
		}
	}
	f.pending = out
	return nil
}

func (f *fakeRevocations) markedList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.marked...)
}

func hashN(n byte) string { return strings.Repeat(string("0123456789abcdef"[n%16]), 64) }

func denyFrame(h string) string { return `{"op":"deny","device":"` + h + `"}` }

func textOps(c *fakeConn) []string {
	var out []string
	for _, f := range c.written() {
		if f.t == Text {
			out = append(out, string(f.b))
		}
	}
	return out
}

func TestClientSendsAllowThenDenyAndStopsAfterAck(t *testing.T) {
	h1, h2 := hashN(1), hashN(2)
	rev := &fakeRevocations{pending: []string{h2}}
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	c := newTestClient(t, d)
	c.AllowFn = func() []string { return []string{h1, h2} }
	c.Revocations = rev
	c.RetrySleep = func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	cancel, done := runBG(c)
	defer stop(t, cancel, done)

	conn.waitWritten(t, isText(denyFrame(h2)))
	ops := textOps(conn)
	// h2 is pending removal: it is not in the allow list the relay is given, and the deny follows the allow
	if ops[0] != `{"op":"allow","devices":["`+h1+`"]}` {
		t.Fatalf("first control = %s", ops[0])
	}
	conn.in <- ctl(`{"op":"denied","device":"` + h2 + `"}`)
	deadline := time.Now().Add(3 * time.Second)
	for len(rev.markedList()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if got := rev.markedList(); len(got) != 1 || got[0] != h2 {
		t.Fatalf("marked = %v", got)
	}
}

func TestClientRetriesDenyWithBackoffUntilAcked(t *testing.T) {
	h := hashN(3)
	rev := &fakeRevocations{pending: []string{h}}
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	c := newTestClient(t, d)
	c.Revocations = rev
	var mu sync.Mutex
	var waits []time.Duration
	step := make(chan struct{}, 16)
	c.RetrySleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		waits = append(waits, d)
		n := len(waits)
		mu.Unlock()
		if n > 7 {
			<-ctx.Done()
			return ctx.Err()
		}
		step <- struct{}{}
		return nil
	}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := 0
		for _, o := range textOps(conn) {
			if o == denyFrame(h) {
				n++
			}
		}
		if n >= 8 || time.Now().After(deadline) {
			if n < 8 {
				t.Fatalf("only %d denies", n)
			}
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second}
	for i, w := range want {
		if waits[i] != w {
			t.Fatalf("waits = %v, want prefix %v", waits, want)
		}
	}
}

func TestClientDeniesAfterAnOfflinePeriodAndAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := relaycrypto.OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pub, hash := newStorePub(t)
	if err := st.Put(hash, relaycrypto.DeviceRecord{PublicKey: pub, DeviceID: "aaaaaaaaaaaa", Name: "P", TokenHash: strings.Repeat("c", 64)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Revoke(hash); err != nil {
		t.Fatal(err)
	}
	// "restart": a new store from the same directory, a client whose first dial fails (relay offline)
	st2, err := relaycrypto.OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	conn := newFakeConn()
	var mu sync.Mutex
	dials := 0
	first := true
	c := newTestClient(t, nil)
	c.Dial = func(ctx context.Context, url string, hdr httpHeader) (Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		dials++
		if first {
			first = false
			return nil, errors.New("relay offline")
		}
		return conn, nil
	}
	c.Sleep = func(ctx context.Context, d time.Duration) error { return nil } // reconnect at once
	c.AllowFn = st2.ActiveHashes
	c.Revocations = st2
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	conn.waitWritten(t, isText(denyFrame(hash)))
	conn.in <- ctl(`{"op":"denied","device":"` + hash + `"}`)
	deadline := time.Now().Add(3 * time.Second)
	for len(st2.PendingRelayRemovals()) > 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	st3, _ := relaycrypto.OpenDeviceStore(dir)
	if len(st3.PendingRelayRemovals()) != 0 {
		t.Fatal("the ack was not persisted")
	}
	mu.Lock()
	defer mu.Unlock()
	if dials < 2 {
		t.Fatalf("dials = %d, want a failed one and a good one", dials)
	}
}

func TestNotifyDevicesChangedPushesAllowThenDenyWithoutReconnect(t *testing.T) {
	h1, h2 := hashN(4), hashN(5)
	rev := &fakeRevocations{}
	var amu sync.Mutex
	active := []string{h1, h2}
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	c := newTestClient(t, d)
	c.AllowFn = func() []string { amu.Lock(); defer amu.Unlock(); return append([]string(nil), active...) }
	c.Revocations = rev
	c.RetrySleep = func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	conn.waitWritten(t, isText(`{"op":"allow","devices":["`+h1+`","`+h2+`"]}`))

	// revoke h2: the store drops it from the active list and marks it pending, then the client is told
	amu.Lock()
	active = []string{h1}
	amu.Unlock()
	rev.mu.Lock()
	rev.pending = []string{h2}
	rev.mu.Unlock()
	c.NotifyDevicesChanged()
	conn.waitWritten(t, isText(denyFrame(h2)))
	ops := textOps(conn)
	last := ops[len(ops)-2:]
	if last[0] != `{"op":"allow","devices":["`+h1+`"]}` || last[1] != denyFrame(h2) {
		t.Fatalf("order after notify = %v", last)
	}
}

// ---- Client.CloseConn ----

func TestClientCloseConnClosesThatGenerationAtTheRelay(t *testing.T) {
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	c := newTestClient(t, d)
	h := &genRecorder{}
	c.Handler = h
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	conn.in <- ctl(`{"op":"open","conn":7,"gen":3}`)
	deadline := time.Now().Add(3 * time.Second)
	for h.opened() == 0 && time.Now().Before(deadline) {
		conn.in <- frame{Binary, bin(7, "x")}
		time.Sleep(5 * time.Millisecond)
	}
	// a stale generation changes nothing
	c.CloseConn(7, 2)
	time.Sleep(50 * time.Millisecond)
	for _, o := range textOps(conn) {
		if strings.Contains(o, `"close"`) {
			t.Fatalf("a close for the wrong generation was sent: %s", o)
		}
	}
	c.CloseConn(7, 3)
	conn.waitWritten(t, isText(`{"op":"close","conn":7,"gen":3}`))
	h.waitClosedGen(t, 7, 3)
}

type genRecorder struct {
	mu     sync.Mutex
	n      int
	closed []connRef
}

func (g *genRecorder) Serve(id uint32, p []byte) ([]byte, error) { return g.ServeGen(id, 0, p) }
func (g *genRecorder) ServeGen(id, gen uint32, p []byte) ([]byte, error) {
	g.mu.Lock()
	g.n++
	g.mu.Unlock()
	return nil, nil
}
func (g *genRecorder) ClosedGen(id, gen uint32) {
	g.mu.Lock()
	g.closed = append(g.closed, connRef{id, gen})
	g.mu.Unlock()
}
func (g *genRecorder) opened() int { g.mu.Lock(); defer g.mu.Unlock(); return g.n }
func (g *genRecorder) waitClosedGen(t *testing.T, id, gen uint32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		g.mu.Lock()
		for _, c := range g.closed {
			if c == (connRef{id, gen}) {
				g.mu.Unlock()
				return
			}
		}
		g.mu.Unlock()
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("ClosedGen(%d,%d) never called", id, gen)
}

// ---- NoiseHandler.RevokeDevice ----

func newStoreRig(t *testing.T) (*NoiseHandler, *relaycrypto.ServerIdentity, *relaycrypto.DeviceStore) {
	t.Helper()
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := relaycrypto.OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	return &NoiseHandler{Server: srv, Token: "unused"}, id, st
}

func pairedDevice(t *testing.T, h *NoiseHandler, id *relaycrypto.ServerIdentity, devID, token string) *relaycrypto.Device {
	t.Helper()
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	d, err := relaycrypto.NewDevice(k, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Server.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: devID, Name: "P " + devID, TokenHash: tokenHashHex(token)}); err != nil {
		t.Fatal(err)
	}
	return d
}

func handshakeOn(t *testing.T, h *NoiseHandler, d *relaycrypto.Device, conn, gen uint32) (*relaycrypto.Session, error) {
	t.Helper()
	rc, m1, err := d.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	m2, err := h.ServeGen(conn, gen, m1)
	if err != nil {
		return nil, err
	}
	return rc.Finish(m2)
}

func TestNoiseHandlerRevokeDeviceEndsEverySessionOfThatDeviceOnly(t *testing.T) {
	h, id, st := newStoreRig(t)
	a := pairedDevice(t, h, id, "aaaaaaaaaaaa", "tok-a")
	b := pairedDevice(t, h, id, "bbbbbbbbbbbb", "tok-b")
	var mu sync.Mutex
	var closedAtRelay []connRef
	h.CloseConn = func(id, gen uint32) { mu.Lock(); closedAtRelay = append(closedAtRelay, connRef{id, gen}); mu.Unlock() }
	sa1, err := handshakeOn(t, h, a, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	sa2, err := handshakeOn(t, h, a, 2, 11)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := handshakeOn(t, h, b, 3, 12)
	if err != nil {
		t.Fatal(err)
	}

	known, err := h.RevokeDevice(a.Hash())
	if !known || err != nil {
		t.Fatalf("RevokeDevice = %v, %v", known, err)
	}
	for name, c := range map[string]struct {
		s         *relaycrypto.Session
		id, genID uint32
	}{"a1": {sa1, 1, 10}, "a2": {sa2, 2, 11}} {
		f, _ := c.s.Seal([]byte(`{}`))
		if out, err := h.ServeGen(c.id, c.genID, f); err == nil || out != nil {
			t.Errorf("%s: a request on a revoked device's session was answered", name)
		}
	}
	f, _ := sb.Seal([]byte(`{"method":"GET","path":"/nope"}`))
	if _, err := h.ServeGen(3, 12, f); err != nil {
		t.Fatalf("the other device's session was affected: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(closedAtRelay) != 2 {
		t.Fatalf("relay closes = %v, want the two sessions of the revoked device", closedAtRelay)
	}
	got := map[connRef]bool{}
	for _, c := range closedAtRelay {
		got[c] = true
	}
	if !got[connRef{1, 10}] || !got[connRef{2, 11}] {
		t.Fatalf("relay closes = %v", closedAtRelay)
	}
	if r, _ := st.Get(a.Hash()); r.RevokedAt.IsZero() || !r.RelayPending {
		t.Fatalf("store entry: %+v", r)
	}
	// the next handshake of the revoked device is refused by the server, whatever the relay still allows
	if _, err := handshakeOn(t, h, a, 4, 13); err == nil {
		t.Fatal("a revoked device completed a handshake")
	}
}

// RevokeDevice racing handshakes of the same device: no session may survive that the revoke did not see.
func TestNoiseHandlerRevokeRacingHandshakesLeavesNoLiveSession(t *testing.T) {
	for round := 0; round < 40; round++ {
		h, id, _ := newStoreRig(t)
		a := pairedDevice(t, h, id, "aaaaaaaaaaaa", "tok-a")
		var wg sync.WaitGroup
		results := make([]*relaycrypto.Session, 8)
		for i := range results {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				s, err := handshakeOn(t, h, a, uint32(i+1), uint32(i+1))
				if err == nil {
					results[i] = s
				}
			}(i)
		}
		_, _ = h.RevokeDevice(a.Hash())
		wg.Wait()
		for i, s := range results {
			if s == nil {
				continue
			}
			f, _ := s.Seal([]byte(`{}`))
			if out, err := h.ServeGen(uint32(i+1), uint32(i+1), f); err == nil || out != nil {
				t.Fatalf("round %d: a session of the revoked device still answers", round)
			}
		}
	}
}

// ---- token to device binding ----

func TestCheckTokenBinding(t *testing.T) {
	st, _ := relaycrypto.OpenDeviceStore(t.TempDir())
	pubA, hA := newStorePub(t)
	pubB, hB := newStorePub(t)
	_ = st.Put(hA, relaycrypto.DeviceRecord{PublicKey: pubA, DeviceID: "aaaaaaaaaaaa", Name: "A", TokenHash: tokenHashHex("tok-a")})
	_ = st.Put(hB, relaycrypto.DeviceRecord{PublicKey: pubB, DeviceID: "bbbbbbbbbbbb", Name: "B", TokenHash: tokenHashHex("tok-b")})
	if be := CheckTokenBinding(st, hA, "tok-a"); be != nil {
		t.Fatalf("own token refused: %+v", be)
	}
	for name, tok := range map[string]string{"another device's token": "tok-b", "the root admin token": "root-admin", "no token": ""} {
		be := CheckTokenBinding(st, hA, tok)
		if be == nil || be.Code != "AIAGENT_RELAY_DEVICE_MISMATCH" || be.Status != 403 {
			t.Errorf("%s: got %+v, want 403 AIAGENT_RELAY_DEVICE_MISMATCH", name, be)
		}
	}
	_, _ = st.Revoke(hA)
	if be := CheckTokenBinding(st, hA, "tok-a"); be == nil {
		t.Fatal("a revoked device's own token was accepted")
	}
	if be := CheckTokenBinding(nil, hA, "tok-a"); be == nil {
		t.Fatal("no store must fail closed")
	}
}

// ---- DeviceRevoker: the hook target for internal/world ----

func TestDeviceRevokerRevokesByWorldDeviceIDAndTellsTheClient(t *testing.T) {
	h, id, st := newStoreRig(t)
	a := pairedDevice(t, h, id, "aaaaaaaaaaaa", "tok-a")
	b := pairedDevice(t, h, id, "bbbbbbbbbbbb", "tok-b")
	sa, err := handshakeOn(t, h, a, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := handshakeOn(t, h, b, 2, 2)
	notified := make(chan struct{}, 4)
	r := &DeviceRevoker{Store: st, Handler: h, Notify: func() { notified <- struct{}{} }}
	r.DevicesRevoked([]string{"aaaaaaaaaaaa", "ffffffffffff"})
	select {
	case <-notified:
	case <-time.After(2 * time.Second):
		t.Fatal("the client was not told")
	}
	fa, _ := sa.Seal([]byte(`{}`))
	if _, err := h.ServeGen(1, 1, fa); err == nil {
		t.Fatal("the revoked device's session survived")
	}
	fb, _ := sb.Seal([]byte(`{"method":"GET","path":"/x"}`))
	if _, err := h.ServeGen(2, 2, fb); err != nil {
		t.Fatalf("the other device was affected: %v", err)
	}
	if got := st.PendingRelayRemovals(); len(got) != 1 || got[0] != a.Hash() {
		t.Fatalf("pending = %v", got)
	}
}
