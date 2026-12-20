package world

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The owner (2026-12-03) opened a Codex session from the web and it was simply
// gone: not on the List, no reason, and the only trace was a tmux name he did
// not know. A session this service opened must never vanish without a word.

// endedRecord saves one spawned session the way CreateSession records it.
func endedRecord(t *testing.T, e *env, slug, provider string) managedSession {
	t.Helper()
	rec := managedSession{
		ID: managedIDPrefix + slug, TmuxSession: managedTmuxPrefix + slug, Provider: provider,
		Workspace: "aiagent", RepoDir: "/repo", WorkDir: "/repo/.worktrees/" + slug,
		Branch: "aiagent/" + slug, DisplayName: "แก้หน้าแรก", CreatedAt: e.now.Add(-time.Hour),
	}
	all := append(e.col.loadManaged(), rec)
	if err := e.col.saveManaged(all); err != nil {
		t.Fatal(err)
	}
	return rec
}

func endedByID(snap Snapshot, id string) *EndedSession {
	for i := range snap.EndedSessions {
		if snap.EndedSessions[i].SessionID == id {
			return &snap.EndedSessions[i]
		}
	}
	return nil
}

func TestSpawnedSessionKeepsItsPaneAfterTheAgentExits(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	e.col.Workspaces = []workspaceEntry{{name: "aiagent", session: "aiagent", dir: dir, provider: "codex"}}
	f := false
	res, err := e.col.CreateSession(context.Background(), CreateSessionRequest{Workspace: "aiagent", Provider: "codex", Worktree: &f, Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	want := "set-option -w -t =" + res.TmuxSession + ": remain-on-exit on"
	for _, c := range e.runner.callsTo("tmux") {
		if strings.Join(c, " ") == want {
			return
		}
	}
	t.Fatalf("no %q after spawning; tmux calls=%v", want, e.runner.callsTo("tmux"))
}

func TestEndedSpawnedSessionStaysListedWithExitStatusAndLastLines(t *testing.T) {
	e := newEnv(t)
	rec := endedRecord(t, e, "fix-home-a1b2c3", "codex")
	e.runner.sessions = rec.TmuxSession + "\t1760000000\n"
	// the pane is dead (remain-on-exit kept it) and tmux knows how it ended
	e.runner.panes = rec.TmuxSession + "\tagent\t1\tcodex\t0\t" + rec.WorkDir + "\t1\t2\n"
	e.runner.dialogScreen = "thinking…\nerror: model gpt-x is not available\n\nPane is dead (status 2, Wed Dec  3 13:04:10 2026)\n"

	snap := e.col.Snapshot(context.Background())
	got := endedByID(snap, rec.ID)
	if got == nil {
		t.Fatalf("ended session missing from the snapshot: %+v", snap.EndedSessions)
	}
	if got.DisplayName != "แก้หน้าแรก" || got.Provider != "codex" || got.Branch != rec.Branch || got.WorkDir != rec.WorkDir || got.Workspace != "aiagent" {
		t.Fatalf("ended session lost what the user knows it by: %+v", got)
	}
	if got.ExitStatus == nil || *got.ExitStatus != 2 || got.Gone {
		t.Fatalf("exit status = %v gone=%v, want 2 and a pane still there", got.ExitStatus, got.Gone)
	}
	joined := strings.Join(got.LastLines, "\n")
	if !strings.Contains(joined, "error: model gpt-x is not available") || strings.Contains(joined, "Pane is dead") {
		t.Fatalf("last lines = %q", got.LastLines)
	}
	for _, s := range snap.Sessions {
		if s.SessionID == rec.ID {
			t.Fatalf("an ended session must not be listed as a live agent: %+v", s)
		}
	}
	// and it is still on record for the next look, until the user removes it
	again := e.col.loadManaged()
	if len(again) != 1 || again[0].ID != rec.ID {
		t.Fatalf("record dropped: %+v", again)
	}
}

func TestSpawnedSessionWhoseTmuxIsGoneIsStillListed(t *testing.T) {
	e := newEnv(t)
	rec := endedRecord(t, e, "gone-d4e5f6", "claude")
	e.runner.sessions = ""
	e.runner.panes = ""

	snap := e.col.Snapshot(context.Background())
	got := endedByID(snap, rec.ID)
	if got == nil || !got.Gone || got.ExitStatus != nil {
		t.Fatalf("a session whose tmux is gone must show as ended with no exit status, got %+v", got)
	}
	if len(e.col.loadManaged()) != 1 {
		t.Fatalf("record dropped silently")
	}
}

func TestRemoveEndedSessionKillsOnlyThatSessionAndDropsTheRecord(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, userTok, err := e.store.AddUser("tiew", "tiew")
	if err != nil {
		t.Fatal(err)
	}
	rec := endedRecord(t, e, "old-111111", "codex")
	keep := endedRecord(t, e, "other-222222", "codex")
	e.runner.sessions = rec.TmuxSession + "\t1\n" + keep.TmuxSession + "\t1\n"
	e.runner.panes = rec.TmuxSession + "\tagent\t1\tcodex\t0\t/x\t1\t0\n" + keep.TmuxSession + "\tagent\t1\tcodex\t0\t/x\t1\t0\n"

	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/"+rec.ID+"/remove", userTok, ""); code != 403 {
		t.Fatalf("user remove = %d %s, want 403", code, raw)
	}
	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/ws-nosuch-000000/remove", admin, ""); code != 404 {
		t.Fatalf("unknown remove = %d %s, want 404", code, raw)
	}
	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/"+rec.ID+"/remove", admin, ""); code != 200 {
		t.Fatalf("admin remove = %d %s", code, raw)
	}
	var kills []string
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "kill-session" {
			kills = append(kills, strings.Join(c, " "))
		}
	}
	if len(kills) != 1 || kills[0] != "kill-session -t ="+rec.TmuxSession {
		t.Fatalf("kills = %v, want only %s", kills, rec.TmuxSession)
	}
	left := e.col.loadManaged()
	if len(left) != 1 || left[0].ID != keep.ID {
		t.Fatalf("records after remove = %+v", left)
	}
}

