package world

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const nightPath = apiPrefix + "/night-queue"

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// nightAPI is a service with an admin, a room user and the admin's phone.
func nightAPI(t *testing.T) (e *env, admin, user, phone string) {
	t.Helper()
	e = newEnv(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	if _, user, err = e.store.AddUser("room-a", "room-a"); err != nil {
		t.Fatal(err)
	}
	if _, phone, err = e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"}); err != nil {
		t.Fatal(err)
	}
	return e, admin, user, phone
}

// nightPost writes once, past the one-write-a-second limit.
func nightPost(t *testing.T, e *env, token, path, body string) (int, map[string]any, string) {
	t.Helper()
	nextWrite(e)
	return e.do(t, "POST", nightPath+path, token, body)
}

func nightTasks(t *testing.T, e *env) []NightTask {
	t.Helper()
	q, err := e.svc.night.read()
	if err != nil {
		t.Fatal(err)
	}
	return q.Tasks
}

func addNight(t *testing.T, e *env, admin, title, bug string) string {
	t.Helper()
	code, got, raw := nightPost(t, e, admin, "", `{"title":`+jsonString(title)+`,"bug":`+jsonString(bug)+`}`)
	if code != 200 {
		t.Fatalf("add = %d %s", code, raw)
	}
	task, _ := details(got)["task"].(map[string]any)
	id, _ := task["id"].(string)
	return id
}

func TestNightQueueAdminAddsApprovesAndCancels(t *testing.T) {
	e, admin, _, _ := nightAPI(t)
	id := addNight(t, e, admin, "login loops", "steps:\n\topen /login")
	if id != "nq-0001" {
		t.Fatalf("id = %q", id)
	}
	if got := nightTasks(t, e); len(got) != 1 || got[0].Status != "pending" || got[0].Title != "login loops" || got[0].Bug != "steps:\n\topen /login" || got[0].CreatedAt == nil {
		t.Fatalf("tasks = %+v", got)
	}
	if code, _, raw := nightPost(t, e, admin, "/nq-0001/approve", ""); code != 200 {
		t.Fatalf("approve = %d %s", code, raw)
	}
	if got := nightTasks(t, e)[0]; got.Status != "approved" || got.ApprovedAt == nil {
		t.Fatalf("approved = %+v", got)
	}
	if code, _, _ := nightPost(t, e, admin, "/nq-0001/approve", ""); code != 409 {
		t.Fatalf("approving twice = %d", code)
	}
	if code, _, raw := nightPost(t, e, admin, "/nq-0001/cancel", ""); code != 200 {
		t.Fatalf("cancel = %d %s", code, raw)
	}
	if got := nightTasks(t, e)[0]; got.Status != "cancelled" || got.EndedAt == nil {
		t.Fatalf("cancelled = %+v", got)
	}
	code, got, raw := e.do(t, "GET", nightPath, admin, "")
	if d := details(got); code != 200 || d["enabled"] != false || d["sessionId"] != "" || len(d["tasks"].([]any)) != 1 {
		t.Fatalf("get = %d %s", code, raw)
	}
	if code, _, _ := nightPost(t, e, admin, "/nq-0099/cancel", ""); code != 404 {
		t.Fatalf("cancel of nothing = %d", code)
	}
	info, err := os.Stat(filepath.Join(e.store.dir, "night-queue.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file = %v %v", info, err)
	}
	audit := auditText(t, e)
	for _, rpc := range []string{"aiagent.nightQueueAdd", "aiagent.nightQueueApprove", "aiagent.nightQueueCancel"} {
		if !strings.Contains(audit, rpc) {
			t.Errorf("audit lacks %s", rpc)
		}
	}
	if strings.Contains(audit, "login loops") || strings.Contains(audit, "/login") {
		t.Errorf("audit carries the task text:\n%s", audit)
	}
}

