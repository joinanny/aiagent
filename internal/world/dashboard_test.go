package world

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// doAs is e.do with extra request headers (the client a request came from).
func (e *env) doAs(t *testing.T, method, path, token, body string, hdr map[string]string) (int, string) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(TokenHeader, token)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

type dashSession struct {
	SID      string         `json:"sid"`
	Name     string         `json:"name"`
	In       int64          `json:"in"`
	Out      int64          `json:"out"`
	Commands map[string]int `json:"commands"`
	Reviewed int            `json:"reviewed"`
	Subs     int            `json:"subAgents"`
	Children int            `json:"childSessions"`
}

type dashBody struct {
	Days     int `json:"days"`
	Totals   struct{ In, Out int64 }
	Active   int            `json:"sessionsActive"`
	Commands map[string]int `json:"commands"`
	Terminal *int           `json:"terminal"`
	Since    *string        `json:"commandsSince"`
	ByDay    []struct {
		Day     string `json:"day"`
		In, Out int64
	} `json:"byDay"`
	Reviews  map[string]int  `json:"reviews"`
	Sessions []dashSession   `json:"sessions"`
	Records  json.RawMessage `json:"records"`
}

func readDash(t *testing.T, e *env, token, query string) dashBody {
	t.Helper()
	code, raw := e.doAs(t, "GET", apiPrefix+"/dashboard"+query, token, "", nil)
	if code != 200 {
		t.Fatalf("GET /dashboard%s = %d %s", query, code, raw)
	}
	var env struct {
		Details dashBody `json:"details"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatal(err)
	}
	return env.Details
}

func dashRow(d dashBody, sid string) *dashSession {
	for i := range d.Sessions {
		if d.Sessions[i].SID == sid {
			return &d.Sessions[i]
		}
	}
	return nil
}

// Every command a person sends is counted once under the channel it came from:
// the web page says so in a header, a paired phone is the app (its platform
// from the app's header), and anything else is "api". The terminal is never
// guessed: the transcript cannot tell a typed prompt from one aiagent typed.
func TestDashboardCountsEachSendUnderItsChannel(t *testing.T) {
	e := countsEnv(t)
	admin, _ := e.store.Enable("test")
	_, phone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "Phone"})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	send := func(tok string, hdr map[string]string) {
		t.Helper()
		n++
		e.svc.lastWrite = time.Time{}
		msg := fmt.Sprintf(`{"message":"ต่อเลย %d"}`, n)
		if code, raw := e.doAs(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/message", tok, msg, hdr); code != 200 {
			t.Fatalf("send = %d %s", code, raw)
		}
	}
	send(admin, map[string]string{"X-Aiagent-Client": "web"})
	send(admin, map[string]string{"X-Aiagent-Client": "web"})
	send(phone, map[string]string{"X-Aiagent-Client": "ios/1.26.0"})
	send(phone, map[string]string{"X-Aiagent-Client": "android/1.26.0"})
	send(phone, nil) // an app older than the header: platform unknown
	send(admin, nil) // a script with the admin token
	// a phone cannot claim to be the web, nor a script to be a phone
	send(phone, map[string]string{"X-Aiagent-Client": "web"})
	send(admin, map[string]string{"X-Aiagent-Client": "ios/9"})
	e.svc.commands().wait()

	d := readDash(t, e, admin, "?days=1")
	want := map[string]int{"web": 2, "ios": 1, "android": 1, "app": 2, "api": 2}
	for k, v := range want {
		if d.Commands[k] != v {
			t.Errorf("commands[%s] = %d, want %d (all %v)", k, d.Commands[k], v, d.Commands)
		}
	}
	if d.Terminal != nil {
		t.Errorf("terminal turns are not measured; want null, got %d", *d.Terminal)
	}
	if d.Since == nil {
		t.Error("commandsSince must name when counting started")
	}
	r := dashRow(d, outboxSession)
	if r == nil || r.Commands["web"] != 2 || r.Commands["ios"] != 1 {
		t.Fatalf("session row = %+v", r)
	}
	if d.Active != 1 {
		t.Errorf("sessionsActive = %d, want 1", d.Active)
	}

	b, _ := os.ReadFile(commandLedgerPath(e.store.dir))
	if strings.Contains(string(b), "ต่อเลย") {
		t.Error("the command ledger must never hold a message's text")
	}
}

// Tokens come from the usage ledger; a sub-agent's tokens are added to the
// session that launched it, so they are counted once and the sub-agent is not
// a row of its own.
func TestDashboardFoldsSubAgentTokensIntoTheirSession(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	fixedUsageClock(t, now)
	at := now.Add(-time.Hour).Format(time.RFC3339)
	old := now.AddDate(0, 0, -10).Format(time.RFC3339)
	writeUsageLedger(t, e.store.dir,
		usageRecord{T: at, SID: "p1", Prov: "anthropic", Name: "builder", In: 100, Out: 10},
		usageRecord{T: at, SID: "p1/agent-a", Parent: "p1", Prov: "anthropic", Name: "builder", In: 30, Out: 3},
		usageRecord{T: at, SID: "p1/agent-a", Parent: "p1", Prov: "anthropic", Name: "builder", In: 10, Out: 1},
		usageRecord{T: at, SID: "p1/agent-b", Parent: "p1", Prov: "anthropic", Name: "builder", In: 10, Out: 1},
		usageRecord{T: at, SID: "p2", Prov: "openai", Name: "codex", In: 7, Out: 3},
		usageRecord{T: old, SID: "p3", Prov: "openai", Name: "old", In: 999, Out: 999},
	)
	d := readDash(t, e, admin, "?days=7")
	if d.Totals.In != 157 || d.Totals.Out != 18 {
		t.Errorf("totals = %+v, want in 157 out 18", d.Totals)
	}
	if len(d.Sessions) != 2 || d.Sessions[0].SID != "p1" {
		t.Fatalf("sessions = %+v, want p1 then p2", d.Sessions)
	}
	if d.Sessions[0].In != 150 || d.Sessions[0].Out != 15 {
		t.Errorf("p1 = %+v, want its sub-agent folded in (150/15)", d.Sessions[0])
	}
	// owner, 2026-12-06: the parent's row says how many sub-agents it ran
	if d.Sessions[0].Subs != 2 || d.Sessions[1].Subs != 0 {
		t.Errorf("sub-agents p1 %d p2 %d, want 2 and 0", d.Sessions[0].Subs, d.Sessions[1].Subs)
	}
	if d.Active != 2 {
		t.Errorf("sessionsActive = %d, want 2: a sub-agent is not a session", d.Active)
	}
	if len(d.ByDay) != 7 {
		t.Errorf("byDay = %d rows, want 7", len(d.ByDay))
	}
	if d.Days != 7 {
		t.Errorf("days = %d", d.Days)
	}
	// only 1, 7 and 30 are ranges; anything else is 7
	if d := readDash(t, e, admin, "?days=12"); d.Days != 7 {
		t.Errorf("days=12 answered %d, want 7", d.Days)
	}
}

// A user token sees its own room only, with no task records; the admin sees
// every room and the records.
func TestDashboardUserSeesOnlyItsOwnSessions(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, user, err := e.store.AddUser("ทีมหนึ่ง", "alice")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	fixedUsageClock(t, now)
	at := now.Add(-time.Hour).Format(time.RFC3339)
	writeUsageLedger(t, e.store.dir,
		usageRecord{T: at, SID: "mine", Owner: "alice", Room: "alice", In: 10, Out: 1},
		usageRecord{T: at, SID: "theirs", Owner: "bob", Room: "bob", In: 20, Out: 2},
	)
	e.now = now
	if _, err := FileReview(e.home, "theirs", "", "theirs", "claudeCode", "", nil, []byte("<p>x</p>"), now); err != nil {
		t.Fatal(err)
	}
	u := readDash(t, e, user, "?days=1")
	if u.Reviews["open"] != 0 {
		t.Errorf("a user counts a review of another room's session: %v", u.Reviews)
	}
	if len(u.Sessions) != 1 || u.Sessions[0].SID != "mine" || u.Totals.In != 10 {
		t.Errorf("user dashboard = %+v, want only its own session", u)
	}
	if len(u.Records) != 0 && string(u.Records) != "null" {
		t.Errorf("a user must not get task records: %s", u.Records)
	}
	a := readDash(t, e, admin, "?days=1")
	if len(a.Sessions) != 2 || a.Totals.In != 30 {
		t.Errorf("admin dashboard = %+v, want both rooms", a)
	}
	if len(a.Records) == 0 || string(a.Records) == "null" {
		t.Error("the admin's dashboard carries the task records")
	}
}

// Reviews decided in the range count as checked (approved or asked to revise);
// open ones wait. A session's row counts its own decided reviews.
func TestDashboardCountsReviews(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	now := e.now
	fixedUsageClock(t, now)
	mk := func(sid, title string) string {
		t.Helper()
		r, err := FileReview(e.home, title, "", sid, "claudeCode", "", nil, []byte("<p>x</p>"), now)
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	a := mk("s1", "one")
	b := mk("s1", "two")
	mk("s2", "three")
	for id, dec := range map[string]string{a: "approve", b: "revise"} {
		if _, _, err := e.col.DecideReview(t.Context(), id, dec, "fix it", nil, nil); err != nil {
			t.Fatalf("decide %s: %v", id, err)
		}
	}
	d := readDash(t, e, admin, "?days=1")
	if d.Reviews["approved"] != 1 || d.Reviews["revise"] != 1 || d.Reviews["open"] != 1 {
		t.Errorf("reviews = %v, want approved 1 revise 1 open 1", d.Reviews)
	}
	if r := dashRow(d, "s1"); r == nil || r.Reviewed != 2 {
		t.Errorf("s1 row = %+v, want reviewed 2", r)
	}
}

// A phone of a user may read its own dashboard; the route is open to users.
func TestDashboardRouteIsOpenToUsersAndPhones(t *testing.T) {
	e := newEnv(t)
	e.store.Enable("test")
	u, _, _ := e.store.AddUser("anna", "")
	_, userPhone, err := e.store.AddDevice(Identity{Role: RoleUser, Name: u.Name, OSUser: u.OSUser, UserID: u.ID}, DeviceInfo{Name: "AnnaPhone"})
	if err != nil {
		t.Fatal(err)
	}
	if code, raw := e.doAs(t, "GET", apiPrefix+"/dashboard", userPhone, "", nil); code != 200 {
		t.Fatalf("user phone GET /dashboard = %d %s", code, raw)
	}
}

// A send the main service forwarded to a room is counted by the main service,
// which knows the client; the room does not count it a second time.
func TestForwardedSendIsCountedOnceByTheMainService(t *testing.T) {
	e := countsEnv(t)
	admin, _ := e.store.Enable("test")
	hdr := map[string]string{forwardedHeader: "1", ClientHeader: "web"}
	if code, raw := e.doAs(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/message", admin, `{"message":"จากห้อง"}`, hdr); code != 200 {
		t.Fatalf("send = %d %s", code, raw)
	}
	e.svc.commands().wait()
	if recs := e.svc.commands().read(); len(recs) != 0 {
		t.Errorf("a forwarded send was counted in the room: %+v", recs)
	}

	for _, c := range []struct {
		path, answer, want string
	}{
		{"/sessions/abc-1/message", "", "abc-1"},
		{"/messages", `{"ok":true,"details":{"sessionId":"s-9"}}`, "s-9"},
		{"/messages", `{"ok":true,"details":{"sessionId":"../x"}}`, ""},
		{"/sessions/abc-1/stop", "", ""},
	} {
		if got := forwardedSend(c.path, []byte(c.answer)); got != c.want {
			t.Errorf("forwardedSend(%q, %q) = %q, want %q", c.path, c.answer, got, c.want)
		}
	}
}
