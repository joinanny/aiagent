package relayclient

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/world"
)

func writeTestFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func transcriptLine(id, text string) string {
	return `{"type":"assistant","timestamp":"2026-11-04T03:00:01Z","message":{"id":"` + id + `","role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
}

// liveSession puts one live idle session (test fixture only) in the world and returns its transcript.
func (f *worldFix) liveSession(t *testing.T, pid, start, id string) string {
	t.Helper()
	fields := make([]string, 20)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0], fields[19] = "S", start
	writeTestFile(t, filepath.Join(f.proc, pid, "stat"), pid+" (claude) "+strings.Join(fields, " ")+"\n")
	writeTestFile(t, filepath.Join(f.home, ".claude", "sessions", pid+".json"), `{"pid":`+pid+`,"sessionId":"`+id+`","cwd":"/root","procStart":"`+start+`","status":"idle"}`)
	tr := filepath.Join(f.home, ".claude", "projects", "-root", id+".jsonl")
	writeTestFile(t, tr, transcriptLine("m0", "hello"))
	return tr
}

// listen serves the app on loopback, as the HTTP listener does.
func (f *worldFix) listen(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = f.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = f.app.ShutdownWithTimeout(time.Second) })
	return "http://" + ln.Addr().String()
}

// sseFrames reads raw SSE frames (each ending with a blank line) from r, skipping keepalive comments.
func sseFrames(r io.Reader) <-chan string {
	ch := make(chan string, 64)
	go func() {
		defer close(ch)
		br := bufio.NewReader(r)
		var cur strings.Builder
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			cur.WriteString(line)
			if line == "\n" {
				if fr := cur.String(); !strings.HasPrefix(fr, ":") {
					ch <- fr
				}
				cur.Reset()
			}
		}
	}()
	return ch
}

func nextFrame(t *testing.T, ch <-chan string, what string) string {
	t.Helper()
	select {
	case fr, ok := <-ch:
		if !ok {
			t.Fatalf("%s: stream ended", what)
		}
		return fr
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: no event in time", what)
		return ""
	}
}

// Parity: the events a device gets through the relay bridge are byte for byte those plain HTTP /events
// gives the same token (hello, then what changed), over the real world app and its event hub.
func TestSSEParityWithHTTPOverRealWorld(t *testing.T) {
	streamLeakGuard(t)
	f := newWorldFix(t)
	tr := f.liveSession(t, "4646", "1001", "s-ev-0001")
	base := f.listen(t)
	st, err := relaycrypto.OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &Bridge{App: FiberApp(f.app, "localhost"), Stream: FiberStream(f.app, "localhost"), Store: st}
	rig := newMuxRig(t, b, st, f.adminTok)

	// plain HTTP
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hr, _ := http.NewRequestWithContext(ctx, "GET", base+"/aiagent/api/events", nil)
	hr.Header.Set(world.TokenHeader, f.adminTok)
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	httpCh := sseFrames(resp.Body)
	httpHello := nextFrame(t, httpCh, "http hello")

	// the relay, same token
	s, status, hdr := openSSE(t, rig.client, f.adminTok)
	if status != resp.StatusCode || hdr["content-type"] != resp.Header.Get("Content-Type") || hdr["cache-control"] != resp.Header.Get("Cache-Control") {
		t.Fatalf("relay %d %v, http %d %v", status, hdr, resp.StatusCode, resp.Header)
	}
	relayCh := sseFrames(s)
	relayHello := nextFrame(t, relayCh, "relay hello")
	if relayHello != httpHello || !strings.HasPrefix(relayHello, "event: hello\n") {
		t.Fatalf("hello differs:\nrelay %q\nhttp  %q", relayHello, httpHello)
	}

	// a change in the session: both streams name it, with the same rev
	f2 := transcriptLine("m1", "TEST-ONLY-REPLY")
	fh, err := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fh.WriteString(f2)
	fh.Close()
	hEv := nextFrame(t, httpCh, "http event")
	rEv := nextFrame(t, relayCh, "relay event")
	if hEv != rEv {
		t.Fatalf("event differs:\nrelay %q\nhttp  %q", rEv, hEv)
	}
	if strings.Contains(rEv, "TEST-ONLY-REPLY") {
		t.Fatal("an event carried content")
	}

	// a canceled relay stream ends its subscription at once (the HTTP one stays)
	_ = s.Cancel()
	waitUntil(t, "the relay stream's handler to return", 5*time.Second, func() bool { return rig.server.Running() == 0 })
	if _, ok := <-relayCh; ok {
		t.Fatal("relay stream delivered after CANCEL")
	}
	// the world's subscription of the relay stream is gone at once, not at the next 20 s keepalive: only the
	// HTTP stream's writer is left
	waitUntil(t, "the relay subscription to end in the world", time.Second, func() bool { return worldStreams() == 1 })
	select { // the HTTP stream of the same token is untouched
	case _, ok := <-httpCh:
		if !ok {
			t.Fatal("the HTTP stream ended with the relay one")
		}
	default:
	}
	cancel()
}

// streamPathGoroutines lists the goroutines still in the stream path: the mux, the bridge pump, the
// in-process connection and the world's event stream and watcher. The world service's own background
// workers (started by Mount, never stopped) are not counted.
func streamPathGoroutines() []string {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	var out []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		for _, m := range []string{"relaymux.", "relayclient.pumpStream", "relayclient.(*Bridge)", "world.(*Service).runStream", "world.(*Service).watchEvents", "fasthttp.(*Server).ServeConn"} {
			if strings.Contains(g, m) {
				out = append(out, g)
				break
			}
		}
	}
	return out
}

// streamLeakGuard fails the test if any stream-path goroutine is left after its other cleanups.
func streamLeakGuard(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for len(streamPathGoroutines()) > 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if g := streamPathGoroutines(); len(g) > 0 {
			t.Errorf("stream path goroutines left: %d\n%s", len(g), strings.Join(g, "\n\n"))
		}
	})
}

// worldStreams counts the world's event-stream writers that are running (one per open subscription).
func worldStreams() int {
	buf := make([]byte, 1<<20)
	return strings.Count(string(buf[:runtime.Stack(buf, true)]), "world.(*Service).runStream(")
}

// Defence in depth behind the token binding: FiberStream writes a raw request, so a header value carrying a
// line break (an attempt to add a header or a second request) is refused before anything reaches the app.
func TestFiberStreamRefusesHeaderInjection(t *testing.T) {
	f := newWorldFix(t)
	stream := FiberStream(f.app, "localhost")
	for _, v := range []string{f.adminTok + "\r\nX-Forwarded-For: 203.0.113.9", f.adminTok + "\nHost: demo-host", "tok\x00"} {
		resp, err := stream(context.Background(), Request{Method: "GET", Path: "/aiagent/api/events", Header: http.Header{"X-Aiagent-Token": {v}}})
		if err == nil {
			resp.Body.Close()
			t.Fatalf("header value %q was sent to the app (status %d)", v, resp.Status)
		}
	}
	if n := worldStreams(); n != 0 {
		t.Fatalf("%d event streams opened by refused requests", n)
	}
}