func TestRemoveRefusesASessionThatIsStillRunning(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	rec := endedRecord(t, e, "busy-333333", "codex")
	e.runner.sessions = rec.TmuxSession + "\t1\n"
	e.runner.panes = rec.TmuxSession + "\tagent\t1\tcodex\t77\t/x\t0\t\n"
	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/"+rec.ID+"/remove", admin, ""); code != 409 {
		t.Fatalf("remove running = %d %s, want 409", code, raw)
	}
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "kill-session" {
			t.Fatalf("a running agent was killed: %v", c)
		}
	}
}

// A user (non-admin) does not see what an admin's protected workspace left on
// screen.
func TestEndedSessionsOfAProtectedWorkspaceAreHiddenFromUsers(t *testing.T) {
	e := newEnv(t)
	_, userTok, _ := e.store.AddUser("tiew", "tiew")
	admin, _ := e.store.Enable("test")
	e.col.Workspaces = []workspaceEntry{{name: "aiagent", session: "aiagent", dir: "/repo", protected: true}}
	endedRecord(t, e, "secret-444444", "claude")

	_, m, raw := e.do(t, "GET", apiPrefix+"/snapshot", admin, "")
	if !strings.Contains(raw, "secret-444444") {
		t.Fatalf("admin snapshot lacks the ended session: %v", m)
	}
	_, _, raw = e.do(t, "GET", apiPrefix+"/snapshot", userTok, "")
	if strings.Contains(raw, "secret-444444") {
		t.Fatalf("user snapshot shows a protected workspace's ended session")
	}
}

// ---- a spawn that dies at once is an error, not "ok" ----

func TestSpawnThatExitsAtOnceReturnsItsLastLines(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	dir := t.TempDir()
	e.col.Workspaces = []workspaceEntry{{name: "aiagent", session: "aiagent", dir: dir, provider: "codex"}}
	e.runner.paneDead = true
	e.runner.deadPaneScreen = "Error: unexpected argument '--approve-for-me' found"
	var waits []time.Duration
	e.col.Sleep = func(d time.Duration) { waits = append(waits, d) }

	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/sessions", admin, `{"workspace":"aiagent","provider":"codex","worktree":false,"prompt":"hi"}`)
	if code == 200 {
		t.Fatalf("a session that exited at once was reported ok: %s", raw)
	}
	msg, _ := m["message"].(string)
	if !strings.Contains(msg, "unexpected argument '--approve-for-me'") {
		t.Fatalf("message %q does not carry the pane's last lines", msg)
	}
	// it waited before looking, so a CLI that needs a moment is not misjudged
	if len(waits) == 0 || waits[len(waits)-1] < 2*time.Second {
		t.Fatalf("no wait of ~3s before the liveness check: %v", waits)
	}
}

