package world

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/hotkhwan/aiagent/internal/taskstore"
)

// serveEnv puts the test app on a real loopback listener: a stream cannot be
// read through app.Test, which waits for the whole body.
func serveEnv(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(time.Second) })
	return "http://" + ln.Addr().String()
}

type sseGot struct {
	name, data string
}

type sseConn struct {
	resp   *http.Response
	cancel context.CancelFunc
	ch     chan sseGot
	mu     sync.Mutex
	raw    strings.Builder
}

func openEvents(t *testing.T, base, token string, hdr map[string]string) (*sseConn, int) {
	t.Helper()
	return openEventsAt(t, base+apiPrefix+"/events", token, hdr)
}

func openEventsWithTicket(t *testing.T, base, ticket string) (*sseConn, int) {
	t.Helper()
	return openEventsAt(t, base+apiPrefix+"/events?ticket="+url.QueryEscape(ticket), "", nil)
}

func openEventsAt(t *testing.T, target, token string, hdr map[string]string) (*sseConn, int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", target, nil)
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		cancel()
		return nil, resp.StatusCode
	}
	sc := &sseConn{resp: resp, cancel: cancel, ch: make(chan sseGot, 64)}
	t.Cleanup(sc.close)
	go func() {
		defer close(sc.ch)
		r := bufio.NewReader(resp.Body)
		var name, data string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			sc.mu.Lock()
			sc.raw.WriteString(line)
			sc.mu.Unlock()
			line = strings.TrimRight(line, "\n")
			switch {
			case line == ": ping":
				sc.ch <- sseGot{name: "ping"}
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			case line == "" && name != "":
				sc.ch <- sseGot{name, data}
				name, data = "", ""
			}
		}
	}()
	return sc, 200
}

func mintEventTicket(t *testing.T, base, token string, hdr map[string]string) (string, int, http.Header) {
	t.Helper()
	req, _ := http.NewRequest("POST", base+apiPrefix+"/events/ticket", nil)
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", resp.StatusCode, resp.Header
	}
	var body struct {
		Details struct {
			Ticket string `json:"ticket"`
		} `json:"details"`
		Ticket string `json:"ticket"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	tk := body.Details.Ticket
	if tk == "" {
		tk = body.Ticket
	}
	return tk, resp.StatusCode, resp.Header
}

func (sc *sseConn) close() { sc.cancel(); sc.resp.Body.Close() }

func (sc *sseConn) text() string {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.raw.String()
}

// wait returns the first event named name (and matching id for "session"),
// skipping others.
func (sc *sseConn) wait(t *testing.T, name, id string, within time.Duration) sseGot {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev, ok := <-sc.ch:
			if !ok {
				t.Fatalf("stream ended while waiting for %s %s", name, id)
			}
			if ev.name != name {
				continue
			}
			if id != "" {
				var d struct{ ID string }
				_ = json.Unmarshal([]byte(ev.data), &d)
				if d.ID != id {
					continue
				}
			}
			return ev
		case <-deadline:
			t.Fatalf("no %s %s within %s", name, id, within)
		}
	}
}

func fastEvents(e *env) {
	e.svc.events.tick = 40 * time.Millisecond
	e.svc.events.ping = 80 * time.Millisecond
}

// liveTranscript makes a live idle Claude session and returns its transcript.
func liveTranscript(t *testing.T, e *env, pid, start, id string) string {
	t.Helper()
	fakeProc(t, e.proc, pid, start)
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", pid+".json"), `{"pid":`+pid+`,"sessionId":"`+id+`","cwd":"/root","procStart":"`+start+`","status":"idle"}`)
	tr := filepath.Join(e.home, ".claude", "projects", "-root", id+".jsonl")
	writeFile(t, tr, evLine("m0", "hello"))
	return tr
}

func evLine(id, text string) string {
	return `{"type":"assistant","timestamp":"2026-11-04T03:00:01Z","message":{"id":"` + id + `","role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
}

func appendFile(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestEventsNeedAToken(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("t"); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/events", "", ""); code != 401 {
		t.Fatalf("no token = %d", code)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/events", "kaw_wrong", ""); code != 401 {
		t.Fatalf("wrong token = %d", code)
	}
	if !localPath("/events") {
		t.Fatal("a room's request for /events would be forwarded")
	}
}

func TestEventsTellWhatChanged(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	fastEvents(e)
	tr := liveTranscript(t, e, "4646", "1001", "s-ev-0001")
	base := serveEnv(t, e.app)

	sc, code := openEvents(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("open = %d", code)
	}
	if ct := sc.resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type %q", ct)
	}
	if sc.resp.Header.Get("Cache-Control") != "no-store" || sc.resp.Header.Get("X-Accel-Buffering") != "no" || sc.resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("headers %v", sc.resp.Header)
	}
	hello := sc.wait(t, "hello", "", 5*time.Second)
	var h0 struct{ Rev uint64 }
	if json.Unmarshal([]byte(hello.data), &h0) != nil {
		t.Fatalf("hello data %q", hello.data)
	}

	// a new message in the transcript: that session, by id only
	appendFile(t, tr, evLine("m1", "SECRET-REPLY"))
	ev := sc.wait(t, "session", "s-ev-0001", 5*time.Second)
	var d struct {
		ID  string
		Rev uint64
	}
	_ = json.Unmarshal([]byte(ev.data), &d)
	if d.Rev <= h0.Rev {
		t.Fatalf("rev did not grow: hello %d, session %d", h0.Rev, d.Rev)
	}

	// the session list changes: a new live session
	liveTranscript(t, e, "4747", "1002", "s-ev-0002")
	ev = sc.wait(t, "snapshot", "", 5*time.Second)
	var d2 struct{ Rev uint64 }
	_ = json.Unmarshal([]byte(ev.data), &d2)
	if d2.Rev <= d.Rev {
		t.Fatalf("rev did not grow: %d then %d", d.Rev, d2.Rev)
	}
	sc.wait(t, "ping", "", time.Second)
	if strings.Contains(sc.text(), "SECRET") || strings.Contains(sc.text(), "hello\"") {
		t.Fatalf("an event carried content: %s", sc.text())
	}
}

