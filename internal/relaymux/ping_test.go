package relaymux

import (
	"context"
	"testing"
	"time"
)

// Plan 4.3: "mux PING every 30 s while any stream is open". A long-lived stream (SSE) keeps the session
// sending PING at the interval; a session with no open stream sends none.
func TestPingWhileAStreamIsOpen(t *testing.T) {
	const every = 60 * time.Millisecond
	hold := func(ctx context.Context, s *Stream) {
		if s.WriteHeaders([]byte(`{"status":200}`), false) != nil {
			return
		}
		<-ctx.Done()
	}
	_, rp := startServer(t, Options{Limits: Limits{PingInterval: every}, Handler: hold})

	// no stream: no PING
	if f, err := rp.recvFrame(4 * every); err == nil {
		t.Fatalf("a session with no stream sent %+v", f)
	}

	rp.send(hdrF(1, true, `{}`))
	start := time.Now()
	pings := 0
	var last []byte
	for pings < 3 {
		f := rp.until(func(f Frame) bool { return f.Kind == KindPing })
		if f.StreamID != 0 || len(f.Body) != 8 || string(f.Body) == string(last) {
			t.Fatalf("PING %+v (previous body %x)", f, last)
		}
		last = append([]byte(nil), f.Body...)
		pings++
	}
	if d := time.Since(start); d < 2*every {
		t.Fatalf("3 PINGs in %s, interval is %s", d, every)
	}

	// the stream ends: no more PING
	rp.send(cancelF(1))
	time.Sleep(every) // a PING already queued may still arrive
	for {
		f, err := rp.recvFrame(3 * every)
		if err != nil {
			break
		}
		if f.Kind == KindPing {
			t.Fatalf("PING after the last stream ended")
		}
	}
}

func TestPingIntervalCanOnlyBeLowered(t *testing.T) {
	if DefaultLimits().PingInterval != 30*time.Second {
		t.Fatalf("default ping interval %s, plan says 30 s", DefaultLimits().PingInterval)
	}
	if _, err := (Limits{PingInterval: 31 * time.Second}).resolve(); err != ErrLimitRaised {
		t.Fatalf("raised ping interval: %v", err)
	}
}
