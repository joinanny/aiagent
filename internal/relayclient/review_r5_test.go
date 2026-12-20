package relayclient

import (
	"context"
	"testing"
	"time"
)

// Round 5 review (docs/review-results/R5_FINDINGS.md), permanent tests.

// gateHandler holds the worker inside ServeGen until released, so the test
// decides the order of ServeGen and ClosedGen without sleeping.
type gateHandler struct {
	*NoiseHandler
	entered chan struct{}
	release chan struct{}
}

func (g *gateHandler) ServeGen(id, gen uint32, p []byte) ([]byte, error) {
	close(g.entered)
	<-g.release
	return g.NoiseHandler.ServeGen(id, gen, p)
}

func (h *NoiseHandler) connCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.conns)
}

// ---- R5-1: ServeGen after ClosedGen must not re-create a session ----

func TestServeGenAfterClosedGenCreatesNoSession(t *testing.T) {
	r := newHandlerRig(t)
	_, m1, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	r.h.ClosedGen(7, 1)
	if out, err := r.h.ServeGen(7, 1, m1); err == nil || len(out) != 0 {
		t.Fatalf("ServeGen(7,1) after ClosedGen(7,1) answered %d bytes, err=%v", len(out), err)
	}
	if n := r.h.connCount(); n != 0 {
		t.Fatalf("leaked %d Noise session(s) for a closed connection", n)
	}
	// the refused message 1 was not spent: another generation still works
	if _, err := r.h.ServeGen(7, 2, m1); err != nil {
		t.Fatalf("a different generation of the same id was refused: %v", err)
	}
}

func TestServeGenRacingClosedGenThroughClient(t *testing.T) {
	r := newHandlerRig(t)
	g := &gateHandler{NoiseHandler: r.h, entered: make(chan struct{}), release: make(chan struct{})}
	s := newR4Session(t, g)
	s.control([]byte(`{"op":"open","conn":7,"gen":1}`))
	_, m1, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	s.dispatch(7, m1)
	select {
	case <-g.entered: // the worker is inside ServeGen, the handshake has not started
	case <-time.After(5 * time.Second):
		t.Fatal("worker never reached ServeGen")
	}
	s.control([]byte(`{"op":"closed","conn":7,"gen":1}`)) // ClosedGen(7,1) runs first
	close(g.release)
	s.cancel()
	s.wg.Wait()
	if n := r.h.connCount(); n != 0 {
		t.Fatalf("leaked %d Noise session(s) after the connection was closed", n)
	}
}

func TestIDOnlyClosedAlsoRefusesItsGenerations(t *testing.T) {
	r := newHandlerRig(t)
	_, m1, _ := r.dev.StartReconnect()
	if _, err := r.h.ServeGen(7, 1, m1); err != nil {
		t.Fatal(err)
	}
	r.h.Closed(7)
	_, m2, _ := r.dev.StartReconnect()
	if _, err := r.h.ServeGen(7, 1, m2); err == nil {
		t.Fatal("generation 1 of id 7 was served again after Closed(7)")
	}
	if n := r.h.connCount(); n != 0 {
		t.Fatalf("%d session(s) left", n)
	}
}

func TestClosedPairMemoryIsBoundedAndEvictsOldestFirst(t *testing.T) {
	h := &NoiseHandler{}
	total := uint32(maxClosedGens + 500)
	for g := uint32(1); g <= total; g++ {
		h.ClosedGen(7, g)
	}
	h.mu.Lock()
	n, ring := len(h.closedGen), len(h.closedRing)
	_, oldest := h.closedGen[connRef{7, 1}]
	_, newest := h.closedGen[connRef{7, total}]
	_, firstKept := h.closedGen[connRef{7, total - maxClosedGens + 1}]
	h.mu.Unlock()
	if n > maxClosedGens || ring > maxClosedGens {
		t.Fatalf("closed memory grew to %d entries (ring %d), cap %d", n, ring, maxClosedGens)
	}
	if oldest {
		t.Error("the oldest closed pair was not evicted")
	}
	if !newest || !firstKept {
		t.Errorf("recent pairs lost: newest=%v firstKept=%v", newest, firstKept)
	}
	// the same pair closed twice must not take two slots
	h.ClosedGen(7, total)
	h.mu.Lock()
	n = len(h.closedGen)
	h.mu.Unlock()
	if n != maxClosedGens {
		t.Errorf("closing a known pair again changed the size to %d", n)
	}
}

