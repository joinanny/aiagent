package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joinanny/aiagent/internal/world"
)

func TestGitCredentialAnswersOnlyItsOwnHost(t *testing.T) {
	dir := t.TempDir()
	svc := &world.Service{Store: world.NewStore(dir)}
	if _, err := svc.AddVault("gl", "gitlab", "push code", "EXAMPLE_0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "aiagent")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	ask := func(op, in string) string {
		c := exec.Command(bin, "git-credential", "--state-dir", dir, "--name", "gl", op)
		c.Stdin = strings.NewReader(in)
		c.Env = os.Environ()
		out, _ := c.Output()
		return string(out)
	}
	if got := ask("get", "protocol=https\nhost=gitlab.com\n\n"); !strings.Contains(got, "password=EXAMPLE_0123456789abcdef") {
		t.Fatalf("own host: %q", got)
	}
	for _, in := range []string{"protocol=https\nhost=evil.example\n\n", "protocol=http\nhost=gitlab.com\n\n", "protocol=https\nhost=github.com\n\n", ""} {
		if got := ask("get", in); got != "" {
			t.Errorf("%q answered %q", in, got)
		}
	}
	if got := ask("store", "protocol=https\nhost=gitlab.com\n\n"); got != "" {
		t.Errorf("store answered %q", got)
	}
}

// In a room the helper runs as the room's OS user with no --state-dir (owner,
// 2026-12-09: demo-git): it must read the room's own vault, the one the
// room's instance keeps under its home, and not root's.
func TestGitCredentialInARoomReadsTheRoomsVault(t *testing.T) {
	home := t.TempDir()
	room := &world.Service{Store: world.NewStore(filepath.Join(home, ".local", "state", "aiagent"))}
	if _, err := room.AddVault("demo-git", "github", "push code", "EXAMPLE_room_0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "aiagent")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "HOME=") && !strings.HasPrefix(kv, "AIAGENT_STATE_DIR=") && !strings.HasPrefix(kv, "XDG_STATE_HOME=") {
			env = append(env, kv)
		}
	}
	c := exec.Command(bin, "git-credential", "--name", "demo-git", "get")
	c.Env = append(env, "HOME="+home)
	c.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	out, _ := c.Output()
	if !strings.Contains(string(out), "password=EXAMPLE_room_0123456789abcdef") {
		t.Fatalf("room helper answered %q", out)
	}
}
