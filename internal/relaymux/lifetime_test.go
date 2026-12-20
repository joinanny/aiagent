package relaymux

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A7 (plan 4.5): a Noise session ends after 24 h, 2^20 frames per direction or 512 MiB, whichever comes
// first, with a fatal ERROR E_LIMIT; then the client reconnects with a fresh handshake. The numbers are
// limits like the others: a caller may lower them (tests), never raise them, and nothing on the wire can
// change or reset them.

func TestLifetimeDefaultsArePlanNumbersAndCannotBeRaised(t *testing.T) {
	d := DefaultLimits()
	if d.MaxSessionAge != 24*time.Hour || d.MaxSessionFrames != 1<<20 || d.MaxSessionBytes != 512<<20 {
		t.Fatalf("defaults %s %d %d", d.MaxSessionAge, d.MaxSessionFrames, d.MaxSessionBytes)
	}
	for _, l := range []Limits{
		{MaxSessionAge: 24*time.Hour + time.Second},
		{MaxSessionFrames: 1<<20 + 1},
		{MaxSessionBytes: 512<<20 + 1},
		{MaxSessionFrames: -1},
	} {
		if _, err := l.resolve(); err != ErrLimitRaised {
			t.Fatalf("%+v accepted: %v", l, err)
		}
	}
}

// pingFrame is a PING with an 8-byte body.
func pingFrame(n byte) Frame { return Frame{Kind: KindPing, Body: []byte{0, 0, 0, 0, 0, 0, 0, n}} }

// Sending: with MaxSessionFrames = 6 the server sends at most 5 ordinary frames, and its 6th frame is the
// fatal ERROR E_LIMIT; then the transport closes. Each PING the peer sends costs the server one PONG.
func TestLifetimeFramesSentEndsTheSession(t *testing.T) {
	c, rp := startServer(t, Options{Limits: Limits{MaxSessionFrames: 6}, Handler: echo})
	for i := byte(1); i <= 5; i++ {
		rp.send(pingFrame(i))
		if f := rp.until(func(f Frame) bool { return true }); f.Kind != KindPong || f.Body[7] != i {
			t.Fatalf("frame %d: %+v", i, f)
		}
	}
	rp.send(pingFrame(6))
	rp.expectFatal(CodeLimit)
	<-c.Done()
	if code, ok := CodeOf(c.Err()); !ok || code != CodeLimit {
		t.Fatalf("Err %v", c.Err())
	}
}

// Receiving: a peer that sends more than MaxSessionFrames is refused with E_LIMIT before its frame is
// decrypted, whatever it sends (a peer that keeps to the rule sends its own ERROR as frame number max).
func TestLifetimeFramesReceivedEndsTheSession(t *testing.T) {
	sl := &countingSealer{}
	a, b := newMemPair(256)
	guard(t)
	c, err := NewConn(RoleServer, a, sl, Options{Limits: Limits{MaxSessionFrames: 3}, Handler: echo})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndWait(t, c) })
	rp := &rawPeer{t: t, tr: b, sl: &plainSealer{}}
	// WINDOW_UPDATEs cost the server nothing to answer: only the receive count moves
	for i := 0; i < 3; i++ {
		rp.send(wuF(0, 1))
	}
	waitFor(t, "three frames opened", func() bool { return sl.opened() == 3 })
	rp.send(wuF(0, 1))
	rp.expectFatal(CodeLimit)
	if n := sl.opened(); n != 3 {
		t.Fatalf("the frame over the limit was decrypted (%d opens)", n)
	}
}

// Bytes: both directions count. A stream that moves more than MaxSessionBytes in total ends the session
// with E_LIMIT, the transfer fails, and the session's last frame is the ERROR.
func TestLifetimeBytesEndTheSession(t *testing.T) {
	const max = 200 << 10
	client, server := startPair(t, Limits{MaxSessionBytes: max}, func(ctx context.Context, s *Stream) {
		if s.WriteHeaders([]byte(`{"status":200}`), false) == nil {
			_, _ = s.Write(make([]byte, 300<<10))
		}
	})
	st, err := client.Open(ctx2s(t), []byte(`{}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Header(ctx2s(t)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64<<10)
	var rerr error
	for rerr == nil {
		_, rerr = st.Read(buf)
	}
	if rerr == nil || errors.Is(rerr, context.Canceled) {
		t.Fatalf("transfer past the byte limit: %v", rerr)
	}
	<-client.Done()
	<-server.Done()
	for name, c := range map[string]*Conn{"client": client, "server": server} {
		if code, ok := CodeOf(c.Err()); !ok || code != CodeLimit {
			t.Fatalf("%s Err %v, want E_LIMIT", name, c.Err())
		}
	}
	if sent, recv := server.Usage(); sent+recv > max {
		t.Fatalf("server moved %d bytes, limit %d", sent+recv, max)
	}
}

// Age: the session ends at MaxSessionAge even when busy, with E_LIMIT on both sides.
func TestLifetimeAgeEndsTheSession(t *testing.T) {
	const age = 300 * time.Millisecond
	client, server := startPair(t, Limits{MaxSessionAge: age}, func(ctx context.Context, s *Stream) {
		_ = s.WriteHeaders([]byte(`{"status":200}`), false)
		<-ctx.Done()
	})
	start := time.Now()
	st, err := client.Open(ctx2s(t), []byte(`{}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Header(ctx2s(t)); err != nil {
		t.Fatal(err)
	}
	<-client.Done()
	if d := time.Since(start); d < age-50*time.Millisecond || d > 10*age {
		t.Fatalf("ended after %s, age limit %s", d, age)
	}
	<-server.Done()
	for name, c := range map[string]*Conn{"client": client, "server": server} {
		if code, ok := CodeOf(c.Err()); !ok || code != CodeLimit {
			t.Fatalf("%s Err %v, want E_LIMIT", name, c.Err())
		}
	}
	if _, err := st.Read(make([]byte, 1)); err == nil {
		t.Fatal("stream readable after the session ended")
	}
}

// countingSealer is plainSealer that counts successful opens.
type countingSealer struct {
	plainSealer
	n int
}

func (s *countingSealer) OpenAD(ad, f []byte) ([]byte, error) {
	pt, err := s.plainSealer.OpenAD(ad, f)
	if err == nil {
		s.mu.Lock()
		s.n++
		s.mu.Unlock()
	}
	return pt, err
}

func (s *countingSealer) opened() int { s.mu.Lock(); defer s.mu.Unlock(); return s.n }

// A peer that ignores the byte limit is refused with E_LIMIT before the frame that passes it is decrypted.
func TestLifetimeBytesReceivedEndTheSession(t *testing.T) {
	sl := &countingSealer{}
	a, b := newMemPair(256)
	guard(t)
	// a WINDOW_UPDATE is 28 bytes on the wire and gets no answer: three fit in 100, the fourth does not
	c, err := NewConn(RoleServer, a, sl, Options{Limits: Limits{MaxSessionBytes: 100}, Handler: echo})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndWait(t, c) })
	rp := &rawPeer{t: t, tr: b, sl: &plainSealer{}}
	for i := 0; i < 3; i++ {
		rp.send(wuF(0, 1))
	}
	waitFor(t, "three frames opened", func() bool { return sl.opened() == 3 })
	rp.send(wuF(0, 1))
	rp.expectFatal(CodeLimit)
	if n := sl.opened(); n != 3 {
		t.Fatalf("the frame over the limit was decrypted (%d opens)", n)
	}
}
