package relaymux

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// R7-M1: a canceled stream frees its map entry at once, but its handler may
// still be running. The open-stream limit must count running handlers, or a
// peer doing OPEN+CANCEL in a loop runs unbounded work.
func TestR7CanceledStreamHandlerStillCountsAgainstLimit(t *testing.T) {
	release := make(chan struct{})
	var started atomic.Int32
	h := func(ctx context.Context, s *Stream) {
		started.Add(1)
		<-release // ignores ctx on purpose: an app that keeps working after cancel
	}
	_, rp := startServer(t, Options{Limits: Limits{MaxStreams: 2}, Handler: h})
	t.Cleanup(func() { close(release) }) // runs before closeAndWait

	rp.send(hdrF(1, true, `{}`))
	rp.send(hdrF(3, true, `{}`))
	waitFor(t, "two handlers", func() bool { return started.Load() == 2 })
	rp.send(cancelF(1))
	rp.send(cancelF(3))
	time.Sleep(50 * time.Millisecond) // let the reader process both CANCELs

	rp.send(hdrF(5, true, `{}`))
	rp.expectError(5, CodeLimit)
	if n := started.Load(); n != 2 {
		t.Fatalf("a third handler started while two were still running: %d", n)
	}
}

// Once the handlers return, their slots come back.
func TestR7SlotFreedWhenHandlerReturns(t *testing.T) {
	release := make(chan struct{})
	var started atomic.Int32
	h := func(ctx context.Context, s *Stream) {
		started.Add(1)
		<-release
	}
	_, rp := startServer(t, Options{Limits: Limits{MaxStreams: 1}, Handler: h})
	rp.send(hdrF(1, true, `{}`))
	waitFor(t, "handler", func() bool { return started.Load() == 1 })
	rp.send(cancelF(1))
	close(release)
	id := uint32(1)
	waitFor(t, "slot back", func() bool {
		id += 2
		rp.send(hdrF(id, true, `{}`))
		time.Sleep(10 * time.Millisecond)
		return started.Load() >= 2
	})
}

// R7-M1 semantics, pinned: a client that cancels and re-opens faster than the handlers return gets E_LIMIT
// once MaxStreams handlers are still running, even though it never has more than one stream open. This is the
// behavior the limit is for (plan 4.3: at most 8 open streams, a canceled stream's work counts until it ends);
// a client retries after the refusal or waits. No grace period: it would re-open the hole.
func TestR7QuickCancelReopenIsRefusedWhileHandlersLinger(t *testing.T) {
	release := make(chan struct{})
	client, _ := startPair(t, Limits{MaxStreams: 2}, func(ctx context.Context, s *Stream) {
		_ = s.WriteHeaders([]byte(`{}`), false)
		<-ctx.Done()
		<-release // slow to wind down
	})
	t.Cleanup(func() { close(release) })
	var refused error
	for i := 0; i < 6 && refused == nil; i++ {
		st, err := client.Open(ctx2s(t), []byte(`{}`), true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Header(ctx2s(t)); err != nil {
			refused = err
			break
		}
		st.Cancel()
	}
	if code, ok := CodeOf(refused); !ok || code != CodeLimit {
		t.Fatalf("want E_LIMIT after quick cancel and re-open with lingering handlers, got %v", refused)
	}
}
