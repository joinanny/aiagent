package relaymux

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func ctx2s(t testing.TB) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

// ---- requests, responses, ids ---------------------------------------------------

func TestRequestResponse(t *testing.T) {
	client, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {
		h, _ := s.Header(ctx)
		if string(h) != `{"method":"GET","path":"/snapshot"}` {
			s.Reset(CodeRoute)
			return
		}
		_ = s.WriteHeaders([]byte(`{"status":200}`), false)
		_, _ = s.Write([]byte("hello"))
	})
	st, err := client.Open(ctx2s(t), []byte(`{"method":"GET","path":"/snapshot"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	h, err := st.Header(ctx2s(t))
	if err != nil || string(h) != `{"status":200}` {
		t.Fatalf("header %q, %v", h, err)
	}
	body, err := io.ReadAll(st)
	if err != nil || string(body) != "hello" {
		t.Fatalf("body %q, %v", body, err)
	}
}

func TestClientStreamIDsAreOddAndIncreasing(t *testing.T) {
	c, rp := startClient(t, Options{})
	for i := 0; i < 3; i++ {
		if _, err := c.Open(ctx2s(t), []byte(`{}`), true); err != nil {
			t.Fatal(err)
		}
	}
	var ids []uint32
	for len(ids) < 3 {
		f := rp.until(func(f Frame) bool { return f.Kind == KindHeaders })
		ids = append(ids, f.StreamID)
	}
	if ids[0] != 1 || ids[1] != 3 || ids[2] != 5 {
		t.Fatalf("ids %v", ids)
	}
}

func TestClientIDsAreNeverReusedOrWrapped(t *testing.T) {
	c, rp := startClient(t, Options{})
	c.mu.Lock()
	c.nextID = 0xffffffff
	c.mu.Unlock()
	st, err := c.Open(ctx2s(t), []byte(`{}`), true)
	if err != nil || st.ID() != 0xffffffff {
		t.Fatalf("id %d, %v", st.ID(), err)
	}
	rp.until(func(f Frame) bool { return f.Kind == KindHeaders && f.StreamID == 0xffffffff })
	// 0xffffffff is the last odd id; the next one would wrap to 1 and reuse it.
	if _, err := c.Open(ctx2s(t), []byte(`{}`), true); !errors.Is(err, ErrStreamIDsExhausted) {
		t.Fatalf("got %v, want ErrStreamIDsExhausted", err)
	}
}

func TestServerRefusesIdViolations(t *testing.T) {
	finishing := func(rp *rawPeer) { // stream 1 answered and finished
		rp.send(hdrF(1, true, `{}`))
		rp.until(func(f Frame) bool { return f.Kind == KindData && f.StreamID == 1 && f.Flags&FlagEndStream != 0 })
	}
	tests := []struct {
		name string
		do   func(rp *rawPeer)
		want Code
	}{
		{"id reused after the stream finished", func(rp *rawPeer) { finishing(rp); rp.send(hdrF(1, true, `{}`)) }, CodeProto},
		{"id lower than the highest seen", func(rp *rawPeer) { rp.send(hdrF(5, true, `{}`)); rp.send(hdrF(3, true, `{}`)) }, CodeProto},
		{"id equal to the highest while open", func(rp *rawPeer) { rp.send(hdrF(1, false, `{}`)); rp.send(hdrF(1, false, `{}`)) }, CodeProto},
		{"DATA on a finished stream (closed id never revives)", func(rp *rawPeer) { finishing(rp); rp.send(dataF(1, false, []byte("x"))) }, CodeProto},
		{"DATA on a stream never opened", func(rp *rawPeer) { rp.send(dataF(1, false, []byte("x"))) }, CodeProto},
		{"WINDOW_UPDATE on a stream never opened", func(rp *rawPeer) { rp.send(wuF(9, 5)) }, CodeProto},
		{"CANCEL on a stream never opened", func(rp *rawPeer) { rp.send(cancelF(9)) }, CodeProto},
		{"ERROR on a stream never opened", func(rp *rawPeer) { rp.send(errF(9, CodeRoute)) }, CodeProto},
		{"DATA after END_STREAM", func(rp *rawPeer) {
			rp.send(hdrF(1, false, `{}`))
			rp.send(dataF(1, true, []byte("a")))
			rp.send(dataF(1, false, []byte("b")))
		}, CodeProto},
		{"DATA after the peer's own CANCEL", func(rp *rawPeer) {
			rp.send(hdrF(1, false, `{}`))
			rp.send(cancelF(1))
			rp.send(dataF(1, false, []byte("x")))
		}, CodeProto},
		{"HEADERS after END on the same id", func(rp *rawPeer) { rp.send(hdrF(1, true, `{}`)); rp.send(hdrF(1, false, `{}`)) }, CodeProto},
		{"undecodable frame (kind 9)", func(rp *rawPeer) { rp.sendPlain([]byte{9, 0, 0, 0, 1, 0, 'x'}) }, CodeProto},
		{"truncated frame", func(rp *rawPeer) { rp.sendPlain([]byte{2, 0}) }, CodeProto},
		{"even stream id", func(rp *rawPeer) { rp.sendPlain([]byte{1, 0, 0, 0, 2, 0, '{', '}'}) }, CodeProto},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, rp := startServer(t, Options{Handler: echo})
			tt.do(rp)
			rp.expectFatal(tt.want)
			<-c.Done()
			if code, ok := CodeOf(c.Err()); !ok || code != tt.want {
				t.Fatalf("Err() = %v", c.Err())
			}
		})
	}
}

func TestClientRefusesUnsolicitedOpen(t *testing.T) {
	c, rp := startClient(t, Options{})
	rp.send(hdrF(1, false, `{}`)) // the client never opened stream 1
	rp.expectFatal(CodeProto)
	<-c.Done()
}

func TestSecondResponseHeadersIsFatal(t *testing.T) {
	c, rp := startClient(t, Options{})
	if _, err := c.Open(ctx2s(t), []byte(`{}`), true); err != nil {
		t.Fatal(err)
	}
	rp.send(hdrF(1, false, `{"status":200}`))
	rp.send(hdrF(1, false, `{"status":200}`))
	rp.expectFatal(CodeProto)
}

func TestDataBeforeResponseHeadersIsFatal(t *testing.T) {
	c, rp := startClient(t, Options{})
	if _, err := c.Open(ctx2s(t), []byte(`{}`), true); err != nil {
		t.Fatal(err)
	}
	rp.send(dataF(1, false, []byte("x")))
	rp.expectFatal(CodeProto)
}

// ---- limits -------------------------------------------------------------------------

func TestLimitsCanOnlyBeLowered(t *testing.T) {
	d := DefaultLimits()
	bad := []Limits{
		{MaxFrameBody: d.MaxFrameBody + 1}, {MaxStreams: d.MaxStreams + 1}, {StreamWindow: d.StreamWindow + 1},
		{ConnWindow: d.ConnWindow + 1}, {MaxHeaderBytes: d.MaxHeaderBytes + 1}, {MaxRequestBody: d.MaxRequestBody + 1},
		{MaxQueue: d.MaxQueue + 1}, {MaxTombstones: d.MaxTombstones + 1}, {MaxStreams: -1},
		{ResponseTimeout: d.ResponseTimeout + 1}, {IdleTimeout: d.IdleTimeout + 1}, {IdleTimeout: -1},
	}
	for i, l := range bad {
		a, b := newMemPair(1)
		_, err := NewConn(RoleServer, a, &plainSealer{}, Options{Limits: l, Handler: echo})
		if !errors.Is(err, ErrLimitRaised) {
			t.Errorf("case %d: got %v, want ErrLimitRaised", i, err)
		}
		a.Close()
		b.Close()
	}
	got, err := Limits{}.resolve()
	if err != nil || got != d {
		t.Fatalf("zero limits must resolve to the defaults: %+v %v", got, err)
	}
	if d.MaxFrameBody != 65000 || d.MaxStreams != 8 || d.StreamWindow != 65536 || d.ConnWindow != 262144 || d.MaxHeaderBytes != 8192 || d.MaxRequestBody != 4<<20+64<<10 {
		t.Fatalf("defaults differ from plan 4.3: %+v", d)
	}
}

func TestServerNeedsAHandler(t *testing.T) {
	a, _ := newMemPair(1)
	if _, err := NewConn(RoleServer, a, &plainSealer{}, Options{}); err == nil {
		t.Fatal("a server without a handler must be refused")
	}
}

func TestMaxConcurrentStreams(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	c, rp := startServer(t, Options{Limits: Limits{MaxStreams: 2}, Handler: func(ctx context.Context, s *Stream) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		_ = s.WriteHeaders([]byte(`{}`), true)
	}})
	rp.send(hdrF(1, false, `{}`))
	rp.send(hdrF(3, false, `{}`))
	rp.send(hdrF(5, false, `{}`)) // third: refused, session stays
	rp.expectError(5, CodeLimit)
	rp.send(dataF(5, false, []byte("body already in flight"))) // tolerated: stream 5 was refused locally
	rp.send(dataF(5, true, []byte("x")))
	rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
	rp.until(func(f Frame) bool { return f.Kind == KindPong }) // still alive
	once.Do(func() { close(release) })
	rp.until(func(f Frame) bool { return f.Kind == KindHeaders && f.StreamID == 1 })
	rp.send(dataF(1, true, []byte("x"))) // finish stream 1's request
	waitFor(t, "a free slot", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.streams) < 2 })
	rp.send(hdrF(7, true, `{}`)) // accepted now
	rp.until(func(f Frame) bool { return f.Kind == KindHeaders && f.StreamID == 7 })
}

func TestClientOpenRefusesBeyondMaxStreams(t *testing.T) {
	c, rp := startClient(t, Options{Limits: Limits{MaxStreams: 2}})
	for i := 0; i < 2; i++ {
		if _, err := c.Open(ctx2s(t), []byte(`{}`), false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Open(ctx2s(t), []byte(`{}`), false); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("got %v", err)
	}
	// the refused Open must not have spent an id
	rp.send(hdrF(1, false, `{"status":200}`))
	rp.send(Frame{Kind: KindCancel, StreamID: 1})
	waitFor(t, "slot", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.streams) < 2 })
	st, err := c.Open(ctx2s(t), []byte(`{}`), false)
	if err != nil || st.ID() != 5 {
		t.Fatalf("id %d, %v (want 5: 1 and 3 used, the refused call spent nothing)", st.ID(), err)
	}
}

func TestHeaderBytesLimit(t *testing.T) {
	c, rp := startServer(t, Options{Limits: Limits{MaxHeaderBytes: 16}, Handler: echo})
	rp.send(hdrF(1, true, strings.Repeat("h", 17)))
	rp.expectError(1, CodeLimit)
	rp.send(hdrF(3, true, strings.Repeat("h", 16))) // exactly the limit passes
	rp.until(func(f Frame) bool { return f.Kind == KindHeaders && f.StreamID == 3 })
	cl, _ := startClient(t, Options{Limits: Limits{MaxHeaderBytes: 16}})
	if _, err := cl.Open(ctx2s(t), []byte(strings.Repeat("h", 17)), true); !errors.Is(err, ErrHeaderTooLarge) {
		t.Fatalf("client: %v", err)
	}
	if c.Err() != nil {
		t.Fatalf("a header limit must not close the session: %v", c.Err())
	}
}

func TestRequestBodyLimit(t *testing.T) {
	var gotErr atomic.Value
	c, rp := startServer(t, Options{Limits: Limits{MaxRequestBody: 10}, Handler: func(ctx context.Context, s *Stream) {
		_, err := io.ReadAll(s)
		gotErr.Store(err)
		<-ctx.Done()
	}})
	rp.send(hdrF(1, false, `{}`))
	rp.send(dataF(1, false, []byte("123456")))
	rp.send(dataF(1, false, []byte("78901"))) // 11 bytes: over
	rp.expectError(1, CodeLimit)
	waitFor(t, "handler to see the abort", func() bool { return gotErr.Load() != nil })
	if code, ok := CodeOf(gotErr.Load().(error)); ok && code != CodeLimit {
		t.Fatalf("handler error code %d", code)
	}
	// exactly 10 passes on another stream, and the session is alive
	rp.send(hdrF(3, false, `{}`))
	rp.send(dataF(3, true, []byte("1234567890")))
	rp.send(Frame{Kind: KindPing, Body: []byte("abcdefgh")})
	rp.until(func(f Frame) bool { return f.Kind == KindPong })
	if c.Err() != nil {
		t.Fatalf("session closed: %v", c.Err())
	}
}

func TestFrameBodyCapSplitsWritesAndRefusesOversize(t *testing.T) {
	c, rp := startClient(t, Options{Limits: Limits{MaxFrameBody: 100}})
	st, err := c.Open(ctx2s(t), []byte(`{}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(bytes.Repeat([]byte("a"), 250)); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for len(sizes) < 3 {
		f := rp.until(func(f Frame) bool { return f.Kind == KindData })
		sizes = append(sizes, len(f.Body))
	}
	if sizes[0] != 100 || sizes[1] != 100 || sizes[2] != 50 {
		t.Fatalf("chunks %v", sizes)
	}
	s, rp2 := startServer(t, Options{Limits: Limits{MaxFrameBody: 100}, Handler: echo})
	rp2.send(hdrF(1, false, `{}`))
	rp2.send(dataF(1, false, bytes.Repeat([]byte("a"), 101)))
	rp2.expectFatal(CodeProto)
	<-s.Done()
}

// ---- flow control ------------------------------------------------------------------

func TestStreamWindowStallsTheSenderExactly(t *testing.T) {
	c, rp := startClient(t, Options{})
	st, err := c.Open(ctx2s(t), []byte(`{}`), false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := st.Write(make([]byte, 100<<10)); done <- err }()
	if got := rp.sumData(150 * time.Millisecond)[1]; got != 64<<10 {
		t.Fatalf("sent %d bytes before any credit, want exactly the 64 KiB window", got)
	}
	select {
	case <-done:
		t.Fatal("Write returned although the window is exhausted")
	default:
	}
	rp.send(wuF(1, 1000))
	if got := rp.sumData(150 * time.Millisecond)[1]; got != 1000 {
		t.Fatalf("after +1000 credit sent %d, want 1000", got)
	}
	rp.send(wuF(1, 1<<20))
	if got := rp.sumData(150 * time.Millisecond)[1]; got != 100<<10-64<<10-1000 {
		t.Fatalf("rest = %d", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestConnWindowIsSharedByStreams(t *testing.T) {
	c, rp := startClient(t, Options{Limits: Limits{ConnWindow: 1000}})
	a, _ := c.Open(ctx2s(t), []byte(`{}`), false)
	b, _ := c.Open(ctx2s(t), []byte(`{}`), false)
	for _, s := range []*Stream{a, b} {
		go s.Write(make([]byte, 800))
	}
	sum := func() int {
		t := 0
		for _, n := range rp.sumData(150 * time.Millisecond) {
			t += n
		}
		return t
	}
	if got := sum(); got != 1000 {
		t.Fatalf("sent %d, want exactly the 1000-byte connection window", got)
	}
	rp.send(wuF(0, 600))
	if got := sum(); got != 600 {
		t.Fatalf("after +600 on the connection sent %d", got)
	}
}

func TestWindowOverrunIsFatal(t *testing.T) {
	tests := []struct {
		name string
		lim  Limits
		send []Frame
		ok   bool
	}{
		{"stream window exactly used", Limits{StreamWindow: 100}, []Frame{dataF(1, false, make([]byte, 100))}, true},
		{"one byte over the stream window", Limits{StreamWindow: 100}, []Frame{dataF(1, false, make([]byte, 101))}, false},
		{"two frames over the stream window", Limits{StreamWindow: 100}, []Frame{dataF(1, false, make([]byte, 60)), dataF(1, false, make([]byte, 41))}, false},
		{"one byte over the connection window", Limits{ConnWindow: 100, StreamWindow: 200}, []Frame{dataF(1, false, make([]byte, 101))}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, rp := startServer(t, Options{Limits: tt.lim, Handler: func(ctx context.Context, s *Stream) { <-ctx.Done() }})
			rp.send(hdrF(1, false, `{}`))
			for _, f := range tt.send {
				rp.send(f)
			}
			if tt.ok {
				rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
				rp.until(func(f Frame) bool { return f.Kind == KindPong })
				return
			}
			rp.expectFatal(CodeFlow)
			<-c.Done()
		})
	}
}

func TestWindowUpdateOverflowIsFatal(t *testing.T) {
	for _, id := range []uint32{0, 1} {
		c, rp := startClient(t, Options{})
		if _, err := c.Open(ctx2s(t), []byte(`{}`), false); err != nil {
			t.Fatal(err)
		}
		rp.send(wuF(id, MaxWindowUpdate)) // default window + 2^31-1 > 2^31-1
		rp.expectFatal(CodeFlow)
		<-c.Done()
	}
}

func TestWindowUpdateForAClosedStreamIsIgnored(t *testing.T) {
	c, rp := startClient(t, Options{})
	st, _ := c.Open(ctx2s(t), []byte(`{}`), true)
	rp.send(hdrF(1, false, `{"status":200}`))
	rp.send(dataF(1, true, []byte("x")))
	io.ReadAll(st) // finished both ways: the stream is gone
	rp.send(wuF(1, 10))
	rp.send(cancelF(1))
	rp.send(errF(1, CodeRoute))
	rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
	rp.until(func(f Frame) bool { return f.Kind == KindPong })
	if c.Err() != nil {
		t.Fatalf("late control frames for a closed id must not kill the session: %v", c.Err())
	}
}

func TestCreditIsSentAfterConsumeNotReceipt(t *testing.T) {
	gate := make(chan struct{})
	_, rp := startServer(t, Options{Limits: Limits{StreamWindow: 100}, Handler: func(ctx context.Context, s *Stream) {
		<-gate
		buf := make([]byte, 60)
		io.ReadFull(s, buf)
		<-ctx.Done()
	}})
	rp.send(hdrF(1, false, `{}`))
	rp.send(dataF(1, false, make([]byte, 60)))
	if f, err := rp.recvFrame(150 * time.Millisecond); err == nil {
		t.Fatalf("got %+v before the handler read anything: credit must follow consumption", f)
	}
	close(gate)
	f := rp.until(func(f Frame) bool { return f.Kind == KindWindowUpdate && f.StreamID == 1 })
	if n := int(f.Body[0])<<24 | int(f.Body[1])<<16 | int(f.Body[2])<<8 | int(f.Body[3]); n != 60 {
		t.Fatalf("credited %d, want 60", n)
	}
	// the credit makes room: 100 more bytes are now legal
	rp.send(dataF(1, false, make([]byte, 100)))
	rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
	rp.until(func(f Frame) bool { return f.Kind == KindPong })
}

func TestSlowReaderStallsOnlyItsOwnStream(t *testing.T) {
	client, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {
		h, _ := s.Header(ctx)
		if string(h) == "slow" {
			<-ctx.Done() // never reads
			return
		}
		echo(ctx, s)
	})
	slow, _ := client.Open(ctx2s(t), []byte("slow"), false)
	slowDone := make(chan int, 1)
	go func() { n, _ := slow.Write(make([]byte, 200<<10)); slowDone <- n }()
	time.Sleep(100 * time.Millisecond)

	payload := bytes.Repeat([]byte("0123456789abcdef"), 60<<10/16) // under the 64 KiB request cap
	for i := 0; i < 12; i++ {                                      // 720 KiB in total: more than any window
		fast, err := client.Open(ctx2s(t), []byte("fast"), false)
		if err != nil {
			t.Fatal(err)
		}
		go func() { fast.Write(payload); fast.CloseWrite() }()
		got, err := io.ReadAll(fast)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("fast stream %d: %d bytes, %v", i, len(got), err)
		}
	}
	select {
	case n := <-slowDone:
		t.Fatalf("the slow stream's Write finished with %d bytes although nobody reads it", n)
	default:
	}
	slow.Cancel()
	if n := <-slowDone; n != 64<<10 {
		t.Fatalf("slow stream accepted %d bytes, want exactly its 64 KiB window", n)
	}
}

func TestConcurrentStreamsKeepWindowsConsistent(t *testing.T) {
	client, server := startPair(t, Limits{StreamWindow: 4096, ConnWindow: 8192, MaxFrameBody: 1000}, echo)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st, err := client.Open(ctx2s(t), []byte("x"), false)
			if err != nil {
				t.Error(err)
				return
			}
			payload := bytes.Repeat([]byte{byte('a' + i)}, 50_000+i)
			go func() { st.Write(payload); st.CloseWrite() }()
			got, err := io.ReadAll(st)
			if err != nil || !bytes.Equal(got, payload) {
				t.Errorf("stream %d: got %d bytes, %v", i, len(got), err)
			}
		}(i)
	}
	wg.Wait()
	for _, c := range []*Conn{client, server} {
		waitFor(t, "windows back to initial", func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return len(c.streams) == 0 && c.sendWin >= 0 && c.sendWin <= 8192 && c.recvAvail >= 0 && c.recvAvail <= 8192
		})
	}
}