func TestNightQueueIsTheAdminsOwnOnTheWeb(t *testing.T) {
	routes := [][3]string{
		{"GET", "", ""},
		{"POST", "", `{"title":"t","bug":"b"}`},
		{"POST", "/nq-0001/approve", ""},
		{"POST", "/nq-0001/cancel", ""},
		{"POST", "/settings", `{"enabled":true,"sessionId":"` + outboxSession + `"}`},
	}
	e, admin, user, phone := nightAPI(t)
	addNight(t, e, admin, "t", "b")
	for name, token := range map[string]string{"user": user, "admin phone": phone} {
		for _, r := range routes {
			nextWrite(e)
			if code, _, raw := e.do(t, r[0], nightPath+r[1], token, r[2]); code != 403 {
				t.Errorf("%s %s %q = %d %s", name, r[0], r[1], code, raw)
			}
		}
	}
	if got := nightTasks(t, e); len(got) != 1 || got[0].Status != "pending" {
		t.Fatalf("tasks = %+v", got)
	}
	if q, _ := e.svc.night.read(); q.Enabled {
		t.Fatal("turned on by someone else")
	}
}

func TestNightQueueRefusesBadInput(t *testing.T) {
	e, admin, _, _ := nightAPI(t)
	for name, c := range map[string][2]string{
		"no title":         {"", "b"},
		"blank bug":        {"t", "  \n "},
		"long title":       {strings.Repeat("ก", 121), "b"},
		"long bug":         {"t", strings.Repeat("ก", 4001)},
		"newline in title": {"a\nb", "b"},
		"escape in bug":    {"t", "a\x1b[31mb"},
		"nul in bug":       {"t", "a\x00b"},
		"cr alone in bug":  {"t", "a\rb"},
	} {
		if code, _, raw := nightPost(t, e, admin, "", `{"title":`+jsonString(c[0])+`,"bug":`+jsonString(c[1])+`}`); code != 400 {
			t.Errorf("%s = %d %s", name, code, raw)
		}
	}
	if got := nightTasks(t, e); len(got) != 0 {
		t.Fatalf("tasks = %+v", got)
	}
	// the limits themselves are allowed
	addNight(t, e, admin, strings.Repeat("ก", 120), strings.Repeat("ก", 4000))
}

func TestNightQueueHoldsFiftyUnfinishedTasks(t *testing.T) {
	e, admin, _, _ := nightAPI(t)
	for range 50 {
		addNight(t, e, admin, "t", "b")
	}
	if code, _, _ := nightPost(t, e, admin, "", `{"title":"t","bug":"b"}`); code != 409 {
		t.Fatalf("51st = %d", code)
	}
	nightPost(t, e, admin, "/nq-0001/cancel", "")
	if got := addNight(t, e, admin, "t", "b"); got != "nq-0051" {
		t.Fatalf("after a cancel = %q", got)
	}
}

func TestNightQueueSettings(t *testing.T) {
	e, admin, _, _ := nightAPI(t)
	for _, bad := range []string{
		`{"enabled":true,"sessionId":""}`,
		`{"enabled":true,"sessionId":"abc"}`,
		`{"enabled":false,"sessionId":"../x"}`,
	} {
		if code, _, raw := nightPost(t, e, admin, "/settings", bad); code != 400 {
			t.Errorf("%s = %d %s", bad, code, raw)
		}
	}
	if code, _, raw := nightPost(t, e, admin, "/settings", `{"enabled":true,"sessionId":"`+outboxSession+`"}`); code != 200 {
		t.Fatalf("on = %d %s", code, raw)
	}
	if q, _ := e.svc.night.read(); !q.Enabled || q.SessionID != outboxSession {
		t.Fatalf("queue = %+v", q)
	}
	if code, _, raw := nightPost(t, e, admin, "/settings", `{"enabled":false,"sessionId":""}`); code != 200 {
		t.Fatalf("off = %d %s", code, raw)
	}
}
