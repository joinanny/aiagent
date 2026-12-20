package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hotkhwan/aiagent/internal/world"
)

// Two missions created at the same moment — the PM dispatching to two
// workspaces, or a phone and a desktop — must get different run ids. The id
// names the run's record and log file; a shared id lets one run overwrite the
// other's record.
func TestConcurrentRunsGetDistinctIDs(t *testing.T) {
	t.Setenv("AGCMD_RUNS", t.TempDir())

	const n = 20
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := nextRunID()
			if err != nil {
				t.Errorf("nextRunID: %v", err)
			}
			ids[i] = id
		}()
	}
	wg.Wait()

	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("run id %s was handed out twice: %v", id, ids)
		}
		seen[id] = true
	}
}

func TestDispatchAgyIdleVsRealDialogsAndClaudeMenu(t *testing.T) {
	dir := t.TempDir()
	wsPath := filepath.Join(dir, "workspaces.json")
	screenPath := filepath.Join(dir, "screen.txt")
	cmdPath := filepath.Join(dir, "running.txt")
	logFile := filepath.Join(dir, "tmux.log")
	tmuxScript := filepath.Join(dir, "fake-tmux.sh")

	wsJSON := `{"workspaces":[
		{"name":"agy","tmuxSession":"agy","dir":"` + dir + `"},
		{"name":"claude","tmuxSession":"claude","dir":"` + dir + `"}
	]}`
	if err := os.WriteFile(wsPath, []byte(wsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"echo \"$*\" >> '" + logFile + "'\n" +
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

	runDispatch := func(ws, running, screen string) (string, error) {
		_ = os.Remove(logFile)
		if err := os.WriteFile(cmdPath, []byte(running), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(screenPath, []byte(screen), 0o600); err != nil {
			t.Fatal(err)
		}
		err := cmdDispatch([]string{ws, "hello from agcmd"})
		b, _ := os.ReadFile(logFile)
		return string(b), err
	}

	// (a) Idle agy screen with "esc to cancel" allows dispatch.
	calls, err := runDispatch("agy", "agy", "Report:\n  1. First\n  2. Second\n────────────────\n> \n  ? for shortcuts · esc to cancel")
	if err != nil {
		t.Fatalf("dispatch to idle agy failed: %v", err)
	}
	if !strings.Contains(calls, "paste-buffer") || !strings.Contains(calls, "send-keys -t %7 Enter") {
		t.Fatalf("expected paste-buffer and Enter, got:\n%s", calls)
	}

	// (b) agy permission prompt, (c) agy survey, and (d) Claude menu all refuse with ErrOnDialog (ExitDialog).
	for _, tc := range []struct {
		name, ws, running, screen string
	}{
		{
			name:    "agy permission",
			ws:      "agy",
			running: "agy",
			screen:  "Requesting permission for: git status\nRun this command?\n> 1. Yes, run command\n  2. Yes, allow\n  3. Edit\n  4. No, cancel\nesc to cancel",
		},
		{
			name:    "agy survey",
			ws:      "agy",
			running: "agy",
			screen:  "Done.\n[1] Good [2] Fine [3] Bad [0] Skip",
		},
		{
			name:    "claude menu",
			ws:      "claude",
			running: "claude",
			screen:  "Do you want to proceed?\n❯ 1. Yes\n  2. No\nEsc to cancel",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, err := runDispatch(tc.ws, tc.running, tc.screen)
			var od *world.ErrOnDialog
			if !errors.As(err, &od) || exitCode(err) != world.ExitDialog {
				t.Fatalf("%s: err = %v (exit=%d), want ErrOnDialog / ExitDialog", tc.name, err, exitCode(err))
			}
			if strings.Contains(calls, "paste-buffer") || strings.Contains(calls, "send-keys") {
				t.Fatalf("%s: typed into dialog:\n%s", tc.name, calls)
			}
		})
	}
}
