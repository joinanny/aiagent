package relayclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaymux"
)

// sseUp is one upstream event stream handed out by sseApp: the test writes what the service would write.
type sseUp struct {
	w      *io.PipeWriter
	closed chan struct{} // closed when the bridge closed the body (the subscription is over)
	once   sync.Once
}

type sseBody struct {
	*io.PipeReader
	up *sseUp
}

func (b sseBody) Close() error {
	err := b.PipeReader.Close()
	b.up.once.Do(func() { close(b.up.closed) })
	return err
}

// sseApp stands in for the service's GET /events: every call opens one upstream stream.
type sseApp struct {
	mu    sync.Mutex
	calls []Request
	ups   chan *sseUp
}

func newSSEApp() *sseApp { return &sseApp{ups: make(chan *sseUp, 64)} }

func (a *sseApp) fn(_ context.Context, r Request) (Response, error) {
	a.mu.Lock()
	a.calls = append(a.calls, r)
	a.mu.Unlock()
	pr, pw := io.Pipe()
	up := &sseUp{w: pw, closed: make(chan struct{})}
	a.ups <- up
	return Response{Status: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "Cache-Control": {"no-store"}, "Connection": {"keep-alive"}}, Body: sseBody{pr, up}}, nil
}

func (a *sseApp) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

func (a *sseApp) next(t *testing.T) *sseUp {
	t.Helper()
	select {
	case up := <-a.ups:
		return up
	case <-time.After(5 * time.Second):
		t.Fatal("the event stream was never opened at the app")
		return nil
	}
}

func (u *sseUp) waitClosed(t *testing.T, what string) {
	t.Helper()
	select {
	case <-u.closed:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: the upstream subscription is still open", what)
	}
}

// openSSE opens GET /events over the mux and returns the stream and the response status and headers.
func openSSE(t *testing.T, c *relaymux.Conn, tok string) (*relaymux.Stream, int, map[string]string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background()) // canceling the Open context cancels the stream
	t.Cleanup(cancel)
	s, err := c.Open(ctx, req("GET", "/events", tok), true)
	if err != nil {
		t.Fatal(err)
	}
	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
	defer hcancel()
	h, err := s.Header(hctx)
	if err != nil {
		t.Fatalf("no response headers: %v", err)
	}
	var hdr struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
	}
	if err := json.Unmarshal(h, &hdr); err != nil {
		t.Fatal(err)
	}
	return s, hdr.Status, hdr.Headers
}

// readN reads exactly n bytes of the stream or fails after a wait.
func readN(t *testing.T, s *relaymux.Stream, n int) string {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		b := make([]byte, n)
		k, err := io.ReadFull(s, b)
		if err != nil {
			got <- "read error: " + err.Error()
			return
		}
		got <- string(b[:k])
	}()
	select {
	case v := <-got:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("no %d bytes on the stream in time", n)
		return ""
	}
}

const (
	evHello = "event: hello\ndata: {\"rev\":1,\"version\":\"test\"}\n\n"
	evSnap  = "event: snapshot\ndata: {\"rev\":2}\n\n"
	evPing  = ": ping\n\n"
)

// sseEnv is bridgeEnv with an event-stream app.
func sseEnv(t *testing.T) (*Bridge, *sseApp, *fakeApp, *muxRig) {
	t.Helper()
	b, app, st, _, _ := bridgeEnv(t)
	sa := newSSEApp()
	b.Stream = sa.fn
	return b, sa, app, newMuxRig(t, b, st, tokA)
}

