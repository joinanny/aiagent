package world

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const actionCommit = "0123456789abcdef0123456789abcdef01234567"

const testMergeRepos = `{"aiagent":{"project":"team/aiagent","target":"develop","rooms":["room-a","room-b","room-c","room-0","room-1","room-2","room-3","room-4","room-5","room-6","room-7","room-8","room-9","room-x","vibe"]}}`

func actionStore(t *testing.T) (*adminActionStore, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	writeMergeRepos(t, dir, testMergeRepos)
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	return &adminActionStore{dir: dir, now: func() time.Time { return now }}, &now
}

func writeMergeRepos(t *testing.T, dir, json string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, mergeReposFile), []byte(json), 0o600); err != nil {
		t.Fatal(err)
	}
}

func actionRequest(room string, n int, branch string) adminActionRequest {
	return adminActionRequest{Room: room, SessionID: "s1", ReviewID: fmt.Sprintf("r20261222-100000-%08x", n),
		Repo: "/home/" + room + "/work/aiagent", Branch: branch, Commit: actionCommit, Base: strings.Repeat("a", 40)}
}

func mustAdd(t *testing.T, st *adminActionStore, req adminActionRequest) AdminAction {
	t.Helper()
	a, err := st.add(req)
	if err != nil {
		t.Fatalf("add %+v: %v", req, err)
	}
	return a
}

func statusOf(t *testing.T, st *adminActionStore, id string) string {
	t.Helper()
	list, err := st.list()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.ID == id {
			return a.Status
		}
	}
	return ""
}

