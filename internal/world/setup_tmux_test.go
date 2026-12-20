package world

import "testing"

// Without tmux no session can start: the status must not say "ready" and send the
// person to a button that cannot work.
func TestSetupNextAsksForTmuxBeforeReady(t *testing.T) {
	ps := []setupProvider{{Provider: "claude", Installed: true, LoggedIn: true}}
	if got := setupNext(ps, 1, false); got != "install_tmux" {
		t.Errorf("no tmux: next = %q, want install_tmux", got)
	}
	if got := setupNext(ps, 1, true); got != "ready" {
		t.Errorf("tmux present: next = %q, want ready", got)
	}
	// the CLI step still comes first
	if got := setupNext([]setupProvider{{Provider: "claude"}}, 1, false); got != "install_cli" {
		t.Errorf("no CLI and no tmux: next = %q, want install_cli", got)
	}
}
