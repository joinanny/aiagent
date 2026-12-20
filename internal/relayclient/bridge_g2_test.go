package relayclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// Slice G2 (docs/V6_RELAY_G2_DESIGN.md): mutations over the relay, every one behind an Idempotency-Key.

func reqK(method, path, tok, key string, extra ...string) []byte {
	h := `"X-Aiagent-Token":"` + tok + `"`
	if key != "" {
		h += `,"Idempotency-Key":"` + key + `"`
	}
	for i := 0; i+1 < len(extra); i += 2 {
		h += `,"` + extra[i] + `":"` + extra[i+1] + `"`
	}
	return []byte(`{"method":"` + method + `","path":"` + path + `","headers":{` + h + `}}`)
}

func do(t *testing.T, b *Bridge, hash string, rq []byte, body string) (int, string, Result) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := b.DoBody(context.Background(), hash, rq, rd)
	return r.Status, readBody(t, r), r
}

const key1 = "send-0123456789ab"

func TestG2MutationRouteAllowlist(t *testing.T) {
	allowed := []string{
		"/messages", "/sessions", "/sessions/abc-123/message", "/sessions/abc-123/answer", "/sessions/abc-123/stop",
		"/sessions/abc-123/model", "/sessions/abc-123/mode", "/sessions/abc-123/keys", "/sessions/abc-123/resume",
		"/sessions/abc-123/pending/cancel", "/reviews/rv_1.x/compose", "/reviews/rv_1.x/decision",
		"/push/devices", "/push/devices/remove", "/uploads",
	}
	for _, p := range allowed {
		b, app, _, hA, _ := bridgeEnv(t)
		s, body, _ := do(t, b, hA, reqK("POST", p, tokA, key1), `{"a":1}`)
		if s != 200 || app.count() != 1 {
			t.Fatalf("POST %s: %d %q calls=%d", p, s, body, app.count())
		}
		if got := app.calls[0].Path; got != "/aiagent/api"+p {
			t.Fatalf("POST %s reached the app as %q", p, got)
		}
	}
	refused := []struct{ m, p string }{
		{"POST", "/relay/bind-proof"}, {"POST", "/aiagent/api/relay/bind-proof"},
		{"POST", "/tokens"}, {"POST", "/tokens/0123456789ab/revoke"}, {"POST", "/tokens/0123456789ab/reissue"},
		{"POST", "/connect/devices/0123456789ab/revoke"}, {"POST", "/connect/pair/cancel"},
		{"POST", "/connect/pair"}, {"POST", "/login-qr/AAAAAAAAAAAAAAAAAAAAAA/approve"},
		{"POST", "/sessions/abc/admin"}, {"POST", "/sessions/abc/sent/m1abc/edit"}, {"POST", "/accounts/claude/login"},
		{"POST", "/vault"}, {"POST", "/tasks"}, {"POST", "/missions"}, {"POST", "/reviews/rv/view"},
		{"PUT", "/faces/account"}, {"DELETE", "/faces/account"}, {"PUT", "/messages"}, {"DELETE", "/sessions"},
		{"GET", "/messages"}, {"PATCH", "/messages"}, {"post", "/messages"},
		{"POST", "/reviews/../decision"}, {"POST", "/reviews/./decision"}, {"POST", "/sessions/a/b/message"},
		{"POST", "/sessions/abc/message/"}, {"POST", "/sessions/abc/message?x=1"}, {"POST", "//messages"},
		{"POST", "/sessions/%61bc/message"}, {"POST", "/MESSAGES"}, {"POST", "/messages/../tokens"},
		{"POST", "/sessions/" + strings.Repeat("a", 65) + "/message"},
	}
	for _, c := range refused {
		b, app, _, hA, _ := bridgeEnv(t)
		s, body, _ := do(t, b, hA, reqK(c.m, c.p, tokA, key1), `{}`)
		if s != 404 || code(body) != CodeRoute || app.count() != 0 {
			t.Fatalf("%s %s: %d %q calls=%d", c.m, c.p, s, body, app.count())
		}
	}
}