// GET /events is a long-lived stream: the response HEADERS come at once, every event the service writes
// reaches the device while the stream stays open, and when the service ends the stream the device sees END.
func TestSSEStreamDeliversEventsAsTheyArriveThenEnd(t *testing.T) {
	_, sa, app, rig := sseEnv(t)
	s, status, hdr := openSSE(t, rig.client, tokA)
	if status != 200 || hdr["content-type"] != "text/event-stream" || hdr["cache-control"] != "no-store" || len(hdr) != 2 {
		t.Fatalf("status %d headers %v", status, hdr)
	}
	up := sa.next(t)
	for _, ev := range []string{evHello, evSnap, evPing} {
		if _, err := up.w.Write([]byte(ev)); err != nil {
			t.Fatal(err)
		}
		if got := readN(t, s, len(ev)); got != ev {
			t.Fatalf("got %q want %q", got, ev)
		}
	}
	_ = up.w.Close() // the service ends the stream (max age, token gone, a newer stream took the slot)
	if rest, err := io.ReadAll(s); err != nil || len(rest) != 0 {
		t.Fatalf("after the service ended: %q %v (want a clean END)", rest, err)
	}
	up.waitClosed(t, "after END")
	if r := sa.calls[0]; r.Method != "GET" || r.Path != "/aiagent/api/events" || r.Header.Get("X-Aiagent-Token") != tokA {
		t.Fatalf("app saw %+v", r)
	}
	if app.count() != 0 {
		t.Fatal("the request/response app was called for a stream route")
	}
}

// The token binding and the GET-has-no-body rule run before the event stream is opened, as for other routes.
func TestSSERefusalsNeverOpenTheStream(t *testing.T) {
	_, sa, _, rig := sseEnv(t)
	for name, c := range map[string]struct {
		tok        string
		body       []byte
		wantStatus int
		wantCode   string
	}{
		"another device's token": {tokB, nil, 403, CodeDeviceMismatch},
		"root admin token":       {tokRoot, nil, 403, CodeDeviceMismatch},
		"no token":               {"", nil, 403, CodeDeviceMismatch},
		"a body":                 {tokA, []byte("x"), 400, CodeBadRequest},
	} {
		got, err := rig.call(t, req("GET", "/events", c.tok), c.body)
		if err != nil || got.Status != c.wantStatus || code(string(got.Body)) != c.wantCode {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
	}
	for _, path := range []string{"/events?ticket=abc", "/events/", "/events/ticket"} {
		if got, err := rig.call(t, req("GET", path, tokA), nil); err != nil || got.Status != 404 || code(string(got.Body)) != CodeRoute {
			t.Fatalf("%s: %+v %v", path, got, err)
		}
	}
	if sa.count() != 0 {
		t.Fatalf("stream app reached %d times by refused requests", sa.count())
	}
}

// A bridge with no stream app (an embedder that did not wire one) still refuses /events, after the binding.
func TestSSEWithoutStreamAppIsNotImplemented(t *testing.T) {
	b, _, st, _, _ := bridgeEnv(t)
	rig := newMuxRig(t, b, st, tokA)
	if got, err := rig.call(t, req("GET", "/events", tokA), nil); err != nil || got.Status != 501 || code(string(got.Body)) != CodeNotImplemented {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := rig.call(t, req("GET", "/events", tokB), nil); err != nil || got.Status != 403 {
		t.Fatalf("binding must come first: %+v %v", got, err)
	}
}

// leakGuard fails the test if goroutines started during it are still running after its other cleanups
// (call it first: cleanups run last in, first out).
func leakGuard(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if n := runtime.NumGoroutine(); n > before {
			buf := make([]byte, 1<<16)
			t.Errorf("goroutine leak: %d -> %d\n%s", before, n, buf[:runtime.Stack(buf, true)])
		}
	})
}

// CANCEL from the device ends the service's subscription promptly, the stream slot comes back, and opening
// and canceling many streams leaves no goroutine and no subscription behind.
func TestSSEStreamCancel(t *testing.T) {
	leakGuard(t)
	_, sa, _, rig := sseEnv(t)
	for i := 0; i < 40; i++ { // five times the stream limit: a slot that leaked would show as E_LIMIT
		s, status, _ := openSSE(t, rig.client, tokA)
		if status != 200 {
			t.Fatalf("round %d: status %d", i, status)
		}
		up := sa.next(t)
		if _, err := up.w.Write([]byte(evHello)); err != nil {
			t.Fatal(err)
		}
		if got := readN(t, s, len(evHello)); got != evHello {
			t.Fatalf("round %d: %q", i, got)
		}
		start := time.Now()
		if err := s.Cancel(); err != nil {
			t.Fatal(err)
		}
		up.waitClosed(t, "after CANCEL")
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("subscription ended %s after CANCEL", d)
		}
		if _, err := up.w.Write([]byte(evSnap)); err == nil {
			t.Fatal("the service could still write after CANCEL")
		}
		waitUntil(t, "the handler slot to come back", 5*time.Second, func() bool { return rig.server.Running() == 0 })
	}
	if got, err := rig.call(t, req("GET", "/me", tokA), nil); err != nil || got.Status != 200 {
		t.Fatalf("session after 40 canceled streams: %+v %v", got, err)
	}
}

