package world

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// format-after-edit (PostToolUse) and guard-secrets for writes, owner
// 2026-12-10. Both are hooks: they hold whether or not the model remembers.

func editEvent(tool, path string) string {
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PostToolUse", "tool_name": tool, "tool_input": map[string]any{"file_path": path}, "cwd": filepath.Dir(path)})
	return string(b)
}

// fakeTool puts an executable shell script named name in a new PATH folder
// and returns the env that puts it first.
func fakeTool(t *testing.T, dir, name, body string) []string {
	t.Helper()
	writeFile(t, filepath.Join(dir, name), "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{"PATH=" + dir + ":" + os.Getenv("PATH")}
}

func TestFormatAfterEditGofmtsOnlyTheEditedFile(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not installed")
	}
	script := hookScript(t, "format-after-edit")
	dir := t.TempDir()
	messy := "package x\nfunc  F( ) {\n}\n"
	writeFile(t, filepath.Join(dir, "a.go"), messy)
	writeFile(t, filepath.Join(dir, "b.go"), messy)
	out, se, code := runHook(t, script, nil, editEvent("Edit", filepath.Join(dir, "a.go")))
	if code != 0 || out != "" || se != "" {
		t.Fatalf("must be silent on success: exit %d %q %q", code, out, se)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.go")); string(b) != "package x\n\nfunc F() {\n}\n" {
		t.Fatalf("a.go = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "b.go")); string(b) != messy {
		t.Fatalf("another file was touched: %q", b)
	}
}

func TestFormatAfterEditSkipsWhatItShouldNotTouch(t *testing.T) {
	script := hookScript(t, "format-after-edit")
	dir, bin := t.TempDir(), t.TempDir()
	mark := filepath.Join(dir, "ran")
	env := fakeTool(t, bin, "gofmt", `echo ran >> `+mark)
	env = append(env, fakeTool(t, bin, "ruff", `echo ran >> `+mark)...)
	for name, setup := range map[string]func() string{
		"unknown type":  func() string { writeFile(t, filepath.Join(dir, "a.txt"), "x"); return filepath.Join(dir, "a.txt") },
		"missing file":  func() string { return filepath.Join(dir, "none.go") },
		"a directory":   func() string { _ = os.Mkdir(filepath.Join(dir, "d.go"), 0o755); return filepath.Join(dir, "d.go") },
		"relative path": func() string { return "a.go" },
		"a symlink": func() string {
			writeFile(t, filepath.Join(dir, "real.go"), "package x\n")
			_ = os.Symlink(filepath.Join(dir, "real.go"), filepath.Join(dir, "link.go"))
			return filepath.Join(dir, "link.go")
		},
		"a credential file": func() string {
			writeFile(t, filepath.Join(dir, ".env.py"), "x=1\n")
			return filepath.Join(dir, ".env.py")
		},
	} {
		p := setup()
		if o, se, code := runHook(t, script, env, editEvent("Write", p)); code != 0 || o != "" || se != "" {
			t.Errorf("%s: exit %d %q %q, want silent 0", name, code, o, se)
		}
		if _, err := os.Stat(mark); err == nil {
			t.Errorf("%s: a formatter ran", name)
			os.Remove(mark)
		}
	}
	// garbage and other tools: silent, exit 0 (a formatter must never fail a turn)
	for _, in := range []string{"garbage", `{"tool_name":"Read","tool_input":{"file_path":"/x/a.go"}}`} {
		if o, se, code := runHook(t, script, env, in); code != 0 || o+se != "" {
			t.Errorf("%q: exit %d %q %q", in, code, o, se)
		}
	}
}

func TestFormatAfterEditUsesWhatTheProjectHasAndNeverInstalls(t *testing.T) {
	script := hookScript(t, "format-after-edit")
	root, bin := t.TempDir(), t.TempDir()
	mark := filepath.Join(root, "calls")
	// python: ruff first, black when there is no ruff, nothing when neither
	py := filepath.Join(root, "m.py")
	writeFile(t, py, "x=1\n")
	empty := t.TempDir()
	if _, _, code := runHook(t, script, []string{"PATH=" + empty}, editEvent("Edit", py)); code != 0 {
		t.Fatalf("no formatter: exit %d", code)
	}
	env := fakeTool(t, bin, "black", `echo "black $*" >> `+mark)
	runHook(t, script, env, editEvent("Edit", py))
	env = fakeTool(t, bin, "ruff", `echo "ruff $*" >> `+mark)
	runHook(t, script, env, editEvent("Edit", py))
	// shell
	sh := filepath.Join(root, "s.sh")
	writeFile(t, sh, "echo hi\n")
	env = fakeTool(t, bin, "shfmt", `echo "shfmt $*" >> `+mark)
	runHook(t, script, env, editEvent("Write", sh))
	// prettier only when the project has it in node_modules/.bin (never npx)
	js := filepath.Join(root, "web", "src", "a.ts")
	writeFile(t, js, "let a=1\n")
	runHook(t, script, env, editEvent("Write", js))
	pr := filepath.Join(root, "web", "node_modules", ".bin")
	writeFile(t, filepath.Join(pr, "prettier"), "#!/bin/sh\necho \"prettier $*\" >> "+mark+"\n")
	_ = os.Chmod(filepath.Join(pr, "prettier"), 0o755)
	runHook(t, script, env, editEvent("Write", js))
	b, _ := os.ReadFile(mark)
	want := []string{"black --quiet " + py, "ruff format " + py, "shfmt -w " + sh, "prettier --write " + js}
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(got) != len(want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("call %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestFormatAfterEditStopsAfterFiveSeconds(t *testing.T) {
	script := hookScript(t, "format-after-edit")
	dir, bin := t.TempDir(), t.TempDir()
	env := fakeTool(t, bin, "gofmt", "sleep 60")
	writeFile(t, filepath.Join(dir, "a.go"), "package x\n")
	start := time.Now()
	if _, _, code := runHook(t, script, env, editEvent("Edit", filepath.Join(dir, "a.go"))); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("took %s", d)
	}
}

func TestFormatAfterEditCodexPatchAndAgyShapes(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not installed")
	}
	script := hookScript(t, "format-after-edit")
	dir := t.TempDir()
	messy := "package x\nfunc  F( ) {\n}\n"
	want := "package x\n\nfunc F() {\n}\n"
	for name, in := range map[string]map[string]any{
		"codex apply_patch": {"cwd": dir, "tool_name": "apply_patch", "tool_input": map[string]any{"command": "*** Begin Patch\n*** Update File: p.go\n@@\n-x\n+y\n*** End Patch\n"}},
		"agy":               {"cwd": dir, "toolCall": map[string]any{"name": "replace_file_content", "args": map[string]any{"TargetFile": filepath.Join(dir, "p.go")}}},
	} {
		writeFile(t, filepath.Join(dir, "p.go"), messy)
		b, _ := json.Marshal(in)
		if o, se, code := runHook(t, script, nil, string(b)); code != 0 || o+se != "" {
			t.Fatalf("%s: exit %d %q %q", name, code, o, se)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "p.go")); string(got) != want {
			t.Errorf("%s: file = %q", name, got)
		}
	}
}