func TestEventsNeverNameAProtectedSessionToAUser(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	_, user, _ := e.store.AddUser("anna", "")
	fastEvents(e)
	const prot = "adm-0000-4000-8000-000000000001"
	ptr := liveTranscript(t, e, "4646", "1001", prot)
	otr := liveTranscript(t, e, "4747", "1002", "open-0000-4000-8000-000000000002")
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+prot+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	base := serveEnv(t, e.app)
	us, code := openEvents(t, base, user, nil)
	if code != 200 {
		t.Fatalf("user open = %d", code)
	}
	as, _ := openEvents(t, base, admin, nil)
	us.wait(t, "hello", "", 5*time.Second)
	as.wait(t, "hello", "", 5*time.Second)

	appendFile(t, ptr, evLine("m1", "admin work"))
	as.wait(t, "session", prot, 5*time.Second)
	// the user's stream then hears of the open session only
	appendFile(t, otr, evLine("m1", "open work"))
	us.wait(t, "session", "open-0000-4000-8000-000000000002", 5*time.Second)
	if strings.Contains(us.text(), prot) || strings.Contains(us.text(), "adm-") {
		t.Fatalf("the user's stream named the admin's session: %s", us.text())
	}

	// revoking the token ends its stream
	st, _ := e.store.Load()
	if err := e.store.RevokeUser(st.Users[0].ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-us.ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("a revoked token's stream stayed open")
		}
	}
}