func TestMissionFallbackSpawnThatExitsAtOnceIsAnError(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	dir := t.TempDir()
	e.col.Workspaces = []workspaceEntry{{name: "example-assistant", session: "core", dir: dir, provider: "codex"}}
	e.runner.paneDead = true
	e.runner.deadPaneScreen = "codex: not logged in"

	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/missions", admin, `{"provider":"codex","task":"เริ่มงาน"}`)
	if code == 200 {
		t.Fatalf("mission fallback reported ok for a session that exited: %s", raw)
	}
	msg, _ := m["message"].(string)
	if !strings.Contains(msg, "codex: not logged in") {
		t.Fatalf("message %q does not carry the pane's last lines", msg)
	}
}

func TestSpawnThatStaysUpIsOK(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	e.col.Workspaces = []workspaceEntry{{name: "aiagent", session: "aiagent", dir: dir, provider: "codex"}}
	f := false
	if _, err := e.col.CreateSession(context.Background(), CreateSessionRequest{Workspace: "aiagent", Provider: "codex", Worktree: &f}); err != nil {
		t.Fatalf("a running session must be ok: %v", err)
	}
}

// ---- Codex asks whether to trust a folder; spawn answers it beforehand ----

func TestCodexSpawnTrustsItsFolderInCodexConfig(t *testing.T) {
	e := newEnv(t)
	root := t.TempDir()
	dir := filepath.Join(root, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.col.TrustedRoots = func() []string { return []string{root} }
	e.col.Workspaces = []workspaceEntry{{name: "aiagent", session: "aiagent", dir: dir, provider: "codex"}}
	cfg := filepath.Join(e.home, ".codex", "config.toml")
	orig := "model = \"gpt-5.5\"\n\n[projects.\"/elsewhere\"]\ntrust_level = \"trusted\"\n"
	writeFile(t, cfg, orig)

	f := false
	for i := 0; i < 2; i++ {
		if _, err := e.col.CreateSession(context.Background(), CreateSessionRequest{Workspace: "aiagent", Provider: "codex", Worktree: &f}); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(cfg)
	got := string(b)
	if !strings.HasPrefix(got, orig) {
		t.Fatalf("existing config changed:\n%s", got)
	}
	section := "[projects." + tomlQuote(dir) + "]\ntrust_level = \"trusted\"\n"
	if strings.Count(got, section) != 1 {
		t.Fatalf("want exactly one trust section for %s, got:\n%s", dir, got)
	}
}

func TestCodexTrustLeavesFoldersOutsideTheRootsAndExistingAnswersAlone(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".codex", "config.toml")
	root := t.TempDir()
	in := filepath.Join(root, "a")
	_ = os.MkdirAll(in, 0o755)

	// outside every root: nothing is written
	if _, err := EnsureCodexTrusted(home, t.TempDir(), []string{root}); err != ErrNotUnderRoot {
		t.Fatalf("outside root err = %v", err)
	}
	if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Fatalf("config written for a folder outside the roots")
	}
	// the owner said no to this folder: that answer stands
	no := "[projects." + tomlQuote(in) + "]\ntrust_level = \"untrusted\"\n"
	writeFile(t, cfg, no)
	if _, err := EnsureCodexTrusted(home, in, []string{root}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cfg); string(b) != no {
		t.Fatalf("an explicit answer was overwritten:\n%s", b)
	}
	// an inline projects table cannot take a new [projects."x"] section
	inline := "projects = { \"/x\" = { trust_level = \"trusted\" } }\n"
	writeFile(t, cfg, inline)
	if _, err := EnsureCodexTrusted(home, in, []string{root}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cfg); string(b) != inline {
		t.Fatalf("an inline projects table was broken:\n%s", b)
	}
}

func TestTomlQuoteEscapes(t *testing.T) {
	if got := tomlQuote(`/a "b"\c`); got != `"/a \"b\"\\c"` {
		t.Fatalf("tomlQuote = %s", got)
	}
}