// ---- cancel ----------------------------------------------------------------------

func TestClientCancelStopsTheHandlerAndFreesTheSlot(t *testing.T) {
	stopped := make(chan struct{})
	client, server := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {
		_ = s.WriteHeaders([]byte(`{"status":200}`), false)
		for ctx.Err() == nil {
			if _, err := s.Write([]byte("event\n")); err != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		close(stopped)
	})
	st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
	if _, err := st.Header(ctx2s(t)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := io.ReadFull(st, buf); err != nil {
		t.Fatal(err)
	}
	if err := st.Cancel(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("handler still running after CANCEL")
	}
	if _, err := st.Read(buf); !errors.Is(err, ErrCanceled) {
		t.Fatalf("local Read after Cancel: %v", err)
	}
	waitFor(t, "slot", func() bool { server.mu.Lock(); defer server.mu.Unlock(); return len(server.streams) == 0 })
	if client.Err() != nil || server.Err() != nil {
		t.Fatalf("a cancel must not close the session: %v %v", client.Err(), server.Err())
	}
}

func TestServerCancelSurfacesToTheReader(t *testing.T) {
	client, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) { s.Cancel() })
	st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
	if _, err := st.Read(make([]byte, 1)); !errors.Is(err, ErrCanceledByPeer) {
		t.Fatalf("got %v", err)
	}
	if _, err := st.Header(ctx2s(t)); !errors.Is(err, ErrCanceledByPeer) {
		t.Fatalf("Header: %v", err)
	}
}