func TestEventsLimitStreamsAndFreeSlots(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	_, user, _ := e.store.AddUser("anna", "")
	fastEvents(e)
	base := serveEnv(t, e.app)
	var open []*sseConn
	for i := 0; i < eventPerWho; i++ {
		sc, code := openEvents(t, base, admin, nil)
		if code != 200 {
			t.Fatalf("stream %d = %d", i+1, code)
		}
		sc.wait(t, "hello", "", 5*time.Second)
		open = append(open, sc)
	}
	// A page that reloads, or a phone that drops off a tunnel, leaves its old
	// stream open until a write to it fails (the next ping, 20 s or more;
	// behind cloudflared longer). Refusing the newest stream then locked the
	// one page the owner was looking at out of live updates (owner,
	// 2026-11-29: "doesn't work on aiagent.example.com"). The newest stream
	// takes the slot of the oldest instead.
	fifth, code := openEvents(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("fifth stream = %d, want 200 (the oldest gives way)", code)
	}
	fifth.wait(t, "hello", "", 5*time.Second)
	ended := time.After(3 * time.Second)
	for gone := false; !gone; {
		select {
		case _, ok := <-open[0].ch:
			gone = !ok
		case <-ended:
			t.Fatal("the oldest stream stayed open after a newer one took its slot")
		}
	}
	if n := e.svc.openStreams(); n != eventPerWho {
		t.Fatalf("%d streams open, want %d", n, eventPerWho)
	}
	open = append(open[1:], fifth)
	// another token has its own slots, and takes none of the admin's
	if sc, code := openEvents(t, base, user, nil); code != 200 {
		t.Fatalf("user stream = %d", code)
	} else {
		sc.wait(t, "hello", "", 5*time.Second)
		sc.close()
	}
	for _, sc := range open {
		select {
		case _, ok := <-sc.ch:
			if !ok {
				t.Fatal("another token's stream ended one of the admin's")
			}
		default:
		}
	}
	open[0].close()
	deadline := time.Now().Add(3 * time.Second)
	for e.svc.openStreams() > eventPerWho-1 {
		if time.Now().After(deadline) {
			t.Fatalf("a closed client kept its slot: %d open", e.svc.openStreams())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if sc, code := openEvents(t, base, admin, nil); code != 200 {
		t.Fatalf("after a close = %d", code)
	} else {
		sc.wait(t, "hello", "", 5*time.Second)
	}
	for _, sc := range open[1:] {
		sc.close()
	}
}

// The real service has a 60 s WriteTimeout, which fasthttp sets once per
// response: a stream must refresh it or die a minute in.
func TestEventsOutliveTheWriteTimeout(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	fastEvents(e)
	app := fiber.New(fiber.Config{WriteTimeout: 300 * time.Millisecond})
	e.svc.Mount(app)
	base := serveEnv(t, app)
	sc, code := openEvents(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("open = %d", code)
	}
	sc.wait(t, "hello", "", 5*time.Second)
	end := time.Now().Add(1200 * time.Millisecond)
	for time.Now().Before(end) {
		sc.wait(t, "ping", "", time.Second)
	}
}

func TestEventsStreamEndsAfterMaxAge(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	fastEvents(e)
	e.svc.events.maxAge = 300 * time.Millisecond
	base := serveEnv(t, e.app)
	sc, _ := openEvents(t, base, admin, nil)
	deadline := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-sc.ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("the stream outlived its age")
		}
	}
}

