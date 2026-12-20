package world

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type snapSession struct {
	SessionID  string         `json:"sessionId"`
	Children   []ChildSession `json:"childSessions"`
	ChildTally *ChildTally    `json:"childTally"`
}

func adminSnapshot(t *testing.T, d *dlgEnv) map[string]snapSession {
	t.Helper()
	d.col.invalidate()
	code, _, body := d.do(t, "GET", "/aiagent/api/snapshot", d.tok, "")
	if code != 200 {
		t.Fatalf("snapshot: %d", code)
	}
	var env struct {
		Details struct {
			Sessions []snapSession `json:"sessions"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatal(err)
	}
	out := map[string]snapSession{}
	for _, s := range env.Details.Sessions {
		out[s.SessionID] = s
	}
	return out
}

func checkFolded(t *testing.T, d *dlgEnv) {
	t.Helper()
	list := adminSnapshot(t, d)
	if _, shown := list[dlgWorker]; shown {
		t.Fatal("a session another session opened is still a row of the list")
	}
	pm, ok := list[dlgPM]
	if !ok || len(pm.Children) != 1 || pm.Children[0].SessionID != dlgWorker || !pm.Children[0].Live {
		t.Fatalf("the parent does not list its child: %+v", pm)
	}
	if pm.ChildTally == nil || pm.ChildTally.Running != 1 || pm.ChildTally.Done != 0 {
		t.Fatalf("child tally: %+v", pm.ChildTally)
	}
	if _, ok := list[dlgAdminOnly]; !ok {
		t.Fatal("an unrelated session went missing")
	}
	// it is still a session: its own page opens
	if code, _, _ := d.do(t, "GET", "/aiagent/api/sessions/"+dlgWorker, d.tok, ""); code != 200 {
		t.Fatalf("the child's own page: %d", code)
	}
	if d.col.SessionParents()[dlgWorker] != dlgPM {
		t.Fatal("the parent was not remembered for the Dashboard")
	}
}

// Linux: the agent process was started with AIAGENT_PARENT_SESSION.
func TestASessionStartedWithAParentFoldsUnderIt(t *testing.T) {
	d := newDlgEnv(t)
	writeFile(t, filepath.Join(d.proc, "5003", "environ"), "PATH=/usr/bin\x00"+ParentSessionEnv+"="+dlgPM+"\x00HOME=/home/dev\x00")
	checkFolded(t, d)
}

// Any host: the tmux session it runs in was opened with
// `tmux new-session -e AIAGENT_PARENT_SESSION=<id>` (an admin session opening
// a helper, or delegate's new_session); macOS lets no process read another's
// environment, tmux keeps it.
func TestATmuxSessionOpenedWithAParentFoldsUnderIt(t *testing.T) {
	d := newDlgEnv(t)
	d.runner.parentPanes = "helper\t1765000000\t5003\nother\t1765000001\t5004\n"
	d.runner.tmuxEnv = map[string]string{"=helper": ParentSessionEnv + "=" + dlgPM}
	checkFolded(t, d)
}

// A session with a parent is never a row of its own, wherever its parent is
// (owner, 2026-12-06: no helper card in Running, nor in any list): under its
// top session when that one is listed, otherwise nowhere.
func TestAChildIsNeverListedOnItsOwn(t *testing.T) {
	snap := Snapshot{Sessions: []Session{
		{SessionID: "kid", ParentSession: "gone", Live: true},
		{SessionID: "p", Live: true},
		{SessionID: "kid2", ParentSession: "p", Live: false, Status: "idle"},
		{SessionID: "grandkid", ParentSession: "kid2", Live: true},
		{SessionID: "remembered", Live: false, Status: "idle"},
		{SessionID: "released", Live: true},
	}, EndedSessions: []EndedSession{
		{SessionID: "ws-old", DisplayName: "old helper", Provider: "codex"},
		{SessionID: "ws-orphan"},
		{SessionID: "ws-other"},
	}}
	got := foldChildren(snap, map[string]string{"ws-old": "p", "ws-orphan": "gone", "remembered": "p", "released": ""})
	ids := []string{}
	for _, s := range got.Sessions {
		ids = append(ids, s.SessionID)
	}
	if strings.Join(ids, ",") != "p,released" {
		t.Fatalf("listed %v, want only p and the session moved back to the list", ids)
	}
	p := got.Sessions[0]
	if p.ChildTally == nil || p.ChildTally.Running != 1 || p.ChildTally.Done != 3 || len(p.Children) != 4 {
		t.Fatalf("p: %+v %+v; want kid2, grandkid, remembered and ws-old under it", p.ChildTally, p.Children)
	}
	if len(got.EndedSessions) != 1 || got.EndedSessions[0].SessionID != "ws-other" {
		t.Fatalf("ended: %+v; want only ws-other", got.EndedSessions)
	}
}

// Tokens, commands and reviews of a child are counted on its parent's row,
// which says how many sessions it opened; the child is not a row.
func TestDashboardCountsAChildSessionUnderItsParent(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
	fixedUsageClock(t, now)
	at := now.Add(-time.Hour).Format(time.RFC3339)
	writeUsageLedger(t, e.store.dir,
		usageRecord{T: at, SID: "pm", Prov: "anthropic", Name: "Global PM", In: 100, Out: 10},
		usageRecord{T: at, SID: "kid", Prov: "openai", Name: "Codex helper", In: 40, Out: 4},
	)
	if err := os.WriteFile(filepath.Join(e.store.dir, sessionParentsFile), []byte(`{"kid":"pm"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d := readDash(t, e, admin, "?days=7")
	if len(d.Sessions) != 1 || d.Sessions[0].SID != "pm" || d.Sessions[0].In != 140 || d.Sessions[0].Children != 1 {
		t.Fatalf("rows %+v; want one row pm with the child's tokens and childSessions 1", d.Sessions)
	}
	if d.Sessions[0].Name != "Global PM" {
		t.Fatalf("the child renamed its parent's row: %q", d.Sessions[0].Name)
	}
}

// A helper's own helper counts on the top session, not as a row.
func TestDashboardCountsAGrandchildUnderTheTopSession(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
	fixedUsageClock(t, now)
	at := now.Add(-time.Hour).Format(time.RFC3339)
	writeUsageLedger(t, e.store.dir,
		usageRecord{T: at, SID: "pm", Prov: "anthropic", Name: "Global PM", In: 100, Out: 10},
		usageRecord{T: at, SID: "kid", Prov: "anthropic", Name: "helper", In: 40, Out: 4},
		usageRecord{T: at, SID: "grandkid", Prov: "anthropic", Name: "helper's helper", In: 2, Out: 1},
	)
	if err := os.WriteFile(filepath.Join(e.store.dir, sessionParentsFile), []byte(`{"kid":"pm","grandkid":"kid"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d := readDash(t, e, admin, "?days=7")
	if len(d.Sessions) != 1 || d.Sessions[0].SID != "pm" || d.Sessions[0].In != 142 || d.Sessions[0].Children != 2 {
		t.Fatalf("rows %+v; want one row pm with both helpers' tokens and childSessions 2", d.Sessions)
	}
}

// A child never pushes a notification of its own: push reads the same
// role-cut list (forRole) the app does, and the child is folded there.
func TestAChildSessionIsNotPushedOnItsOwn(t *testing.T) {
	d := newDlgEnv(t)
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	snap := Snapshot{Sessions: []Session{
		{SessionID: dlgPM, DisplayName: "PM", Live: true, Status: StatusIdle, LastEventAt: &at},
		{SessionID: dlgWorker, DisplayName: "helper", Live: true, Status: StatusIdle, LastEventAt: &at, ParentSession: dlgPM},
	}}
	items := pushItems(d.svc.forRole(Identity{Role: RoleAdmin}, snap), nil)
	if len(items) != 1 || items[0].Ref != dlgPM {
		t.Fatalf("push items %+v; want the PM's finished turn only", items)
	}
}

// Nothing a child does pushes on its own, its parent listed or not: a
// finished turn, a question, being blocked.
func TestAChildSessionNeverPushes(t *testing.T) {
	d := newDlgEnv(t)
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, role := range []string{RoleAdmin, RoleUser} {
		snap := Snapshot{Sessions: []Session{
			{SessionID: "kid-done", DisplayName: "helper", Live: true, Status: StatusIdle, LastEventAt: &at, ParentSession: "gone-parent"},
			{SessionID: "kid-ask", DisplayName: "helper", Live: true, Status: StatusIdle, ParentSession: dlgPM,
				Prompt: &Prompt{Question: "Proceed?", Options: []PromptOption{{N: 1, Label: "Yes"}}}},
			{SessionID: "kid-blocked", DisplayName: "helper", Live: true, AgentState: "blocked", ParentSession: "kid-ask"},
		}}
		if items := pushItems(d.svc.forRole(Identity{Role: role}, snap), nil); len(items) != 0 {
			t.Fatalf("%s: push items %+v; a child must push nothing", role, items)
		}
	}
}

// delegate with new_session opens a session for the task, its tmux session
// carries the caller as parent, the task is its first message, and it answers
// the task as its worker.
func TestDelegateOpensANewChildSessionForTheTask(t *testing.T) {
	d := newDlgEnv(t)
	dir := t.TempDir()
	d.col.Workspaces = []workspaceEntry{{name: "assets", session: "assets", dir: dir}}
	code, m := d.call(t, "6001", "delegate", `{"task":"draw a bunny","newSession":{"agent":"codex","workspace":"assets","name":"bunny"}}`)
	if code != 200 {
		t.Fatalf("delegate new_session: %d %v", code, m)
	}
	// with a user token on the host, the PM a user may command opens only
	// what a user may open (none, unless the admin allowed it)
	defer func() {
		if _, _, err := d.store.AddUser("partner", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(writeSpacing)
		code, _ := d.call(t, "6001", "delegate", `{"task":"draw again","newSession":{"agent":"codex","workspace":"assets"}}`)
		if code != 403 {
			t.Errorf("a user-commandable PM opened a session users may not open: %d", code)
		}
	}()
	got := dlgDetails(m)
	if got["opened"] != true || !strings.HasPrefix(got["to"].(string), "ws-") || got["toTmux"] == "" {
		t.Fatalf("task: %v", got)
	}
	var spawn []string
	for _, c := range d.runner.callsTo("tmux") {
		if len(c) > 0 && c[0] == "new-session" {
			spawn = c
		}
	}
	joined := strings.Join(spawn, " ")
	if !strings.Contains(joined, "-e "+ParentSessionEnv+"="+dlgPM) || !strings.Contains(joined, "draw a bunny") || !strings.Contains(joined, got["taskId"].(string)) {
		t.Fatalf("spawn argv: %q", spawn)
	}
	// the new session, still named by its spawn, files its answer
	task := got["taskId"].(string)
	tmuxName := got["toTmux"].(string)
	worker := &Session{SessionID: "codex-proc-7001", Live: true, Pid: 7001, managedTmux: tmuxName}
	if _, err := d.svc.linkReview(worker, task, DelegationReview{ReviewID: "r20261206-000000-00000000", Status: "open"}); err != nil {
		t.Fatalf("the opened session cannot answer its task: %v", err)
	}
	other := &Session{SessionID: "codex-proc-7002", Live: true, Pid: 7002, managedTmux: "aiagent-ws-else"}
	if _, err := d.svc.linkReview(other, task, DelegationReview{ReviewID: "r20261206-000000-00000001", Status: "open"}); err == nil {
		t.Fatal("another session answered the task")
	}
}
