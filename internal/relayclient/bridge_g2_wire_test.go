package relayclient

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/world"
)

// post sends one mutation through the real Noise session and mux of the rig, body in 16 KiB writes.
func (r *wireRig) post(t *testing.T, path, tok, key string, body []byte) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := r.client.Open(ctx, reqK("POST", path, tok, key), false)
	if err != nil {
		return -1, err.Error()
	}
	for b := body; len(b) > 0; {
		n := min(len(b), 16<<10)
		if _, err := st.Write(b[:n]); err != nil {
			break // the host answered early (413) and ended the stream: read its answer
		}
		b = b[n:]
	}
	_ = st.CloseWrite()
	h, err := st.Header(ctx)
	if err != nil {
		return -1, err.Error()
	}
	out, _ := io.ReadAll(st)
	return statusOf(h), string(out)
}

func TestG2WireMutationReachesTheAppWithItsBody(t *testing.T) {
	r := newWireRig(t)
	s, body := r.post(t, "/messages", tokA, key1, []byte(`{"message":"hello"}`))
	if s != 200 || body != `{"ok":true}` || r.app.count() != 1 || string(r.app.calls[0].Body) != `{"message":"hello"}` {
		t.Fatalf("%d %q calls %d", s, body, r.app.count())
	}
	// the same request again on the same session: replayed, not run
	if s2, b2 := r.post(t, "/messages", tokA, key1, []byte(`{"message":"hello"}`)); s2 != 200 || b2 != body || r.app.count() != 1 {
		t.Fatalf("same session: %d %q calls %d", s2, b2, r.app.count())
	}
}

func TestG2WireMissingKeyAndConflict(t *testing.T) {
	r := newWireRig(t)
	if s, b := r.post(t, "/messages", tokA, "", []byte(`{}`)); s != 400 || code(b) != CodeIdemKey || r.app.count() != 0 {
		t.Fatalf("missing key: %d %q", s, b)
	}
	r.post(t, "/messages", tokA, key1, []byte(`{"m":1}`))
	if s, b := r.post(t, "/messages", tokA, key1, []byte(`{"m":2}`)); s != 409 || code(b) != CodeIdemConflict || r.app.count() != 1 {
		t.Fatalf("conflict: %d %q", s, b)
	}
}

// A lost answer: the phone's session dies after the host ran the request, it reconnects (a fresh Noise session
// on a new relay socket) and sends the same request again. The key is the device's, not the session's.
func TestG2WireSameKeyAfterReconnectRunsOnce(t *testing.T) {
	r := newWireRig(t)
	first, _ := r.post(t, "/messages", tokA, key1, []byte(`{"m":1}`))
	r.client.Close() // the connection drops; the answer is assumed lost
	<-r.client.Done()
	r.connect(t)
	s, b := r.post(t, "/messages", tokA, key1, []byte(`{"m":1}`))
	if first != 200 || s != 200 || b != `{"ok":true}` || r.app.count() != 1 {
		t.Fatalf("after reconnect: %d %q calls %d", s, b, r.app.count())
	}
}

func TestG2WireUploadThroughTheMux(t *testing.T) {
	r := newWireRig(t)
	data := bytes.Repeat([]byte("0123456789abcdef"), 3<<16) // 3 MiB, many windows of flow control
	s, b := r.post(t, "/uploads", tokA, key1, data)
	if s != 200 || r.app.count() != 1 || !bytes.Equal(r.app.calls[0].Body, data) {
		t.Fatalf("%d %q calls %d", s, b, r.app.count())
	}
	// the duplicate (same key, same bytes) is answered from the store
	if s2, _ := r.post(t, "/uploads", tokA, key1, data); s2 != 200 || r.app.count() != 1 {
		t.Fatalf("duplicate upload: %d calls %d", s2, r.app.count())
	}
}

func TestG2WireOversizedUploadIsRefusedAndNothingRuns(t *testing.T) {
	r := newWireRig(t)
	s, b := r.post(t, "/uploads", tokA, key1, make([]byte, maxRelayUpload+1))
	if s != 413 || code(b) != CodeTooLarge || r.app.count() != 0 {
		t.Fatalf("%d %q calls %d", s, b, r.app.count())
	}
	// the session is still good
	if s, _ := r.get(t, "/me", tokA); s != 200 {
		t.Fatalf("session after 413: %d", s)
	}
}

