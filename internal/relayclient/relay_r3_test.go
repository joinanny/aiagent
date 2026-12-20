package relayclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// ---- R3-1: per-connection generation on the wire ----

// genRelay models the Worker's close routing: a close with a gen closes only
// the socket of that generation, a close without one closes whatever holds the id.
type genRelay struct {
	*fakeConn
	mu       sync.Mutex
	curGen   uint32 // generation currently held by the relay-side socket of conn 7
	alive    bool
	closeLog []string
}

func (f *genRelay) Write(ctx context.Context, typ MsgType, b []byte) error {
	var m struct {
		Op   string  `json:"op"`
		Conn uint32  `json:"conn"`
		Gen  *uint32 `json:"gen"`
	}
	if typ == Text && json.Unmarshal(b, &m) == nil && m.Op == "close" {
		f.mu.Lock()
		f.closeLog = append(f.closeLog, string(b))
		if m.Conn == 7 && (m.Gen == nil || *m.Gen == f.curGen) {
			f.alive = false
		}
		f.mu.Unlock()
	}
	return f.fakeConn.Write(ctx, typ, b)
}

func (f *genRelay) relayInstalls(gen uint32) {
	f.mu.Lock()
	f.curGen, f.alive = gen, true
	f.mu.Unlock()
}

func (f *genRelay) isAlive() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.alive }

