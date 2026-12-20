package world

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// keychainRunner answers `security` the way macOS does: exit 0 when the item
// is there, 44 when it is not. Everything else goes to the usual fake.
type keychainRunner struct {
	*fakeRunner
	has  bool
	asks [][]string
}

func (k *keychainRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == macSecurity {
		k.asks = append(k.asks, args)
		if k.has {
			return []byte(`keychain: "/Users/x/Library/Keychains/login.keychain-db"`), nil
		}
		return []byte("security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain."), errors.New("exit status 44")
	}
	return k.fakeRunner.Run(ctx, name, args...)
}

// withAgentBox points agentBox at path for one test.
func withAgentBox(t *testing.T, path string) {
	t.Helper()
	old := agentBox
	agentBox = path
	t.Cleanup(func() { agentBox = old })
}

func TestAgyLoginRunsTheCLIItselfWhereThereIsNoBox(t *testing.T) {
	e := newEnv(t)
	withAgentBox(t, filepath.Join(e.dir, "no-such-agent-box.sh"))
	t.Setenv("AIAGENT_AGY", "/opt/bin/agy")
	bin, args, err := e.col.loginArgv("agy", "")
	if err != nil || bin != "/opt/bin/agy" || len(args) != 0 {
		t.Fatalf("got %q %q %v, want the agy binary with no arguments", bin, args, err)
	}
	if _, err := e.col.StartLogin(context.Background(), "agy", ""); err != nil {
		t.Fatal(err)
	}
	var started []string
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "new-session" {
			started = c[:slices.Index(c, ";")] // the pane's own command, before tmux's remain-on-exit
		}
	}
	if len(started) == 0 || started[len(started)-1] != "/opt/bin/agy" || slices.Contains(started, "login") {
		t.Fatalf("the sign-in pane runs %q", started)
	}
}

func TestAgyLoginFindsTheCLIOnThePath(t *testing.T) {
	e := newEnv(t)
	withAgentBox(t, filepath.Join(e.dir, "no-such-agent-box.sh"))
	t.Setenv("AIAGENT_AGY", "")
	bin := filepath.Join(e.dir, "bin", "agy")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(bin))
	if got, _, err := e.col.loginArgv("agy", ""); err != nil || got != bin {
		t.Fatalf("got %q %v, want %q", got, err, bin)
	}
}

func TestAgyLoginKeepsTheBoxWhereItIsInstalled(t *testing.T) {
	e := newEnv(t)
	box := filepath.Join(e.dir, "agent-box.sh")
	if err := os.WriteFile(box, []byte("#!/bin/bash\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	withAgentBox(t, box)
	t.Setenv("AIAGENT_AGY", "/opt/bin/agy")
	bin, args, err := e.col.loginArgv("agy", "")
	if err != nil || bin != box || strings.Join(args, " ") != "agy login" {
		t.Fatalf("got %q %q %v, want the box with agy login", bin, args, err)
	}
}

func TestAgySignInIsReadFromTheMacKeychain(t *testing.T) {
	e := newEnv(t)
	k := &keychainRunner{fakeRunner: e.runner, has: true}
	e.col.Runner = k
	e.col.AgyKeychain = true
	if a := e.col.agyAccount(); !a.LoggedIn || a.Method != "Google" {
		t.Fatalf("a keychain sign-in was not seen: %+v", a)
	}
	if len(k.asks) == 0 {
		t.Fatal("the keychain was not asked")
	}
	for _, ask := range k.asks {
		if strings.Join(ask, " ") != "find-generic-password -s gemini -a antigravity" {
			t.Fatalf("asked the keychain %q; only the item's presence may be asked, never its secret", ask)
		}
	}
	if _, _, err := e.col.loginArgv("agy", ""); err == nil {
		t.Fatal("a signed-in Antigravity started a second sign-in")
	}
	k.has = false
	if e.col.agySignedIn() {
		t.Fatal("no keychain item, no file: still signed in")
	}
}

func TestAgyKeychainIsNotAskedOffTheMac(t *testing.T) {
	e := newEnv(t)
	k := &keychainRunner{fakeRunner: e.runner, has: true}
	e.col.Runner = k
	if e.col.agySignedIn() || len(k.asks) != 0 {
		t.Fatalf("signed in %v after %d keychain asks with the keychain off", e.col.agySignedIn(), len(k.asks))
	}
	// the file a keyring-less host keeps still counts, on the Mac as well
	e.col.AgyKeychain = true
	k.has = false
	if err := os.MkdirAll(filepath.Dir(e.col.agyTokenPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.col.agyTokenPath(), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !e.col.agySignedIn() {
		t.Fatal("the token file was not seen")
	}
}

func TestAgyPanePassesTheFirstRunColourScreen(t *testing.T) {
	e := newEnv(t)
	screen := "Welcome to Antigravity CLI!\n\nChoose your color scheme:\n  > terminal\n    light\n    [Next]\n  ↑/↓ Navigate · enter Confirm"
	if e.col.agyPane(context.Background(), loginSessions["agy"], screen) {
		t.Fatal("the pane was closed before any sign-in")
	}
	var keys [][]string
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "send-keys" {
			keys = append(keys, c)
		}
	}
	if len(keys) != 1 || keys[0][len(keys[0])-1] != "Enter" {
		t.Fatalf("keys sent: %q", keys)
	}
}