func TestDataCrossingALocalCancelIsDroppedAndStillCredited(t *testing.T) {
	c, rp := startClient(t, Options{Limits: Limits{ConnWindow: 100, StreamWindow: 100}})
	st, _ := c.Open(ctx2s(t), []byte(`{}`), true)
	rp.send(hdrF(1, false, `{"status":200}`))
	st.Cancel()
	rp.until(func(f Frame) bool { return f.Kind == KindCancel && f.StreamID == 1 })
	rp.send(dataF(1, false, make([]byte, 90))) // was already in flight
	rp.send(dataF(1, false, make([]byte, 10)))
	// the connection window (100) is fully used by the dropped data; it must be credited back
	rp.until(func(f Frame) bool { return f.Kind == KindWindowUpdate && f.StreamID == 0 })
	st2, _ := c.Open(ctx2s(t), []byte(`{}`), true) // stream 3 works
	rp.send(hdrF(st2.ID(), false, `{"status":200}`))
	rp.send(dataF(st2.ID(), true, make([]byte, 90)))
	b, err := io.ReadAll(st2)
	if err != nil || len(b) != 90 {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
	rp.send(cancelF(1)) // the peer's late CANCEL for the id we already reset: ignored
	rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
	rp.until(func(f Frame) bool { return f.Kind == KindPong })
	if c.Err() != nil {
		t.Fatal(c.Err())
	}
}

func TestTombstonesAreBounded(t *testing.T) {
	c, rp := startServer(t, Options{Limits: Limits{MaxStreams: 1, MaxTombstones: 4}, Handler: func(ctx context.Context, s *Stream) { <-ctx.Done() }})
	rp.send(hdrF(1, false, `{}`))
	for id := uint32(3); id <= 21; id += 2 {
		rp.send(hdrF(id, false, `{}`)) // each refused with E_LIMIT, each remembered
	}
	waitFor(t, "refusals", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.maxID == 21 })
	c.mu.Lock()
	n := len(c.tomb)
	c.mu.Unlock()
	if n > 4 {
		t.Fatalf("%d tombstones kept, cap is 4", n)
	}
	// Ids that are added and then dropped (their END arrived) leave stale
	// entries in the eviction queue; it must be compacted, not grow forever.
	c.mu.Lock()
	for id := uint32(101); id < 4001; id += 2 {
		c.addTombLocked(id)
		c.dropTombLocked(id)
	}
	q := len(c.tombQ)
	c.mu.Unlock()
	if q > 2*4+16 {
		t.Fatalf("tombstone queue grew to %d after add/drop churn (cap 4)", q)
	}
	rp.send(dataF(3, false, []byte("x"))) // 3 was evicted: unknown closed id => fatal
	rp.expectFatal(CodeProto)
}

