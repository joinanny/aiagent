package world

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// quickExitRunner is tmux with a sign-in CLI that ends at once (on example-aiagent-host,
// 2026-12-08: no agy installed, so the shell said "command not found"). Real
// tmux takes such a session away before a separate `set-option remain-on-exit`
// reaches it; only remain-on-exit given with new-session keeps the dead pane.
type quickExitRunner struct {
	*fakeRunner
	session string
	kept    bool // the dead pane is still there
}

func (q *quickExitRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name != "tmux" || len(args) == 0 || !slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, q.session) }) {
		return q.fakeRunner.Run(ctx, name, args...)
	}
	q.fakeRunner.mu.Lock()
	q.fakeRunner.calls = append(q.fakeRunner.calls, append([]string{name}, args...))
	q.fakeRunner.mu.Unlock()
	gone := []byte("can't find session: " + q.session)
	switch args[0] {
	case "new-session":
		q.kept = slices.Contains(args, "remain-on-exit")
		return nil, nil
	case "kill-session":
		q.kept = false
		return nil, nil
	}
	if !q.kept {
		return gone, errors.New("exit status 1")
	}
	switch args[0] {
	case "list-panes":
		return []byte("1 127\n"), nil
	case "capture-pane":
		return []byte("bash: line 1: agy: command not found\n\nPane is dead (status 127, Tue Dec  8 14:43:42 2026)"), nil
	}
	return nil, nil
}

// The owner's Login for Antigravity answered 200 with "login": null and the
// card stayed "not signed in": the CLI ended at once and its session was gone
// before the service could keep it. The sign-in must say why instead.
func TestAgyLoginThatEndsAtOnceSaysWhy(t *testing.T) {
	e := newEnv(t)
	withAgentBox(t, filepath.Join(e.dir, "no-such-agent-box.sh"))
	agy := filepath.Join(e.dir, "bin", "agy")
	writeFile(t, agy, "#!/bin/sh\nexit 127\n")
	t.Setenv("AIAGENT_AGY", agy)
	q := &quickExitRunner{fakeRunner: e.runner, session: loginSessions["agy"]}
	e.col.Runner = q

	f, err := e.col.StartLogin(context.Background(), "agy", "")
	if err != nil {
		t.Fatal(err)
	}
	if f == nil {
		t.Fatal(`login = null: the web is told nothing, as on example-aiagent-host`)
	}
	if f.Running || !strings.Contains(f.Output, "command not found") {
		t.Fatalf("login = %+v, want a finished sign-in showing the CLI's words", f)
	}
}

// With no Antigravity CLI on the machine, Login says so before it starts
// anything, and the card says so too.
func TestAgyLoginWithoutTheCLISaysItIsNotInstalled(t *testing.T) {
	e := newEnv(t)
	withAgentBox(t, filepath.Join(e.dir, "no-such-agent-box.sh"))
	t.Setenv("AIAGENT_AGY", "")
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	_, err := e.col.StartLogin(context.Background(), "agy", "")
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != "AIAGENT_CLI_MISSING" {
		t.Fatalf("err = %v, want AIAGENT_CLI_MISSING", err)
	}
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "new-session" {
			t.Fatalf("a sign-in pane was started: %q", c)
		}
	}
	if a := e.col.agyAccount(); a.LoggedIn || a.Detail != "ยังไม่ได้ติดตั้ง CLI นี้บนเครื่อง" {
		t.Fatalf("account = %+v, want not installed", a)
	}
	// the box (Linux) runs agy from the same PATH: it is checked there too
	box := filepath.Join(e.dir, "agent-box.sh")
	writeFile(t, box, "#!/bin/bash\n")
	if err := os.Chmod(box, 0o755); err != nil {
		t.Fatal(err)
	}
	withAgentBox(t, box)
	if _, err := e.col.StartLogin(context.Background(), "agy", ""); !errors.As(err, &ae) || ae.Code != "AIAGENT_CLI_MISSING" {
		t.Fatalf("boxed: err = %v, want AIAGENT_CLI_MISSING", err)
	}
}
