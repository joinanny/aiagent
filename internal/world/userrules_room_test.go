package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// roomSpawnEnv is a room's own instance with one workspace (no git: the
// session opens in the folder).
func roomSpawnEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")
	e.col.Sleep = func(time.Duration) {}
	e.col.IsUserRoom, e.col.RoomName = true, "vibe"
	e.col.RoomRulesDir = t.TempDir()
	dir := t.TempDir()
	e.col.Workspaces = []workspaceEntry{{name: "web", session: "web", dir: dir}}
	tok, _ := e.store.Enable("room")
	return e, tok
}

func newSessionArgv(e *env) string {
	for _, c := range e.runner.callsTo("tmux") {
		if len(c) > 0 && c[0] == "new-session" {
			return strings.Join(c, " ")
		}
	}
	return ""
}

// The room records who opened a session (from the main service's header),
// shows it, and starts the default name with it; an older session has none.
func TestRoomRecordsCreatorAndPrefixesDefaultName(t *testing.T) {
	e, tok := roomSpawnEnv(t)
	code, m := e.doAs(t, "POST", apiPrefix+"/sessions", tok, `{"workspace":"web","provider":"codex","worktree":false}`,
		map[string]string{creatorHeader: "user:vibe", forwardedHeader: "1"})
	if code != 200 {
		t.Fatalf("create = %d %s", code, m)
	}
	if !strings.Contains(m, `"displayName":"vibe · Codex · `) || !strings.Contains(m, `"createdBy":"vibe"`) || !strings.Contains(m, `"createdByRole":"user"`) {
		t.Fatalf("answer %s", m)
	}
	list := e.col.loadManaged()
	if len(list) != 1 || list[0].CreatedBy != "vibe" || list[0].CreatedByRole != "user" {
		t.Fatalf("managed %+v", list)
	}
	// a typed name is kept as typed
	e.svc.lastWrite = time.Time{}
	_, m = e.doAs(t, "POST", apiPrefix+"/sessions", tok, `{"workspace":"web","provider":"codex","worktree":false,"name":"fix"}`,
		map[string]string{creatorHeader: "duty:boss"})
	if !strings.Contains(m, `"displayName":"fix"`) || !strings.Contains(m, `"createdByRole":"duty"`) {
		t.Fatalf("named %s", m)
	}
}

// Outside a room the creator comes from the token itself, never a header a
// browser sent.
func TestMainServiceIgnoresCreatorHeaderFromBrowser(t *testing.T) {
	e, tok := roomSpawnEnv(t)
	e.col.IsUserRoom = false
	_, m := e.doAs(t, "POST", apiPrefix+"/sessions", tok, `{"workspace":"web","provider":"codex","worktree":false}`,
		map[string]string{creatorHeader: "user:mallory"})
	if strings.Contains(m, "mallory") || !strings.Contains(m, `"createdBy":"admin"`) {
		t.Fatalf("answer %s", m)
	}
}

// The room enforces the user's limit of sessions opened from the web,
// counting only those still running.
func TestRoomEnforcesMaxSessions(t *testing.T) {
	e, tok := roomSpawnEnv(t)
	writeFile(t, e.col.managedPath(), `[{"id":"ws-a","tmuxSession":"aiagent-ws-a","provider":"codex","workspace":"web","workDir":"/x"},{"id":"ws-b","tmuxSession":"aiagent-ws-b","provider":"codex","workspace":"web","workDir":"/x"}]`)
	e.runner.sessions = "aiagent-ws-a\t1760000000\n"
	e.runner.panes = "aiagent-ws-a\tagent\t1\tcodex\t5555\t/x\n"
	code, body := e.doAs(t, "POST", apiPrefix+"/sessions", tok, `{"workspace":"web","provider":"codex","worktree":false}`,
		map[string]string{creatorHeader: "user:vibe", maxSessionsHeader: "1"})
	if code != 403 || !strings.Contains(body, "AIAGENT_RULES_MAX_SESSIONS") {
		t.Fatalf("over the limit = %d %s", code, body)
	}
	e.svc.lastWrite = time.Time{}
	if code, body := e.doAs(t, "POST", apiPrefix+"/sessions", tok, `{"workspace":"web","provider":"codex","worktree":false}`,
		map[string]string{creatorHeader: "user:vibe", maxSessionsHeader: "2"}); code != 200 {
		t.Fatalf("under the limit = %d %s", code, body)
	}
}

// Every CLI the room opens is given the room's rules: Claude in its system
// prompt (a file the room cannot change), Codex as developer instructions.
func TestRoomSessionsCarryTheRules(t *testing.T) {
	e, _ := roomSpawnEnv(t)
	rules := filepath.Join(e.col.RoomRulesDir, "vibe.md")
	if err := os.WriteFile(rules, []byte("ห้าม push \"main\"\nline2"), 0o640); err != nil {
		t.Fatal(err)
	}
	_, args := e.col.spawnArgv("claude", "", "")
	if !strings.Contains(strings.Join(args, " "), "--append-system-prompt-file "+rules) {
		t.Fatalf("claude argv %v", args)
	}
	_, args = e.col.spawnArgv("codex", "", "")
	want := `developer_instructions="ห้าม push \"main\"\nline2"`
	if !contains(args, "-c") || !contains(args, want) {
		t.Fatalf("codex argv %v", args)
	}
	// no rules file: nothing added; the main service never adds them
	if err := os.Remove(rules); err != nil {
		t.Fatal(err)
	}
	if _, args = e.col.spawnArgv("claude", "", ""); strings.Contains(strings.Join(args, " "), "append-system-prompt") {
		t.Fatalf("claude argv without rules %v", args)
	}
}