// ---- guard-secrets for writes ----

func hookGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git: %v %s", err, out)
	}
	writeFile(t, filepath.Join(repo, ".gitignore"), "local.cfg\n")
	return repo
}

func writeEv(tool, path, content, cwd string) string {
	in := map[string]any{"file_path": path}
	if tool == "Edit" {
		in["new_string"] = content
	} else {
		in["content"] = content
	}
	b, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": in, "cwd": cwd})
	return string(b)
}

func TestGuardBlocksWritesToCredentialFiles(t *testing.T) {
	script := hookScript(t, "guard-secrets")
	for _, p := range []string{"/work/app/.env", "/work/app/.env.production", "/home/u/.ssh/authorized_keys", "/home/u/.config/aiagent/env/a.env", "/work/k/server.pem", "/home/u/id_rsa", "/home/u/.npmrc", "/home/u/.pypirc"} {
		for _, tool := range []string{"Write", "Edit", "MultiEdit"} {
			if _, se, code := runHook(t, script, nil, writeEv(tool, p, "x", "/work")); code != 2 || !strings.Contains(se, "Blocked") {
				t.Errorf("%s %s: exit %d %q", tool, p, code, se)
			}
		}
	}
	for _, c := range []string{
		"echo FOO=1 > .env", "echo x >> ~/.ssh/authorized_keys", "printf a | tee id_ed25519", "cp /tmp/x server.pem",
		"cat <<EOF > .env.local\nA=1\nEOF", "sed -i s/a/b/ .env", "echo x > ~/.config/aiagent/env/a", "echo y>>.npmrc",
	} {
		if _, _, code := runHook(t, script, nil, bashEvent(c)); code != 2 {
			t.Errorf("%q: exit %d, want blocked", c, code)
		}
	}
	// ordinary writes stay possible
	for _, p := range []string{"/work/app/main.go", "/work/app/.env.example", "/work/app/README.md"} {
		if _, se, code := runHook(t, script, nil, writeEv("Write", p, "package x\n", "/work")); code != 0 {
			t.Errorf("%s blocked: %q", p, se)
		}
	}
	if _, _, code := runHook(t, script, nil, bashEvent("echo hi > out.txt")); code != 0 {
		t.Error("a plain redirect was blocked")
	}
}