func TestG2WireAbortedUploadRunsNothing(t *testing.T) {
	r := newWireRig(t)
	ctx := context.Background()
	st, err := r.client.Open(ctx, reqK("POST", "/uploads", tokA, key1), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(make([]byte, 200<<10)); err != nil {
		t.Fatal(err)
	}
	_ = st.Cancel() // the phone gives up half way
	deadline := time.Now().Add(5 * time.Second)
	for r.hostRunning() != 0 || r.h.Bridge.idem().size(r.hash) != 0 {
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r.app.count() != 0 || r.h.Bridge.idem().size(r.hash) != 0 {
		t.Fatalf("calls %d keys %d", r.app.count(), r.h.Bridge.idem().size(r.hash))
	}
	// the same key may be used again afterwards
	if s, _ := r.post(t, "/uploads", tokA, key1, []byte("abc")); s != 200 || r.app.count() != 1 {
		t.Fatalf("retry after abort: %d", s)
	}
}

func TestG2WireRevokedMidUploadRunsNothing(t *testing.T) {
	r := newWireRig(t)
	r.post(t, "/messages", tokA, "earlier-key-0001", []byte(`{}`))
	if r.h.Bridge.idem().size(r.hash) != 1 {
		t.Fatal("setup: no key stored")
	}
	ctx := context.Background()
	st, err := r.client.Open(ctx, reqK("POST", "/uploads", tokA, key1), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(make([]byte, 100<<10)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.RevokeDevice(r.hash); err != nil {
		t.Fatal(err)
	}
	st.Write(make([]byte, 100<<10)) // may fail: the session is gone
	_ = st.CloseWrite()
	select {
	case <-r.client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("session survived the revoke")
	}
	if r.app.count() != 1 { // only the earlier message
		t.Fatalf("a revoked device's upload reached the app: %d calls", r.app.count())
	}
	if r.h.Bridge.idem().size(r.hash) != 0 {
		t.Fatal("revoked device's keys kept")
	}
}

// --- over the real world (the app's own gates, limits and files) ---

var png = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 512)...)

func (f *worldFix) direct(t *testing.T, method, path, tok string, body []byte, hdr ...string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(method, "/aiagent/api"+path, bytes.NewReader(body))
	r.Header.Set(world.TokenHeader, tok)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := f.app.Test(r, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (f *worldFix) files(t *testing.T) []string {
	t.Helper()
	var out []string
	filepath.Walk(f.stateDir+"/uploads", func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func worldBridge(t *testing.T) (*worldFix, *Bridge, *relaycrypto.DeviceStore, string, string) {
	f := newWorldFix(t)
	st, _ := relaycrypto.OpenDeviceStore(t.TempDir())
	hAdmin := f.bind(t, st, f.adminDev)
	hUser := f.bind(t, st, f.userDev)
	return f, &Bridge{App: FiberApp(f.app, "localhost"), Store: st}, st, hAdmin, hUser
}

func TestG2WorldUserPhoneOnAnAdminRouteIs403(t *testing.T) {
	f, b, _, _, hUser := worldBridge(t)
	for _, p := range []string{"/sessions", "/push/devices/remove"} {
		// what direct HTTP says to the same phone, then the relay
		ds, db := f.direct(t, "POST", p, f.userTok, []byte(`{}`), "Content-Type", "application/json")
		s, body, _ := do(t, b, hUser, reqK("POST", p, f.userTok, key1), `{}`)
		if p == "/sessions" && (s != 403 || ds != 403) {
			t.Fatalf("%s: relay %d %q, direct %d %q", p, s, body, ds, db)
		}
		if s != ds {
			t.Fatalf("%s: relay %d, direct %d", p, s, ds)
		}
	}
}

func TestG2WorldBindProofStaysRefusedOverTheRelay(t *testing.T) {
	f, b, _, hAdmin, _ := worldBridge(t)
	s, body, _ := do(t, b, hAdmin, reqK("POST", "/relay/bind-proof", f.adminTok, key1), `{"store":"apple","sid":"1"}`)
	if s != 404 || code(body) != CodeRoute {
		t.Fatalf("%d %q", s, body)
	}
	// the handler's own marker check, if the route were ever listed by mistake
	ds, _ := f.direct(t, "POST", "/relay/bind-proof", f.adminTok, []byte(`{"store":"apple","sid":"1"}`), world.ViaRelayHeader, "1")
	if ds != 403 && ds != 503 {
		t.Fatalf("a marked request to the bind proof: %d", ds)
	}
	if ds == 503 {
		t.Log("fixture has no relay identity: the 503 comes before the marker check; the marker check is covered in internal/world")
	}
}

func TestG2WorldUploadNormalDuplicateAndSameAnswerAsDirect(t *testing.T) {
	f, b, _, hAdmin, _ := worldBridge(t)
	ds, db := f.direct(t, "POST", "/uploads", f.adminTok, png)
	if ds != 200 {
		t.Fatalf("direct upload: %d %s", ds, db)
	}
	s1, b1, _ := do(t, b, hAdmin, reqK("POST", "/uploads", f.adminTok, key1), string(png))
	s2, b2, r2 := do(t, b, hAdmin, reqK("POST", "/uploads", f.adminTok, key1), string(png))
	if s1 != 200 || s2 != 200 || b1 != b2 || r2.Header["idempotent-replay"] != "true" {
		t.Fatalf("relay: %d %q / %d %q", s1, b1, s2, b2)
	}
	if n := len(f.files(t)); n != 2 { // one direct, one relay (the duplicate saved nothing)
		t.Fatalf("%d files: %v", n, f.files(t))
	}
}

func TestG2WorldUploadKeepsTheAppsTypeAndSizeLimits(t *testing.T) {
	f, b, _, hAdmin, _ := worldBridge(t)
	notAFile := bytes.Repeat([]byte{0, 1, 2, 3}, 100)
	bigPicture := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 3_600_000)...)
	for name, data := range map[string][]byte{"binary junk": notAFile, "picture over the app's cap": bigPicture} {
		ds, _ := f.direct(t, "POST", "/uploads", f.adminTok, data)
		s, body, _ := do(t, b, hAdmin, reqK("POST", "/uploads", f.adminTok, "k-"+strings.ReplaceAll(name, " ", "-")+"-123"), string(data))
		if ds < 400 || s != ds {
			t.Fatalf("%s: relay %d %q, direct %d", name, s, body, ds)
		}
	}
	if n := len(f.files(t)); n != 0 {
		t.Fatalf("refused uploads left %d files: %v", n, f.files(t))
	}
	// over the relay's own cap: refused before the app, even for a zip the app would take (up to 50 MiB)
	s, body, _ := do(t, b, hAdmin, reqK("POST", "/uploads", f.adminTok, key1), string(make([]byte, maxRelayUpload+1)))
	if s != 413 || code(body) != CodeTooLarge {
		t.Fatalf("%d %q", s, body)
	}
}

func TestG2WorldUploadAbortedOrRevokedLeavesNothing(t *testing.T) {
	for _, mode := range []string{"abort", "revoke", "timeout"} {
		f, b, st, hAdmin, _ := worldBridge(t)
		b.BodyTimeout = 300 * time.Millisecond
		ctx, cancel := context.WithCancel(context.Background())
		pr, pw := io.Pipe()
		done := make(chan Result, 1)
		go func() { done <- b.DoBody(ctx, hAdmin, reqK("POST", "/uploads", f.adminTok, key1), pr) }()
		pw.Write(png[:300])
		switch mode {
		case "abort":
			cancel()
		case "revoke":
			if _, err := st.Revoke(hAdmin); err != nil {
				t.Fatal(err)
			}
			pw.Write(png[300:])
			pw.Close()
		}
		r := <-done
		readBody(t, r)
		pw.Close()
		cancel()
		if r.Status == 200 || len(f.files(t)) != 0 {
			t.Fatalf("%s: status %d, files %v", mode, r.Status, f.files(t))
		}
		if entries, _ := os.ReadDir(f.stateDir); len(entries) > 0 {
			for _, e := range entries {
				if strings.Contains(e.Name(), "tmp") || strings.Contains(e.Name(), "upload") && e.Name() != "uploads" {
					t.Fatalf("%s: stray file %s", mode, e.Name())
				}
			}
		}
	}
}

// Slowloris: a device opens a mutation, sends a few bytes and goes quiet. It gets 408 after the body timeout,
// the app never runs, the stream slot comes back and no key is left.
func TestG2WireSlowBodyTimesOutAndFreesItsSlot(t *testing.T) {
	r := newWireRig(t)
	r.h.Bridge.BodyTimeout = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := r.client.Open(ctx, reqK("POST", "/messages", tokA, key1), false)
	if err != nil {
		t.Fatal(err)
	}
	st.Write([]byte(`{"mes`))
	h, err := st.Header(ctx)
	if err != nil || statusOf(h) != 408 {
		t.Fatalf("header %q err %v", h, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.hostRunning() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if r.app.count() != 0 || r.h.Bridge.idem().size(r.hash) != 0 {
		t.Fatalf("calls %d keys %d", r.app.count(), r.h.Bridge.idem().size(r.hash))
	}
}

// hostRunning is how many request handlers are still running on the host side of the rig's session.
func (r *wireRig) hostRunning() int {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	n := 0
	for _, ms := range r.h.muxes {
		n += ms.conn.Running()
	}
	return n
}