// ---- handler lifecycle ---------------------------------------------------------------

func TestHandlerPanicBecomesInternalError(t *testing.T) {
	client, server := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {
		h, _ := s.Header(ctx)
		if string(h) == "panic" {
			panic("boom")
		}
		echo(ctx, s)
	})
	st, _ := client.Open(ctx2s(t), []byte("panic"), true)
	_, err := st.Header(ctx2s(t))
	if code, ok := CodeOf(err); !ok || code != CodeInternal {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "boom") {
		t.Fatal("the panic text must not reach the peer")
	}
	st2, _ := client.Open(ctx2s(t), []byte("ok"), true)
	if _, err := st2.Header(ctx2s(t)); err != nil {
		t.Fatalf("the session must survive a handler panic: %v", err)
	}
	if server.Err() != nil {
		t.Fatal(server.Err())
	}
}

func TestHandlerReturningWithoutAResponseIsInternalError(t *testing.T) {
	client, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {})
	st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
	_, err := st.Header(ctx2s(t))
	if code, ok := CodeOf(err); !ok || code != CodeInternal {
		t.Fatalf("got %v", err)
	}
}

func TestHandlerReturningEndsTheResponse(t *testing.T) {
	client, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {
		_ = s.WriteHeaders([]byte(`{"status":200}`), false)
		_, _ = s.Write([]byte("partial"))
	})
	st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
	b, err := io.ReadAll(st)
	if err != nil || string(b) != "partial" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestHandlerReturningBeforeTheRequestEndedCancelsIt(t *testing.T) {
	_, rp := startServer(t, Options{Handler: func(ctx context.Context, s *Stream) { _ = s.WriteHeaders([]byte(`{}`), true) }})
	rp.send(hdrF(1, false, `{}`)) // body still coming
	rp.until(func(f Frame) bool { return f.Kind == KindCancel && f.StreamID == 1 })
	rp.send(dataF(1, false, []byte("late"))) // in flight: tolerated
	rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
	rp.until(func(f Frame) bool { return f.Kind == KindPong })
}