func TestGuardBlocksSecretValuesInTrackedFilesButNotIgnoredOnes(t *testing.T) {
	script := hookScript(t, "guard-secrets")
	repo := hookGitRepo(t)
	generic := `api_key = "Zq8fK2mP9xR4tV7nB3cD6"` // no known prefix
	prefixed := "ghp_" + strings.Repeat("a1B2", 6)
	for _, c := range []string{generic, "export TOKEN=" + prefixed, "-----BEGIN RSA PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC"} {
		// a relative path, as the CLI often sends it
		for _, tool := range []string{"Write", "Edit"} {
			if _, se, code := runHook(t, script, nil, writeEv(tool, "conf.yml", c, repo)); code != 2 || strings.Contains(se, "Zq8f") || strings.Contains(se, prefixed) {
				t.Errorf("%s relative: exit %d %q", tool, code, se)
			}
			if _, _, code := runHook(t, script, nil, writeEv(tool, filepath.Join(repo, "conf.yml"), c, repo)); code != 2 {
				t.Errorf("%s absolute: exit %d", tool, code)
			}
		}
		if _, _, code := runHook(t, script, nil, writeEv("Write", "local.cfg", c, repo)); code != 0 {
			t.Errorf("an ignored file was blocked for %.12q", c)
		}
	}
	// shell writes carrying a secret value
	for _, cmd := range []string{
		`echo 'api_key = "Zq8fK2mP9xR4tV7nB3cD6"' > conf.yml`,
		"printf 'token=" + prefixed + "' | tee notes.txt",
		"cat > conf.yml <<EOF\nsecret: Zq8fK2mP9xR4tV7nB3cD6\nEOF",
		"sed -i 's/x/" + prefixed + "/' conf.yml",
	} {
		b, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": cmd}, "cwd": repo})
		if _, se, code := runHook(t, script, nil, string(b)); code != 2 || strings.Contains(se, prefixed) {
			t.Errorf("%q: exit %d %q", cmd, code, se)
		}
	}
	// ordinary content that only looks like config is fine
	for _, c := range []string{"password: requiredStringFieldName\n", "token = os.Getenv(\"TOKEN\")\n", "api_key: ${API_KEY}\n", "secret: <your secret here>\n", "func Token() string { return \"\" }\n"} {
		if _, se, code := runHook(t, script, nil, writeEv("Write", "conf.go", c, repo)); code != 0 {
			t.Errorf("%q blocked: %q", c, se)
		}
	}
}

func TestGuardFailsClosedOnWritesItCannotJudge(t *testing.T) {
	script := hookScript(t, "guard-secrets")
	secret := `api_key = "Zq8fK2mP9xR4tV7nB3cD6"`
	// a path in a repo whose state git cannot read: closed
	bad := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bad, ".git"), 0o755); err != nil { // not a real repo
		t.Fatal(err)
	}
	if _, _, code := runHook(t, script, nil, writeEv("Write", filepath.Join(bad, "c.yml"), secret, bad)); code != 2 {
		t.Errorf("an unreadable repo: exit %d, want 2", code)
	}
	// outside any repo: open for an ordinary room, closed for an external one
	plain := t.TempDir()
	if _, _, code := runHook(t, script, nil, writeEv("Write", filepath.Join(plain, "c.yml"), secret, plain)); code != 0 {
		t.Errorf("outside git, ordinary room: exit %d", code)
	}
	if _, _, code := runHook(t, script, nil, writeEv("Write", filepath.Join(plain, "c.yml"), secret, plain), "--strict"); code != 2 {
		t.Errorf("outside git, external room: exit %d, want 2", code)
	}
	// external: an ignored file is no excuse
	repo := hookGitRepo(t)
	if _, _, code := runHook(t, script, nil, writeEv("Write", "local.cfg", secret, repo), "--strict"); code != 2 {
		t.Errorf("external, ignored file: exit %d, want 2", code)
	}
	// a path that is not a string the guard can read, in a write tool: closed
	if _, _, code := runHook(t, script, nil, `{"tool_name":"Write","tool_input":{"file_path":{"x":1},"content":"a"}}`); code != 0 && code != 2 {
		t.Errorf("exit %d", code)
	}
}

