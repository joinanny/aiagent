package world

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

const actionReview = "r20261222-100000-0000000a"

// actionRoom is a room's instance as far as reviews go: it lists what it
// holds and answers a decision with status.
type actionRoom struct {
	reviews   []Review
	status    int
	decisions int
	bundle    []byte
	// messages are the bodies posted to its sessions; refuse, when set, is
	// the code it answers them with
	messages []string
	refuse   string
}

func roomReview(id, branch string) Review {
	return Review{ID: id, Title: "page", Status: "open", SessionID: "s1", CreatedAt: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC),
		Code: &ReviewCode{Repo: "/home/room-a/work/aiagent", Branch: branch, Commit: actionCommit, Base: strings.Repeat("a", 40)}}
}

func (r *actionRoom) serve(t *testing.T, o *OSUsers, name string) {
	t.Helper()
	instance(t, o, name, func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(q.URL.Path, "/admin-actions/bundle") {
			_, _ = w.Write(r.bundle)
			return
		}
		if strings.HasSuffix(q.URL.Path, "/message") {
			b, _ := io.ReadAll(q.Body)
			if r.refuse != "" {
				w.WriteHeader(500)
				_, _ = w.Write([]byte(`{"code":"` + r.refuse + `"}`))
				return
			}
			r.messages = append(r.messages, q.URL.Path+" "+string(b))
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{}}`))
			return
		}
		if q.Method == "GET" {
			_ = json.NewEncoder(w).Encode(okEnv(map[string]any{"reviews": r.reviews}))
			return
		}
		r.decisions++
		w.WriteHeader(r.status)
		_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"reviewId":"x","reply":"ok","via":""}}`))
	})
}