func TestWriteBeforeHeadersAndAfterEnd(t *testing.T) {
	res := make(chan [3]error, 1)
	client, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {
		_, e1 := s.Write([]byte("x")) // no headers yet
		e2 := s.WriteHeaders([]byte(`{}`), false)
		e3 := s.WriteHeaders([]byte(`{}`), false) // twice
		_ = s.CloseWrite()
		_, e4 := s.Write([]byte("x")) // after END
		res <- [3]error{e1, errors.Join(e2, e3), e4}
	})
	st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
	io.ReadAll(st)
	r := <-res
	if !errors.Is(r[0], ErrHeadersNotSent) || !errors.Is(r[1], ErrHeadersSent) || !errors.Is(r[2], ErrWriteAfterEnd) {
		t.Fatalf("%v", r)
	}
}

// ---- error codes (plan 4.5), each reachable ------------------------------------------

func TestEveryErrorCodeIsReachable(t *testing.T) {
	t.Run("E_PROTO", func(t *testing.T) {
		_, rp := startServer(t, Options{Handler: echo})
		rp.sendPlain([]byte{9, 0, 0, 0, 1, 0, 'x'})
		rp.expectFatal(CodeProto)
	})
	t.Run("E_FLOW", func(t *testing.T) {
		_, rp := startServer(t, Options{Limits: Limits{StreamWindow: 10}, Handler: echo})
		rp.send(hdrF(1, false, `{}`))
		rp.send(dataF(1, false, make([]byte, 11)))
		rp.expectFatal(CodeFlow)
	})
	t.Run("E_LIMIT", func(t *testing.T) {
		_, rp := startServer(t, Options{Limits: Limits{MaxHeaderBytes: 2}, Handler: echo})
		rp.send(hdrF(1, true, `{}{}`))
		rp.expectError(1, CodeLimit)
	})
	t.Run("E_ROUTE", func(t *testing.T) {
		client, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) { s.Reset(CodeRoute) })
		st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
		_, err := st.Header(ctx2s(t))
		if code, ok := CodeOf(err); !ok || code != CodeRoute {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("E_REVOKED", func(t *testing.T) {
		client, server := startPair(t, Limits{}, func(ctx context.Context, s *Stream) { <-ctx.Done() })
		st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
		waitFor(t, "stream on the server", func() bool { server.mu.Lock(); defer server.mu.Unlock(); return len(server.streams) == 1 })
		server.Revoke()
		<-client.Done()
		if code, ok := CodeOf(client.Err()); !ok || code != CodeRevoked {
			t.Fatalf("client Err %v", client.Err())
		}
		if _, err := st.Header(ctx2s(t)); err == nil {
			t.Fatal("stream must fail after revoke")
		}
		if _, err := client.Open(ctx2s(t), []byte(`{}`), true); !errors.Is(err, ErrConnClosed) {
			t.Fatalf("Open after close: %v", err)
		}
	})
	t.Run("E_TIMEOUT", func(t *testing.T) {
		client, _ := startPair(t, Limits{ResponseTimeout: 50 * time.Millisecond}, func(ctx context.Context, s *Stream) { <-ctx.Done() })
		st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
		_, err := st.Header(ctx2s(t))
		if code, ok := CodeOf(err); !ok || code != CodeTimeout {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("E_INTERNAL", func(t *testing.T) {
		client, _ := startPair(t, Limits{}, func(ctx context.Context, s *Stream) { panic("x") })
		st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
		_, err := st.Header(ctx2s(t))
		if code, ok := CodeOf(err); !ok || code != CodeInternal {
			t.Fatalf("got %v", err)
		}
	})
}

func TestIdleTimeoutAndActivity(t *testing.T) {
	client, _ := startPair(t, Limits{IdleTimeout: 120 * time.Millisecond}, func(ctx context.Context, s *Stream) {
		_ = s.WriteHeaders([]byte(`{}`), false)
		if h, _ := s.Header(ctx); string(h) == "quiet" {
			<-ctx.Done()
			return
		}
		for i := 0; i < 8; i++ { // keepalive faster than the idle timeout
			time.Sleep(40 * time.Millisecond)
			if _, err := s.Write([]byte("k")); err != nil {
				return
			}
		}
	})
	quiet, _ := client.Open(ctx2s(t), []byte("quiet"), true)
	busy, _ := client.Open(ctx2s(t), []byte("busy"), true)
	if _, err := quiet.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected the idle stream to time out")
	} else if code, ok := CodeOf(err); !ok || code != CodeTimeout {
		t.Fatalf("quiet: %v", err)
	}
	b, err := io.ReadAll(busy)
	if err != nil || len(b) != 8 {
		t.Fatalf("a stream with activity must not time out: %d bytes, %v", len(b), err)
	}
}

func TestPeerConnectionErrorClosesWithoutEcho(t *testing.T) {
	c, rp := startServer(t, Options{Handler: echo})
	rp.send(errF(0, CodeRevoked))
	<-c.Done()
	if code, ok := CodeOf(c.Err()); !ok || code != CodeRevoked {
		t.Fatalf("Err %v", c.Err())
	}
	for {
		f, err := rp.recvFrame(time.Second)
		if err != nil {
			break
		}
		if f.Kind == KindError {
			t.Fatalf("answered an ERROR with an ERROR: %+v", f)
		}
	}
}

func TestPingIsAnsweredWithTheSameBytes(t *testing.T) {
	_, rp := startServer(t, Options{Handler: echo})
	rp.send(Frame{Kind: KindPing, Body: []byte("abcdefgh")})
	f := rp.until(func(f Frame) bool { return f.Kind == KindPong })
	if string(f.Body) != "abcdefgh" {
		t.Fatalf("%q", f.Body)
	}
}

func TestPingFloodFailsClosedInsteadOfGrowingMemory(t *testing.T) {
	a, b := newMemPair(0) // unbuffered, nobody reads: the writer stalls
	guard(t)
	c, err := NewConn(RoleServer, a, &plainSealer{}, Options{Limits: Limits{MaxQueue: 8}, Handler: echo})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndWait(t, c); b.Close() })
	rp := &rawPeer{t: t, tr: b, sl: &plainSealer{}}
	go func() {
		for i := 0; i < 100; i++ {
			rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
		}
	}()
	select {
	case <-c.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("a peer that floods PINGs without reading must get the session closed")
	}
	if code, ok := CodeOf(c.Err()); !ok || code != CodeLimit {
		t.Fatalf("Err %v", c.Err())
	}
}

func TestFatalErrorClosesEveryStream(t *testing.T) {
	client, rp := startClient(t, Options{})
	var sts []*Stream
	for i := 0; i < 3; i++ {
		st, _ := client.Open(ctx2s(t), []byte(`{}`), false)
		sts = append(sts, st)
	}
	var wg sync.WaitGroup
	for _, st := range sts {
		wg.Add(1)
		go func(st *Stream) {
			defer wg.Done()
			if _, err := st.Read(make([]byte, 1)); err == nil {
				t.Error("Read must fail")
			}
		}(st)
	}
	rp.send(errF(0, CodeProto))
	wg.Wait()
	for _, st := range sts {
		if _, err := st.Write([]byte("x")); err == nil {
			t.Fatal("Write after fatal must fail")
		}
		select {
		case <-st.Context().Done():
		default:
			t.Fatal("stream context must be canceled")
		}
	}
}

func TestPeerTransportCloseEndsEverything(t *testing.T) {
	c, rp := startServer(t, Options{Handler: func(ctx context.Context, s *Stream) { <-ctx.Done() }})
	rp.send(hdrF(1, false, `{}`))
	rp.tr.Close()
	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Conn did not stop after the transport closed")
	}
}

