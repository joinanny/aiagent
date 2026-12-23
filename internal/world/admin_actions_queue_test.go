package world

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joinanny/aiagent/internal/audit"
)

func actionCLI(t *testing.T, dir string) func(args ...string) (string, error) {
	t.Helper()
	lg, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lg.Close() })
	return func(args ...string) (string, error) {
		var out strings.Builder
		err := RunAdminAction(args, &out, dir, lg, "cli:root")
		return out.String(), err
	}
}

// An admin session takes the next request itself: it lists the queue, starts
// one (which nobody can take or type a second time) and reports the end.
func TestTheAdminSessionPullsTheQueue(t *testing.T) {
	e, a, _ := sendEnv(t)
	run := actionCLI(t, e.store.dir)
	waiting := mustAdd(t, e.svc.actions, actionRequest("room-a", 2, "feat/not-approved"))
	if _, err := run("start", waiting.ID); err == nil {
		t.Fatal("a request the owner did not approve was started")
	}
	if _, err := run("start", a.ID); err == nil || !strings.Contains(err.Error(), "bundle") {
		t.Fatalf("started without its commit: %v", err)
	}
	pin(t, e) // no session is pinned: the commit is fetched all the same
	dispatch(e)
	out, err := run("list")
	if err != nil || !strings.Contains(out, a.ID) || !strings.Contains(out, "approved") || strings.Contains(out, waiting.ID) {
		t.Fatalf("list = %q %v", out, err)
	}
	out, err = run("list", "--json")
	var got []struct {
		ID, Status, Project, Branch, Commit, Target, Bundle string
		DeployUAT                                           bool
	}
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || len(got) != 1 || got[0].Commit != a.Commit || got[0].Target != "develop" {
		t.Fatalf("list --json = %q %v", out, err)
	}
	if b, err := os.ReadFile(got[0].Bundle); err != nil || len(b) == 0 {
		t.Fatalf("bundle %q: %v", got[0].Bundle, err)
	}
	out, err = run("start", a.ID)
	if err != nil || !strings.Contains(out, "commit: "+a.Commit) || !strings.Contains(out, got[0].Bundle) || !strings.Contains(out, "admin-action done "+a.ID) {
		t.Fatalf("start = %q %v", out, err)
	}
	if r := actionByID(t, e, a.ID); r.Status != "doing" || r.StartedAt == nil {
		t.Fatalf("record = %+v", r)
	}
	if _, err := run("start", a.ID); err == nil {
		t.Fatal("started twice")
	}
	pin(t, e, adminSessionID)
	dispatch(e)
	if len(adminMessages(e)) != 0 {
		t.Fatal("a request already taken was typed into a session too")
	}
	for _, bad := range []string{"", "two words", "x;rm", "-flag", strings.Repeat("a", 300)} {
		if _, err := run("done", a.ID, "--mr", "7", "--commit", actionCommit, "--uat", "passed", "--image="+bad); err == nil && bad != "" {
			t.Errorf("image %q was accepted", bad)
		}
		if actionByID(t, e, a.ID).Status == "done" {
			if bad != "" {
				t.Fatal("done with a bad image")
			}
			// an empty image is the same as none: put it back for the rest
			if _, err := e.svc.actions.move(a.ID, actionDoing, []string{actionDone}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	const image = "core-regis.aisom.cloud/core/core-auth:26.8.2-1a2b3c4@sha256:0123"
	if out, err := run("done", a.ID, "--mr", "7", "--commit", actionCommit, "--uat", "passed", "--image", image); err != nil || out != a.ID+"\tdone\n" {
		t.Fatalf("done = %q %v", out, err)
	}
	r := actionByID(t, e, a.ID)
	if r.Image != image || !strings.Contains(notice(r), "image: "+image) {
		t.Fatalf("record = %+v", r)
	}
	if out, _ := run("list"); strings.Contains(out, a.ID) {
		t.Fatal("a finished request is still in the queue")
	}
	if out, _ := run("list", "--all"); !strings.Contains(out, a.ID) || !strings.Contains(out, waiting.ID) {
		t.Fatalf("list --all = %q", out)
	}
	log, _ := os.ReadFile(filepath.Join(e.store.dir, "audit.jsonl"))
	if !strings.Contains(string(log), "aiagent.adminActionStart") {
		t.Error("the start is not in the audit log")
	}
}

// A typed request may be started too, so the room sees it is being worked on;
// a started one that never ends can be sent again or closed.
func TestASentRequestIsStartedAndAStuckOneIsFreed(t *testing.T) {
	e, a, _ := sendEnv(t)
	run := actionCLI(t, e.store.dir)
	dispatch(e)
	if _, err := run("start", a.ID); err != nil {
		t.Fatal(err)
	}
	if r, err := e.svc.actions.retry(a.ID); err != nil || r.Status != "approved" || r.Retries != 1 || r.StartedAt != nil {
		t.Fatalf("retry = %+v %v", r, err)
	}
	if _, err := run("start", a.ID); err != nil {
		t.Fatal(err)
	}
	if r, err := e.svc.actions.reject(a.ID, "ทำเอง", "admin"); err != nil || r.Status != "rejected" {
		t.Fatalf("close = %+v %v", r, err)
	}
}
