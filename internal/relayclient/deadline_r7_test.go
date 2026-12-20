package relayclient

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// estHandler is a handler that reports whether a connection finished its handshake (R7-M2).
type estHandler struct{ est atomic.Bool }

func (h *estHandler) Serve(uint32, []byte) ([]byte, error) { return nil, nil }
func (h *estHandler) Established(id, gen uint32) bool      { return h.est.Load() }

func r7Session(t *testing.T, h Handler, hs, idle time.Duration) (*session, *fakeConn) {
	t.Helper()
	c := &Client{Handler: h, HandshakeTimeout: hs, ConnIdleTimeout: idle}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fc := newFakeConn()
	s := &session{c: c, conn: fc, ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	t.Cleanup(func() { cancel(); s.wg.Wait() })
	return s, fc
}

func (s *session) has(id uint32) bool { s.mu.Lock(); defer s.mu.Unlock(); return s.conns[id] != nil }

func isCloseOf(id string) func(frame) bool {
	return func(f frame) bool {
		return f.t == Text && strings.Contains(string(f.b), `"op":"close"`) && strings.Contains(string(f.b), `"conn":`+id)
	}
}

// R7-M2: a relayed connection that never completes a handshake is closed (and the relay told) at the deadline.
func TestR7HandshakeDeadlineClosesSilentConnection(t *testing.T) {
	s, fc := r7Session(t, &estHandler{}, 80*time.Millisecond, time.Minute)
	s.control([]byte(`{"op":"open","conn":4,"gen":2}`))
	if !s.has(4) {
		t.Fatal("setup: connection not open")
	}
	waitUntil(t, "silent connection dropped", 2*time.Second, func() bool { return !s.has(4) })
	fc.waitWritten(t, isCloseOf("4"))
}

// A connection that finished the handshake survives the handshake deadline, then goes at the idle timeout.
func TestR7IdleTimeoutAfterHandshake(t *testing.T) {
	h := &estHandler{}
	s, fc := r7Session(t, h, 60*time.Millisecond, 250*time.Millisecond)
	s.control([]byte(`{"op":"open","conn":5,"gen":1}`))
	h.est.Store(true)
	time.Sleep(150 * time.Millisecond) // past the handshake deadline, inside the idle timeout
	if !s.has(5) {
		t.Fatal("an established connection was closed at the handshake deadline")
	}
	waitUntil(t, "idle connection dropped", 2*time.Second, func() bool { return !s.has(5) })
	fc.waitWritten(t, isCloseOf("5"))
}

// Traffic in either direction keeps an established connection alive.
func TestR7TrafficResetsIdleTimer(t *testing.T) {
	h := &estHandler{}
	h.est.Store(true)
	s, _ := r7Session(t, h, 60*time.Millisecond, 200*time.Millisecond)
	s.control([]byte(`{"op":"open","conn":6,"gen":1}`))
	for i := 0; i < 8; i++ { // 8 x 60 ms is well past one idle period
		time.Sleep(60 * time.Millisecond)
		s.dispatch(6, []byte("ping"))
		if !s.has(6) {
			t.Fatalf("an active connection was closed after %d frames", i)
		}
	}
}

// A handler that cannot report a handshake (echo) gets no deadline.
func TestR7NoDeadlineForHandlerWithoutHandshake(t *testing.T) {
	s, _ := r7Session(t, EchoHandler{}, 30*time.Millisecond, 30*time.Millisecond)
	s.control([]byte(`{"op":"open","conn":7,"gen":1}`))
	time.Sleep(200 * time.Millisecond)
	if !s.has(7) {
		t.Fatal("echo connection was closed by a deadline")
	}
}

func TestR7NoiseHandlerReportsEstablished(t *testing.T) {
	h, id, _ := newStoreRig(t)
	a := pairedDevice(t, h, id, "aaaaaaaaaaaa", "tok-a")
	if h.Established(1, 10) {
		t.Fatal("established before any handshake")
	}
	if _, err := handshakeOn(t, h, a, 1, 10); err != nil {
		t.Fatal(err)
	}
	if !h.Established(1, 10) || h.Established(1, 11) || h.Established(2, 10) {
		t.Fatal("Established must be true for exactly the (id, gen) that finished")
	}
}

// asyncEstHandler is estHandler that also keeps the sender (as NoiseHandler with a Bridge does).
type asyncEstHandler struct {
	estHandler
	mu   sync.Mutex
	send func([]byte) error
}

func (h *asyncEstHandler) OpenGen(id, gen uint32, send func([]byte) error) {
	h.mu.Lock()
	h.send = send
	h.mu.Unlock()
}

// A6: an open event stream with no events sends only keepalives, server to device. Payload in that direction
// alone keeps the relayed connection out of the idle timeout; once it stops, the timeout applies again.
func TestA6OutboundKeepalivesHoldTheConnectionOpen(t *testing.T) {
	h := &asyncEstHandler{}
	h.est.Store(true)
	s, fc := r7Session(t, h, 60*time.Millisecond, 200*time.Millisecond)
	s.control([]byte(`{"op":"open","conn":8,"gen":1}`))
	h.mu.Lock()
	send := h.send
	h.mu.Unlock()
	if send == nil {
		t.Fatal("no sender")
	}
	for i := 0; i < 8; i++ { // 8 x 60 ms is well past one idle period, nothing comes from the device
		time.Sleep(60 * time.Millisecond)
		if err := send([]byte("keepalive")); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		if !s.has(8) {
			t.Fatalf("a connection with outbound keepalives was closed after %d of them", i)
		}
	}
	waitUntil(t, "the idle timeout once keepalives stop", 2*time.Second, func() bool { return !s.has(8) })
	fc.waitWritten(t, isCloseOf("8"))
}