func apiStatus(err error) int {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func TestAdminActionIsStoredForItsAllowedRepo(t *testing.T) {
	st, _ := actionStore(t)
	a := mustAdd(t, st, actionRequest("room-a", 1, "feat/x"))
	if !adminActionIDRE.MatchString(a.ID) || a.Kind != "merge" || a.Status != "pending" || a.Project != "team/aiagent" || a.Target != "develop" || a.UAT != "na" || a.CreatedAt.IsZero() {
		t.Fatalf("record = %+v", a)
	}
	fi, err := os.Stat(filepath.Join(st.dir, adminActionsFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file = %v %v, want 0600", fi, err)
	}
	// another process on the same folder sees it
	other := &adminActionStore{dir: st.dir, now: st.now}
	if got := statusOf(t, other, a.ID); got != "pending" {
		t.Fatalf("other store = %q", got)
	}
}

func TestAdminActionRefusesWhatMayNotBeMerged(t *testing.T) {
	st, _ := actionStore(t)
	for name, change := range map[string]func(*adminActionRequest){
		"short commit":    func(r *adminActionRequest) { r.Commit = "0123456" },
		"upper commit":    func(r *adminActionRequest) { r.Commit = strings.ToUpper(actionCommit) },
		"main branch":     func(r *adminActionRequest) { r.Branch = "main" },
		"no branch":       func(r *adminActionRequest) { r.Branch = "" },
		"dots":            func(r *adminActionRequest) { r.Branch = "feat/a..b" },
		"spaces":          func(r *adminActionRequest) { r.Branch = "feat/a b" },
		"long branch":     func(r *adminActionRequest) { r.Branch = "feat/" + strings.Repeat("a", 76) },
		"repo not listed": func(r *adminActionRequest) { r.Repo = "/home/room-a/work/other" },
		"no repo":         func(r *adminActionRequest) { r.Repo = "" },
		"no room":         func(r *adminActionRequest) { r.Room = "" },
		"relative repo":   func(r *adminActionRequest) { r.Repo = "work/aiagent" },
		"huge repo path":  func(r *adminActionRequest) { r.Repo = "/" + strings.Repeat("a/", 600) + "aiagent" },
		"base not a sha":  func(r *adminActionRequest) { r.Base = "; do this instead" },
	} {
		req := actionRequest("room-a", 1, "feat/x")
		change(&req)
		if a, err := st.add(req); apiStatus(err) != 400 {
			t.Errorf("%s: added %+v, err %v", name, a, err)
		}
	}
	if list, _ := st.list(); len(list) != 0 {
		t.Fatalf("list = %+v", list)
	}
	// no allowlist, or one that is not readable JSON: nothing is allowed
	for _, cfg := range []string{"", "not json", `{"aiagent":{"project":"team/aiagent","target":"a b","rooms":["room-a"]}}`, `{"aiagent":{"project":"x y; rm","target":"main","rooms":["room-a"]}}`,
		`{"aiagent":{"project":"team/aiagent","target":"develop"}}`, `{"aiagent":{"project":"team/aiagent","target":"develop","rooms":[]}}`,
		`{"aiagent":{"project":"team/aiagent","target":"develop","rooms":["room-b"]}}`, `{"aiagent":{"project":"team/aiagent","target":"develop","rooms":"room-a"}}`} {
		writeMergeRepos(t, st.dir, cfg)
		if _, err := st.add(actionRequest("room-a", 1, "feat/x")); apiStatus(err) != 400 {
			t.Errorf("merge-repos %q: %v", cfg, err)
		}
	}
}

func TestAdminActionStateMachine(t *testing.T) {
	st, _ := actionStore(t)
	a := mustAdd(t, st, actionRequest("room-a", 1, "feat/a"))
	if _, err := st.retry(a.ID); apiStatus(err) != 409 {
		t.Fatalf("retry of pending: %v", err)
	}
	if _, err := st.approve(a.ID, strings.Repeat("b", 40), "admin"); apiStatus(err) != 409 {
		t.Fatalf("approve of another commit: %v", err)
	}
	got, err := st.approve(a.ID, actionCommit, "admin")
	if err != nil || got.Status != "approved" || got.DecidedBy != "admin" || got.DecidedAt == nil {
		t.Fatalf("approve = %+v %v", got, err)
	}
	if _, err := st.approve(a.ID, actionCommit, "admin"); apiStatus(err) != 409 {
		t.Fatalf("second approve: %v", err)
	}
	if got, err = st.retry(a.ID); err != nil || got.Status != "approved" {
		t.Fatalf("retry of approved = %+v %v", got, err)
	}

	b := mustAdd(t, st, actionRequest("room-a", 2, "feat/b"))
	for _, reason := range []string{"", "   ", strings.Repeat("ก", 501)} {
		if _, err := st.reject(b.ID, reason, "admin"); apiStatus(err) != 400 {
			t.Errorf("reject with %d runes: %v", len([]rune(reason)), err)
		}
	}
	got, err = st.reject(b.ID, "token=ghp_abcdefghijklmnopqrstuvwxyz0123456789 ยังไม่เอา", "admin")
	if err != nil || got.Status != "rejected" || strings.Contains(got.Reason, "ghp_") || !strings.Contains(got.Reason, "ยังไม่เอา") {
		t.Fatalf("reject = %+v %v", got, err)
	}
	if _, err := st.approve(b.ID, actionCommit, "admin"); apiStatus(err) != 409 {
		t.Fatalf("approve after reject: %v", err)
	}
	if _, err := st.approve("aa20261222-100000-deadbeef", actionCommit, "admin"); apiStatus(err) != 404 {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestAdminActionSupersedesTheOlderPendingOne(t *testing.T) {
	st, _ := actionStore(t)
	old := mustAdd(t, st, actionRequest("room-a", 1, "feat/x"))
	otherRoom := mustAdd(t, st, actionRequest("room-b", 2, "feat/x"))
	otherBranch := mustAdd(t, st, actionRequest("room-a", 3, "feat/y"))
	approved := mustAdd(t, st, actionRequest("room-a", 4, "fix/z"))
	if _, err := st.approve(approved.ID, actionCommit, "admin"); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, st, actionRequest("room-a", 5, "feat/x"))
	mustAdd(t, st, actionRequest("room-a", 6, "fix/z"))
	for id, want := range map[string]string{old.ID: "superseded", otherRoom.ID: "pending", otherBranch.ID: "pending", approved.ID: "approved"} {
		if got := statusOf(t, st, id); got != want {
			t.Errorf("%s = %s, want %s", id, got, want)
		}
	}
	// one record for one review
	again, err := st.add(actionRequest("room-a", 1, "feat/x"))
	if apiStatus(err) != 409 || again.ID != old.ID {
		t.Fatalf("same review again = %+v %v", again, err)
	}
}

func TestAdminActionLimits(t *testing.T) {
	st, now := actionStore(t)
	for i := range 20 {
		mustAdd(t, st, actionRequest("room-a", i, fmt.Sprintf("feat/%d", i)))
	}
	if _, err := st.add(actionRequest("room-a", 20, "feat/20")); apiStatus(err) != 409 {
		t.Fatalf("21st pending: %v", err)
	}
	// a new page of a branch already waiting replaces it, so it still fits
	mustAdd(t, st, actionRequest("room-a", 21, "feat/0"))
	mustAdd(t, st, actionRequest("room-b", 22, "feat/0"))

	// finished records stay 30 days
	list, _ := st.list()
	var done AdminAction
	for _, a := range list {
		if a.Room == "room-b" {
			done = a
		}
	}
	if _, err := st.reject(done.ID, "no", "admin"); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(29 * 24 * time.Hour)
	mustAdd(t, st, actionRequest("room-c", 23, "feat/a"))
	if statusOf(t, st, done.ID) != "rejected" {
		t.Fatal("a finished record went before 30 days")
	}
	*now = now.Add(2 * 24 * time.Hour)
	mustAdd(t, st, actionRequest("room-c", 24, "feat/b"))
	if statusOf(t, st, done.ID) != "" {
		t.Fatal("a finished record stayed after 30 days")
	}
}

func TestAdminActionStoreHoldsAtMost200(t *testing.T) {
	st, now := actionStore(t)
	var first AdminAction
	for i := range 200 {
		a := mustAdd(t, st, actionRequest(fmt.Sprintf("room-%d", i/20), i, fmt.Sprintf("feat/%d", i)))
		if i == 0 {
			first = a
		}
		*now = now.Add(time.Second)
	}
	if _, err := st.add(actionRequest("room-x", 200, "feat/x")); apiStatus(err) != 409 {
		t.Fatalf("201st with none finished: %v", err)
	}
	// a finished one makes room
	if _, err := st.reject(first.ID, "no", "admin"); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, st, actionRequest("room-x", 200, "feat/x"))
	if list, _ := st.list(); len(list) != 200 || statusOf(t, st, first.ID) != "" {
		t.Fatalf("len %d", len(list))
	}
}

func TestAdminActionFileThatDoesNotParseIsKept(t *testing.T) {
	st, _ := actionStore(t)
	path := filepath.Join(st.dir, adminActionsFile)
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.add(actionRequest("room-a", 1, "feat/x")); err == nil {
		t.Fatal("wrote over a file it could not read")
	}
	if b, _ := os.ReadFile(path); string(b) != "{broken" {
		t.Fatalf("file = %s", b)
	}
}

func TestAdminActionConcurrentAddsAllLand(t *testing.T) {
	st, _ := actionStore(t)
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			other := &adminActionStore{dir: st.dir, now: st.now}
			if _, err := other.add(actionRequest("room-a", i, fmt.Sprintf("feat/%d", i))); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if list, _ := st.list(); len(list) != 10 {
		t.Fatalf("len = %d", len(list))
	}
}

// A sent request whose admin session never reports would stay open for good:
// the admin sends it again, or closes it.
func TestAdminActionSentAndForgottenCanBeRetriedOrClosed(t *testing.T) {
	st, _ := actionStore(t)
	sent := func(n int, message string) AdminAction {
		a := mustAdd(t, st, actionRequest("room-a", n, "feat/s"+strings.Repeat("x", n)))
		if _, err := st.approve(a.ID, actionCommit, "admin"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.move(a.ID, actionSent, []string{actionApproved}, func(r *AdminAction) { r.MessageID = message }); err != nil {
			t.Fatal(err)
		}
		return a
	}
	typing := sent(1, "")
	if _, err := st.retry(typing.ID); apiStatus(err) != 409 {
		t.Fatalf("retry while it is being typed: %v", err)
	}
	a := sent(2, "m1")
	if got, err := st.retry(a.ID); err != nil || got.Status != "approved" || got.Retries != 1 || got.MessageID != "" {
		t.Fatalf("retry of sent = %+v %v", got, err)
	}
	if got, err := st.reject(a.ID, "ทำเองแล้ว", "admin"); err != nil || got.Status != "rejected" {
		t.Fatalf("close of approved = %+v %v", got, err)
	}
	b := sent(3, "m2")
	if got, err := st.reject(b.ID, "ไม่ต้องแล้ว", "admin"); err != nil || got.Status != "rejected" {
		t.Fatalf("close of sent = %+v %v", got, err)
	}
	c := sent(4, "m3")
	told := time.Now()
	if _, err := st.move(c.ID, actionFailed, []string{actionSent}, func(r *AdminAction) { r.FailCode, r.RoomNotifiedAt = "push", &told }); err != nil {
		t.Fatal(err)
	}
	if got, err := st.reject(c.ID, "ปิด", "admin"); err != nil || got.Status != "rejected" || got.RoomNotifiedAt != nil {
		t.Fatalf("close of failed = %+v %v; the room must hear of it", got, err)
	}
	if _, err := st.reject(c.ID, "อีกครั้ง", "admin"); apiStatus(err) != 409 {
		t.Fatalf("closed twice: %v", err)
	}
}
