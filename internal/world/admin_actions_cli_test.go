package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/audit"
)

func TestAdminActionCLIOnlyReportsOnSentActions(t *testing.T) {
	st, _ := actionStore(t)
	auditPath := filepath.Join(st.dir, "audit.jsonl")
	lg, err := audit.Open(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	run := func(args ...string) (string, error) {
		var out strings.Builder
		err := RunAdminAction(args, &out, st.dir, lg, "cli:root")
		return out.String(), err
	}
	sent := func(n int) AdminAction {
		a := mustAdd(t, st, actionRequest("room-a", n, "feat/"+strings.Repeat("x", n)))
		if _, err := st.approve(a.ID, actionCommit, "admin"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.move(a.ID, actionSent, []string{actionApproved}, nil); err != nil {
			t.Fatal(err)
		}
		return a
	}
	pending := mustAdd(t, st, actionRequest("room-a", 9, "feat/p"))
	for _, args := range [][]string{
		{"done", pending.ID, "--mr", "1", "--commit", actionCommit, "--uat", "na"},
		{"failed", pending.ID, "--code", "push"},
		{"approve", pending.ID},
		{"approve", pending.ID, "--commit", actionCommit},
		{"reject", pending.ID},
		{"retry", pending.ID},
		{},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	if got := statusOf(t, st, pending.ID); got != "pending" {
		t.Fatalf("pending became %s", got)
	}

	a := sent(1)
	for name, args := range map[string][]string{
		"no mr":        {"done", a.ID, "--commit", actionCommit, "--uat", "na"},
		"mr not a num": {"done", a.ID, "--mr", "x", "--commit", actionCommit, "--uat", "na"},
		"short commit": {"done", a.ID, "--mr", "7", "--commit", "abc", "--uat", "na"},
		"bad uat":      {"done", a.ID, "--mr", "7", "--commit", actionCommit, "--uat", "maybe"},
		"no uat":       {"done", a.ID, "--mr", "7", "--commit", actionCommit},
		"bad code":     {"failed", a.ID, "--code", "because I say so"},
		"extra":        {"failed", a.ID, "--code", "push", "more"},
		"bad id":       {"failed", "../x", "--code", "push"},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	out, err := run("done", a.ID, "--mr", "7", "--commit", actionCommit, "--uat", "pending")
	if err != nil || out != a.ID+"\tdone\n" {
		t.Fatalf("done = %q %v", out, err)
	}
	if _, err := run("failed", a.ID, "--code", "push"); err == nil {
		t.Fatal("a done action was failed")
	}
	b := sent(2)
	if _, err := run("failed", b.ID, "--code", "pipeline"); err != nil {
		t.Fatal(err)
	}
	// a send the service gave up on may have arrived, and a failed one may get
	// through by hand: the later "done" counts, and the room is told again
	c := sent(3)
	if err := st.edit(c.ID, func(r *AdminAction) {
		now := time.Now()
		r.Status, r.FailCode, r.RoomNotifiedAt = actionFailed, failSendUncertain, &now
	}); err != nil {
		t.Fatal(err)
	}
	if out, err := run("done", c.ID, "--mr", "8", "--commit", actionCommit, "--uat", "passed"); err != nil || out != c.ID+"\tdone\n" {
		t.Fatalf("done after a failure = %q %v", out, err)
	}
	list, _ := st.list()
	got := map[string]AdminAction{}
	for _, r := range list {
		got[r.ID] = r
	}
	if r := got[a.ID]; r.MRIID != 7 || r.MergeCommit != actionCommit || r.UAT != "pending" || r.ResultAt == nil {
		t.Fatalf("done record = %+v", r)
	}
	if r := got[c.ID]; r.FailCode != "" || r.RoomNotifiedAt != nil {
		t.Fatalf("done after a failure kept %+v", r)
	}
	if r := got[b.ID]; r.Status != "failed" || r.FailCode != "pipeline" || r.ResultAt == nil {
		t.Fatalf("failed record = %+v", r)
	}
	log, _ := os.ReadFile(auditPath)
	for _, want := range []string{"aiagent.adminActionDone", "aiagent.adminActionFailed", "cli:root"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("audit is missing %s", want)
		}
	}
}
