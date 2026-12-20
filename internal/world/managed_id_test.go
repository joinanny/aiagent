package world

import "testing"

// An agent started by the web (agy sets no session variable) knows only the
// tmux session it runs in; `aiagent review` needs the session id from it.
func TestManagedSessionIDFromTmux(t *testing.T) {
	for name, want := range map[string]string{
		"aiagent-ws-bravovms-92d7de": "ws-bravovms-92d7de",
		"aiagent-ws-":                "",
		"core":                       "",
		"aiagent-ws-a b":             "",
		"aiagent-ws-x;rm":            "",
		"":                           "",
	} {
		if got := ManagedSessionIDFromTmux(name); got != want {
			t.Errorf("ManagedSessionIDFromTmux(%q) = %q, want %q", name, got, want)
		}
	}
}