// A device that goes away (its session closes) ends every subscription it held.
func TestSSESessionCloseEndsTheStreams(t *testing.T) {
	for name, closeIt := range map[string]func(r *muxRig){
		"device side closes": func(r *muxRig) { r.client.Close() },
		"server side closes": func(r *muxRig) { r.server.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			leakGuard(t)
			_, sa, _, rig := sseEnv(t)
			var ups []*sseUp
			var streams []*relaymux.Stream
			for i := 0; i < 3; i++ {
				s, _, _ := openSSE(t, rig.client, tokA)
				streams = append(streams, s)
				ups = append(ups, sa.next(t))
			}
			closeIt(rig)
			for _, up := range ups {
				up.waitClosed(t, name)
			}
			for _, s := range streams {
				if _, err := s.Read(make([]byte, 1)); err == nil || err == io.EOF {
					t.Fatalf("stream read after the session closed: %v (want an error, not a clean END)", err)
				}
			}
		})
	}
}

// The service's stream failing is ERROR E_INTERNAL on that stream (never a clean END), and the session lives.
func TestSSEUpstreamFailureIsInternalError(t *testing.T) {
	leakGuard(t)
	_, sa, _, rig := sseEnv(t)
	s, _, _ := openSSE(t, rig.client, tokA)
	up := sa.next(t)
	_, _ = up.w.Write([]byte(evHello))
	if got := readN(t, s, len(evHello)); got != evHello {
		t.Fatal(got)
	}
	_ = up.w.CloseWithError(errors.New("disk on fire: /secret/path"))
	_, err := io.ReadAll(s)
	if c, ok := relaymux.CodeOf(err); !ok || c != relaymux.CodeInternal {
		t.Fatalf("read error %v, want E_INTERNAL", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("the service's error text reached the device: %v", err)
	}
	up.waitClosed(t, "after the failure")
	if got, err := rig.call(t, req("GET", "/me", tokA), nil); err != nil || got.Status != 200 {
		t.Fatalf("session after a failed stream: %+v %v", got, err)
	}
}

// A device that stops reading one event stream stalls that stream only: other streams of the session keep
// working, the bridge holds a bounded number of bytes for it, and past the bound that stream alone is
// canceled (plan 4.3) and its subscription ends.
func TestSlowSSEReaderStallsOnlyItsStream(t *testing.T) {
	leakGuard(t)
	_, sa, app, rig := sseEnv(t)
	queues := make(chan *streamQueue, 8)
	hook := func(q *streamQueue) {
		select {
		case queues <- q:
		default:
		}
	}
	streamQueueHook.Store(&hook)
	t.Cleanup(func() { streamQueueHook.Store(nil) })
	slow, _, _ := openSSE(t, rig.client, tokA)
	slowUp := sa.next(t)
	q := <-queues
	chunk := bytes.Repeat([]byte("x"), 1024)
	write := func(n int) (accepted int) {
		for i := 0; i < n; i++ {
			if _, err := slowUp.w.Write(chunk); err != nil {
				return accepted
			}
			accepted += len(chunk)
		}
		return accepted
	}
	// 100 KiB with no reader: more than the stream window (64 KiB), less than window + queue. All of it is
	// taken, nothing is canceled yet. Up to the window the service is paced by the pump (8 KiB, then wait until
	// the pump has taken them): a service that bursts faster than the pump can forward is allowed to overflow the queue,
	// and that is not what this part checks.
	// Pacing stops at the stream window: past it the pump is blocked in Write and the bytes wait in the queue.
	first := 0
	for i := 0; i < 8; i++ {
		first += write(8)
		deadline := time.Now().Add(5 * time.Second)
		for q.queued() > 0 && time.Now().Before(deadline) {
			runtime.Gosched()
		}
	}
	first += write(100 - 64)
	if first != 100<<10 {
		t.Fatalf("the bridge took %d bytes of the first 100 KiB", first)
	}
	// Nothing is slept on: 100 KiB is below the cancel point (window + queue - one slice, 124 KiB), so no
	// cancel can happen, whatever the scheduling. A late cancel would fail the byte counts below.
	select {
	case <-slowUp.closed:
		t.Fatal("stream canceled while still inside the bound")
	default:
	}

	// the rest of the session is unaffected: a large request/response, and a second event stream
	big := bytes.Repeat([]byte(`{"line":"snapshot"}`+"\n"), 30000)
	app.resp = func(Request) Response {
		return Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(big))}
	}
	if got, err := rig.call(t, req("GET", "/snapshot", tokA), nil); err != nil || !bytes.Equal(got.Body, big) {
		t.Fatalf("request beside a stalled stream: %d bytes, %v", len(got.Body), err)
	}
	live, _, _ := openSSE(t, rig.client, tokA)
	liveUp := sa.next(t)
	_, _ = liveUp.w.Write([]byte(evHello))
	if got := readN(t, live, len(evHello)); got != evHello {
		t.Fatalf("second stream beside a stalled one: %q", got)
	}

	// keep writing: the bound is the stream window + the bridge queue + one read buffer
	total := 100<<10 + write(1000)
	bound := 64<<10 + streamQueueBytes + streamReadBuf
	if total > bound {
		t.Fatalf("the bridge accepted %d bytes for a stalled reader, bound is %d", total, bound)
	}
	if total < 64<<10+streamQueueBytes-streamReadBuf {
		t.Fatalf("canceled after only %d bytes: the queue is not used", total)
	}
	slowUp.waitClosed(t, "after the queue overflowed")
	// the device may still hold up to one window of data it did not read; after that comes the CANCEL
	var err error
	drained := 0
	waitUntil(t, "the CANCEL to reach the device", 5*time.Second, func() bool {
		var n int
		n, err = slow.Read(make([]byte, 4096))
		drained += n
		return err != nil
	})
	if !errors.Is(err, relaymux.ErrCanceledByPeer) || drained > 64<<10 {
		t.Fatalf("stalled stream ended with %v after %d buffered bytes, want CANCEL from the server", err, drained)
	}
	// only that stream: the other one still delivers, and the session takes new requests
	_, _ = liveUp.w.Write([]byte(evSnap))
	if got := readN(t, live, len(evSnap)); got != evSnap {
		t.Fatalf("second stream after the cancel: %q", got)
	}
	if got, err := rig.call(t, req("GET", "/me", tokA), nil); err != nil || got.Status != 200 {
		t.Fatalf("session after the cancel: %+v %v", got, err)
	}
}

