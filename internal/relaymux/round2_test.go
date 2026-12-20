package relaymux

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// All peers and transports in this file are local test harness objects.
func TestA201QueueBoundOnHandlerErrors(t *testing.T) {
	a, b := newMemPair(0) // peer sends requests but does not drain responses
	c, err := NewConn(RoleServer, a, &plainSealer{}, Options{Limits: Limits{MaxQueue: 4}, Handler: func(_ context.Context, s *Stream) { _ = s.Reset(CodeRoute) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndWait(t, c); b.Close() })
	rp := &rawPeer{t: t, tr: b, sl: &plainSealer{}}
	for id := uint32(1); id < 33; id += 2 {
		rp.send(hdrF(id, true, "{}"))
		waitFor(t, "handler retirement", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.closed || c.maxID == id && len(c.streams) == 0 })
		if c.Err() != nil {
			break
		}
	}
	c.mu.Lock()
	queued, cap, closed := len(c.outq), c.lim.MaxQueue, c.closed
	c.mu.Unlock()
	if !closed && queued > cap {
		t.Fatalf("queue grew to %d frames with MaxQueue=%d; peer-triggered handler errors bypass the cap", queued, cap)
	}
}

func TestA205NeverOpenedLowerID(t *testing.T) {
	for _, f := range []Frame{cancelF(1), errF(1, CodeRoute), wuF(1, 1)} {
		t.Run(f.KindNameForReview(), func(t *testing.T) {
			c, rp := startServer(t, Options{Handler: func(ctx context.Context, s *Stream) { <-ctx.Done() }})
			rp.send(hdrF(5, true, "{}")) // 1 and 3 were never opened
			rp.send(f)
			rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
			got := rp.until(func(f Frame) bool { return f.Kind == KindPong || f.Kind == KindError && f.StreamID == 0 })
			if got.Kind == KindPong {
				t.Fatalf("accepted control frame for never-opened id 1 below maxID 5; Err=%v", c.Err())
			}
		})
	}
}
func (f Frame) KindNameForReview() string {
	switch f.Kind {
	case KindCancel:
		return "cancel"
	case KindError:
		return "error"
	default:
		return "window_update"
	}
}

func TestA204LoweredFrameBodyRejectsLocalHeaders(t *testing.T) {
	c, rp := startClient(t, Options{Limits: Limits{MaxFrameBody: 8}})
	if _, err := c.Open(context.Background(), []byte("123456789"), true); err != nil {
		return
	}
	got := rp.until(func(f Frame) bool { return f.Kind == KindHeaders })
	if len(got.Body) > c.lim.MaxFrameBody {
		t.Fatalf("Open emitted %d-byte HEADERS with MaxFrameBody=%d; identically configured peer rejects it", len(got.Body), c.lim.MaxFrameBody)
	}
}

func TestA202EarlyResponseSurvivesRequestCancellation(t *testing.T) {
	c, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {
		if err := s.WriteHeaders([]byte(`{"status":413}`), false); err != nil {
			return
		}
		_, _ = s.Write([]byte("request refused"))
	})
	s, err := c.Open(ctx2s(t), []byte("{}"), false)
	if err != nil {
		t.Fatal(err)
	}
	// Let the handler's END and automatic CANCEL both arrive before consuming.
	waitFor(t, "terminal response", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return s.err != nil || s.finished })
	body, err := io.ReadAll(s)
	if err != nil || string(body) != "request refused" {
		t.Fatalf("completed response lost when handler cancels unfinished upload: body=%q err=%v", body, err)
	}
}

