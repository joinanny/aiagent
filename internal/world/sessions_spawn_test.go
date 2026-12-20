package world

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.email", "test@example.invalid")
	runGit("config", "user.name", "test")
	writeFile(t, filepath.Join(dir, "README.md"), "hello\n")
	runGit("add", "README.md")
	runGit("commit", "-q", "-m", "init")
	return dir
}

// hybridRunner executes real git commands while mocking tmux/agcmd calls.
type hybridRunner struct {
	*fakeRunner
}

func (h hybridRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == "git" {
		return ExecRunner{}.Run(ctx, name, args...)
	}
	return h.fakeRunner.Run(ctx, name, args...)
}

func TestCodexDetectedLiveOnMacOSViaTmuxPaneCwd(t *testing.T) {
	e := newEnv(t)
	// Simulate macOS: no /proc directory.
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")

	realDir := filepath.Join(t.TempDir(), "real-proj")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(t.TempDir(), "proj-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}

	e.runner.sessions = "codex-box\t1760000000\n"
	e.runner.panes = "codex-box\tagent\t1\tcodex\t9876\t" + linkDir + "\n"

	rollout := filepath.Join(e.home, ".codex", "sessions", "2026", "11", "29", "rollout-2026-11-29-1.jsonl")
	now := e.col.Now().UTC().Format(time.RFC3339)
	lines := strings.Join([]string{
		agyJSON(t, map[string]any{
			"timestamp": now, "type": "session_meta",
			"payload": map[string]any{"id": "codex-mac-1", "timestamp": now, "cwd": realDir},
		}),
		agyJSON(t, map[string]any{
			"timestamp": now, "type": "turn_context",
			"payload": map[string]any{"model": "gpt-5.3-codex"},
		}),
		agyJSON(t, map[string]any{
			"timestamp": now, "type": "response_item",
			"payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "เช็กโค้ดให้หน่อย"}}},
		}),
		agyJSON(t, map[string]any{
			"timestamp": now, "type": "response_item",
			"payload": map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "เช็กเรียบร้อยครับ"}}},
		}),
	}, "\n") + "\n"
	writeFile(t, rollout, lines)

	snap := e.col.Snapshot(context.Background())
	var found *Session
	for i := range snap.Sessions {
		if snap.Sessions[i].SessionID == "codex-mac-1" {
			found = &snap.Sessions[i]
		}
	}
	if found == nil {
		t.Fatalf("codex session missing from snapshot: %+v", snap.Sessions)
	}
	if !found.Live || found.Pid != 9876 || found.LiveEvidence != "processCwd" {
		t.Fatalf("codex session not live via tmux cwd: %+v", found)
	}
	if found.Model != "gpt-5.3-codex" {
		t.Fatalf("Model = %q, want gpt-5.3-codex", found.Model)
	}
	msgs, err := e.col.Messages(context.Background(), "codex-mac-1", 10)
	if err != nil || len(msgs) != 2 || msgs[0].Text != "เช็กโค้ดให้หน่อย" || msgs[1].Text != "เช็กเรียบร้อยครับ" {
		t.Fatalf("codex messages = %+v, err=%v", msgs, err)
	}
}