func TestG2MissingOrBadKeyIsRefusedForEveryMutatingRoute(t *testing.T) {
	routes := []string{"/messages", "/sessions", "/sessions/abc/stop", "/reviews/r1/decision", "/push/devices", "/uploads"}
	bad := []string{"", "short", strings.Repeat("a", 65), "has space 1234567", "semi;colon12345", "uniécode12345", "slash/12345678"}
	for _, p := range routes {
		for _, k := range bad {
			b, app, _, hA, _ := bridgeEnv(t)
			s, body, _ := do(t, b, hA, reqK("POST", p, tokA, ""), `{}`) // sanity: no header at all
			if s != 400 || code(body) != CodeIdemKey || app.count() != 0 {
				t.Fatalf("%s without key: %d %q", p, s, body)
			}
			if k == "" {
				continue
			}
			rq := []byte(`{"method":"POST","path":"` + p + `","headers":{"X-Aiagent-Token":"` + tokA + `","Idempotency-Key":"` + k + `"}}`)
			s, body, _ = do(t, b, hA, rq, `{}`)
			if s != 400 || code(body) != CodeIdemKey || app.count() != 0 {
				t.Fatalf("%s key %q: %d %q calls=%d", p, k, s, body, app.count())
			}
		}
	}
	// the key header twice is ambiguous
	b, app, _, hA, _ := bridgeEnv(t)
	rq := []byte(`{"method":"POST","path":"/messages","headers":{"X-Aiagent-Token":"` + tokA + `","Idempotency-Key":"` + key1 + `","idempotency-key":"` + key1 + `"}}`)
	if s, _, _ := do(t, b, hA, rq, `{}`); s != 400 || app.count() != 0 {
		t.Fatalf("duplicate key header: %d calls=%d", s, app.count())
	}
}

func TestG2TokenBindingStillFirst(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	for _, tok := range []string{tokB, tokRoot, ""} {
		s, body, _ := do(t, b, hA, reqK("POST", "/messages", tok, key1), `{}`)
		if s != 403 || code(body) != CodeDeviceMismatch || app.count() != 0 {
			t.Fatalf("token %q: %d %q", tok, s, body)
		}
	}
}

func TestG2SameKeySameBodyReplaysTheFirstAnswer(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	n := 0
	app.resp = func(Request) Response {
		n++
		return Response{Status: 201, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"n":` + string(rune('0'+n)) + `}`))}
	}
	s1, b1, _ := do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"message":"hi"}`)
	s2, b2, r2 := do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"message":"hi"}`)
	if s1 != 201 || s2 != 201 || b1 != b2 || b1 != `{"n":1}` || app.count() != 1 {
		t.Fatalf("first %d %q, replay %d %q, calls %d", s1, b1, s2, b2, app.count())
	}
	if r2.Header["idempotent-replay"] != "true" || r2.Header["content-type"] != "application/json" {
		t.Fatalf("replay headers: %v", r2.Header)
	}
}

func TestG2SameKeyDifferentBodyIs409(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"message":"one"}`)
	s, body, _ := do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"message":"two"}`)
	if s != 409 || code(body) != CodeIdemConflict || app.count() != 1 {
		t.Fatalf("%d %q calls=%d", s, body, app.count())
	}
	// the upload hint is part of what was asked for
	s, body, _ = do(t, b, hA, reqK("POST", "/uploads", tokA, key1, "X-Upload-Hint", "md"), `# a`)
	if s != 200 {
		t.Fatalf("upload: %d %q", s, body)
	}
	s, body, _ = do(t, b, hA, reqK("POST", "/uploads", tokA, key1, "X-Upload-Hint", "txt"), `# a`)
	if s != 409 || code(body) != CodeIdemConflict {
		t.Fatalf("same bytes, other hint: %d %q", s, body)
	}
}

