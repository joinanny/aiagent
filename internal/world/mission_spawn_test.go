package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A tracked job by provider with no running workspace falls back to opening a
// new session. When that cannot happen, the owner must see why, not only the
// routing 409 (example-aiagent-host-2, 2026-12-03: "no configured claude workspace has a
// running agent" hid the real reason).
func TestMissionFallbackFailureNamesTheRealReason(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	// configured, but its folder does not exist on this machine
	e.col.Workspaces = []workspaceEntry{{name: "lit", session: "lit", dir: filepath.Join(t.TempDir(), "gone"), provider: "claude"}}

	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/missions", admin, `{"provider":"claude","task":"เริ่มงาน"}`)
	if code != 409 {
		t.Fatalf("mission = %d %s, want 409", code, raw)
	}
	msg, _ := m["message"].(string)
	if msg == "" {
		msg = raw
	}
	for _, want := range []string{"ไม่มี workspace ของ claude ที่มี agent รันอยู่", "ยังไม่มี workspace ที่พร้อมเปิด session", "+ New session"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q does not contain %q", msg, want)
		}
	}
}

// example-aiagent-host-2's only Claude workspace is a home folder, not a git checkout. The
// fallback asked for a worktree there, failed, and said nothing. With no git
// repository a worktree is impossible, so the session opens in the folder.
func TestMissionFallbackOpensInAFolderThatIsNotAGitRepo(t *testing.T) {
	e := newEnv(t)
	e.col.Runner = hybridRunner{e.runner}
	admin, _ := e.store.Enable("test")
	dir := filepath.Join(t.TempDir(), "example-assistant")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.col.Workspaces = []workspaceEntry{{name: "example-assistant", session: "core", dir: dir, provider: "claude"}}

	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/missions", admin, `{"provider":"claude","task":"เริ่มงาน"}`)
	if code != 200 {
		t.Fatalf("mission = %d %s, want 200", code, raw)
	}
	det := m["details"].(map[string]any)
	if det["provider"] != "claude" || det["sessionId"] == "" || det["workDir"] != dir || det["branch"] != "" {
		t.Fatalf("want a claude session opened in %s without a branch, got %v", dir, det)
	}
	opened := false
	for _, c := range e.runner.callsTo("tmux") {
		if len(c) > 0 && c[0] == "new-session" && strings.Contains(strings.Join(c, " "), "-c "+dir+" ") && strings.Contains(strings.Join(c, " "), "เริ่มงาน") {
			opened = true
		}
	}
	if !opened {
		t.Fatalf("no tmux new-session in %s with the task; calls=%v", dir, e.runner.callsTo("tmux"))
	}
}

// A git checkout the service may not write to (systemd ProtectSystem=strict
// or ProtectHome=read-only) cannot hold a worktree. The message names the
// folder and what to configure, instead of a bare mkdir error.
func TestWorktreeInAReadOnlyRepoSaysWhatToConfigure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	e := newEnv(t)
	e.col.Runner = hybridRunner{e.runner}
	admin, _ := e.store.Enable("test")
	repo := initTestGitRepo(t)
	if err := os.Chmod(repo, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(repo, 0o755) })
	e.col.Workspaces = []workspaceEntry{{name: "lit", session: "lit", dir: repo, provider: "claude"}}

	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/missions", admin, `{"provider":"claude","task":"เริ่มงาน"}`)
	if code != 409 {
		t.Fatalf("mission = %d %s, want 409", code, raw)
	}
	msg, _ := m["message"].(string)
	if msg == "" {
		msg = raw
	}
	for _, want := range []string{"ReadWritePaths=" + repo, "+ New session"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q does not contain %q", msg, want)
		}
	}
}
