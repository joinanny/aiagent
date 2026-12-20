package world

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

// binRunner records which program every call ran and can fail one of them.
type binRunner struct {
	mu    sync.Mutex
	calls [][]string // bin, args...
	fail  string     // a bin whose calls fail
	out   string
}

func (r *binRunner) Run(_ context.Context, bin string, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string{bin}, args...))
	if bin == r.fail {
		return []byte(r.out), errors.New("exit status 1")
	}
	return nil, nil
}

// The service sees ~/.claude and ~/.codex read-only (packaging/aiagent@.service),
// so a logout run by the service itself cannot remove the sign-in and failed
// with "exit status 1" every time. It must run through tmux, outside that
// sandbox, the way the sign-in does.
func TestLogoutRunsOutsideTheServiceSandbox(t *testing.T) {
	for provider, want := range map[string]string{
		"claude": "'/opt/my bin/claude' 'auth' 'logout'",
		"codex":  "'/opt/my bin/codex' 'logout'",
	} {
		r := &binRunner{}
		c := &Collector{Runner: r, TmuxPath: "/usr/bin/tmux", ClaudePath: "/opt/my bin/claude", CodexPath: "/opt/my bin/codex"}
		if err := c.Logout(t.Context(), provider); err != nil {
			t.Fatalf("%s: %v", provider, err)
		}
		if len(r.calls) != 1 {
			t.Fatalf("%s: calls %q", provider, r.calls)
		}
		got := r.calls[0]
		if got[0] != "/usr/bin/tmux" || len(got) != 3 || got[1] != "run-shell" || got[2] != want {
			t.Errorf("%s: ran %q, want tmux run-shell %q", provider, got, want)
		}
	}
}

// A failed logout says what the CLI said, not only "exit status 1".
func TestLogoutFailureSaysWhy(t *testing.T) {
	r := &binRunner{fail: "/usr/bin/tmux", out: "EACCES: permission denied, unlink '/root/.claude/.credentials.json'\n"}
	c := &Collector{Runner: r, TmuxPath: "/usr/bin/tmux", ClaudePath: "/usr/bin/claude"}
	err := c.Logout(t.Context(), "claude")
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("err = %v", err)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{"a": "'a'", "it's": `'it'\''s'`, "": "''", "a#{b}": "'a##{b}'"} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