func TestG2KeyIsScopedToDeviceAndRoute(t *testing.T) {
	b, app, _, hA, hB := bridgeEnv(t)
	do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
	// another device with the same key and a different body is not a conflict and not a replay
	if s, _, _ := do(t, b, hB, reqK("POST", "/messages", tokB, key1), `{"m":2}`); s != 200 {
		t.Fatalf("other device: %d", s)
	}
	// the same device, the same key, another route
	if s, _, _ := do(t, b, hA, reqK("POST", "/sessions/abc/stop", tokA, key1), `{}`); s != 200 {
		t.Fatalf("other route: %d", s)
	}
	if app.count() != 3 {
		t.Fatalf("calls %d, want 3", app.count())
	}
}

func TestG2DuplicateWhileTheFirstIsRunningWaitsAndReplays(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	entered, release := make(chan struct{}), make(chan struct{})
	app.resp = func(Request) Response {
		close(entered)
		<-release
		return Response{Status: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"once":true}`))}
	}
	var wg sync.WaitGroup
	got := make([]string, 2)
	run := func(i int) {
		defer wg.Done()
		_, got[i], _ = do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
	}
	wg.Add(2)
	go run(0)
	<-entered
	go run(1)
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if app.count() != 1 || got[0] != `{"once":true}` || got[1] != got[0] {
		t.Fatalf("calls %d answers %q", app.count(), got)
	}
}

func TestG2NotExecutedAnswersAreNotRemembered(t *testing.T) {
	for _, st := range []int{401, 403, 429} {
		b, app, _, hA, _ := bridgeEnv(t)
		first := true
		app.resp = func(Request) Response {
			s := 200
			if first {
				s, first = st, false
			}
			return Response{Status: s, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}
		}
		do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
		if s, _, _ := do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`); s != 200 || app.count() != 2 {
			t.Fatalf("status %d was remembered: retry %d calls %d", st, s, app.count())
		}
	}
	// an answer that may mean "ran" is remembered: a 500 is replayed, not re-run
	b, app, _, hA, _ := bridgeEnv(t)
	app.resp = func(Request) Response {
		return Response{Status: 500, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}
	}
	do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
	if s, _, _ := do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`); s != 500 || app.count() != 1 {
		t.Fatalf("500 not replayed: %d calls %d", s, app.count())
	}
}

func TestG2KeysExpireAfter15Minutes(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	now := time.Unix(1_800_000_000, 0)
	b.Now = func() time.Time { return now }
	do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
	now = now.Add(14*time.Minute + 59*time.Second)
	do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
	if app.count() != 1 {
		t.Fatalf("inside 15 min: calls %d", app.count())
	}
	now = now.Add(2 * time.Second)
	// 15 min and 1 s after the first answer: gone, so a different body is a fresh key, not a 409
	if s, _, _ := do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":2}`); s != 200 || app.count() != 2 {
		t.Fatalf("after 15 min: %d calls %d", s, app.count())
	}
}

func TestG2StoreIsBoundedPerDevice(t *testing.T) {
	b, app, _, hA, hB := bridgeEnv(t)
	for i := 0; i < idemMaxEntries+50; i++ {
		k := "key-" + strings.Repeat("0", 8) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26))
		do(t, b, hA, reqK("POST", "/messages", tokA, k), `{"i":`+k+`}`)
	}
	if n := b.idem().size(hA); n > idemMaxEntries {
		t.Fatalf("device A holds %d entries, cap %d", n, idemMaxEntries)
	}
	// at the cap a new key is refused, never evicting an unexpired one; device B is not affected by A's traffic
	if s, body, _ := do(t, b, hA, reqK("POST", "/messages", tokA, "over-the-cap-0001"), `{}`); s != 429 || code(body) != CodeBusy {
		t.Fatalf("over the cap: %d %q", s, body)
	}
	do(t, b, hB, reqK("POST", "/messages", tokB, key1), `{"m":1}`)
	if n := b.idem().size(hB); n != 1 {
		t.Fatalf("device B holds %d entries", n)
	}
	// a large answer is not kept; its duplicate is refused rather than run again
	big := strings.Repeat("x", idemMaxBody+1)
	app.resp = func(Request) Response {
		return Response{Status: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(big))}
	}
	before := app.count()
	do(t, b, hB, reqK("POST", "/sessions", tokB, "bigkey-12345678"), `{"m":1}`)
	s, body, _ := do(t, b, hB, reqK("POST", "/sessions", tokB, "bigkey-12345678"), `{"m":1}`)
	if s != 409 || code(body) != CodeIdemNoReplay || app.count() != before+1 {
		t.Fatalf("big answer duplicate: %d %q calls %d", s, body, app.count()-before)
	}
}