// With --os-users a user's stream follows their room's snapshot, watched by
// the main service over the room's socket.
func TestEventsFollowAUsersRoom(t *testing.T) {
	e, _, o := osUserEnv(t)
	admin, _ := e.store.Enable("t")
	_, user, _ := e.store.AddUser("anna", "anna")
	fastEvents(e)
	var mu sync.Mutex
	at, status := "2026-11-04T03:00:01Z", "idle"
	instance(t, o, "anna", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/reviews") {
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"reviews":[]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"generatedAt":"` + time.Now().Format(time.RFC3339Nano) + `","sessions":[{"sessionId":"anna-sess","live":true,"status":"` + status + `","lastEventAt":"` + at + `"}]}}`))
	})
	base := serveEnv(t, e.app)
	us, code := openEvents(t, base, user, nil)
	if code != 200 {
		t.Fatalf("user open = %d", code)
	}
	us.wait(t, "hello", "", 5*time.Second)
	mu.Lock()
	at = "2026-11-04T03:00:09Z"
	mu.Unlock()
	us.wait(t, "session", "anna-sess", 5*time.Second)
	mu.Lock()
	status = "running"
	mu.Unlock()
	us.wait(t, "snapshot", "", 5*time.Second)

	// the admin viewing that room follows it too; an unknown room is refused
	as, code := openEvents(t, base, admin, map[string]string{AsHeader: "anna"})
	if code != 200 {
		t.Fatalf("admin as anna = %d", code)
	}
	as.wait(t, "hello", "", 5*time.Second)
	mu.Lock()
	at = "2026-11-04T03:00:20Z"
	mu.Unlock()
	as.wait(t, "session", "anna-sess", 5*time.Second)
	if _, code := openEvents(t, base, admin, map[string]string{AsHeader: "nobody"}); code != 404 {
		t.Fatalf("admin as an unknown room = %d", code)
	}
}

func TestFingerprintIgnoresVolatileFields(t *testing.T) {
	a := fingerprint([]byte(`{"generatedAt":"1","sessions":[{"sessionId":"x","lastEventAt":"1","usage":{"inputTokens":1},"doing":{"detail":"d","at":"1"},"status":"idle"}]}`))
	b := fingerprint([]byte(`{"sessions":[{"status":"idle","doing":{"at":"2","detail":"d"},"usage":{"inputTokens":9},"lastEventAt":"2","sessionId":"x"}],"generatedAt":"2"}`))
	c := fingerprint([]byte(`{"sessions":[{"sessionId":"x","status":"running"}]}`))
	if a != b || a == c {
		t.Fatalf("a %s b %s c %s", a, b, c)
	}
}

// Tasks, PM and policy are admin-browser routes (roles.go refuses users;
// devicegate.go refuses paired phones). The admin browser hears each change
// by event name and rev only; a user token and a paired phone never do.
func TestEventsTasksPMAndPolicyAreAdminOnly(t *testing.T) {
	e, admin := pmEnv(t, &fakePM{plan: twoStepPlan()})
	_, user, err := e.store.AddUser("anna", "")
	if err != nil {
		t.Fatal(err)
	}
	_, phone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "iPhone"})
	if err != nil {
		t.Fatal(err)
	}
	fastEvents(e)
	base := serveEnv(t, e.app)

	as, code := openEvents(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("admin open = %d", code)
	}
	us, code := openEvents(t, base, user, nil)
	if code != 200 {
		t.Fatalf("user open = %d", code)
	}
	ps, code := openEvents(t, base, phone, nil)
	if code != 200 {
		t.Fatalf("phone open = %d", code)
	}
	var lastRev uint64
	if h := as.wait(t, "hello", "", 5*time.Second); json.Unmarshal([]byte(h.data), &struct{ Rev *uint64 }{&lastRev}) != nil {
		t.Fatalf("hello data %q", h.data)
	}
	us.wait(t, "hello", "", 5*time.Second)
	ps.wait(t, "hello", "", 5*time.Second)

	checkRev := func(ev sseGot) {
		t.Helper()
		var d struct{ Rev uint64 }
		if err := json.Unmarshal([]byte(ev.data), &d); err != nil || d.Rev <= lastRev {
			t.Fatalf("%s event bad rev: got %q after %d", ev.name, ev.data, lastRev)
		}
		lastRev = d.Rev
	}

	if _, err := e.svc.Tasks.Create(taskstore.NewTask{
		ProjectID:          "api",
		Title:              "SECRET-TASK-TITLE",
		AcceptanceCriteria: []string{"pass"},
	}, taskstore.ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	checkRev(as.wait(t, "tasks", "", 5*time.Second))

	if _, err := e.svc.PMThread.Ask("SECRET-PM-NOTE"); err != nil {
		t.Fatal(err)
	}
	checkRev(as.wait(t, "pm", "", 5*time.Second))

	if _, err := e.svc.SetMainModel("sonnet"); err != nil {
		t.Fatal(err)
	}
	checkRev(as.wait(t, "policy", "", 5*time.Second))

	if strings.Contains(as.text(), "SECRET") {
		t.Fatalf("admin stream leaked content: %s", as.text())
	}

	// Prove both the user stream and the admin phone stream ticked after all
	// three admin-only changes, and still received none of them.
	liveTranscript(t, e, "4848", "1003", "open-ev-0003")
	us.wait(t, "snapshot", "", 5*time.Second)
	ps.wait(t, "snapshot", "", 5*time.Second)

	for label, body := range map[string]string{"user": us.text(), "phone": ps.text()} {
		for _, forbidden := range []string{"event: tasks", "event: pm", "event: policy", "SECRET"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("%s stream received %q:\n%s", label, forbidden, body)
			}
		}
	}
}

func TestEventsTicketRequiresValidToken(t *testing.T) {
	e := newEnv(t)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/events/ticket", "", ""); code != 404 {
		t.Fatalf("disabled service = %d, want 404", code)
	}
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/events/ticket", "", ""); code != 401 {
		t.Fatalf("no token = %d, want 401", code)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/events/ticket", "kaw_wrong", ""); code != 401 {
		t.Fatalf("wrong token = %d, want 401", code)
	}
	if !localPath("/events/ticket") {
		t.Fatal("a room's request for /events/ticket would be forwarded")
	}

	base := serveEnv(t, e.app)
	tk, code, hdr := mintEventTicket(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("valid token = %d, want 200", code)
	}
	if hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", hdr.Get("Cache-Control"))
	}
	raw, err := base64.RawURLEncoding.DecodeString(tk)
	if err != nil || len(raw) != 32 {
		t.Fatalf("ticket %q is not 32-byte base64url (len=%d, err=%v)", tk, len(raw), err)
	}
	// a ticket is never accepted on other API routes and is not consumed by them
	req, _ := http.NewRequest("GET", base+apiPrefix+"/snapshot?ticket="+url.QueryEscape(tk), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("ticket on /snapshot = %d, want 401", resp.StatusCode)
	}
	sc, code := openEventsWithTicket(t, base, tk)
	if code != 200 {
		t.Fatalf("ticket after /snapshot attempt = %d, want 200", code)
	}
	sc.wait(t, "hello", "", 5*time.Second)
}

func TestEventsTicketSingleUseExpiredAndCapped(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	fastEvents(e)
	now := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	e.svc.events.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	base := serveEnv(t, e.app)

	// unknown ticket is 401
	if _, code := openEventsWithTicket(t, base, "unknown-ticket"); code != 401 {
		t.Fatalf("unknown ticket = %d, want 401", code)
	}

	// valid ticket works once, second use is 401
	tk, code, _ := mintEventTicket(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("mint = %d", code)
	}
	sc, code := openEventsWithTicket(t, base, tk)
	if code != 200 {
		t.Fatalf("first use = %d, want 200", code)
	}
	sc.wait(t, "hello", "", 5*time.Second)
	if _, code := openEventsWithTicket(t, base, tk); code != 401 {
		t.Fatalf("second use = %d, want 401", code)
	}
	sc.close()

	// expired ticket is 401
	tkExp, code, _ := mintEventTicket(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("mint exp = %d", code)
	}
	clockMu.Lock()
	now = now.Add(eventTicketTTL)
	clockMu.Unlock()
	if _, code := openEventsWithTicket(t, base, tkExp); code != 401 {
		t.Fatalf("expired ticket = %d, want 401", code)
	}

	// cap: eventTicketsPerToken+1 drops this token's oldest, keeping the rest
	var issued []string
	for i := 0; i < eventTicketsPerToken+1; i++ {
		tk, code, _ := mintEventTicket(t, base, admin, nil)
		if code != 200 {
			t.Fatalf("mint %d = %d", i, code)
		}
		issued = append(issued, tk)
	}
	if _, code := openEventsWithTicket(t, base, issued[0]); code != 401 {
		t.Fatalf("evicted oldest ticket = %d, want 401", code)
	}
	sc2, code := openEventsWithTicket(t, base, issued[1])
	if code != 200 {
		t.Fatalf("second-oldest ticket = %d, want 200", code)
	}
	sc2.wait(t, "hello", "", 5*time.Second)
	sc2.close()
	scLast, code := openEventsWithTicket(t, base, issued[len(issued)-1])
	if code != 200 {
		t.Fatalf("newest ticket = %d, want 200", code)
	}
	scLast.wait(t, "hello", "", 5*time.Second)
	scLast.close()
}

// The cap belongs to each token: one user who mints in a loop evicts only
// their own tickets, so the admin's ticket (and another user's) stays valid.
func TestEventsTicketFloodFromOneTokenKeepsOthers(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	_, flood, err := e.store.AddUser("flood", "")
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := e.store.AddUser("other", "")
	if err != nil {
		t.Fatal(err)
	}
	fastEvents(e)
	base := serveEnv(t, e.app)

	adminTk, code, _ := mintEventTicket(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("admin mint = %d", code)
	}
	otherTk, code, _ := mintEventTicket(t, base, other, nil)
	if code != 200 {
		t.Fatalf("other mint = %d", code)
	}
	for i := 0; i < 64+eventTicketsPerToken; i++ { // more than the old shared pool of 64
		if _, code, _ := mintEventTicket(t, base, flood, nil); code != 200 {
			t.Fatalf("flood mint %d = %d", i, code)
		}
	}
	sc, code := openEventsWithTicket(t, base, adminTk)
	if code != 200 {
		t.Fatalf("admin ticket after a flood from another token = %d, want 200", code)
	}
	sc.close()
	sc, code = openEventsWithTicket(t, base, otherTk)
	if code != 200 {
		t.Fatalf("other user's ticket after a flood = %d, want 200", code)
	}
	sc.close()
}

func TestEventsTicketUserGetsOnlyUserEventsAndRevokeEndsStream(t *testing.T) {
	e, admin := pmEnv(t, &fakePM{plan: twoStepPlan()})
	u, user, err := e.store.AddUser("anna", "")
	if err != nil {
		t.Fatal(err)
	}
	_, phone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "iPhone"})
	if err != nil {
		t.Fatal(err)
	}
	fastEvents(e)
	const prot = "adm-0000-4000-8000-000000000011"
	ptr := liveTranscript(t, e, "4646", "1001", prot)
	otr := liveTranscript(t, e, "4747", "1002", "open-0000-4000-8000-000000000022")
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+prot+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	base := serveEnv(t, e.app)

	adminTk, code, _ := mintEventTicket(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("admin ticket = %d", code)
	}
	userTk, code, _ := mintEventTicket(t, base, user, nil)
	if code != 200 {
		t.Fatalf("user ticket = %d", code)
	}
	phoneTk, code, _ := mintEventTicket(t, base, phone, nil)
	if code != 200 {
		t.Fatalf("phone ticket = %d", code)
	}
	// keep one unused user ticket to check revocation before redemption too
	unusedUserTk, code, _ := mintEventTicket(t, base, user, nil)
	if code != 200 {
		t.Fatalf("second user ticket = %d", code)
	}

	as, code := openEventsWithTicket(t, base, adminTk)
	if code != 200 {
		t.Fatalf("admin stream = %d", code)
	}
	us, code := openEventsWithTicket(t, base, userTk)
	if code != 200 {
		t.Fatalf("user stream = %d", code)
	}
	ps, code := openEventsWithTicket(t, base, phoneTk)
	if code != 200 {
		t.Fatalf("phone stream = %d", code)
	}
	as.wait(t, "hello", "", 5*time.Second)
	us.wait(t, "hello", "", 5*time.Second)
	ps.wait(t, "hello", "", 5*time.Second)

	if _, err := e.svc.Tasks.Create(taskstore.NewTask{
		ProjectID:          "api",
		Title:              "SECRET-TICKET-TASK",
		AcceptanceCriteria: []string{"pass"},
	}, taskstore.ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	as.wait(t, "tasks", "", 5*time.Second)

	if _, err := e.svc.PMThread.Ask("SECRET-TICKET-PM"); err != nil {
		t.Fatal(err)
	}
	as.wait(t, "pm", "", 5*time.Second)

	if _, err := e.svc.SetMainModel("sonnet"); err != nil {
		t.Fatal(err)
	}
	as.wait(t, "policy", "", 5*time.Second)

	appendFile(t, ptr, evLine("m1", "admin work"))
	as.wait(t, "session", prot, 5*time.Second)

	appendFile(t, otr, evLine("m1", "open work"))
	us.wait(t, "session", "open-0000-4000-8000-000000000022", 5*time.Second)
	ps.wait(t, "session", "open-0000-4000-8000-000000000022", 5*time.Second)

	for label, body := range map[string]string{"user": us.text(), "phone": ps.text()} {
		for _, forbidden := range []string{"event: tasks", "event: pm", "event: policy", "SECRET"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("%s ticket stream received %q:\n%s", label, forbidden, body)
			}
		}
	}
	if strings.Contains(us.text(), prot) || strings.Contains(us.text(), "adm-") {
		t.Fatalf("user ticket stream named protected session: %s", us.text())
	}

	// revoking the user token ends their open ticket stream and invalidates unused tickets
	if err := e.store.RevokeUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if _, code := openEventsWithTicket(t, base, unusedUserTk); code != 401 {
		t.Fatalf("unused ticket of revoked user = %d, want 401", code)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-us.ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("a revoked token's ticket stream stayed open")
		}
	}
}

func TestEventsTicketPreservesAdminAsRoomAndSharesStreamLimit(t *testing.T) {
	e, _, o := osUserEnv(t)
	admin, _ := e.store.Enable("t")
	_, _, _ = e.store.AddUser("anna", "anna")
	fastEvents(e)
	var mu sync.Mutex
	at := "2026-11-04T03:00:01Z"
	instance(t, o, "anna", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/reviews") {
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"reviews":[]}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/tasks") || strings.HasSuffix(r.URL.Path, "/pm") || strings.HasSuffix(r.URL.Path, "/policy") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"generatedAt":"` + time.Now().Format(time.RFC3339Nano) + `","sessions":[{"sessionId":"anna-sess","live":true,"status":"idle","lastEventAt":"` + at + `"}]}}`))
	})
	base := serveEnv(t, e.app)

	if _, code, _ := mintEventTicket(t, base, admin, map[string]string{AsHeader: "nobody"}); code != 404 {
		t.Fatalf("ticket for unknown room = %d, want 404", code)
	}
	tk, code, _ := mintEventTicket(t, base, admin, map[string]string{AsHeader: "anna"})
	if code != 200 {
		t.Fatalf("ticket for anna = %d", code)
	}
	as, code := openEventsWithTicket(t, base, tk)
	if code != 200 {
		t.Fatalf("open ticket for anna = %d", code)
	}
	as.wait(t, "hello", "", 5*time.Second)
	mu.Lock()
	at = "2026-11-04T03:00:30Z"
	mu.Unlock()
	as.wait(t, "session", "anna-sess", 5*time.Second)

	// ticket streams share the same per-token stream limit & oldest eviction as header streams
	open := []*sseConn{as}
	for i := 1; i < eventPerWho; i++ {
		sc, code := openEvents(t, base, admin, nil)
		if code != 200 {
			t.Fatalf("header stream %d = %d", i+1, code)
		}
		sc.wait(t, "hello", "", 5*time.Second)
		open = append(open, sc)
	}
	tk5, code, _ := mintEventTicket(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("fifth ticket = %d", code)
	}
	fifth, code := openEventsWithTicket(t, base, tk5)
	if code != 200 {
		t.Fatalf("fifth stream via ticket = %d", code)
	}
	fifth.wait(t, "hello", "", 5*time.Second)
	ended := time.After(3 * time.Second)
	for gone := false; !gone; {
		select {
		case _, ok := <-open[0].ch:
			gone = !ok
		case <-ended:
			t.Fatal("oldest stream was not evicted by a ticket stream for the same token")
		}
	}
}
