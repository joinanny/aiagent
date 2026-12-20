package world

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// createdLog records each POST /sessions a room's instance received, with
// the headers the main service set on it.
type createdLog struct {
	sync.Mutex
	got map[string][]http.Header
}

func (l *createdLog) of(room string) []http.Header {
	l.Lock()
	defer l.Unlock()
	return append([]http.Header(nil), l.got[room]...)
}

// rulesRooms serves boss's and vibe's instances; each answers a new session.
func rulesRooms(t *testing.T, e *env) *createdLog {
	t.Helper()
	log := &createdLog{got: map[string][]http.Header{}}
	for _, room := range []string{"boss", "vibe"} {
		instance(t, e.svc.OSUsers, room, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == "POST" && r.URL.Path == apiPrefix+"/sessions" {
				log.Lock()
				log.got[room] = append(log.got[room], r.Header.Clone())
				log.Unlock()
				_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessionId":"ws-x","provider":"claude"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessions":[],"workspaces":[{"name":"web"}]}}`))
		})
	}
	return log
}

func errCode(t *testing.T, body string) string {
	t.Helper()
	var m struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal([]byte(body), &m)
	return m.Code
}

// A room user opens a session in their own room: never another room, and
// the room is told who opened it. A user's own headers are not passed on.
func TestUserOpensSessionInOwnRoomWithCreator(t *testing.T) {
	e, _, _, vibe, _, _ := roomAdminEnv(t)
	log := rulesRooms(t, e)
	vibePhone := pairDevice(t, e, vibe)

	for _, tok := range []string{vibe, vibePhone} {
		next(e)
		code, body := e.doAs(t, "POST", apiPrefix+"/sessions", tok, `{"workspace":"web","provider":"claude"}`,
			map[string]string{AsHeader: "boss", creatorHeader: "admin:admin", maxSessionsHeader: "99"})
		if code != 200 {
			t.Fatalf("user new session = %d %s", code, body)
		}
	}
	if len(log.of("boss")) != 0 || len(log.of("vibe")) != 2 {
		t.Fatalf("sent to boss %d, vibe %d", len(log.of("boss")), len(log.of("vibe")))
	}
	h := log.of("vibe")[0]
	if h.Get(creatorHeader) != "user:vibe" || h.Get(maxSessionsHeader) != "" {
		t.Fatalf("creator %q max %q", h.Get(creatorHeader), h.Get(maxSessionsHeader))
	}
}

// Without rooms a user's session would run in the admin's own account.
func TestUserCannotOpenSessionWithoutRooms(t *testing.T) {
	e := newEnv(t)
	root, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.AllowSharedUsers = true
	_, m, _ := e.do(t, "POST", apiPrefix+"/tokens", root, `{"name":"vibe"}`)
	tok := m["details"].(map[string]any)["token"].(string)
	next(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions", tok, `{"provider":"claude"}`); code != 403 {
		t.Fatalf("shared-mode user new session = %d", code)
	}
}

// An admin-duty account and the root admin are named as such.
func TestCreatorOfAdmins(t *testing.T) {
	e, root, boss, _, _, _ := roomAdminEnv(t)
	log := rulesRooms(t, e)
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/sessions", boss, `{"provider":"claude"}`); code != 200 {
		t.Fatalf("boss = %d %s", code, body)
	}
	next(e)
	if code, body := e.doAs(t, "POST", apiPrefix+"/sessions", root, `{"provider":"claude"}`, map[string]string{AsHeader: "vibe"}); code != 200 {
		t.Fatalf("root as vibe = %d %s", code, body)
	}
	if got := log.of("boss")[0].Get(creatorHeader); got != "duty:boss" {
		t.Fatalf("boss creator %q", got)
	}
	if got := log.of("vibe")[0].Get(creatorHeader); got != "admin:admin" {
		t.Fatalf("root creator %q", got)
	}
}

func setRules(t *testing.T, e *env, tok, id, body string) (int, string) {
	t.Helper()
	next(e)
	code, _, b := e.do(t, "POST", apiPrefix+"/tokens/"+id+"/rules", tok, body)
	return code, b
}

// Each scope rule is enforced by the server before the room is reached.
func TestRulesScopeIsEnforcedOnNewSessions(t *testing.T) {
	e, root, _, vibe, _, vibeID := roomAdminEnv(t)
	log := rulesRooms(t, e)
	if code, b := setRules(t, e, root, vibeID, `{"allowNewSessions":true,"workspaces":["web"],"providers":["claude","gemini"],"models":["claude-sonnet-5"],"maxSessions":2,"text":"ทำงานเฉพาะ web"}`); code != 200 {
		t.Fatalf("set rules = %d %s", code, b)
	}
	cases := []struct {
		name, body, code string
	}{
		{"other workspace", `{"workspace":"api","provider":"claude","model":"claude-sonnet-5"}`, "AIAGENT_RULES_WORKSPACE"},
		{"no workspace", `{"provider":"claude","model":"claude-sonnet-5"}`, "AIAGENT_RULES_WORKSPACE"},
		{"codex", `{"workspace":"web","provider":"codex","model":"claude-sonnet-5"}`, "AIAGENT_RULES_PROVIDER"},
		{"other model", `{"workspace":"web","provider":"claude","model":"claude-opus-5"}`, "AIAGENT_RULES_MODEL"},
		{"no model", `{"workspace":"web","provider":"claude"}`, "AIAGENT_RULES_MODEL"},
	}
	for _, tc := range cases {
		next(e)
		code, _, body := e.do(t, "POST", apiPrefix+"/sessions", vibe, tc.body)
		if code != 403 || errCode(t, body) != tc.code {
			t.Fatalf("%s = %d %s", tc.name, code, body)
		}
	}
	if n := len(log.of("vibe")); n != 0 {
		t.Fatalf("a refused session reached the room %d times", n)
	}
	// agy is allowed as gemini; the limit travels with the request
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/sessions", vibe, `{"workspace":"web","provider":"agy","model":"claude-sonnet-5"}`); code != 200 {
		t.Fatalf("allowed = %d %s", code, body)
	}
	if got := log.of("vibe")[0].Get(maxSessionsHeader); got != "2" {
		t.Fatalf("max header %q", got)
	}
	// a model change of a running session is held to the same list
	if err := e.svc.saveRoomPolicy(RoomPolicy{Business: BusinessPolicy{Enabled: true, Claude: true, Codex: true}}); err != nil {
		t.Fatal(err)
	}
	if code, _, body := e.do(t, "POST", apiPrefix+"/codex/model", vibe, `{"model":"gpt-9"}`); code != 403 || errCode(t, body) != "AIAGENT_RULES_MODEL" {
		t.Fatalf("codex model = %d %s", code, body)
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/sessions/vibe-s/model", vibe, `{"model":"claude-opus-5"}`); code != 403 || errCode(t, body) != "AIAGENT_RULES_MODEL" {
		t.Fatalf("session model = %d %s", code, body)
	}
	// no new sessions at all
	setRules(t, e, root, vibeID, `{"allowNewSessions":false}`)
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/sessions", vibe, `{"workspace":"web","provider":"claude"}`); code != 403 || errCode(t, body) != "AIAGENT_RULES_NO_NEW_SESSIONS" {
		t.Fatalf("no new = %d %s", code, body)
	}
}

// Admins set rules (an admin-duty account too); a user cannot set their own,
// and nobody sets rules on the root admin's own token.
func TestWhoMaySetRules(t *testing.T) {
	e, root, boss, vibe, bossID, vibeID := roomAdminEnv(t)
	rulesRooms(t, e)
	if code, b := setRules(t, e, vibe, vibeID, `{"allowNewSessions":true}`); code != 403 {
		t.Fatalf("user sets own rules = %d %s", code, b)
	}
	if code, b := setRules(t, e, boss, vibeID, `{"allowNewSessions":true,"text":"x"}`); code != 200 {
		t.Fatalf("admin-duty sets rules = %d %s", code, b)
	}
	for _, tok := range []string{root, boss} {
		if code, _ := setRules(t, e, tok, "self", `{"text":"x"}`); code != 403 {
			t.Fatalf("rules on self = %d", code)
		}
	}
	if code, _ := setRules(t, e, root, "000000000000", `{}`); code != 404 {
		t.Fatalf("unknown token = %d", code)
	}
	if code, b := setRules(t, e, root, vibeID, `{"providers":["perl"]}`); code != 400 {
		t.Fatalf("bad provider = %d %s", code, b)
	}
	if code, b := setRules(t, e, root, vibeID, `{"text":"`+strings.Repeat("ก", maxRulesText+1)+`"}`); code != 400 {
		t.Fatalf("long text = %d %s", code, b)
	}
	// admins read anyone's; the user reads only their own, through /rules/mine
	code, m, _ := e.do(t, "GET", apiPrefix+"/tokens/"+vibeID+"/rules", root, "")
	if code != 200 || m["details"].(map[string]any)["rules"].(map[string]any)["text"] != "x" {
		t.Fatalf("get rules = %d %v", code, m)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/tokens/"+bossID+"/rules", vibe, ""); code != 403 {
		t.Fatalf("user reads another's rules = %d", code)
	}
	code, m, _ = e.do(t, "GET", apiPrefix+"/rules/mine", vibe, "")
	if code != 200 || m["details"].(map[string]any)["rules"].(map[string]any)["text"] != "x" {
		t.Fatalf("mine = %d %v", code, m)
	}
}

// The room's rules text is published for room-share.py, root-only; an
// empty one is removed.
func TestRulesTextIsPublishedForTheRoom(t *testing.T) {
	e, root, _, _, _, vibeID := roomAdminEnv(t)
	rulesRooms(t, e)
	setRules(t, e, root, vibeID, `{"allowNewSessions":true,"providers":["claude"],"text":"ห้าม push"}`)
	p := filepath.Join(filepath.Dir(e.svc.Duties.Path), "room-rules", "vibe.md")
	b, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(b), "ห้าม push") || !strings.Contains(string(b), "claude") {
		t.Fatalf("published %q %v", b, err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if fi, _ := os.Stat(filepath.Dir(p)); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", fi.Mode())
	}
	if r := e.svc.OSUsers.Runner.(*unitRunner); !strings.Contains(strings.Join(r.calls, "\n"), roomShareUnit) {
		t.Fatalf("room-share not started: %v", r.calls)
	}
	setRules(t, e, root, vibeID, `{"allowNewSessions":true}`)
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("default rules left a file: %v", err)
	}
}

// A user asks for a change; an admin approves (applying rules) or rejects
// with a note; the user sees the status. Users cannot decide.
func TestRuleChangeRequests(t *testing.T) {
	e, root, boss, vibe, _, vibeID := roomAdminEnv(t)
	rulesRooms(t, e)
	next(e)
	code, m, body := e.do(t, "POST", apiPrefix+"/rules/requests", vibe, `{"message":"ขอใช้ codex ด้วย"}`)
	if code != 200 {
		t.Fatalf("request = %d %s", code, body)
	}
	rid := m["details"].(map[string]any)["request"].(map[string]any)["id"].(string)
	next(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/rules/requests", vibe, `{"message":"  "}`); code != 400 {
		t.Fatalf("empty request = %d", code)
	}
	// the admin's list and its count in the snapshot
	if _, m, _ := e.do(t, "GET", apiPrefix+"/rules/requests", root, ""); len(m["details"].(map[string]any)["requests"].([]any)) != 1 {
		t.Fatalf("admin list %v", m)
	}
	if _, m, _ := e.do(t, "GET", apiPrefix+"/snapshot", root, ""); m["details"].(map[string]any)["ruleRequests"] != float64(1) {
		t.Fatalf("snapshot count %v", m["details"].(map[string]any)["ruleRequests"])
	}
	next(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/rules/requests/"+rid+"/approve", vibe, `{}`); code != 403 {
		t.Fatalf("user approves = %d", code)
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/rules/requests/"+rid+"/approve", boss, `{"note":"ok","rules":{"allowNewSessions":true,"providers":["claude","codex"]}}`); code != 200 {
		t.Fatalf("approve = %d %s", code, body)
	}
	next(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/rules/requests/"+rid+"/reject", root, `{"note":"no"}`); code != 409 {
		t.Fatalf("decided twice = %d", code)
	}
	_, m, _ = e.do(t, "GET", apiPrefix+"/rules/mine", vibe, "")
	d := m["details"].(map[string]any)
	if ps := d["rules"].(map[string]any)["providers"].([]any); len(ps) != 2 {
		t.Fatalf("approved rules not applied: %v", d)
	}
	rq := d["requests"].([]any)[0].(map[string]any)
	if rq["status"] != "approved" || rq["note"] != "ok" || rq["decidedBy"] != "boss" {
		t.Fatalf("request status %v", rq)
	}
	_ = vibeID
}
