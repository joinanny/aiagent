package world

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
}

func roomReview(id, branch string) Review {
	return Review{ID: id, Title: "page", Status: "open", SessionID: "s1", CreatedAt: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC),
		Code: &ReviewCode{Repo: "/home/room-a/work/aiagent", Branch: branch, Commit: actionCommit, Base: strings.Repeat("a", 40)}}
}

func (r *actionRoom) serve(t *testing.T, o *OSUsers, name string) {
	t.Helper()
	instance(t, o, name, func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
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
	writeMergeRepos(t, e.store.dir, `{"aiagent":{"project":"team/aiagent","target":"develop"}}`)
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
		writeMergeRepos(t, e.store.dir, `{"aiagent":{"project":"team/aiagent","target":"develop"}}`)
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

func TestARoomsOwnPagesAndUsersMakeNoRequest(t *testing.T) {
	e, admin, user, room, _ := actionEnv(t)
	room.reviews[0].Status = "approved"
	for _, path := range []string{"/reviews", "/snapshot"} {
		e.do(t, "GET", apiPrefix+path, admin, "")
	}
	room.reviews[0].Status = "open"
	if code, _ := decide(t, e, user, "", actionReview, passBody); code != 403 || room.decisions != 0 {
		t.Fatalf("user decide = %d, room got %d", code, room.decisions)
	}
	if list := actions(t, e); len(list) != 0 {
		t.Fatalf("made %+v", list)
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
