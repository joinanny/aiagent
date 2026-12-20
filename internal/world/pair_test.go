package world

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var pairTicketRE = regexp.MustCompile(`^pair_[A-Za-z0-9_-]{43}$`)

// pairCall makes one request and returns the status, the Cache-Control
// header and the raw body.
func pairCall(t *testing.T, e *env, path, token, body, ip string) (int, string, string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	if ip != "" {
		req.Header.Set("Cf-Connecting-Ip", ip)
	}
	resp, err := e.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Cache-Control"), string(b)
}

type pairIssued struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expiresAt"`
	QR        string `json:"qr"`
}

// issuePair asks for a pairing code with token and returns it and its ticket.
func issuePair(t *testing.T, e *env, token string) (pairIssued, string) {
	t.Helper()
	code, cc, body := pairCall(t, e, "/aiagent/api/connect/pair", token, `{"origin":"https://aiagent.example.com"}`, "")
	if code != 200 || !strings.Contains(cc, "no-store") {
		t.Fatalf("issue: %d %q %s", code, cc, body)
	}
	var env struct {
		Code    string     `json:"code"`
		Details pairIssued `json:"details"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil || env.Code != "SUCCESS" {
		t.Fatalf("issue body: %s", body)
	}
	u, err := url.Parse(env.Details.Code)
	if err != nil || u.Scheme != "aiagent" || u.Host != "pair" {
		t.Fatalf("code = %q", env.Details.Code)
	}
	ticket := u.Query().Get("c")
	if !pairTicketRE.MatchString(ticket) {
		t.Fatalf("ticket shape %q", ticket)
	}
	if u.Query().Get("u") != "https://aiagent.example.com" {
		t.Fatalf("origin in code: %q", env.Details.Code)
	}
	if !strings.HasPrefix(env.Details.Code, "aiagent://pair?c=pair_") {
		t.Fatalf("c comes first: %q", env.Details.Code)
	}
	return env.Details, ticket
}

func redeem(t *testing.T, e *env, ticket, ip string) (int, string, string) {
	t.Helper()
	return pairCall(t, e, "/aiagent/pair", "", `{"code":"`+ticket+`"}`, ip)
}

func redeemedToken(t *testing.T, body string) string {
	t.Helper()
	var env struct {
		Code    string `json:"code"`
		Details struct {
			Token string `json:"token"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil || env.Code != "SUCCESS" {
		t.Fatalf("redeem body: %s", body)
	}
	return env.Details.Token
}

func TestPairIssueNeedsATokenAndDrawsTheQR(t *testing.T) {
	e := newEnv(t)
	_, _ = e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")

	if code, _, _ := pairCall(t, e, "/aiagent/api/connect/pair", "", `{"origin":"https://aiagent.example.com"}`, ""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _, _ := pairCall(t, e, "/aiagent/api/connect/pair", user, `{"origin":"http://aiagent.example.com"}`, ""); code != 400 {
		t.Fatalf("http origin: %d", code)
	}
	d, _ := issuePair(t, e, user)
	exp, err := time.Parse(time.RFC3339, d.ExpiresAt)
	if err != nil {
		t.Fatalf("expiresAt %q: %v", d.ExpiresAt, err)
	}
	if left := time.Until(exp); left < 9*time.Minute || left > 10*time.Minute+time.Second {
		t.Fatalf("expires in %v", left)
	}
	b64, ok := strings.CutPrefix(d.QR, "data:image/png;base64,")
	if !ok {
		t.Fatalf("qr = %.40q", d.QR)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("not a png: %v", err)
	}
}

func TestPairRedeemGivesAPhoneTokenOnce(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")

	for _, tok := range []string{admin, user} {
		_, ticket := issuePair(t, e, tok)
		code, cc, body := redeem(t, e, ticket, "203.0.113.1")
		if code != 200 || !strings.Contains(cc, "no-store") {
			t.Fatalf("redeem: %d %q %s", code, cc, body)
		}
		// the phone's own token, with the scope of the page that paired it
		got := redeemedToken(t, body)
		page, _ := e.store.Identify(tok)
		phone, ok := e.store.Identify(got)
		if got == tok || !ok || phone.Role != page.Role || phone.UserID != page.UserID {
			t.Fatalf("redeemed %+v %v for a page of %+v", phone, ok, page)
		}
		if code, _, _ := redeem(t, e, ticket, "203.0.113.1"); code != 404 {
			t.Fatalf("second redeem: %d", code)
		}
	}
}

func TestPairRedeemIsHiddenWhileDisabled(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, ticket := issuePair(t, e, admin)
	_ = e.store.Disable("test")
	code, _, body := redeem(t, e, ticket, "")
	if code != 404 || !strings.Contains(body, "NOT_FOUND") {
		t.Fatalf("disabled: %d %s", code, body)
	}
}

func TestPairConcurrentRedeemsHaveOneWinner(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, ticket := issuePair(t, e, admin)
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := httptest.NewRequest("POST", "/aiagent/pair", strings.NewReader(`{"code":"`+ticket+`"}`))
			req.Header.Set("Content-Type", "application/json")
			resp, err := e.app.Test(req)
			if err == nil && resp.StatusCode == 200 {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d redeems won", wins)
	}
}

func TestPairFailuresLookTheSame(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	uid, user, _ := e.store.AddUser("nok", "")
	now := time.Now()
	e.svc.pair.now = func() time.Time { return now }
	const ip = "198.51.100.2"

	answers := map[string]string{}
	fail := func(name, body string) {
		t.Helper()
		code, cc, got := pairCall(t, e, "/aiagent/pair", "", body, ip)
		if code != 404 || !strings.Contains(cc, "no-store") {
			t.Errorf("%s: %d %q %s", name, code, cc, got)
		}
		answers[name] = got
	}
	ticketBody := func(ticket string) string { return `{"code":"` + ticket + `"}` }

	fail("bad shape", ticketBody("pair_short"))
	fail("no prefix", ticketBody(strings.Repeat("A", 48)))
	fail("unknown", ticketBody("pair_"+strings.Repeat("A", 43)))
	fail("empty", ticketBody(""))
	fail("not json", `nope`)

	_, used := issuePair(t, e, admin)
	if code, _, _ := redeem(t, e, used, "198.51.100.1"); code != 200 {
		t.Fatal("first redeem failed")
	}
	fail("used", ticketBody(used))

	// revoked: the user's token is withdrawn while its ticket waits
	_, revoked := issuePair(t, e, user)
	if err := e.store.RevokeUser(uid.ID); err != nil {
		t.Fatal(err)
	}
	fail("revoked", ticketBody(revoked))

	_, old := issuePair(t, e, admin)
	now = now.Add(pairTTL + time.Second)
	fail("expired", ticketBody(old))

	var want string
	for name, got := range answers {
		if want == "" {
			want = got
		} else if got != want {
			t.Errorf("%s answers %s; another answers %s", name, got, want)
		}
	}
	// one issued after the clock moved still works
	_, fresh := issuePair(t, e, admin)
	if code, _, _ := redeem(t, e, fresh, "198.51.100.10"); code != 200 {
		t.Errorf("fresh ticket: %d", code)
	}
}

func TestPairFailedRedeemsAreRateLimited(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	now := time.Now()
	e.svc.pair.now = func() time.Time { return now }
	_, good := issuePair(t, e, admin)
	bad := "pair_" + strings.Repeat("B", 43)
	for i := 0; i < pairMaxFailures; i++ {
		if code, _, _ := redeem(t, e, bad, "192.0.2.7"); code != 404 {
			t.Fatalf("try %d: %d", i, code)
		}
	}
	if code, _, _ := redeem(t, e, bad, "192.0.2.7"); code != 429 {
		t.Fatalf("after %d failures: %d", pairMaxFailures, code)
	}
	// another address is not held back
	// (the test peer is not loopback, so Cf-Connecting-Ip is not trusted and
	// every request here is one address; ask the table directly)
	if e.svc.pair.limited("192.0.2.8", now) {
		t.Fatal("another address is held back")
	}
	// and the limit lifts after the window
	now = now.Add(pairFailureWindow + time.Second)
	if code, _, _ := redeem(t, e, bad, "192.0.2.7"); code != 404 {
		t.Fatalf("after the window: %d", code)
	}
	// A live code is taken even from a locked-out address: anyone on the
	// machine can name an address (Cf-Connecting-Ip from loopback) and must
	// not be able to keep the owner's phone from pairing.
	for i := 0; i < pairMaxFailures; i++ {
		redeem(t, e, bad, "192.0.2.7")
	}
	if code, _, _ := redeem(t, e, good, "192.0.2.7"); code != 200 {
		t.Fatalf("a live code from a locked-out address: %d", code)
	}
}

func TestPairTableIsCapped(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	now := time.Now()
	e.svc.pair.now = func() time.Time { return now }
	_, first := issuePair(t, e, admin)
	// many tokens, so the global cap is reached before any token's own
	var toks []string
	for i := 0; i*pairMaxPerToken < pairMaxTickets; i++ {
		_, tok, err := e.store.AddUser(fmt.Sprintf("u%d", i), "")
		if err != nil {
			t.Fatal(err)
		}
		toks = append(toks, tok)
	}
	var last string
	for i := 0; i < pairMaxTickets; i++ {
		now = now.Add(time.Millisecond)
		_, last = issuePair(t, e, toks[i/pairMaxPerToken])
	}
	e.svc.pair.mu.Lock()
	n := len(e.svc.pair.tickets)
	e.svc.pair.mu.Unlock()
	if n > pairMaxTickets {
		t.Fatalf("%d tickets held", n)
	}
	if code, _, _ := redeem(t, e, first, "192.0.2.20"); code != 404 {
		t.Fatalf("oldest ticket kept: %d", code)
	}
	if code, _, _ := redeem(t, e, last, "192.0.2.20"); code != 200 {
		t.Fatalf("newest ticket lost: %d", code)
	}
}

func TestPairNeverWritesTheTicketOrToken(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	_, t1 := issuePair(t, e, user)
	_, t2 := issuePair(t, e, admin)
	redeem(t, e, t1, "")
	redeem(t, e, t1, "")
	b, _ := os.ReadFile(e.auditFP)
	for _, s := range []string{user, admin, t1, t2, strings.TrimPrefix(t1, "pair_")} {
		if bytes.Contains(b, []byte(s)) {
			t.Fatal("a ticket or token was written to the audit log")
		}
	}
	// nor anywhere under the service's directories
	walkContains(t, e.dir, []string{t1, t2, strings.TrimPrefix(t2, "pair_")})
}

// walkContains fails the test if any file under dir holds one of the strings.
func walkContains(t *testing.T, dir string, needles []string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, en := range entries {
		p := dir + "/" + en.Name()
		if en.IsDir() {
			walkContains(t, p, needles)
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, n := range needles {
			if bytes.Contains(b, []byte(n)) {
				t.Errorf("%s holds a ticket", p)
			}
		}
	}
}

// With a room per user, a user's request is sent on to their room unless the
// path is answered here: the tickets live in this service, so issuing must be.
func TestPairIssueIsAnsweredHere(t *testing.T) {
	for _, p := range []string{"/connect/pair", "/connect/pair/cancel"} {
		if !localPath(p) {
			t.Errorf("%s must be answered by the main service", p)
		}
		allowed := false
		for _, re := range userRoutes["POST"] {
			allowed = allowed || re.MatchString(p)
		}
		if !allowed {
			t.Errorf("a user token may call %s", p)
		}
	}
}

// Two people signed in with the same token each open the phone dialog a few
// seconds apart (2026-12-08): the second code must not end the first, or the
// first person's phone is told its fresh code "was already used".
func TestPairTwoBrowsersOfOneTokenBothPair(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	a, first := issuePair(t, e, admin)
	b, second := issuePair(t, e, admin)
	if a.ID == "" || b.ID == "" || a.ID == b.ID {
		t.Fatalf("each code needs its own id: %q %q", a.ID, b.ID)
	}
	if code, _, body := redeem(t, e, second, "192.0.2.30"); code != 200 {
		t.Fatalf("the second browser's code: %d %s", code, body)
	}
	if code, _, body := redeem(t, e, first, "192.0.2.31"); code != 200 {
		t.Fatalf("the first browser's code was ended by the second: %d %s", code, body)
	} else if id, ok := e.store.Identify(redeemedToken(t, body)); !ok || id.Role != RoleAdmin {
		t.Fatalf("the first code paired %+v %v", id, ok)
	}
}

// One token holds at most pairMaxPerToken live codes: asking for more drops
// that token's oldest, and leaves other tokens' codes alone.
func TestPairCodesPerTokenAreCapped(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	now := time.Now()
	e.svc.pair.now = func() time.Time { return now }
	_, other := issuePair(t, e, user)
	var tickets []string
	for i := 0; i < pairMaxPerToken+1; i++ {
		now = now.Add(time.Second)
		_, tk := issuePair(t, e, admin)
		tickets = append(tickets, tk)
	}
	if code, _, _ := redeem(t, e, tickets[0], "192.0.2.32"); code != 404 {
		t.Fatalf("the token's oldest code outlived the cap: %d", code)
	}
	for i, tk := range tickets[1:] {
		if code, _, body := redeem(t, e, tk, "192.0.2.32"); code != 200 {
			t.Fatalf("code %d of the token: %d %s", i+1, code, body)
		}
	}
	if code, _, _ := redeem(t, e, other, "192.0.2.32"); code != 200 {
		t.Fatalf("another token's code was dropped: %d", code)
	}
}

func cancelPair(t *testing.T, e *env, token, id string) (int, string) {
	t.Helper()
	code, cc, body := pairCall(t, e, "/aiagent/api/connect/pair/cancel", token, `{"id":"`+id+`"}`, "")
	if code == 200 && !strings.Contains(cc, "no-store") {
		t.Fatalf("cancel cache-control %q", cc)
	}
	return code, body
}

// Closing the dialog ends the code that dialog showed, and nothing else: not
// another browser's code of the same token, not another token's code.
func TestPairCancelEndsOnlyThatCode(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	mine, mineT := issuePair(t, e, admin)
	_, sameTokenT := issuePair(t, e, admin)
	theirs, theirsT := issuePair(t, e, user)
	if code, body := cancelPair(t, e, admin, mine.ID); code != 200 {
		t.Fatalf("cancel: %d %s", code, body)
	}
	// a token cannot end a code it did not ask for
	if code, body := cancelPair(t, e, admin, theirs.ID); code != 200 {
		t.Fatalf("cancel of another token's id: %d %s", code, body)
	}
	if code, _ := cancelPair(t, e, "", mine.ID); code == 200 {
		t.Fatal("cancel without a token was answered")
	}
	for _, bad := range []string{"", "nope", strings.Repeat("g", 64)} {
		if code, _ := cancelPair(t, e, admin, bad); code != 400 {
			t.Errorf("cancel with id %q: %d", bad, code)
		}
	}
	if code, _, _ := redeem(t, e, mineT, "192.0.2.33"); code != 404 {
		t.Fatalf("a cancelled code still works: %d", code)
	}
	if code, _, _ := redeem(t, e, sameTokenT, "192.0.2.33"); code != 200 {
		t.Fatalf("cancel ended another browser's code of the same token: %d", code)
	}
	if code, _, _ := redeem(t, e, theirsT, "192.0.2.33"); code != 200 {
		t.Fatalf("cancel ended another token's code: %d", code)
	}
}

// Every redeem leaves a line in the audit log, so a phone that paired is on
// record, and so is a guess; neither line holds the code or the token.
func TestPairRedeemIsAudited(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, ticket := issuePair(t, e, admin)
	redeem(t, e, ticket, "192.0.2.32")
	redeem(t, e, ticket, "192.0.2.33")
	b, err := os.ReadFile(e.auditFP)
	if err != nil {
		t.Fatal(err)
	}
	var ok, denied int
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var r struct{ RPC, Result, AdminSub string }
		if json.Unmarshal([]byte(line), &r) != nil || r.RPC != "aiagent.pairRedeem" {
			continue
		}
		// the address is the caller's as clientAddr sees it (a test request
		// is not from loopback, so Cf-Connecting-Ip is not believed)
		if !strings.HasPrefix(r.AdminSub, "aiagent-pair@") {
			continue
		}
		switch r.Result {
		case "ok":
			ok++
		case "denied":
			denied++
		}
	}
	if ok != 1 || denied != 1 {
		t.Fatalf("pair redeems in the audit log: %d ok, %d denied\n%s", ok, denied, b)
	}
	if bytes.Contains(b, []byte(admin)) || bytes.Contains(b, []byte(ticket)) {
		t.Fatal("the audit log holds the token or the code")
	}
}
