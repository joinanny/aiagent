package relayclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/joinanny/aiagent/internal/relaycrypto"
)

// fakeApp records what reached the "handler" and answers 200 with a fixed body.
type fakeApp struct {
	mu    sync.Mutex
	calls []Request
	resp  func(Request) Response
}

func (f *fakeApp) fn(_ context.Context, r Request) (Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, r)
	f.mu.Unlock()
	if f.resp != nil {
		return f.resp(r), nil
	}
	return Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
}

func (f *fakeApp) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

const (
	tokA    = "device-token-A-0123456789"
	tokB    = "device-token-B-0123456789"
	tokRoot = "root-admin-token-0123456789"
)

// bridgeEnv: a store with device A (hash hA, token tokA) and device B (hB, tokB).
func bridgeEnv(t *testing.T) (*Bridge, *fakeApp, *relaycrypto.DeviceStore, string, string) {
	t.Helper()
	st, err := relaycrypto.OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := relaycrypto.NewServer(mustID(t), relaycrypto.Options{Store: st})
	add := func(devID, tok string) string {
		k, _ := relaycrypto.GenerateDeviceKey(nil)
		h, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: devID, Name: "p" + devID, TokenHash: sha(tok)})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	hA, hB := add("aaaaaaaaaaaa", tokA), add("bbbbbbbbbbbb", tokB)
	app := &fakeApp{}
	return &Bridge{App: app.fn, Store: st}, app, st, hA, hB
}