func actionEnv(t *testing.T) (e *env, admin, user string, room *actionRoom, o *OSUsers) {
	t.Helper()
	e, _, o = osUserEnv(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	if _, user, err = e.store.AddUser("room-a", "room-a"); err != nil {
		t.Fatal(err)
	}
	writeMergeRepos(t, e.store.dir, testMergeRepos)
	room = &actionRoom{reviews: []Review{roomReview(actionReview, "feat/x")}, status: 200}
	room.serve(t, o, "room-a")
	return e, admin, user, room, o
}

// decide posts a decision and returns the status and details.adminAction.
func decide(t *testing.T, e *env, token, as, review, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("POST", apiPrefix+"/reviews/"+review+"/decision", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(TokenHeader, token)
	if as != "" {
		req.Header.Set(AsHeader, as)
	}
	resp, err := e.app.Test(req, fiber.TestConfig{Timeout: testRequestTimeout, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Details struct {
			Reply       string         `json:"reply"`
			AdminAction map[string]any `json:"adminAction"`
		} `json:"details"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&env)
	if resp.StatusCode == 200 && env.Details.Reply != "ok" {
		t.Fatalf("the room's answer was lost: %+v", env)
	}
	return resp.StatusCode, env.Details.AdminAction
}

func actions(t *testing.T, e *env) []AdminAction {
	t.Helper()
	list, err := e.svc.actions.list()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

var passBody = `{"decision":"approve","send":true,"expectCommit":"` + actionCommit + `"}`

func TestAdminPassMakesAPendingMergeRequest(t *testing.T) {
	e, admin, _, room, _ := actionEnv(t)
	code, got := decide(t, e, admin, "", actionReview, passBody)
	list := actions(t, e)
	if code != 200 || len(list) != 1 || got["id"] != list[0].ID {
		t.Fatalf("decide = %d %v, list %+v", code, got, list)
	}
	a := list[0]
	if a.Room != "room-a" || a.ReviewID != actionReview || a.SessionID != "s1" || a.Branch != "feat/x" || a.Commit != actionCommit ||
		a.Project != "team/aiagent" || a.Target != "develop" || a.Status != "pending" || room.decisions != 1 {
		t.Fatalf("record = %+v", a)
	}
}

func TestEveryKindOfAdminAndWayOfPassingMakesTheRequest(t *testing.T) {
	items := `{"items":[{"title":"one","verdict":"approve"},{"title":"two","verdict":"approve"}],"expectCommit":"` + actionCommit + `"}`
	t.Run("sections, viewing the room", func(t *testing.T) {
		e, admin, _, _, _ := actionEnv(t)
		if code, got := decide(t, e, admin, "room-a", actionReview, items); code != 200 || got["id"] == nil || len(actions(t, e)) != 1 {
			t.Fatalf("%d %v", code, got)
		}
	})
	t.Run("admin phone", func(t *testing.T) {
		e, _, _, _, _ := actionEnv(t)
		_, phone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
		if err != nil {
			t.Fatal(err)
		}
		if code, got := decide(t, e, phone, "", actionReview, passBody); code != 200 || got["id"] == nil {
			t.Fatalf("%d %v", code, got)
		}
	})
	t.Run("admin-duty account", func(t *testing.T) {
		e, root, boss, _, _, _ := roomAdminEnv(t)
		writeMergeRepos(t, e.store.dir, testMergeRepos)
		o := e.svc.OSUsers
		(&actionRoom{status: 200}).serve(t, o, "boss")
		(&actionRoom{status: 200, reviews: []Review{roomReview(actionReview, "feat/x")}}).serve(t, o, "vibe")
		_ = root
		if code, got := decide(t, e, boss, "", actionReview, passBody); code != 200 || got["id"] == nil {
			t.Fatalf("%d %v", code, got)
		}
	})
}

// Nothing but the admin's own pass of an open page makes a request.
func TestNoRequestWithoutTheAdminsPass(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*actionRoom)
		body   string
		want   int
		reason bool // the pass stands and the page is told why there is no request
	}{
		// the room's files claim it was approved already: copying the reply of
		// an answered page changes nothing and must not make one
		"page already claims approved": {change: func(r *actionRoom) { r.reviews[0].Status = "approved" }, body: passBody, want: 200, reason: true},
		"resend":                       {body: `{"decision":"approve","send":true,"resend":true,"expectCommit":"` + actionCommit + `"}`, want: 200},
		"sent back":                    {body: `{"decision":"revise","note":"no","expectCommit":"` + actionCommit + `"}`, want: 200},
		"one section sent back":        {body: `{"decision":"approve","items":[{"title":"a","verdict":"approve"},{"title":"b","verdict":"revise","note":"no"}],"expectCommit":"` + actionCommit + `"}`, want: 200},
		"another commit on screen":     {body: `{"decision":"approve","expectCommit":"` + strings.Repeat("b", 40) + `"}`, want: 200, reason: true},
		"no commit on screen":          {body: `{"decision":"approve"}`, want: 200, reason: true},
		"repo not allowed":             {change: func(r *actionRoom) { r.reviews[0].Code.Repo = "/home/room-a/work/other" }, body: passBody, want: 200, reason: true},
		"branch not allowed":           {change: func(r *actionRoom) { r.reviews[0].Code.Branch = "main" }, body: passBody, want: 200, reason: true},
		"no code on the page":          {change: func(r *actionRoom) { r.reviews[0].Code = nil }, body: passBody, want: 200, reason: true},
		"the room refuses":             {change: func(r *actionRoom) { r.status = 409 }, body: passBody, want: 409},
	} {
		t.Run(name, func(t *testing.T) {
			e, admin, _, room, _ := actionEnv(t)
			if c.change != nil {
				c.change(room)
			}
			code, got := decide(t, e, admin, "", actionReview, c.body)
			if code != c.want {
				t.Fatalf("decide = %d, want %d", code, c.want)
			}
			if reason, _ := got["reason"].(string); (reason != "") != c.reason || got["id"] != nil {
				t.Fatalf("adminAction = %v", got)
			}
			if list := actions(t, e); len(list) != 0 {
				t.Fatalf("made %+v", list)
			}
		})
	}
}

func TestARoomsOwnPagesMakeNoRequest(t *testing.T) {
	e, admin, user, room, _ := actionEnv(t)
	room.reviews[0].Status = "approved"
	for _, path := range []string{"/reviews", "/snapshot"} {
		e.do(t, "GET", apiPrefix+path, admin, "")
	}
	_ = user
	if list := actions(t, e); len(list) != 0 {
		t.Fatalf("made %+v", list)
	}
}

// The room's user passes their own work: that asks the admin for the merge and
// gives nothing more. Approving stays with the admin.
func TestARoomUsersPassAsksTheAdmin(t *testing.T) {
	e, admin, user, room, _ := actionEnv(t)
	code, got := decide(t, e, user, "", actionReview, passBody)
	list := actions(t, e)
	if code != 200 || room.decisions != 1 || len(list) != 1 || got["id"] != list[0].ID {
		t.Fatalf("user decide = %d %v, list %+v", code, got, list)
	}
	a := list[0]
	if a.Status != "pending" || a.PassedBy != "room" || a.Room != "room-a" || a.Commit != actionCommit {
		t.Fatalf("record = %+v", a)
	}
	nextWrite(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/admin-actions/"+a.ID+"/approve", user, `{"commit":"`+actionCommit+`"}`); code != 403 {
		t.Fatalf("the room approved its own merge: %d", code)
	}
	nextWrite(e)
	if code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions/"+a.ID+"/approve", admin, `{"commit":"`+actionCommit+`"}`); code != 200 {
		t.Fatalf("admin approve = %d %s", code, raw)
	}
}

func TestAUserAsksOnlyForTheirOwnRoomsPage(t *testing.T) {
	e, _, user, room, _ := actionEnv(t)
	room.reviews[0].Status = "approved"
	_, other, err := e.store.AddUser("room-b", "room-b")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"reviewId":"` + actionReview + `","commit":"` + actionCommit + `"}`
	nextWrite(e)
	if code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions", other, body); code == 200 || len(actions(t, e)) != 0 {
		t.Fatalf("another room's user = %d %s", code, raw)
	}
	nextWrite(e)
	if code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions", user, body); code != 200 || len(actions(t, e)) != 1 {
		t.Fatalf("own page = %d %s", code, raw)
	}
}

// A review id two rooms list belongs to neither.
func TestAReviewTwoRoomsClaimMakesNoRequest(t *testing.T) {
	e, admin, _, _, o := actionEnv(t)
	if _, _, err := e.store.AddUser("room-b", "room-b"); err != nil {
		t.Fatal(err)
	}
	(&actionRoom{status: 200, reviews: []Review{roomReview(actionReview, "feat/x")}}).serve(t, o, "room-b")
	if code, got := decide(t, e, admin, "room-a", actionReview, passBody); code != 200 || got["id"] != nil {
		t.Fatalf("%d %v", code, got)
	}
	if list := actions(t, e); len(list) != 0 {
		t.Fatalf("made %+v", list)
	}
}

func TestASecondPassOfTheBranchSupersedes(t *testing.T) {
	e, admin, _, room, _ := actionEnv(t)
	const second = "r20261222-110000-0000000b"
	room.reviews = append(room.reviews, roomReview(second, "feat/x"))
	_, first := decide(t, e, admin, "", actionReview, passBody)
	_, next := decide(t, e, admin, "", second, passBody)
	got := map[string]string{}
	for _, a := range actions(t, e) {
		got[a.ID] = a.Status
	}
	if len(got) != 2 || got[first["id"].(string)] != "superseded" || got[next["id"].(string)] != "pending" {
		t.Fatalf("%v", got)
	}
}

// ---------- endpoints ----------

// pendingActions is a service with one waiting request of room-a and one of
// room-b.
func pendingActions(t *testing.T) (e *env, admin, userA string, a, b AdminAction) {
	t.Helper()
	e, admin, userA, _, _ = actionEnv(t)
	if _, _, err := e.store.AddUser("room-b", "room-b"); err != nil {
		t.Fatal(err)
	}
	a = mustAdd(t, e.svc.actions, actionRequest("room-a", 1, "feat/a"))
	b = mustAdd(t, e.svc.actions, actionRequest("room-b", 2, "feat/b"))
	return e, admin, userA, a, b
}

func listedActions(t *testing.T, e *env, token string) (int, []AdminAction) {
	t.Helper()
	code, _, raw := e.do(t, "GET", apiPrefix+"/admin-actions", token, "")
	var env struct {
		Details struct {
			Actions []AdminAction `json:"actions"`
		} `json:"details"`
	}
	_ = json.Unmarshal([]byte(raw), &env)
	return code, env.Details.Actions
}

func TestAdminActionListIsScopedToTheRoom(t *testing.T) {
	e, admin, userA, a, b := pendingActions(t)
	if _, err := e.svc.actions.approve(a.ID, actionCommit, "aiagent-token@10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	code, list := listedActions(t, e, admin)
	if code != 200 || len(list) != 2 || list[0].ID != b.ID || list[1].DecidedBy == "" {
		t.Fatalf("admin = %d %+v", code, list)
	}
	code, list = listedActions(t, e, userA)
	if code != 200 || len(list) != 1 || list[0].ID != a.ID || list[0].Status != "approved" || list[0].DecidedBy != "" {
		t.Fatalf("user = %d %+v", code, list)
	}
}

func TestOnlyTheAdminAnswersAnAdminAction(t *testing.T) {
	e, _, userA, a, _ := pendingActions(t)
	who, _ := e.store.Identify(userA)
	_, userPhone, err := e.store.AddDevice(who, DeviceInfo{Name: "UserPhone"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{userA, userPhone} {
		for tail, body := range map[string]string{"approve": `{"commit":"` + actionCommit + `"}`, "reject": `{"reason":"no"}`, "retry": `{}`} {
			if code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions/"+a.ID+"/"+tail, tok, body); code != 403 || !strings.Contains(raw, "AIAGENT_ADMIN_ONLY") {
				t.Errorf("user %s = %d %s", tail, code, raw)
			}
		}
	}
	if code, list := listedActions(t, e, userPhone); code != 200 || len(list) != 1 {
		t.Errorf("user phone list = %d %+v", code, list)
	}
	if got := statusOf(t, e.svc.actions, a.ID); got != "pending" {
		t.Fatalf("status = %s", got)
	}
}

func TestAdminApprovesRejectsAndRetries(t *testing.T) {
	e, admin, _, a, b := pendingActions(t)
	post := func(token, id, tail, body string) (int, string) {
		t.Helper()
		next(e)
		code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions/"+id+"/"+tail, token, body)
		return code, raw
	}
	approve := `{"commit":"` + actionCommit + `"}`
	if code, raw := post(admin, a.ID, "approve", `{"commit":"`+strings.Repeat("b", 40)+`"}`); code != 409 {
		t.Fatalf("other commit = %d %s", code, raw)
	}
	if code, raw := post(admin, a.ID, "approve", `{}`); code != 409 {
		t.Fatalf("no commit = %d %s", code, raw)
	}
	if code, raw := post(admin, a.ID, "approve", approve); code != 200 || !strings.Contains(raw, `"approved"`) {
		t.Fatalf("approve = %d %s", code, raw)
	}
	if code, raw := post(admin, a.ID, "approve", approve); code != 409 {
		t.Fatalf("second approve = %d %s", code, raw)
	}
	if code, raw := post(admin, a.ID, "retry", `{}`); code != 200 {
		t.Fatalf("retry = %d %s", code, raw)
	}
	if code, raw := post(admin, b.ID, "reject", `{}`); code != 400 {
		t.Fatalf("reject without reason = %d %s", code, raw)
	}
	if code, raw := post(admin, b.ID, "reject", `{"reason":"not yet"}`); code != 200 || !strings.Contains(raw, `"rejected"`) {
		t.Fatalf("reject = %d %s", code, raw)
	}
	if code, raw := post(admin, "aa20261222-100000-deadbeef", "approve", approve); code != 404 {
		t.Fatalf("unknown = %d %s", code, raw)
	}
	log, _ := os.ReadFile(e.auditFP)
	for _, rpc := range []string{"aiagent.adminActionApprove", "aiagent.adminActionReject", "aiagent.adminActionRetry"} {
		if !strings.Contains(string(log), rpc) {
			t.Errorf("audit has no %s", rpc)
		}
	}
}

func TestAdminPhoneAndAdminDutyApprove(t *testing.T) {
	e, _, _, a, b := pendingActions(t)
	_, phone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
	if err != nil {
		t.Fatal(err)
	}
	if code, list := listedActions(t, e, phone); code != 200 || len(list) != 2 {
		t.Fatalf("phone list = %d %+v", code, list)
	}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions/"+a.ID+"/approve", phone, `{"commit":"`+actionCommit+`"}`); code != 200 {
		t.Fatalf("phone approve = %d %s", code, raw)
	}
	next(e)
	if code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions/"+a.ID+"/retry", phone, `{}`); code != 200 {
		t.Fatalf("phone retry = %d %s", code, raw)
	}
	next(e)
	if code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions/"+b.ID+"/reject", phone, `{"reason":"no"}`); code != 200 {
		t.Fatalf("phone reject = %d %s", code, raw)
	}

	// an admin-duty account is answered by the main service, not by its room
	d, _, boss, _, _, _ := roomAdminEnv(t)
	writeMergeRepos(t, d.store.dir, testMergeRepos)
	c := mustAdd(t, d.svc.actions, actionRequest("vibe", 3, "feat/c"))
	if code, list := listedActions(t, d, boss); code != 200 || len(list) != 1 {
		t.Fatalf("boss list = %d %+v", code, list)
	}
	next(d)
	if code, _, raw := d.do(t, "POST", apiPrefix+"/admin-actions/"+c.ID+"/approve", boss, `{"commit":"`+actionCommit+`"}`); code != 200 {
		t.Fatalf("boss approve = %d %s", code, raw)
	}
}

// A page passed before requests existed, or whose request could not be made
// then, gets one when the admin asks for it (owner, 2026-12-23).
func TestTheAdminAsksForTheMergeOfAPassedPage(t *testing.T) {
	ask := func(e *env, token, body string) (int, string) {
		nextWrite(e)
		code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions", token, body)
		return code, raw
	}
	good := `{"reviewId":"` + actionReview + `","commit":"` + actionCommit + `"}`
	e, admin, user, room, _ := actionEnv(t)
	if code, raw := ask(e, admin, good); code == 200 || len(actions(t, e)) != 0 {
		t.Fatalf("an open page: %d %s", code, raw)
	}
	room.reviews[0].Status = "approved"
	_ = user
	for name, body := range map[string]string{
		"other commit": `{"reviewId":"` + actionReview + `","commit":"` + strings.Repeat("9", 40) + `"}`,
		"no commit":    `{"reviewId":"` + actionReview + `"}`,
		"no page":      `{"reviewId":"r20261222-120000-ffffffff","commit":"` + actionCommit + `"}`,
	} {
		if code, raw := ask(e, admin, body); code == 200 || len(actions(t, e)) != 0 {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
	for _, st := range []string{"revise", "superseded"} {
		room.reviews[0].Status = st
		if code, raw := ask(e, admin, good); code == 200 || len(actions(t, e)) != 0 {
			t.Errorf("%s: %d %s", st, code, raw)
		}
	}
	room.reviews[0].Status = "approved"
	_, phone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
	if err != nil {
		t.Fatal(err)
	}
	if code, raw := ask(e, phone, good); code != 200 {
		t.Fatalf("ask: %d %s", code, raw)
	}
	if list := actions(t, e); len(list) != 1 || list[0].Status != "pending" || list[0].Commit != actionCommit {
		t.Fatalf("records = %+v", list)
	}
	if code, _ := ask(e, admin, good); code != 409 || len(actions(t, e)) != 1 {
		t.Fatalf("asked twice = %d", code)
	}
}

func TestApprovalKeepsTheUATChoice(t *testing.T) {
	e, admin, _, a, b := pendingActions(t)
	for id, body := range map[string]string{a.ID: `{"commit":"` + actionCommit + `","uat":true}`, b.ID: `{"commit":"` + actionCommit + `"}`} {
		nextWrite(e)
		if code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions/"+id+"/approve", admin, body); code != 200 {
			t.Fatalf("approve = %d %s", code, raw)
		}
	}
	for _, r := range actions(t, e) {
		if r.Status != "approved" || r.DeployUAT != (r.ID == a.ID) {
			t.Fatalf("record = %+v", r)
		}
	}
}