// R3-5: the early response is kept and the upload, not the response, reports
// the cancellation: a Write after END+CANCEL must say ErrCanceledByPeer (not
// "write after end"), and the response must still be readable.
func TestA202WriteAfterEarlyResponseReportsCancellation(t *testing.T) {
	c, rp := startClient(t, Options{})
	s, err := c.Open(ctx2s(t), []byte("{}"), false)
	if err != nil {
		t.Fatal(err)
	}
	rp.send(hdrF(s.ID(), false, "{}"))
	rp.send(dataF(s.ID(), true, []byte("refused")))
	rp.send(cancelF(s.ID()))
	waitFor(t, "upload canceled", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return s.upCanceled })
	if _, err := s.Write([]byte("more body")); !errors.Is(err, ErrCanceledByPeer) {
		t.Fatalf("Write after the peer stopped the upload = %v, want ErrCanceledByPeer", err)
	}
	if body, err := io.ReadAll(s); err != nil || string(body) != "refused" {
		t.Fatalf("early response lost: %q, %v", body, err)
	}
}

// R3-5: the sending side must cap its own HEADERS by the frame body limit too,
// not only by MaxHeaderBytes (a peer with the same limit rejects the frame).
func TestA204LoweredFrameBodyRejectsHandlerHeaders(t *testing.T) {
	got := make(chan error, 1)
	_, rp := startServer(t, Options{Limits: Limits{MaxFrameBody: 8}, Handler: func(ctx context.Context, s *Stream) {
		got <- s.WriteHeaders([]byte("123456789"), true)
	}})
	rp.send(hdrF(1, true, "{}"))
	select {
	case err := <-got:
		if !errors.Is(err, ErrHeaderTooLarge) {
			t.Fatalf("WriteHeaders with 9 bytes under MaxFrameBody=8 = %v, want ErrHeaderTooLarge", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler never ran")
	}
}

func TestA203FinishedReadDoesNotRestartIdleTimer(t *testing.T) {
	c, rp := startClient(t, Options{})
	s, err := c.Open(ctx2s(t), []byte("{}"), true)
	if err != nil {
		t.Fatal(err)
	}
	rp.send(hdrF(s.ID(), false, "{}"))
	rp.send(dataF(s.ID(), true, []byte("x")))
	waitFor(t, "finished stream", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return s.finished })
	if _, err := io.ReadAll(s); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	restarted := s.idle.Stop()
	c.mu.Unlock()
	if restarted {
		t.Fatal("reading a retired stream restarted its 5-minute timer, retaining the Stream and Conn after completion")
	}
}

// Receipt-credit regression: four stalled request readers must not block a fifth.
func TestCreditOnReceiptFourSlowReaders(t *testing.T) {
	c, rp := startServer(t, Options{Handler: func(ctx context.Context, s *Stream) { <-ctx.Done() }})
	for id := uint32(1); id <= 7; id += 2 {
		rp.send(hdrF(id, false, "{}"))
		rp.send(dataF(id, false, make([]byte, MaxBody)))
		rp.send(dataF(id, false, make([]byte, (64<<10)-MaxBody)))
	}
	rp.send(hdrF(9, false, "{}"))
	rp.send(dataF(9, false, []byte("x")))
	rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
	rp.until(func(f Frame) bool { return f.Kind == KindPong })
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || len(c.streams[9].chunks) != 1 {
		t.Fatalf("fifth stream stalled or closed: %v", c.err)
	}
}

func TestTombQueueCompactsAfterDrops(t *testing.T) {
	c, _ := startClient(t, Options{Limits: Limits{MaxTombstones: 4}})
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := uint32(1); id < 2001; id += 2 {
		c.addTombLocked(id)
		c.dropTombLocked(id)
	}
	if len(c.tombQ) > 2*c.lim.MaxTombstones+16 {
		t.Fatalf("tombQ grew: %d", len(c.tombQ))
	}
}

func TestA206PlanHeaderLengthMatchesCodec(t *testing.T) {
	plan, err := os.ReadFile("../../docs/V6_RELAY_PHASE1.md")
	if err != nil {
		t.Fatal(err)
	}
	if HeaderLen == 6 && strings.Contains(string(plan), "7-byte mux header") {
		t.Fatal("phase-plan prose says 7-byte mux header; codec and v2 vectors use 6")
	}
}
