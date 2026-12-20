package world

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// outsideRunner stands for the user's tmux server, which runs outside the
// service's unit: for run-shell, the read-only folder is writable to it.
type outsideRunner struct {
	dir  string
	cmds []string
}

func (r *outsideRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if len(args) != 2 || args[0] != "run-shell" {
		return nil, nil
	}
	r.cmds = append(r.cmds, args[1])
	_ = os.Chmod(r.dir, 0o755)
	defer os.Chmod(r.dir, 0o555)
	// tmux expands formats first: ## is a literal #
	return exec.CommandContext(ctx, "/bin/sh", "-c", strings.ReplaceAll(args[1], "##", "#")).CombinedOutput()
}

// A codex session spawned from the web in a folder under a trusted root sat
// on Codex's "trust this folder?" question on a systemd install: the service
// sees ~/.codex read-only, so adding the folder to config.toml failed. The
// edit is made through tmux, outside that sandbox, as logout is.
func TestCodexTrustIsWrittenWhenCodexFolderIsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	home, state := t.TempDir(), t.TempDir()
	root := filepath.Join(t.TempDir(), "srv")
	work := filepath.Join(root, "repo #1")
	_ = os.MkdirAll(work, 0o755)
	codexDir := filepath.Join(home, ".codex")
	cfg := filepath.Join(codexDir, "config.toml")
	writeFile(t, cfg, "model = \"gpt-5\"\n")
	_ = os.Chmod(cfg, 0o400) // a read-only mount: the file cannot be rewritten in place either
	if err := os.Chmod(codexDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(codexDir, 0o755) })

	r := &outsideRunner{dir: codexDir}
	var gotErr error
	var got []string
	c := &Collector{Runner: r, TmuxPath: "tmux", ServiceHome: home, Homes: []string{home}, StateDir: state,
		TrustedRoots: func() []string { return []string{root} },
		OnTrust:      func(_ string, changed []string, err error) { got, gotErr = changed, err }}
	c.trustCodexFolder(work)

	if gotErr != nil || len(got) == 0 {
		t.Fatalf("trust = %v, %v; want the folder added", got, gotErr)
	}
	if len(r.cmds) != 1 {
		t.Fatalf("run-shell calls = %q, want one", r.cmds)
	}
	b, _ := os.ReadFile(cfg)
	if !strings.HasPrefix(string(b), "model = \"gpt-5\"\n") || !strings.Contains(string(b), "[projects."+tomlQuote(work)+"]\ntrust_level = \"trusted\"\n") {
		t.Fatalf("config.toml =\n%s", b)
	}
	if fi, _ := os.Stat(cfg); fi.Mode().Perm() != 0o400 {
		t.Fatalf("config.toml mode = %v, want 0400 kept", fi.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(state, "staged", "*")); len(left) != 0 {
		t.Fatalf("staged copies left behind: %q", left)
	}
	if left, _ := filepath.Glob(filepath.Join(codexDir, "*aiagent*")); len(left) != 0 {
		t.Fatalf("temp files left in ~/.codex: %q", left)
	}
}

// When tmux cannot do it either, the reason reaches the audit, in Thai.
func TestCodexTrustThatCannotBeWrittenSaysWhy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	home, state := t.TempDir(), t.TempDir()
	root := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	writeFile(t, filepath.Join(codexDir, "config.toml"), "")
	_ = os.Chmod(filepath.Join(codexDir, "config.toml"), 0o400)
	_ = os.Chmod(codexDir, 0o555)
	t.Cleanup(func() { _ = os.Chmod(codexDir, 0o755) })
	var gotErr error
	c := &Collector{Runner: failRunner{os.ErrPermission}, TmuxPath: "tmux", ServiceHome: home, StateDir: state,
		TrustedRoots: func() []string { return []string{root} },
		OnTrust:      func(_ string, _ []string, err error) { gotErr = err }}
	work := filepath.Join(root, "w")
	_ = os.MkdirAll(work, 0o755)
	c.trustCodexFolder(work)
	if gotErr == nil || !strings.Contains(gotErr.Error(), "บันทึกการเชื่อถือโฟลเดอร์ของ Codex ไม่ได้") {
		t.Fatalf("err = %v, want the reason in Thai", gotErr)
	}
}