// An event stream occupies one of the session's 8 stream slots for its whole life (R7-M1 rule): with one
// stream open a device has 7 slots left for requests, and the slot returns when the stream is canceled.
func TestSSEStreamHoldsOneOfEightSlots(t *testing.T) {
	leakGuard(t)
	_, sa, app, rig := sseEnv(t)
	sse, _, _ := openSSE(t, rig.client, tokA)
	up := sa.next(t)

	entered, release := make(chan struct{}, 16), make(chan struct{})
	app.resp = func(Request) Response {
		entered <- struct{}{}
		<-release
		return Response{Status: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}
	}
	results := make(chan error, 8)
	for i := 0; i < 7; i++ {
		go func() {
			got, err := rig.call(t, req("GET", "/snapshot", tokA), nil)
			if err == nil && got.Status != 200 {
				err = errors.New("wrong status")
			}
			results <- err
		}()
	}
	for i := 0; i < 7; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of 7 requests ran beside the event stream", i)
		}
	}
	// the 8 slots are taken (1 stream + 7 requests): a ninth is refused, here already by the device's own mux
	if _, err := rig.client.Open(context.Background(), req("GET", "/me", tokA), true); !errors.Is(err, relaymux.ErrTooManyStreams) {
		t.Fatalf("ninth stream: %v", err)
	}
	if n := rig.server.Running(); n != 8 {
		t.Fatalf("server handlers running: %d, want 8", n)
	}
	close(release)
	for i := 0; i < 7; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	// the stream is still alive after the burst, and frees its slot when canceled
	_, _ = up.w.Write([]byte(evSnap))
	if got := readN(t, sse, len(evSnap)); got != evSnap {
		t.Fatal(got)
	}
	_ = sse.Cancel()
	up.waitClosed(t, "after CANCEL")
	waitUntil(t, "all slots to come back", 5*time.Second, func() bool { return rig.server.Running() == 0 })
}