// ---- wiring ----

func TestRoomHooksWireTheFormatterAfterEditAndNotOnStop(t *testing.T) {
	e, hooks := hooksRoomEnv(t)
	_, args := e.col.spawnArgv("claude", "", "hi")
	h, _ := json.Marshal(settingsOf(t, args)["hooks"])
	for _, want := range []string{`"PostToolUse"`, `"matcher":"Edit|Write|MultiEdit"`, filepath.Join(hooks, "format-after-edit")} {
		if !strings.Contains(string(h), want) {
			t.Fatalf("claude hooks lack %q: %s", want, h)
		}
	}
	if strings.Contains(string(h), `"Stop"`) {
		t.Fatalf("a Stop hook: %s", h)
	}
	_, args = e.col.spawnArgv("codex", "", "hi")
	j := strings.Join(args, " ")
	if !strings.Contains(j, "hooks.PostToolUse=") || !strings.Contains(j, filepath.Join(hooks, "format-after-edit")) {
		t.Fatalf("codex: %v", args)
	}
	e.col.spawnArgv("agy", "", "")
	b, _ := os.ReadFile(filepath.Join(e.col.ServiceHome, ".gemini", "config", "hooks.json"))
	if !strings.Contains(string(b), "PostToolUse") || !strings.Contains(string(b), filepath.Join(hooks, "format-after-edit")) {
		t.Fatalf("agy hooks.json: %s", b)
	}
}

// After /clear, `claude --continue` lands on the new empty session (measured
// on Claude Code 2.1.334); the SessionStart note is what carries the job over.
func TestHandoffNoteOnStartAndClearOnly(t *testing.T) {
	script := hookScript(t, "handoff-note")
	dir, home := t.TempDir(), t.TempDir()
	env := []string{"HOME=" + home}
	ev := func(src string) string {
		b, _ := json.Marshal(map[string]any{"hook_event_name": "SessionStart", "source": src, "cwd": dir})
		return string(b)
	}
	if o, se, code := runHook(t, script, env, ev("clear")); code != 0 || o+se != "" {
		t.Fatalf("no HANDOFF.md: exit %d %q %q", code, o, se)
	}
	writeFile(t, filepath.Join(dir, "HANDOFF.md"), "# Handoff\n")
	for _, src := range []string{"clear", "startup"} {
		o, se, code := runHook(t, script, env, ev(src))
		if code != 0 || se != "" || !strings.Contains(o, filepath.Join(dir, "HANDOFF.md")) || strings.Count(o, "\n") != 1 {
			t.Fatalf("%s: exit %d %q %q", src, code, o, se)
		}
	}
	if o, _, _ := runHook(t, script, env, ev("resume")); o != "" {
		t.Fatalf("a resumed session was told: %q", o)
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "HANDOFF.md"), old, old)
	if o, _, _ := runHook(t, script, env, ev("clear")); o != "" {
		t.Fatalf("a stale handoff was announced: %q", o)
	}
	// the room's ~/work is the fallback
	writeFile(t, filepath.Join(home, "work", "HANDOFF.md"), "x")
	if o, _, _ := runHook(t, script, env, ev("startup")); !strings.Contains(o, filepath.Join(home, "work", "HANDOFF.md")) {
		t.Fatalf("fallback: %q", o)
	}
}

func TestRoomClaudeHooksCarryTheHandoffNote(t *testing.T) {
	e, hooks := hooksRoomEnv(t)
	_, args := e.col.spawnArgv("claude", "", "hi")
	h, _ := json.Marshal(settingsOf(t, args)["hooks"])
	for _, want := range []string{`"SessionStart"`, `"matcher":"startup|clear"`, filepath.Join(hooks, "handoff-note")} {
		if !strings.Contains(string(h), want) {
			t.Fatalf("hooks lack %q: %s", want, h)
		}
	}
}