func TestOpenAndCancelManyTimesDoesNotLeak(t *testing.T) {
	client, server := startPair(t, Limits{}, func(ctx context.Context, s *Stream) {
		_ = s.WriteHeaders([]byte(`{}`), false)
		<-ctx.Done()
	})
	for i := 0; i < 300; i++ {
		st, err := client.Open(ctx2s(t), []byte(`{}`), true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Header(ctx2s(t)); err != nil {
			t.Fatal(err)
		}
		st.Cancel()
		// A canceled stream's slot comes back when its handler returns (R7-M1), and that is a goroutine
		// that may be scheduled late on a loaded machine: wait for it, or the 9th quick re-open is E_LIMIT.
		waitFor(t, "the handler of the canceled stream to return", func() bool {
			server.mu.Lock()
			defer server.mu.Unlock()
			return server.running == 0
		})
	}
	for _, c := range []*Conn{client, server} {
		waitFor(t, "no streams, no tombstones beyond the cap", func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return len(c.streams) == 0 && len(c.tomb) <= 256
		})
	}
}

func TestDecodeFrameDoesNotAllocate(t *testing.T) {
	huge := make([]byte, HeaderLen+MaxBody+100)
	huge[0], huge[4], huge[5] = byte(KindData), 1, 0
	small := []byte{byte(KindData), 0, 0, 0, 1, 0, 'x'}
	for name, b := range map[string][]byte{"oversize": huge, "valid": small, "truncated": small[:3]} {
		if n := testing.AllocsPerRun(100, func() { _, _ = DecodeFrame(b) }); n != 0 {
			t.Errorf("%s: DecodeFrame allocates %v times", name, n)
		}
	}
}