func TestStaleCloseDoesNotCloseRelaySideReplacement(t *testing.T) {
	h := &genDelayedCloser{NoiseHandler: &NoiseHandler{}, entered: make(chan struct{}), release: make(chan struct{})}
	c := &Client{Handler: h}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	f := &genRelay{fakeConn: newFakeConn()}
	s := &session{c: c, conn: f, ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	s.control([]byte(`{"op":"open","conn":7,"gen":1}`))
	s.mu.Lock()
	old := s.conns[7]
	s.mu.Unlock()
	if old == nil {
		t.Fatal("open with a generation was not installed")
	}
	dropped := make(chan struct{})
	go func() { s.dropConn(7, old, true); close(dropped) }()
	genWait(t, h.entered)
	f.relayInstalls(2) // the relay has already replaced conn 7 (generation 2)
	opened := make(chan struct{})
	go func() { s.control([]byte(`{"op":"open","conn":7,"gen":2,"future":true}`)); close(opened) }()
	close(h.release)
	genWait(t, dropped)
	genWait(t, opened)
	s.drop(7, false)
	cancel()
	s.wg.Wait()
	if !f.isAlive() {
		t.Fatalf("stale close killed the relay-side replacement; closes sent: %v", f.closeLog)
	}
	if len(f.closeLog) != 1 || f.closeLog[0] != `{"op":"close","conn":7,"gen":1}` {
		t.Fatalf("close must echo the generation of the connection it ends: %v", f.closeLog)
	}
}

type errHandler struct{}

func (errHandler) Serve(uint32, []byte) ([]byte, error) { return nil, errors.New("boom") }

func TestCloseEchoesGenerationAndOmitsItWhenAbsent(t *testing.T) {
	for _, tc := range []struct{ open, want string }{
		{`{"op":"open","conn":9,"gen":5}`, `{"op":"close","conn":9,"gen":5}`},
		{`{"op":"open","conn":9}`, `{"op":"close","conn":9}`}, // echo path against an older relay: as before
		// a present gen of 0 is not "absent": that message is ignored (TestControlGenerationValidation)
	} {
		fc := newFakeConn()
		d, _ := fakeDialer(fc)
		c := newTestClient(t, d)
		c.Handler = errHandler{}
		cancel, done := runBG(c)
		fc.in <- ctl(tc.open)
		fc.in <- frame{Binary, bin(9, "x")}
		fc.waitWritten(t, isText(tc.want))
		stop(t, cancel, done)
	}
}

func TestClosedWithOtherGenerationKeepsConnection(t *testing.T) {
	c := &Client{Handler: &recHandler{}}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{c: c, conn: newFakeConn(), ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	has := func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.conns[3] != nil }
	s.control([]byte(`{"op":"open","conn":3,"gen":2}`))
	s.control([]byte(`{"op":"closed","conn":3,"gen":1}`)) // a stale closed for the previous generation
	if !has() {
		t.Fatal("closed for generation 1 dropped generation 2")
	}
	s.control([]byte(`{"op":"closed","conn":3,"gen":2}`))
	if has() {
		t.Fatal("closed for the current generation did not drop it")
	}
	s.control([]byte(`{"op":"open","conn":3}`)) // echo path: no generation, id-only closed as before
	s.control([]byte(`{"op":"closed","conn":3}`))
	if has() {
		t.Fatal("id-only closed no longer works for a connection opened without a generation")
	}
	s.wg.Wait()
}

func TestNoiseHandlerRequiresGeneration(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	h := newHandlerRig(t).h
	c := newTestClient(t, d)
	c.Handler = h
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	fc.in <- ctl(`{"op":"open","conn":4}`)
	fc.waitWritten(t, isText(`{"op":"close","conn":4}`)) // refused: an id-only connection could be closed or replaced by a stale close
	fc.in <- ctl(`{"op":"open","conn":4,"gen":0}`)
	fc.in <- ctl(`{"op":"open","conn":5,"gen":1}`)
	fc.in <- frame{Binary, bin(5, "junk")} // the handler runs only on an accepted connection and closes it with its generation
	fc.waitWritten(t, isText(`{"op":"close","conn":5,"gen":1}`))
	for _, fr := range fc.written() {
		if string(fr.b) == `{"op":"close","conn":4,"gen":1}` {
			t.Fatal("conn 4 was accepted")
		}
	}
	// a closed without a generation must not touch a Noise connection either
	fc.in <- ctl(`{"op":"open","conn":6,"gen":3}`)
	fc.in <- ctl(`{"op":"closed","conn":6}`)
	fc.in <- frame{Binary, bin(6, "junk")}
	fc.waitWritten(t, isText(`{"op":"close","conn":6,"gen":3}`))
}

// ---- R3-2: bounded, cancellable teardown ----

// blockingCloser never returns from Closed until released.
type blockingCloser struct {
	recHandler
	release chan struct{}
	calls   atomic.Int32
}

func (h *blockingCloser) Closed(uint32) { h.calls.Add(1); <-h.release }

func TestHungClosedCallbackDoesNotStopReconnect(t *testing.T) {
	h := &blockingCloser{release: make(chan struct{})}
	defer close(h.release)
	c1, c2 := newFakeConn(), newFakeConn()
	var dials atomic.Int32
	dial, _ := fakeDialer(c1, c2)
	c := newTestClient(t, func(ctx context.Context, u string, hd http.Header) (Conn, error) {
		dials.Add(1)
		return dial(ctx, u, hd)
	})
	c.Handler = h
	c.TeardownTimeout = 50 * time.Millisecond
	c.Sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	cancel, done := runBG(c)
	defer stop(t, cancel, done)

	c1.in <- ctl(`{"op":"open","conn":4,"gen":1}`)
	c1.in <- ctl(`{"op":"open","conn":4,"gen":2}`) // replaces conn 4: Closed hangs inside the read loop
	waitFor(t, func() bool { return h.calls.Load() >= 1 })
	c1.Close() // the relay connection drops while a callback is stuck
	waitFor(t, func() bool { return dials.Load() >= 2 })
	waitFor(t, func() bool { return c.HungCallbacks() >= 1 })
}

func TestHungClosedCallbacksAreCapped(t *testing.T) {
	h := &blockingCloser{release: make(chan struct{})}
	defer close(h.release)
	c := &Client{Handler: h, TeardownTimeout: 5 * time.Millisecond}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{c: c, conn: newFakeConn(), ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	for i := 0; i < 3*maxHungCallbacks; i++ {
		s.control([]byte(`{"op":"open","conn":4,"gen":1}`))
		s.drop(4, false)
	}
	if n := h.calls.Load(); int(n) > maxHungCallbacks {
		t.Fatalf("%d callbacks stuck in Closed, cap is %d", n, maxHungCallbacks)
	}
	s.wg.Wait()
}

// ---- R3-3 / R3-2 from the review, as written by the reviewer ----

func TestGenerationWrapCannotResurrectClosedHandshake(t *testing.T) {
	r := newHandlerRig(t)
	g := &genGate{}
	for i := range g.entered {
		g.entered[i], g.release[i] = make(chan struct{}), make(chan struct{})
	}
	r.srv = relaycrypto.NewServer(r.id, relaycrypto.Options{Rand: g})
	k, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.srv.AllowDevice(k.Public); err != nil {
		t.Fatal(err)
	}
	r.dev, err = relaycrypto.NewDevice(k, r.id.ServerID(), r.id.StaticPublic(), r.id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.h.Server = r.srv
	r.h.gen = ^uint64(0)
	defer r.srv.Revoke(r.dev.Hash())
	_, m1, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		b   []byte
		err error
	}
	done := make(chan result, 1)
	go func() { b, e := r.h.Serve(7, m1); done <- result{b, e} }()
	genWait(t, g.entered[0])
	r.h.Closed(7)
	close(g.release[0])
	got := <-done
	defer r.h.Closed(7)
	if got.err == nil || len(got.b) != 0 {
		t.Fatalf("closed handshake resurrected at counter wrap: reply=%d err=%v", len(got.b), got.err)
	}
}

func TestCanceledOpenDoesNotWaitForClosedCallback(t *testing.T) {
	h := &genDelayedCloser{NoiseHandler: &NoiseHandler{}, entered: make(chan struct{}), release: make(chan struct{})}
	c := &Client{Handler: h}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{c: c, conn: newFakeConn(), ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	s.control([]byte(`{"op":"open","conn":7,"gen":1}`))
	done := make(chan struct{})
	go func() { s.control([]byte(`{"op":"open","conn":7,"gen":2}`)); close(done) }()
	genWait(t, h.entered)
	cancel()
	returned := false
	select {
	case <-done:
		returned = true
	case <-time.After(500 * time.Millisecond):
	}
	close(h.release)
	genWait(t, done)
	s.drop(7, false)
	s.wg.Wait()
	if !returned {
		t.Fatal("open/read-loop remained in Closed after session cancellation")
	}
}
