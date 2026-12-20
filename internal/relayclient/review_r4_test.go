package relayclient

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// Round 4 review (docs/review-results/R4_FINDINGS.md), permanent tests.

func newR4Session(t *testing.T, h Handler) *session {
	t.Helper()
	c := &Client{Handler: h, TeardownTimeout: 20 * time.Millisecond}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{c: c, conn: newFakeConn(), ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	t.Cleanup(func() { cancel(); s.wg.Wait() })
	return s
}

func (s *session) connStateFor(id uint32) *connState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns[id]
}

// ---- R4-2: a present but invalid gen makes the whole message ignored ----

func TestControlGenerationValidation(t *testing.T) {
	invalid := []struct{ name, raw string }{
		{"null", `null`},
		{"zero", `0`},
		{"negative", `-1`},
		{"float", `1.5`},
		{"float with zero fraction", `2.0`},
		{"exponent", `2e0`},
		{"string", `"2"`},
		{"huge", `4294967296`},
		{"bool", `true`},
		{"object", `{}`},
	}
	for _, h := range []struct {
		name string
		mk   func(*testing.T) Handler
	}{
		{"echo", func(*testing.T) Handler { return EchoHandler{} }},
		{"noise", func(*testing.T) Handler { return &NoiseHandler{} }},
	} {
		for _, tc := range invalid {
			for _, op := range []string{"open", "closed"} {
				t.Run(fmt.Sprintf("%s/%s/gen_%s", h.name, op, tc.name), func(t *testing.T) {
					s := newR4Session(t, h.mk(t))
					s.control([]byte(`{"op":"open","conn":7,"gen":2}`))
					before := s.connStateFor(7)
					if before == nil {
						t.Fatal("setup: connection 7 not open")
					}
					s.control([]byte(fmt.Sprintf(`{"op":%q,"conn":7,"gen":%s}`, op, tc.raw)))
					if got := s.connStateFor(7); got != before {
						t.Fatalf("invalid gen %s changed the connection (op %s)", tc.raw, op)
					}
					if w := s.conn.(*fakeConn).written(); len(w) != 0 {
						t.Fatalf("invalid gen %s produced output: %s", tc.raw, w[0].b)
					}
				})
			}
		}
	}
}

func TestControlGenerationAbsentAndValid(t *testing.T) {
	// absent: the echo handler accepts and the id alone decides.
	s := newR4Session(t, EchoHandler{})
	s.control([]byte(`{"op":"open","conn":7}`))
	if s.connStateFor(7) == nil {
		t.Fatal("echo: open without gen refused")
	}
	s.control([]byte(`{"op":"closed","conn":7}`))
	if s.connStateFor(7) != nil {
		t.Fatal("echo: closed without gen did not end the connection")
	}
	// absent: the Noise handler refuses an open (id-only close, no gen).
	n := newR4Session(t, &NoiseHandler{})
	n.control([]byte(`{"op":"open","conn":7}`))
	if n.connStateFor(7) != nil {
		t.Fatal("noise: open without gen accepted")
	}
	n.conn.(*fakeConn).waitWritten(t, isText(`{"op":"close","conn":7}`))
	// valid: only the matching generation ends the connection.
	v := newR4Session(t, &NoiseHandler{})
	v.control([]byte(`{"op":"open","conn":7,"gen":2}`))
	v.control([]byte(`{"op":"closed","conn":7,"gen":3}`))
	if v.connStateFor(7) == nil {
		t.Fatal("closed for another generation ended the connection")
	}
	v.control([]byte(`{"op":"closed","conn":7,"gen":2}`))
	if v.connStateFor(7) != nil {
		t.Fatal("closed for the same generation did not end the connection")
	}
	v.control([]byte(`{"op":"open","conn":8,"gen":4294967295}`))
	if v.connStateFor(8) == nil {
		t.Fatal("largest uint32 generation refused")
	}
}

// ---- R4-1: a late Closed of an old generation spares the replacement ----