func TestCreateSessionWorktreeAutoModeAndMessaging(t *testing.T) {
	e := newEnv(t)
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")
	e.col.Sleep = func(time.Duration) {}
	e.col.Runner = hybridRunner{e.runner}

	repo := initTestGitRepo(t)
	e.col.Workspaces = []workspaceEntry{{name: "aiagent", session: "aiagent", dir: repo, provider: "claude"}}
	admin, _ := e.store.Enable("test")

	// 1) Spawn Codex session with worktree (default true) and initial prompt
	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/sessions", admin, `{"workspace":"aiagent","provider":"codex","name":"fix-sse","prompt":"แก้โค้ดให้ที"}`)
	if code != 200 {
		t.Fatalf("create codex session = %d %s", code, raw)
	}
	det := m["details"].(map[string]any)
	workDir := det["workDir"].(string)
	branch := det["branch"].(string)
	tmuxName := det["tmuxSession"].(string)
	if !strings.HasPrefix(branch, "aiagent/fix-sse-") {
		t.Fatalf("branch = %q", branch)
	}
	if fi, err := os.Stat(filepath.Join(workDir, "README.md")); err != nil || fi.IsDir() {
		t.Fatalf("worktree checkout missing at %s: %v", workDir, err)
	}
	// Verify tmux new-session argv includes codex auto flags and prompt
	tmuxCalls := e.runner.callsTo("tmux")
	var newSessArgs []string
	for _, c := range tmuxCalls {
		if len(c) > 0 && c[0] == "new-session" {
			newSessArgs = c
		}
	}
	joined := strings.Join(newSessArgs, " ")
	for _, want := range []string{"-s " + tmuxName, "-n agent", "-c " + workDir, "--approve-for-me", "แก้โค้ดให้ที"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("tmux new-session argv missing %q: %v", want, newSessArgs)
		}
	}
	// Codex 0.172 refuses --sandbox next to --approve-for-me (exit 2,
	// 2026-12-06), and --approve-for-me already runs in workspace-write
	if strings.Contains(joined, "--sandbox") {
		t.Fatalf("--sandbox with --approve-for-me: codex exits at once: %v", newSessArgs)
	}

	// Simulate the live managed codex tmux pane + its rollout transcript
	e.runner.sessions = tmuxName + "\t1760000000\n"
	e.runner.panes = tmuxName + "\tagent\t1\tcodex\t5555\t" + workDir + "\n"
	now := e.col.Now().UTC().Format(time.RFC3339)
	rollout := filepath.Join(e.home, ".codex", "sessions", "2026", "11", "29", "rollout-managed-1.jsonl")
	writeFile(t, rollout, strings.Join([]string{
		agyJSON(t, map[string]any{"timestamp": now, "type": "session_meta", "payload": map[string]any{"id": "codex-wt-1", "timestamp": now, "cwd": workDir}}),
		agyJSON(t, map[string]any{"timestamp": now, "type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "แก้โค้ดให้ที"}}}}),
		agyJSON(t, map[string]any{"timestamp": now, "type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "กำลังแก้ครับ"}}}}),
	}, "\n")+"\n")

	e.col.invalidate()
	snap := e.col.Snapshot(context.Background())
	var cs *Session
	for i := range snap.Sessions {
		if snap.Sessions[i].SessionID == "codex-wt-1" {
			cs = &snap.Sessions[i]
		}
	}
	if cs == nil || !cs.Live || cs.MessageVia != "managed" || cs.StopVia != "managedStop" || cs.GitBranch != branch {
		t.Fatalf("managed codex session not wired properly: %+v", cs)
	}

	// Send follow-up message through web API and verify delivery acked via rollout
	e.runner.afterType = func() {
		appendFile(t, rollout, agyJSON(t, map[string]any{
			"timestamp": e.col.Now().UTC().Add(time.Second).Format(time.RFC3339),
			"type":      "response_item",
			"payload":   map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "รันเทสต์ด้วย"}}},
		})+"\n")
	}
	e.svc.lastWrite = time.Time{}
	code, m2, raw2 := e.do(t, "POST", apiPrefix+"/sessions/codex-wt-1/message", admin, `{"message":"รันเทสต์ด้วย"}`)
	if code != 200 {
		t.Fatalf("message managed codex = %d %s", code, raw2)
	}
	if d := m2["details"].(map[string]any); d["delivery"] != DeliveryAcked {
		t.Fatalf("delivery = %v, want acked", d["delivery"])
	}

	// 2) Verify Claude and Agy spawn argv use auto mode
	binCl, argsCl := e.col.spawnArgv("claude", "my-task", "hello")
	if binCl == "" || !strings.Contains(strings.Join(argsCl, " "), "--permission-mode auto") || !strings.Contains(strings.Join(argsCl, " "), "--name my-task") {
		t.Fatalf("claude spawnArgv = %q %v", binCl, argsCl)
	}
	binAgy, argsAgy := e.col.spawnArgv("agy", "", "hello")
	if binAgy == "" || strings.Join(argsAgy, " ") != "--mode accept-edits --model gemini-4-hydrogen-medium -i hello" {
		t.Fatalf("agy spawnArgv = %q %v", binAgy, argsAgy)
	}

	// 3) Stop managed session kills tmux session
	e.svc.lastWrite = time.Time{}
	code, _, rawStop := e.do(t, "POST", apiPrefix+"/sessions/codex-wt-1/stop", admin, `{}`)
	if code != 200 {
		t.Fatalf("stop managed = %d %s", code, rawStop)
	}
	killed := false
	for _, c := range e.runner.callsTo("tmux") {
		if len(c) >= 3 && c[0] == "kill-session" && c[2] == "="+tmuxName {
			killed = true
		}
	}
	if !killed {
		t.Fatalf("expected tmux kill-session for %s, calls=%v", tmuxName, e.runner.callsTo("tmux"))
	}
}

func TestMissionByProviderSpawnsCodexWorktreeWhenNoneRunning(t *testing.T) {
	e := newEnv(t)
	e.col.Runner = hybridRunner{e.runner}
	repo := initTestGitRepo(t)
	e.col.Workspaces = []workspaceEntry{{name: "aiagent", session: "aiagent", dir: repo, provider: "claude"}}
	admin, _ := e.store.Enable("test")

	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/missions", admin, `{"provider":"codex","task":"ตรวจบั๊กทั้งหมด"}`)
	if code != 200 {
		t.Fatalf("mission provider=codex fallback = %d %s", code, raw)
	}
	det := m["details"].(map[string]any)
	if det["provider"] != "codex" || det["sessionId"] == "" || det["branch"] == "" {
		t.Fatalf("expected spawned codex worktree session, got %v", det)
	}
}

func TestCreateSessionSecurityGates(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("anna", "")
	phone := pairDevice(t, e, admin)

	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions", "", `{"provider":"codex"}`); code != 401 {
		t.Fatalf("no token = %d, want 401", code)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions", user, `{"provider":"codex"}`); code != 403 {
		t.Fatalf("user token = %d, want 403", code)
	}
	// an admin's phone may open a session (owner, 2026-12-03: the app's New
	// session screen); the gate must not refuse it. A user's phone is still
	// refused (TestAdminPhoneMayOpenSessionsAndJobs).
	if _, _, raw := e.do(t, "POST", apiPrefix+"/sessions", phone, `{"provider":"codex"}`); strings.Contains(raw, "AIAGENT_DEVICE_FORBIDDEN") {
		t.Fatalf("admin phone token refused by the device gate: %s", raw)
	}
	e.svc.lastWrite = time.Time{}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions", admin, `{"provider":"llama"}`); code != 400 {
		t.Fatalf("bad provider = %d, want 400", code)
	}
	e.svc.lastWrite = time.Time{}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions", admin, `{"workspace":"unknown","provider":"codex"}`); code != 400 {
		t.Fatalf("unknown workspace = %d, want 400", code)
	}
}