// Only eviction reopens a pair. Generations are issued once by the relay (a
// counter, 0 never) and a Worker connection lives far shorter than 2^32
// connections, so a pair that is evicted is never legitimately reused, and an
// evicted pair that is replayed is just a handshake again (replay memory and the
// device allowlist still apply).
func TestEvictedPairIsTheOnlyWayToReopen(t *testing.T) {
	r := newHandlerRig(t)
	r.h.ClosedGen(9, 1)
	_, m1, _ := r.dev.StartReconnect()
	if _, err := r.h.ServeGen(9, 1, m1); err == nil {
		t.Fatal("closed pair served before eviction")
	}
	for g := uint32(2); g < 2+maxClosedGens; g++ {
		r.h.ClosedGen(9, g)
	}
	_, m2, _ := r.dev.StartReconnect()
	if _, err := r.h.ServeGen(9, 1, m2); err != nil {
		t.Fatalf("evicted pair (9,1) still refused: %v", err)
	}
}

// Generation 0 is the id-only legacy path where an id IS reused, so it must
// never be remembered as closed (see V6_RELAY_T1_NOTES.md, R5-1).
func TestLegacyIDReuseAfterClosedStillServes(t *testing.T) {
	r := newHandlerRig(t)
	r.open(t, 5)
	r.h.Closed(5)
	r.h.ClosedGen(5, 0)
	r.open(t, 5)
	if n := r.h.connCount(); n != 1 {
		t.Fatalf("expected the reused id to hold 1 session, have %d", n)
	}
}

// ---- R5-3: the worker must call ServeGen with the relay's generation ----

// The assertion looks at the handler's own state, not at a session made on the
// device side (a device Seal can never show which key the handler used).
func TestWorkerHandsTheGenerationToTheHandler(t *testing.T) {
	r := newHandlerRig(t)
	s := newR4Session(t, r.h)
	s.control([]byte(`{"op":"open","conn":7,"gen":3}`))
	_, m1, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	s.dispatch(7, m1)
	deadline := time.After(5 * time.Second)
	for r.h.connCount() == 0 {
		select {
		case <-deadline:
			t.Fatal("handler never created a session")
		case <-time.After(time.Millisecond):
		}
	}
	r.h.mu.Lock()
	_, atGen := r.h.conns[connRef{7, 3}]
	_, atZero := r.h.conns[connRef{7, 0}]
	r.h.mu.Unlock()
	if !atGen || atZero {
		t.Fatalf("session stored at (7,3)=%v, at (7,0)=%v; the worker did not call ServeGen with the generation", atGen, atZero)
	}
}

// ---- R5-2: strict control messages (no duplicate keys, no case variants) ----

func TestControlRejectsAmbiguousKeys(t *testing.T) {
	bad := []struct{ name, raw string }{
		{"duplicate gen valid then invalid", `{"op":"closed","conn":7,"gen":2,"gen":null}`},
		{"duplicate gen invalid then valid", `{"op":"closed","conn":7,"gen":null,"gen":2}`},
		{"duplicate gen both valid", `{"op":"closed","conn":7,"gen":2,"gen":3}`},
		{"upper GEN", `{"op":"closed","conn":7,"GEN":2}`},
		{"mixed Gen", `{"op":"closed","conn":7,"Gen":2}`},
		{"gen and GEN", `{"op":"closed","conn":7,"gen":2,"GEN":3}`},
		{"GEN then gen", `{"op":"closed","conn":7,"GEN":3,"gen":2}`},
		{"duplicate conn", `{"op":"closed","conn":7,"conn":8,"gen":2}`},
		{"upper CONN", `{"op":"closed","CONN":7,"gen":2}`},
		{"duplicate op", `{"op":"closed","op":"open","conn":7,"gen":2}`},
		{"upper OP", `{"OP":"closed","conn":7,"gen":2}`},
		{"conn null", `{"op":"closed","conn":null,"gen":2}`},
		{"trailing data", `{"op":"closed","conn":7,"gen":2} {"x":1}`},
		{"escaped key spells gen", `{"op":"closed","conn":7,"\u0067en":3,"gen":2}`},
	}
	for _, tc := range bad {
		for _, h := range []struct {
			name string
			h    Handler
		}{{"echo", EchoHandler{}}, {"noise", &NoiseHandler{}}} {
			t.Run(h.name+"/"+tc.name, func(t *testing.T) {
				s := newR4Session(t, h.h)
				s.control([]byte(`{"op":"open","conn":7,"gen":2}`))
				before := s.connStateFor(7)
				if before == nil {
					t.Fatal("setup: connection 7 not open")
				}
				s.control([]byte(tc.raw))
				if got := s.connStateFor(7); got != before {
					t.Fatalf("ambiguous message %s changed the connection", tc.raw)
				}
				// an open with the same shape must not open a connection either
				s.control([]byte(`{"op":"open","conn":9,"gen":2,"gen":3}`))
				if s.connStateFor(9) != nil {
					t.Fatal("open with a duplicate gen was accepted")
				}
			})
		}
	}
}