// A2-05: ids a client skipped were never opened; the V1 vectors skip one, so a
// skip is legal, but a later frame naming it is E_PROTO, and the memory kept
// for skips is bounded.
func TestSkippedIDsAreRememberedAndBounded(t *testing.T) {
	c, rp := startServer(t, Options{Limits: Limits{MaxTombstones: 4}, Handler: func(ctx context.Context, s *Stream) { <-ctx.Done() }})
	rp.send(hdrF(7, true, "{}")) // skips 1, 3, 5
	rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
	rp.until(func(f Frame) bool { return f.Kind == KindPong })
	c.mu.Lock()
	n := len(c.skipped)
	c.mu.Unlock()
	if n != 3 {
		t.Fatalf("%d skipped ids remembered, want 3", n)
	}
	rp.send(hdrF(1001, true, "{}")) // would skip ~500 ids: over the cap, fatal
	rp.expectFatal(CodeProto)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.skipped) > 4 {
		t.Fatalf("%d skipped ids kept, cap is 4", len(c.skipped))
	}
}

// Proposal 4 (credit on receipt): the memory a peer can make us hold is not
// 8 x 64 KiB of payload. Streams are capped by MaxStreams x StreamWindow
// (unread request bytes; every stream window can be full at once, the
// connection window is credited as soon as bytes arrive), and each chunk is a
// separate allocation, so with one-byte DATA frames the slice headers and
// allocations dominate. This asserts the real, derived bound.
func TestReceiveMemoryBoundDerivedFromLimits(t *testing.T) {
	lim := DefaultLimits()
	c, rp := startServer(t, Options{Handler: func(ctx context.Context, s *Stream) { <-ctx.Done() }})
	// Fill every stream's window; 8 x 64 KiB is twice the connection window,
	// which only works because the connection credit returns on receipt.
	for id := uint32(1); id <= uint32(2*lim.MaxStreams); id += 2 {
		rp.send(hdrF(id, false, "{}"))
		rp.send(dataF(id, false, make([]byte, MaxBody)))
		rp.send(dataF(id, false, make([]byte, lim.StreamWindow-MaxBody)))
		rp.send(Frame{Kind: KindPing, Body: []byte("12345678")})
		rp.until(func(f Frame) bool { return f.Kind == KindPong })
	}
	// Read the state under the lock, then assert with it released: a failing
	// assertion (t.Fatalf) must never run with, or unlock, the mutex.
	var held, chunks int64
	var closed bool
	var closeErr error
	var winOK = true
	var badWin int64
	func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		closed, closeErr = c.closed, c.err
		for _, s := range c.streams {
			for _, ch := range s.chunks {
				held += int64(len(ch))
				chunks++
			}
			if s.recvAvail < 0 || s.recvAvail > int64(lim.StreamWindow) {
				winOK, badWin = false, s.recvAvail
			}
		}
	}()
	if closed {
		t.Fatalf("session closed: %v", closeErr)
	}
	if !winOK {
		t.Fatalf("stream window out of range: %d", badWin)
	}
	bound := int64(lim.MaxStreams) * int64(lim.StreamWindow) // 8 x 64 KiB of unread payload per window, never more
	if held > bound {
		t.Fatalf("holding %d unread bytes, derived bound %d (MaxStreams x StreamWindow)", held, bound)
	}
	// Chunk metadata: one chunk is at least one payload byte, so the count
	// is bounded by the same windows (the real cost is a slice header and an
	// allocation per chunk, not 8 x 64 KiB).
	if chunks > bound {
		t.Fatalf("%d chunks, derived bound %d", chunks, bound)
	}
	// And the real bound is the sum of the stream windows, not the 256 KiB
	// connection window: the connection credit does not limit unread bytes.
	if held <= int64(lim.ConnWindow) {
		t.Fatalf("held %d bytes, expected more than the connection window %d (credit is on receipt)", held, lim.ConnWindow)
	}
	// R3-5: both bounds are enforced, not merely observed. A further stream is
	// refused (admission) and one byte past a full stream window ends the
	// session (receive bound).
	next := uint32(2*lim.MaxStreams) + 1
	rp.send(hdrF(next, false, "{}"))
	rp.expectError(next, CodeLimit)
	rp.send(dataF(1, false, []byte{1}))
	rp.expectFatal(CodeFlow)
}