func TestG2RevokedDeviceKeysAreDropped(t *testing.T) {
	b, _, st, hA, _ := bridgeEnv(t)
	do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
	if b.idem().size(hA) != 1 {
		t.Fatal("entry not stored")
	}
	if _, err := st.Revoke(hA); err != nil {
		t.Fatal(err)
	}
	b.idem().dropDevice(hA)
	if b.idem().size(hA) != 0 {
		t.Fatal("entries of a revoked device kept")
	}
	if s, _, _ := do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`); s != 403 {
		t.Fatalf("revoked device: %d", s)
	}
}

func TestG2ForgedMarkerIsOverwritten(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	for _, v := range []string{"0", "", "no"} {
		do(t, b, hA, reqK("POST", "/messages", tokA, "k-"+v+"-0123456789", ViaRelayHeader, v), `{}`)
	}
	for _, c := range app.calls {
		if c.Header.Get(ViaRelayHeader) != "1" {
			t.Fatalf("marker %q reached the app", c.Header.Get(ViaRelayHeader))
		}
	}
}

func TestG2AppSeesOnlyWhatTheBridgeSets(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	rq := reqK("POST", "/messages", tokA, key1, "Content-Type", "text/evil", "Host", "evil", "X-Forwarded-For", "1.2.3.4", "Idempotency-Key2", "z")
	do(t, b, hA, rq, `{"message":"x"}`)
	c := app.calls[0]
	if string(c.Body) != `{"message":"x"}` || c.Header.Get("Content-Type") != "application/json" || c.Header.Get("Host") != "" ||
		c.Header.Get("X-Forwarded-For") != "" || c.Header.Get("X-Aiagent-As") != "" || c.Header.Get("Idempotency-Key") != "" || c.Header.Get("X-Aiagent-Token") != tokA {
		t.Fatalf("app request: %+v", c)
	}
}

func TestG2OversizedBodyIs413AndNothingRuns(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	s, body, _ := do(t, b, hA, reqK("POST", "/messages", tokA, key1), strings.Repeat("a", maxJSONBody+1))
	if s != 413 || code(body) != CodeTooLarge || app.count() != 0 {
		t.Fatalf("json over cap: %d %q calls %d", s, body, app.count())
	}
	if s, _, _ := do(t, b, hA, reqK("POST", "/messages", tokA, "key-exactcap-1"), strings.Repeat("a", maxJSONBody)); s != 200 {
		t.Fatalf("json at cap: %d", s)
	}
	s, body, _ = do(t, b, hA, reqK("POST", "/uploads", tokA, "key-upload-0001"), strings.Repeat("a", maxRelayUpload+1))
	if s != 413 || code(body) != CodeTooLarge {
		t.Fatalf("upload over relay cap: %d %q", s, body)
	}
	// a refused-for-size request leaves no key behind: the same key may be used for a good body
	if s, _, _ := do(t, b, hA, reqK("POST", "/uploads", tokA, "key-upload-0001"), "ok"); s != 200 {
		t.Fatalf("key stuck after 413: %d", s)
	}
}

func TestG2SlowBodyTimesOut(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	b.BodyTimeout = 100 * time.Millisecond
	pr, pw := io.Pipe()
	defer pw.Close()
	go func() { pw.Write([]byte(`{"a":`)) }() // one drop, then silence
	t0 := time.Now()
	r := b.DoBody(context.Background(), hA, reqK("POST", "/messages", tokA, key1), pr)
	body := readBody(t, r)
	if r.Status != 408 || code(body) != CodeBodyTimeout || app.count() != 0 || time.Since(t0) > 3*time.Second {
		t.Fatalf("%d %q calls %d after %v", r.Status, body, app.count(), time.Since(t0))
	}
}

func TestG2BodyThatEndsWithAnErrorRunsNothing(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	rd := io.MultiReader(strings.NewReader(`{"a":`), errReader{io.ErrUnexpectedEOF})
	r := b.DoBody(context.Background(), hA, reqK("POST", "/messages", tokA, key1), rd)
	readBody(t, r)
	if r.Status != 400 || app.count() != 0 {
		t.Fatalf("%d calls %d", r.Status, app.count())
	}
	if b.idem().size(hA) != 0 {
		t.Fatal("an aborted body left a key")
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestG2RevokedWhileTheBodyIsStillComingRunsNothing(t *testing.T) {
	b, app, st, hA, _ := bridgeEnv(t)
	pr, pw := io.Pipe()
	done := make(chan Result, 1)
	go func() { done <- b.DoBody(context.Background(), hA, reqK("POST", "/messages", tokA, key1), pr) }()
	pw.Write([]byte(`{"a":`))
	if _, err := st.Revoke(hA); err != nil {
		t.Fatal(err)
	}
	pw.Write([]byte(`1}`))
	pw.Close()
	r := <-done
	body := readBody(t, r)
	if r.Status != 403 || code(body) != CodeDeviceMismatch || app.count() != 0 {
		t.Fatalf("%d %q calls %d", r.Status, body, app.count())
	}
}

func TestG2CanceledContextRunsNothing(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan Result, 1)
	go func() { done <- b.DoBody(ctx, hA, reqK("POST", "/uploads", tokA, key1), pr) }()
	pw.Write(bytes.Repeat([]byte("a"), 1000))
	cancel()
	r := <-done
	readBody(t, r)
	if app.count() != 0 || b.idem().size(hA) != 0 {
		t.Fatalf("calls %d keys %d", app.count(), b.idem().size(hA))
	}
}

func TestG2GetsKeepTheirRules(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	// a GET needs no key and carries no body, as before
	if s, _, _ := do(t, b, hA, req("GET", "/me", tokA), ""); s != 200 {
		t.Fatalf("GET /me: %d", s)
	}
	if s, _, _ := do(t, b, hA, req("GET", "/me", tokA), "x"); s != 400 {
		t.Fatalf("GET with body: %d", s)
	}
	// a GET never sees the key or the hint
	do(t, b, hA, reqK("GET", "/snapshot", tokA, key1, "X-Upload-Hint", "md"), "")
	last := app.calls[len(app.calls)-1]
	if last.Header.Get("Idempotency-Key") != "" || last.Header.Get("X-Upload-Hint") != "" {
		t.Fatalf("GET got %v", last.Header)
	}
}

func TestG2UploadHintIsMdOrTxtOnly(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	if s, _, _ := do(t, b, hA, reqK("POST", "/uploads", tokA, key1, "X-Upload-Hint", "../../x"), "abc"); s != 400 || app.count() != 0 {
		t.Fatalf("bad hint: %d", s)
	}
	if s, _, _ := do(t, b, hA, reqK("POST", "/uploads", tokA, "key-md-0123456", "X-Upload-Hint", "md"), "abc"); s != 200 || app.calls[0].Header.Get("X-Upload-Hint") != "md" {
		t.Fatalf("md hint: %d", s)
	}
}
