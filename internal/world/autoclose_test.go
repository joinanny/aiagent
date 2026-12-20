package world

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func listed(t *testing.T, e *env, id string) bool {
	t.Helper()
	e.col.invalidate()
	for _, s := range e.col.Snapshot(context.Background()).Sessions {
		if s.SessionID == id {
			return true
		}
	}
	return false
}

func makeLive(t *testing.T, e *env, pid, id string) {
	t.Helper()
	fakeProc(t, e.proc, pid, "81")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", pid+".json"),
		`{"pid":`+pid+`,"sessionId":"`+id+`","cwd":"/home/dev/proj","procStart":"81","kind":"interactive","entrypoint":"cli","status":"idle"}`)
}

// Owner, 2026-12-06: a stopped session that was not opened from aiagent
// could not be removed anywhere. Removing it takes it off aiagent's lists
// only: its transcript stays, and it is back once it runs again.
func TestRemovingAStoppedSessionTakesItOffTheListOnly(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	copyFoldFixtures(t, e.home, e.now.Add(-time.Hour))
	if !listed(t, e, foldResumed) {
		t.Fatal("fixture: the stopped session is not listed")
	}
	if code, _, body := e.do(t, "POST", "/aiagent/api/sessions/"+foldResumed+"/remove", admin, "{}"); code != 200 {
		t.Fatalf("remove: %d %s", code, body)
	}
	if listed(t, e, foldResumed) {
		t.Fatal("still listed after remove")
	}
	if !listed(t, e, foldParent) {
		t.Fatal("another stopped session went with it")
	}
	if _, err := os.Stat(filepath.Join(e.home, ".claude", "projects", "-home-dev-proj", foldResumed+".jsonl")); err != nil {
		t.Fatalf("the transcript was touched: %v", err)
	}
	if b, _ := os.ReadFile(e.auditFP); !bytes.Contains(b, []byte(`"aiagent.removeEnded"`)) {
		t.Fatal("not audited")
	}
	makeLive(t, e, "8003", foldResumed)
	if !listed(t, e, foldResumed) {
		t.Fatal("a removed session that runs again is not listed")
	}
}

func TestARunningSessionIsNotRemoved(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	copyFoldFixtures(t, e.home, e.now.Add(-time.Hour))
	makeLive(t, e, "8001", foldParent)
	if code, _, _ := e.do(t, "POST", "/aiagent/api/sessions/"+foldParent+"/remove", admin, "{}"); code != 409 {
		t.Fatalf("remove of a running session: %d, want 409", code)
	}
	if !listed(t, e, foldParent) {
		t.Fatal("a running session left the list")
	}
}