func mustID(t *testing.T) *relaycrypto.ServerIdentity {
	t.Helper()
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func req(method, path, tok string) []byte {
	h := ""
	if tok != "" {
		h = `"X-Aiagent-Token":"` + tok + `"`
	}
	return []byte(`{"method":"` + method + `","path":"` + path + `","headers":{` + h + `}}`)
}

func readBody(t *testing.T, r Result) string {
	t.Helper()
	if r.Body == nil {
		return ""
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func code(body string) string {
	i := strings.Index(body, `"code":"`)
	if i < 0 {
		return ""
	}
	rest := body[i+8:]
	return rest[:strings.Index(rest, `"`)]
}

// Behaviour 1: only GET /me, /snapshot, /events are routes; everything else is AIAGENT_RELAY_ROUTE and
// never reaches the handler.
func TestBridgeRouteAllowlist(t *testing.T) {
	long := "/" + strings.Repeat("a", 5000)
	cases := []struct {
		name, method, path string
		wantStatus         int
		wantCode           string
		forwarded          bool
	}{
		{"me", "GET", "/me", 200, "", true},
		{"snapshot", "GET", "/snapshot", 200, "", true},
		{"events not yet", "GET", "/events", 501, CodeNotImplemented, false},
		{"post me", "POST", "/me", 404, CodeRoute, false},
		{"put snapshot", "PUT", "/snapshot", 404, CodeRoute, false},
		{"delete me", "DELETE", "/me", 404, CodeRoute, false},
		{"lowercase method", "get", "/me", 404, CodeRoute, false},
		{"head me", "HEAD", "/me", 404, CodeRoute, false},
		{"options snapshot", "OPTIONS", "/snapshot", 404, CodeRoute, false},
		{"patch me", "PATCH", "/me", 404, CodeRoute, false},
		{"connect", "CONNECT", "/me", 404, CodeRoute, false},
		{"empty method", "", "/me", 404, CodeRoute, false},
		{"other route", "GET", "/sessions/abc", 404, CodeRoute, false},
		{"tokens", "GET", "/tokens", 404, CodeRoute, false},
		{"api prefix", "GET", "/aiagent/api/me", 404, CodeRoute, false},
		{"dotdot", "GET", "/me/../tokens", 404, CodeRoute, false},
		{"dotdot front", "GET", "/../me", 404, CodeRoute, false},
		{"double slash", "GET", "//me", 404, CodeRoute, false},
		{"double slash mid", "GET", "/me//", 404, CodeRoute, false},
		{"trailing slash", "GET", "/me/", 404, CodeRoute, false},
		{"encoded slash", "GET", "/me%2f", 404, CodeRoute, false},
		{"encoded dot", "GET", "/%2e%2e/me", 404, CodeRoute, false},
		{"encoded letter", "GET", "/m%65", 404, CodeRoute, false},
		{"upper case", "GET", "/ME", 404, CodeRoute, false},
		{"query on me", "GET", "/me?x=1", 404, CodeRoute, false},
		{"empty query", "GET", "/me?", 404, CodeRoute, false},
		{"fragment", "GET", "/me#x", 404, CodeRoute, false},
		{"semicolon", "GET", "/me;x=1", 404, CodeRoute, false},
		{"backslash", "GET", `/me\\..`, 404, CodeRoute, false},
		{"nul byte", "GET", `/me\u0000`, 404, CodeRoute, false},
		{"newline", "GET", `/me\r\nX: y`, 404, CodeRoute, false},
		{"space", "GET", "/me ", 404, CodeRoute, false},
		{"absolute url", "GET", "http://localhost/me", 404, CodeRoute, false},
		{"empty path", "GET", "", 404, CodeRoute, false},
		{"oversized path", "GET", long, 404, CodeRoute, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, app, _, hA, _ := bridgeEnv(t)
			r := b.Do(context.Background(), hA, req(c.method, c.path, tokA), false)
			body := readBody(t, r)
			if r.Status != c.wantStatus || code(body) != c.wantCode {
				t.Fatalf("status %d code %q body %q; want %d %q", r.Status, code(body), body, c.wantStatus, c.wantCode)
			}
			if (app.count() == 1) != c.forwarded || app.count() > 1 {
				t.Fatalf("handler calls = %d, forwarded want %v", app.count(), c.forwarded)
			}
		})
	}
}

// Behaviour 2: the token must be the one the Noise session's device was paired with.
func TestBridgeTokenBinding(t *testing.T) {
	b, app, st, hA, hB := bridgeEnv(t)
	ctx := context.Background()
	refused := func(name string, r Result) {
		t.Helper()
		body := readBody(t, r)
		if r.Status != 403 || code(body) != CodeDeviceMismatch {
			t.Fatalf("%s: status %d body %q; want 403 %s", name, r.Status, body, CodeDeviceMismatch)
		}
	}
	refused("root admin token", b.Do(ctx, hA, req("GET", "/me", tokRoot), false))
	refused("another device's token", b.Do(ctx, hA, req("GET", "/me", tokB), false))
	refused("no token", b.Do(ctx, hA, req("GET", "/snapshot", ""), false))
	refused("unknown device hash", b.Do(ctx, strings.Repeat("0", 64), req("GET", "/me", tokA), false))
	if app.count() != 0 {
		t.Fatalf("handler saw %d refused requests", app.count())
	}
	if r := b.Do(ctx, hA, req("GET", "/me", tokA), false); r.Status != 200 {
		t.Fatalf("own token: %d", r.Status)
	}
	// device B is revoked at the store: its next request is refused, A is unaffected
	if _, err := st.Revoke(hB); err != nil {
		t.Fatal(err)
	}
	refused("revoked device", b.Do(ctx, hB, req("GET", "/me", tokB), false))
	if r := b.Do(ctx, hA, req("GET", "/me", tokA), false); r.Status != 200 {
		t.Fatalf("A after B revoked: %d", r.Status)
	}
	// a not-allowlisted route is answered as a route error before the token matters
	if code(readBody(t, b.Do(ctx, hA, req("POST", "/me", tokRoot), false))) != CodeRoute {
		t.Fatal("route check must not depend on the token")
	}
}

// Behaviour 3: header allowlist in, filtered headers out, no body on GET, one token header.
func TestBridgeHeaderAndBodyRules(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	ctx := context.Background()
	app.resp = func(Request) Response {
		return Response{Status: 200, Header: http.Header{
			"Content-Type": {"application/json"}, "Set-Cookie": {"s=1"}, "Server": {"fiber"}, "X-Secret": {"y"},
			"Cache-Control": {"no-store"}, "Content-Length": {"2"},
		}, Body: io.NopCloser(strings.NewReader("{}"))}
	}
	raw := `{"method":"GET","path":"/me","headers":{"x-aiagent-token":"` + tokA + `","Accept":"application/json","Host":"evil.example",` +
		`"X-Forwarded-For":"1.2.3.4","Forwarded":"for=1.2.3.4","Cf-Connecting-Ip":"1.2.3.4","Connection":"close","Transfer-Encoding":"chunked",` +
		`"Cookie":"a=b","Authorization":"Bearer x","Content-Length":"5","X-Aiagent-Forwarded":"1","Upgrade":"websocket"}}`
	r := b.Do(ctx, hA, []byte(raw), false)
	if r.Status != 200 {
		t.Fatalf("status %d %q", r.Status, readBody(t, r))
	}
	got := app.calls[0]
	// the token, Accept and the bridge's own relay marker, nothing else
	if len(got.Header) != 3 || got.Header.Get(ViaRelayHeader) != "1" || got.Header.Get("X-Aiagent-Token") != tokA || got.Header.Get("Accept") != "application/json" {
		t.Fatalf("headers passed to the app: %v", got.Header)
	}
	if got.Method != "GET" || got.Path != "/aiagent/api/me" {
		t.Fatalf("request: %+v", got)
	}
	for k := range r.Header {
		if k != "content-type" && k != "cache-control" && k != "x-content-type-options" {
			t.Fatalf("response header %q leaked", k)
		}
	}
	if r.Header["content-type"] != "application/json" {
		t.Fatalf("content-type lost: %v", r.Header)
	}

	// a GET with a body is refused and not forwarded
	n := app.count()
	rb := b.Do(ctx, hA, req("GET", "/me", tokA), true)
	if body := readBody(t, rb); rb.Status != 400 || code(body) != CodeBadRequest || app.count() != n {
		t.Fatalf("body on GET: %d %q calls %d->%d", rb.Status, body, n, app.count())
	}
	// two token headers: ambiguous, refused (whichever is first)
	dup := `{"method":"GET","path":"/me","headers":{"X-Aiagent-Token":"` + tokA + `","x-aiagent-token":"` + tokB + `"}}`
	rd := b.Do(ctx, hA, []byte(dup), false)
	if body := readBody(t, rd); rd.Status != 400 || code(body) != CodeBadRequest || app.count() != n {
		t.Fatalf("duplicate token: %d %q", rd.Status, body)
	}
	// malformed JSON, oversized header block, too many headers
	for name, in := range map[string]string{
		"not json":    `GET /me`,
		"headers arr": `{"method":"GET","path":"/me","headers":["x"]}`,
		"huge value":  `{"method":"GET","path":"/me","headers":{"Accept":"` + strings.Repeat("a", 3000) + `","X-Aiagent-Token":"` + tokA + `"}}`,
		"many hdrs":   `{"method":"GET","path":"/me","headers":{` + strings.Repeat(`"a":"b",`, 40) + `"X-Aiagent-Token":"` + tokA + `"}}`,
		"big token":   `{"method":"GET","path":"/me","headers":{"X-Aiagent-Token":"` + strings.Repeat("t", 600) + `"}}`,
		"too big":     `{"method":"GET","path":"/me","headers":{"X":"` + strings.Repeat("a", 9000) + `"}}`,
	} {
		r := b.Do(ctx, hA, []byte(in), false)
		if body := readBody(t, r); r.Status != 400 || code(body) != CodeBadRequest || app.count() != n {
			t.Fatalf("%s: %d %q (calls %d)", name, r.Status, body, app.count())
		}
	}
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// Logging: a refusal is logged with a short device hash prefix only, never the token, the path or a body.
func TestBridgeLogsNeverContainSecrets(t *testing.T) {
	b, _, _, hA, _ := bridgeEnv(t)
	var buf strings.Builder
	b.Logger = logSink{&buf}
	b.Do(context.Background(), hA, req("GET", "/me", tokRoot), false)
	b.Do(context.Background(), hA, req("GET", "/me", tokB), false)
	b.Do(context.Background(), hA, req("GET", "/secret-path-xyz", tokA), false)
	b.App = func(context.Context, Request) (Response, error) { return Response{}, io.ErrUnexpectedEOF }
	b.Do(context.Background(), hA, req("GET", "/snapshot", tokA), false)
	out := buf.String()
	if out == "" {
		t.Fatal("refusals are not logged at all")
	}
	for _, bad := range []string{tokRoot, tokB, tokA, "secret-path-xyz", "/me", "/snapshot", hA} {
		if strings.Contains(out, bad) {
			t.Fatalf("log contains %q:\n%s", bad, out)
		}
	}
}

type logSink struct{ b *strings.Builder }

func (l logSink) Printf(f string, a ...any) { l.b.WriteString(fmt.Sprintf(f, a...) + "\n") }
