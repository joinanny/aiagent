package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hotkhwan/aiagent/internal/world"
)

// A dispatch that the agent accepted leaves one line in the dispatch log the
// service counts as PM-relayed; a dispatch refused by a dialog leaves none.
func TestDispatchLogsOnlyTheDispatchesThatWereTyped(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	wsPath := filepath.Join(dir, "workspaces.json")
	screenPath := filepath.Join(dir, "screen.txt")
	cmdPath := filepath.Join(dir, "running.txt")
	tmuxScript := filepath.Join(dir, "fake-tmux.sh")

	wsJSON := `{"workspaces":[{"name":"agy","tmuxSession":"agy","dir":"` + dir + `"}]}`
	if err := os.WriteFile(wsPath, []byte(wsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  list-panes) printf '1\\t%%7\\t4242\\t%s\\n' \"$(cat '" + cmdPath + "')\" ;;\n" +
		"  capture-pane) cat '" + screenPath + "' ;;\n" +
		"  load-buffer) cat >/dev/null ;;\n" +
		"  paste-buffer|send-keys|delete-buffer) exit 0 ;;\n" +
		"esac\n"
	if err := os.WriteFile(tmuxScript, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGCMD_WORKSPACES", wsPath)
	t.Setenv("AGCMD_TMUX", tmuxScript)
	t.Setenv("AIAGENT_STATE_DIR", state)
	if err := os.WriteFile(cmdPath, []byte("agy"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := world.DispatchLogPath(state)

	// an idle agy screen: the dispatch is typed and must be logged
	if err := os.WriteFile(screenPath, []byte("> \n  ? for shortcuts · esc to cancel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdDispatch([]string{"agy", "hello from agcmd"}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("no dispatch log after a typed dispatch: %v", err)
	}
	if !strings.Contains(string(b), `"w":"agy"`) || strings.Contains(string(b), "hello") {
		t.Fatalf("dispatch log = %q; want one workspace line and no message text", b)
	}

	// a permission dialog refuses the dispatch: nothing typed, nothing logged
	if err := os.WriteFile(screenPath, []byte("Run this command?\n> 1. Yes\n  2. No\nesc to cancel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdDispatch([]string{"agy", "refused"}); err == nil {
		t.Fatal("a dispatch into a dialog must be refused")
	}
	if got, _ := os.ReadFile(logPath); strings.Count(string(got), "\n") != 1 {
		t.Fatalf("a refused dispatch was logged: %q", got)
	}
}
