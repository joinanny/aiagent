package world

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// roomCollector is a room's instance (IsUserRoom) whose environment still
// holds a Claude token (an /etc/aiagent/claude.env from before v1.25.0).
func roomCollector(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.col.IsUserRoom = true
	e.col.ClaudeEnv = func(k string) string {
		if k == "CLAUDE_CODE_OAUTH_TOKEN" {
			return "sk-ant-oat01-shared-token-for-every-room"
		}
		return ""
	}
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")
	e.col.Workspaces = []workspaceEntry{{name: "w", session: "w", dir: t.TempDir(), provider: "claude"}}
	return e
}

func spawnedClaude(t *testing.T, e *env) []string {
	t.Helper()
	no := false
	if _, err := e.col.CreateSession(context.Background(), CreateSessionRequest{Workspace: "w", Provider: "claude", Worktree: &no, Role: RoleUser}); err != nil {
		t.Fatal(err)
	}
	for _, c := range e.runner.callsTo("tmux") {
		if len(c) > 0 && c[0] == "new-session" {
			return c[slices.Index(c, "--")+1:]
		}
	}
	t.Fatal("no new-session")
	return nil
}

const dropShared = "env -u CLAUDE_CODE_OAUTH_TOKEN "

// Signing in and out in a room always works on the room's own sign-in.
func TestRoomSignInAndOutNeverUseTheSharedToken(t *testing.T) {
	e := roomCollector(t)
	bin, args, err := e.col.loginArgv("claude", "")
	if err != nil || !strings.HasPrefix(bin+" "+strings.Join(args, " "), dropShared) {
		t.Fatalf("login argv = %s %v %v", bin, args, err)
	}
	// the main service (not a room) keeps the admin's environment as it is
	e.col.IsUserRoom = false
	if bin, _, _ := e.col.loginArgv("claude", ""); bin == "env" {
		t.Fatal("the main service dropped its own token")
	}
}
