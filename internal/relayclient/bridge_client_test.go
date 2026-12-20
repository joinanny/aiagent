package relayclient

import (
	"strings"
	"sync"
	"testing"
)

// asyncHandler pushes from its own goroutine through the sender given at OpenGen.
type asyncHandler struct {
	recHandler
	mu2   sync.Mutex
	sends map[uint32]func([]byte) error
}

func (h *asyncHandler) OpenGen(id, gen uint32, send func([]byte) error) {
	h.mu2.Lock()
	if h.sends == nil {
		h.sends = map[uint32]func([]byte) error{}
	}
	h.sends[id] = send
	h.mu2.Unlock()
}

func (h *asyncHandler) sender(id uint32) func([]byte) error {
	h.mu2.Lock()
	defer h.mu2.Unlock()
	return h.sends[id]
}

// Behaviour 8: the client gives an AsyncOpener handler a sender for each opened connection; what it sends goes
// out as that connection's binary frame, and the sender stops working once the connection is closed.
func TestClientGivesAsyncHandlerASenderPerConnection(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	h := &asyncHandler{}
	c := newTestClient(t, d)
	c.Handler = h
	cancel, done := runBG(c)
	defer stop(t, cancel, done)

	fc.in <- ctl(`{"op":"open","conn":7,"device":"` + strings.Repeat("a", 64) + `"}`)
	waitFor(t, func() bool { return h.sender(7) != nil })
	if err := h.sender(7)([]byte("pushed")); err != nil {
		t.Fatal(err)
	}
	fc.waitWritten(t, func(f frame) bool { return f.t == Binary && string(f.b) == string(bin(7, "pushed")) })
	send := h.sender(7)
	fc.in <- ctl(`{"op":"closed","conn":7}`)
	waitFor(t, func() bool { return send([]byte("late")) != nil })
}