func TestLateClosedOfOldGenerationKeepsReplacementSession(t *testing.T) {
	r := newHandlerRig(t)
	gd := &genDelayedCloser{NoiseHandler: r.h, entered: make(chan struct{}), release: make(chan struct{})}
	s := newR4Session(t, gd)
	fc := s.conn.(*fakeConn)

	s.control([]byte(`{"op":"open","conn":7,"gen":1}`))
	done := make(chan struct{})
	go func() { s.drop(7, false); close(done) }()
	genWait(t, gd.entered)
	genWait(t, done) // the 20 ms teardown timeout expired; Closed(gen 1) is still running

	s.control([]byte(`{"op":"open","conn":7,"gen":2}`))
	rc, m1, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	s.dispatch(7, m1)
	m2 := fc.waitWritten(t, func(f frame) bool { return f.t == Binary && binary.BigEndian.Uint32(f.b) == 7 })
	sess, err := rc.Finish(m2.b[4:])
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	close(gd.release) // the old Closed finishes now
	waitFor(t, func() bool { return s.c.running.Load() == 0 })

	req, _ := json.Marshal(FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": testToken}})
	frm, err := sess.Seal(req)
	if err != nil {
		t.Fatalf("replacement is unusable: %v", err)
	}
	before := len(fc.written())
	s.dispatch(7, frm)
	var resp frame
	for deadline := time.Now().Add(3 * time.Second); resp.b == nil; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no answer from the replacement")
		}
		for _, f := range fc.written()[before:] {
			if f.t == Text {
				t.Fatalf("replacement connection was closed by the late Closed: %s", f.b)
			}
			resp = f
		}
	}
	pt, err := sess.Open(resp.b[4:])
	if err != nil {
		t.Fatalf("replacement session was torn down by the late Closed: %v", err)
	}
	var fr FrameResponse
	if err := json.Unmarshal(pt, &fr); err != nil || fr.Status != 200 {
		t.Fatalf("replacement answered %s (%v)", pt, err)
	}
}

// ---- R4-3: HungCallbacks counts callbacks, not batches ----

func TestHungCallbacksCountsEachCallback(t *testing.T) {
	h := &blockingCloser{release: make(chan struct{})}
	c := &Client{Handler: h, TeardownTimeout: 20 * time.Millisecond}
	c.defaults()
	defer close(h.release)
	c.callClosed(context.Background(), []connRef{{1, 1}, {2, 1}, {3, 1}})
	if got := c.HungCallbacks(); got != 3 {
		t.Fatalf("3 abandoned callbacks, HungCallbacks()=%d", got)
	}
}

func TestHungCallbacksIgnoresCallbacksThatReturned(t *testing.T) {
	h := &partlyBlockingCloser{blockingCloser: blockingCloser{release: make(chan struct{})}}
	c := &Client{Handler: h, TeardownTimeout: 20 * time.Millisecond}
	c.defaults()
	defer close(h.release)
	c.callClosed(context.Background(), []connRef{{1, 1}, {2, 1}, {3, 1}})
	if got := c.HungCallbacks(); got != 1 {
		t.Fatalf("1 of 3 callbacks abandoned, HungCallbacks()=%d", got)
	}
}

type partlyBlockingCloser struct {
	blockingCloser
}

func (h *partlyBlockingCloser) Closed(id uint32) {
	if id == 2 { // only this one blocks
		h.blockingCloser.Closed(id)
	}
}

func TestCallClosedSeventeenthSkippedAndSlotRecovers(t *testing.T) {
	h := &blockingCloser{release: make(chan struct{})}
	c := &Client{Handler: h, TeardownTimeout: 20 * time.Millisecond}
	c.defaults()
	ids := make([]connRef, 16)
	for i := range ids {
		ids[i] = connRef{uint32(i), 1}
	}
	c.callClosed(context.Background(), ids)
	waitFor(t, func() bool { return h.calls.Load() == 16 })
	c.callClosed(context.Background(), []connRef{{17, 1}})
	if got := h.calls.Load(); got != 16 {
		t.Errorf("17th callback ran: %d", got)
	}
	close(h.release)
	waitFor(t, func() bool { return c.running.Load() == 0 })
	c.callClosed(context.Background(), []connRef{{18, 1}})
	if got := h.calls.Load(); got != 17 {
		t.Errorf("slot failed to recover: %d", got)
	}
}

func TestNoiseHandlerClosedGenEndsOnlyThatGeneration(t *testing.T) {
	r := newHandlerRig(t)
	open := func(gen uint32) *relaycrypto.Session {
		rc, m1, err := r.dev.StartReconnect()
		if err != nil {
			t.Fatal(err)
		}
		m2, err := r.h.ServeGen(7, gen, m1)
		if err != nil {
			t.Fatal(err)
		}
		s, err := rc.Finish(m2)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	_, s2 := open(1), open(2)
	r.h.ClosedGen(7, 1)
	r.h.mu.Lock()
	_, g1 := r.h.conns[connRef{7, 1}]
	_, g2 := r.h.conns[connRef{7, 2}]
	r.h.mu.Unlock()
	if g1 || !g2 {
		t.Fatalf("after ClosedGen(7,1): gen 1 present=%v, gen 2 present=%v", g1, g2)
	}
	if _, err := s2.Seal(nil); err != nil {
		t.Fatalf("generation 2 session unusable: %v", err)
	}
	// the id-only Closed keeps its old meaning: every generation of the id
	r.h.Closed(7)
	r.h.mu.Lock()
	n := len(r.h.conns)
	r.h.mu.Unlock()
	if n != 0 {
		t.Fatalf("Closed(7) left %d sessions", n)
	}
}