// What auto-close does with a child session: gone → off the lists; resting
// (idle or done) for closeChildAfter → stopped; anything at work or waiting
// on a person → kept.
func TestAutoCloseOnlyClosesFinishedChildren(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	old, recent := now.Add(-closeChildAfter-time.Minute), now.Add(-5*time.Minute)
	ask := &Prompt{Question: "Proceed?"}
	cases := []struct {
		name string
		ss   Session
		want string
	}{
		{"process gone", Session{Live: false, Status: StatusEnded}, closeRemove},
		{"resting long", Session{Live: true, Status: StatusIdle, LastEventAt: &old}, closeStop},
		{"done long", Session{Live: true, Status: StatusCompleted, LastEventAt: &old}, closeStop},
		{"resting a little", Session{Live: true, Status: StatusIdle, LastEventAt: &recent}, ""},
		{"mid-turn", Session{Live: true, Status: StatusRunning, LastEventAt: &old}, ""},
		{"asking", Session{Live: true, Status: StatusNeedsInput, LastEventAt: &old}, ""},
		{"idle with a question", Session{Live: true, Status: StatusIdle, LastEventAt: &old, Prompt: ask}, ""},
		{"blocked", Session{Live: true, Status: StatusIdle, AgentState: "blocked", LastEventAt: &old}, ""},
		{"never seen to act", Session{Live: true, Status: StatusIdle}, ""},
	}
	for _, c := range cases {
		if got := closeAction(c.ss, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The tick closes a finished child and leaves its parent (and every session
// without a parent) alone, audited.
func TestAutoCloseTickRemovesAFinishedChildOnly(t *testing.T) {
	e := newEnv(t)
	copyFoldFixtures(t, e.home, e.now.Add(-time.Hour))
	if err := os.WriteFile(filepath.Join(e.store.dir, sessionParentsFile), []byte(`{"`+foldResumed+`":"`+foldParent+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stopped []string
	e.svc.closeStopFn = func(_ context.Context, id string) (string, error) { stopped = append(stopped, id); return "test", nil }
	e.svc.AutoCloseTick(context.Background())
	if listed(t, e, foldResumed) {
		t.Fatal("the finished child is still listed")
	}
	if !listed(t, e, foldParent) {
		t.Fatal("the parent (no parent of its own) was closed")
	}
	if len(stopped) != 0 {
		t.Fatalf("stopped %v; a child with no process needs no stop", stopped)
	}
	if b, _ := os.ReadFile(e.auditFP); !bytes.Contains(b, []byte(`"aiagent.autoClose"`)) {
		t.Fatal("not audited")
	}
	// once more: nothing left to do, nothing written
	before, _ := os.ReadFile(e.auditFP)
	e.svc.AutoCloseTick(context.Background())
	if after, _ := os.ReadFile(e.auditFP); len(after) != len(before) {
		t.Fatal("a second tick closed again")
	}
}

// A live child at rest long enough is stopped, then off the lists once its
// process is gone; a live child at work is not stopped.
func TestAutoCloseTickStopsARestingLiveChild(t *testing.T) {
	e := newEnv(t)
	e.now = time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC) // the fixtures' last line is 02:10
	copyFoldFixtures(t, e.home, e.now.Add(-2*time.Hour))
	makeLive(t, e, "8003", foldResumed)
	if err := os.WriteFile(filepath.Join(e.store.dir, sessionParentsFile), []byte(`{"`+foldResumed+`":"`+foldParent+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stopped []string
	e.svc.closeStopFn = func(_ context.Context, id string) (string, error) { stopped = append(stopped, id); return "test", nil }
	e.col.invalidate()
	var ss Session
	for _, s := range e.col.Snapshot(context.Background()).Sessions {
		if s.SessionID == foldResumed {
			ss = s
		}
	}
	if got := closeAction(ss, e.col.now()); got != closeStop {
		t.Fatalf("fixture: the live child is %s (last %v), not at rest long enough: %q", ss.Status, ss.LastEventAt, got)
	}
	e.svc.AutoCloseTick(context.Background())
	if len(stopped) != 1 || stopped[0] != foldResumed {
		t.Fatalf("stopped %v, want the resting child", stopped)
	}
}

// A resting child in a terminal aiagent did not open (an admin session's
// helper in its own tmux session) has no stop of its own: its tmux session
// is closed, only when that session holds this one agent and nothing else.
func TestARestingChildInItsOwnTmuxIsClosedThere(t *testing.T) {
	killed := func(d *dlgEnv) []string {
		var out []string
		d.runner.mu.Lock()
		defer d.runner.mu.Unlock()
		for _, c := range d.runner.calls {
			if len(c) > 3 && c[1] == "kill-session" {
				out = append(out, c[3])
			}
		}
		return out
	}
	stopWorker := func(d *dlgEnv) error {
		d.col.invalidate()
		_, err := d.svc.stopChild(context.Background(), dlgWorker, d.col.Snapshot(context.Background()).Sessions)
		return err
	}

	d := newDlgEnv(t)
	d.runner.parentPanes = "helper\t1765000000\t5003\nother\t1765000001\t5004\n"
	if err := stopWorker(d); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if k := killed(d); len(k) != 1 || k[0] != "=helper" {
		t.Fatalf("killed %v, want only the helper's own tmux session", k)
	}

	// a tmux session with another window: not closed
	d = newDlgEnv(t)
	d.runner.parentPanes = "helper\t1765000000\t5003\nhelper\t1765000000\t5004\n"
	if err := stopWorker(d); err == nil {
		t.Fatal("a tmux session holding another agent was closed")
	}
	if k := killed(d); len(k) != 0 {
		t.Fatalf("killed %v", k)
	}

	// not in tmux at all: refused, nothing killed
	d = newDlgEnv(t)
	d.runner.parentPanes = "other\t1765000001\t5004\n"
	if err := stopWorker(d); err == nil || len(killed(d)) != 0 {
		t.Fatalf("not in tmux: err %v killed %v", err, killed(d))
	}
}

// A child whose tmux session was closed while it kept running (its parent is
// the tmux server, no pane holds it: nobody can type to it any more) is
// stopped with SIGTERM to its own pid. A process under any other parent is not.
func TestARestingChildLeftRunningAfterItsTmuxClosedIsStopped(t *testing.T) {
	kills := func(d *dlgEnv) [][]string {
		var out [][]string
		d.runner.mu.Lock()
		defer d.runner.mu.Unlock()
		for _, c := range d.runner.calls {
			if c[0] == "kill" {
				out = append(out, c)
			}
		}
		return out
	}
	stopWorker := func(d *dlgEnv) error {
		d.col.invalidate()
		_, err := d.svc.stopChild(context.Background(), dlgWorker, d.col.Snapshot(context.Background()).Sessions)
		return err
	}

	d := newDlgEnv(t)
	fakeProcPPID(t, d.proc, "4999", "40", "1")
	writeFile(t, filepath.Join(d.proc, "4999", "cmdline"), "/opt/homebrew/bin/tmux\x00new-session\x00-d\x00")
	fakeProcPPID(t, d.proc, "5003", "52", "4999")
	d.runner.parentPanes = "other\t1765000001\t5004\n"
	if err := stopWorker(d); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if k := kills(d); len(k) != 1 || strings.Join(k[0], " ") != "kill -TERM 5003" {
		t.Fatalf("kills %v, want kill -TERM 5003", k)
	}

	// the same process under a terminal app: left alone
	d = newDlgEnv(t)
	fakeProcPPID(t, d.proc, "4999", "40", "1")
	writeFile(t, filepath.Join(d.proc, "4999", "cmdline"), "/bin/zsh\x00-l\x00")
	fakeProcPPID(t, d.proc, "5003", "52", "4999")
	d.runner.parentPanes = "other\t1765000001\t5004\n"
	if err := stopWorker(d); err == nil || len(kills(d)) != 0 {
		t.Fatalf("a terminal's session: err %v kills %v", err, kills(d))
	}
}