func TestControlStrictDecoderKeepsValidMessages(t *testing.T) {
	good := []string{
		`{"op":"closed","conn":7,"gen":2}`,
		`{"gen":2,"conn":7,"op":"closed"}`,
		` {"op":"closed", "conn":7, "gen":2, "extra":{"gen":1,"gen":5,"GEN":9}} `, // nested keys belong to an ignored value
		`{"op":"closed","conn":7,"gen":2,"unknown":[1,{"gen":3}],"Other":true}`,
		`{"op":"closed","conn":7,"gen":2,"genx":1,"gen2":4,"xgen":5}`, // other names, not variants
	}
	for _, raw := range good {
		s := newR4Session(t, EchoHandler{})
		s.control([]byte(`{"op":"open","conn":7,"gen":2}`))
		if s.connStateFor(7) == nil {
			t.Fatal("setup: connection 7 not open")
		}
		s.control([]byte(raw))
		if s.connStateFor(7) != nil {
			t.Errorf("valid message not applied: %s", raw)
		}
	}
	s := newR4Session(t, EchoHandler{})
	s.control([]byte(`{"gen":4,"extra":{"gen":1,"gen":2},"op":"open","conn":3}`))
	if cs := s.connStateFor(3); cs == nil || cs.gen != 4 {
		t.Fatalf("valid open not applied with its own gen: %+v", cs)
	}
}

// ---- R5-4: the relay re-announces the same (id, gen) after a server reconnect ----

type resultHandler struct {
	*NoiseHandler
	res chan error
}

func (h *resultHandler) ServeGen(id, gen uint32, p []byte) ([]byte, error) {
	out, err := h.NoiseHandler.ServeGen(id, gen, p)
	h.res <- err
	return out, err
}

// The end of the first session calls ClosedGen for its live connections. When
// the Worker re-announces the same (id, gen) to the next session, the Noise
// session of that device is gone (its keys died with the first session), so a
// fresh handshake on it is refused: fail closed, the device reconnects with a
// new generation. NoiseHandler.ClosedGen never blocks, so a stalled teardown
// cannot tear down state of the re-announced connection (only custom handlers
// can stall; see V6_RELAY_T1_NOTES.md).
func TestReannouncedPairAfterSessionEndIsRefused(t *testing.T) {
	r := newHandlerRig(t)
	h := &resultHandler{NoiseHandler: r.h, res: make(chan error, 1)}
	s1 := newR4Session(t, h)
	s1.control([]byte(`{"op":"open","conn":7,"gen":1}`))
	_, m1, _ := r.dev.StartReconnect()
	s1.dispatch(7, m1)
	if err := <-h.res; err != nil {
		t.Fatalf("first handshake: %v", err)
	}
	s1.cancel()
	s1.wg.Wait()
	s1.c.callClosed(context.Background(), []connRef{{7, 1}}) // what the end of a session does
	if n := r.h.connCount(); n != 0 {
		t.Fatalf("%d session(s) survived the end of the session", n)
	}
	s2 := newR4Session(t, h)
	s2.control([]byte(`{"op":"open","conn":7,"gen":1}`))
	_, m2, _ := r.dev.StartReconnect()
	s2.dispatch(7, m2)
	if err := <-h.res; err == nil {
		t.Fatal("a handshake on a re-announced closed pair was served")
	}
	if n := r.h.connCount(); n != 0 {
		t.Fatalf("%d session(s) for the re-announced pair", n)
	}
}