// Plan 4.3: "idle stream <= 5 min unless SSE keepalive arrives". The service's keepalive comment is DATA on
// the stream, so an open stream with no events outlives the idle timeout for as long as keepalives flow, and
// a stream whose keepalives stop is ended with E_TIMEOUT (and its subscription with it).
func TestSSEKeepaliveHoldsTheStreamOpenPastTheIdleTimeout(t *testing.T) {
	leakGuard(t)
	b, _, st, _, _ := bridgeEnv(t)
	sa := newSSEApp()
	b.Stream = sa.fn
	const idle = 300 * time.Millisecond
	rig := newMuxRigLimits(t, b, st, tokA, relaymux.Limits{IdleTimeout: idle})
	s, _, _ := openSSE(t, rig.client, tokA)
	up := sa.next(t)
	start := time.Now()
	for time.Since(start) < 4*idle { // four idle periods with nothing but keepalives
		if _, err := up.w.Write([]byte(evPing)); err != nil {
			t.Fatalf("stream ended after %s although keepalives were flowing: %v", time.Since(start), err)
		}
		if got := readN(t, s, len(evPing)); got != evPing {
			t.Fatalf("after %s: %q", time.Since(start), got)
		}
		time.Sleep(idle / 4)
	}
	// keepalives stop: the idle timeout ends the stream
	stopped := time.Now()
	_, err := s.Read(make([]byte, 1))
	if c, ok := relaymux.CodeOf(err); !ok || c != relaymux.CodeTimeout {
		t.Fatalf("silent stream ended with %v, want E_TIMEOUT", err)
	}
	if d := time.Since(stopped); d < idle/2 || d > 10*idle {
		t.Fatalf("silent stream ended after %s, idle timeout is %s", d, idle)
	}
	up.waitClosed(t, "after the idle timeout")
}

// Revoking the device ends its live event stream: the service's subscription is closed, the device sees the
// session end (not a clean END), and nothing more is delivered.
func TestSSEDeviceRevokeEndsTheStream(t *testing.T) {
	leakGuard(t)
	r := newWireRig(t)
	sa := newSSEApp()
	r.h.Bridge.Stream = sa.fn
	s, status, _ := openSSE(t, r.client, tokA)
	if status != 200 {
		t.Fatalf("status %d", status)
	}
	up := sa.next(t)
	_, _ = up.w.Write([]byte(evHello))
	if got := readN(t, s, len(evHello)); got != evHello {
		t.Fatal(got)
	}
	if _, err := r.h.RevokeDevice(r.hash); err != nil {
		t.Fatal(err)
	}
	up.waitClosed(t, "after revoke")
	_, _ = up.w.Write([]byte(evSnap))
	rest, err := io.ReadAll(s)
	if err == nil || strings.Contains(string(rest), "snapshot") {
		t.Fatalf("after revoke: %q %v", rest, err)
	}
	// the device is told why (ERROR(0, E_REVOKED)), not just cut off (review W3)
	select {
	case <-r.client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the device session did not end")
	}
	if code, ok := relaymux.CodeOf(r.client.Err()); !ok || code != relaymux.CodeRevoked {
		t.Fatalf("a revoked device must see E_REVOKED, got %v", r.client.Err())
	}
}
