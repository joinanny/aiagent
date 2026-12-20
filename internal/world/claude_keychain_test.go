package world

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSecurity plays macOS's security tool over an in-memory login keychain:
// find-generic-password -w, delete-generic-password, and add-generic-password
// typed on stdin to `security -i`. failAdd/failDelete make those refuse the
// way a keychain that needs a prompt it cannot show does.
type fakeSecurity struct {
	mu         sync.Mutex
	items      map[string]string // service + "/" + account
	failAdd    bool
	failDelete map[string]bool // by service
	argvs      []string
}

var fakeAddRE = regexp.MustCompile(`^add-generic-password -a "([^"]+)" -s "([^"]+)" -X ([0-9a-f]+)$`)

func (f *fakeSecurity) run(_ context.Context, stdin []byte, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.items == nil {
		f.items = map[string]string{}
	}
	f.argvs = append(f.argvs, strings.Join(args, " "))
	arg := func(flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	notFound := errors.New("security: The specified item could not be found in the keychain. (exit 44)")
	switch {
	case len(args) > 0 && args[0] == "find-generic-password":
		v, ok := f.items[arg("-s")+"/"+arg("-a")]
		if !ok {
			return nil, notFound
		}
		return []byte(v + "\n"), nil
	case len(args) > 0 && args[0] == "delete-generic-password":
		k := arg("-s") + "/" + arg("-a")
		if _, ok := f.items[k]; !ok {
			return nil, notFound
		}
		if f.failDelete[arg("-s")] {
			return []byte("SecKeychainItemDelete: User interaction is not allowed."), errors.New("exit 1")
		}
		delete(f.items, k)
		return nil, nil
	case len(args) == 1 && args[0] == "-i":
		line := strings.TrimSuffix(string(stdin), "\n")
		m := fakeAddRE.FindStringSubmatch(line)
		if m == nil || strings.Contains(line, "\n") {
			return []byte("bad command"), errors.New("exit 2")
		}
		if f.failAdd {
			return []byte("SecKeychainItemCreateFromContent: User interaction is not allowed."), errors.New("exit 1")
		}
		k := m[2] + "/" + m[1]
		if _, ok := f.items[k]; ok {
			return []byte("The specified item already exists in the keychain."), errors.New("exit 45")
		}
		raw, err := hex.DecodeString(m[3])
		if err != nil {
			return nil, err
		}
		f.items[k] = string(raw)
		return nil, nil
	}
	return nil, errors.New("unexpected security call: " + strings.Join(args, " "))
}

func (f *fakeSecurity) item(service string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.items[service+"/claude-code-user"]
	return v, ok
}

const kcService = "Claude Code-credentials"

// macEnv is a Mac instance whose web sign-in landed in the file while the
// keychain kept the old account (the v1.23.0 state).
func macEnv(t *testing.T) (*env, *fakeSecurity, string) {
	t.Helper()
	e := newEnv(t)
	sec := &fakeSecurity{items: map[string]string{kcService + "/claude-code-user": credsJSON("tok-old", "default_claude_max_20x")}}
	e.col.ClaudeSecurity = sec.run
	e.col.ClaudeKeychain = func(service, account string) ([]byte, bool) {
		out, err := sec.run(context.Background(), nil, "find-generic-password", "-a", account, "-w", "-s", service)
		return out, err == nil
	}
	file := filepath.Join(e.home, ".claude", ".credentials.json")
	writeFile(t, file, credsJSON("tok-new", "default_claude_max_5x"))
	return e, sec, file
}

func inUse(t *testing.T, e *env) ClaudeLogin {
	t.Helper()
	l, ok := e.col.claudeCreds().Current()
	if !ok {
		t.Fatal("no sign-in in use")
	}
	return l
}

// TestUseWebLoginReplacesStaleKeychainItem: the owner's web sign-in ends up
// the one Claude Code uses: the stale keychain item is kept as a backup item,
// replaced by a new item holding the web login, and the plaintext file goes.
// The secret only ever travels on stdin, never in an argv.
func TestUseWebLoginReplacesStaleKeychainItem(t *testing.T) {
	e, sec, file := macEnv(t)
	if got := inUse(t, e); got.Key != ClaudeAccountKey("tok-old") {
		t.Fatalf("precondition: in use %+v", got)
	}
	l, err := e.col.UseClaudeFileLogin(context.Background(), ClaudeAccountKey("tok-new"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Where != "keychain" || l.Key != ClaudeAccountKey("tok-new") {
		t.Fatalf("result = %+v", l)
	}
	if v, _ := sec.item(kcService); v != credsJSON("tok-new", "default_claude_max_5x") {
		t.Fatalf("keychain item = %q", v)
	}
	if v, _ := sec.item(kcService + ".aiagent-backup"); v != credsJSON("tok-old", "default_claude_max_20x") {
		t.Fatalf("backup item = %q", v)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("credentials file left behind: %v", err)
	}
	if got := inUse(t, e); got.Where != "keychain" || got.Key != ClaudeAccountKey("tok-new") {
		t.Fatalf("in use %+v", got)
	}
	for _, a := range sec.argvs {
		if strings.Contains(a, "tok-") || strings.Contains(a, hex.EncodeToString([]byte("tok-"))) {
			t.Fatalf("secret in argv: %q", a)
		}
	}
	if a := e.col.claudeAccount(context.Background()); len(a.Logins) != 0 {
		t.Fatalf("still two logins: %+v", a.Logins)
	}
}

// TestUseWebLoginWhenKeychainRefusesNewItem: a keychain that lets the stale
// item go but refuses a new one (locked, no prompt possible) still ends with
// Claude Code on the web login: with no item it reads the file, kept.
func TestUseWebLoginWhenKeychainRefusesNewItem(t *testing.T) {
	e, sec, file := macEnv(t)
	sec.items[kcService+".aiagent-backup/claude-code-user"] = "older backup"
	sec.failAdd = true
	_, err := e.col.UseClaudeFileLogin(context.Background(), ClaudeAccountKey("tok-new"))
	if err == nil {
		// the backup could not be written: nothing may be deleted
		t.Fatal("no error although the backup was refused")
	}
	if v, _ := sec.item(kcService); v != credsJSON("tok-old", "default_claude_max_20x") {
		t.Fatalf("stale item touched without a backup: %q", v)
	}

	// the backup goes in, the new item does not
	sec.failAdd = false
	delete(sec.items, kcService+".aiagent-backup/claude-code-user")
	refuseAfter := 1
	orig := e.col.ClaudeSecurity
	e.col.ClaudeSecurity = func(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-i" {
			if refuseAfter == 0 {
				return []byte("User interaction is not allowed."), errors.New("exit 1")
			}
			refuseAfter--
		}
		return orig(ctx, stdin, args...)
	}
	l, err := e.col.UseClaudeFileLogin(context.Background(), ClaudeAccountKey("tok-new"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Where != "file" || l.Key != ClaudeAccountKey("tok-new") {
		t.Fatalf("result = %+v", l)
	}
	if _, ok := sec.item(kcService); ok {
		t.Fatal("stale item still there")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("file gone although it is the login in use: %v", err)
	}
	if got := inUse(t, e); got.Where != "file" || got.Key != ClaudeAccountKey("tok-new") {
		t.Fatalf("in use %+v", got)
	}
}

// TestUseWebLoginRefusals: nothing changes when the stale item cannot be
// removed, when the page showed another login than the file holds now, or
// where there is no macOS keychain.
func TestUseWebLoginRefusals(t *testing.T) {
	t.Run("stale item cannot be deleted", func(t *testing.T) {
		e, sec, file := macEnv(t)
		sec.failDelete = map[string]bool{kcService: true}
		if _, err := e.col.UseClaudeFileLogin(context.Background(), ClaudeAccountKey("tok-new")); err == nil || !strings.Contains(err.Error(), "Keychain") {
			t.Fatalf("err = %v", err)
		}
		if v, _ := sec.item(kcService); v != credsJSON("tok-old", "default_claude_max_20x") {
			t.Fatalf("item = %q", v)
		}
		if _, err := os.Stat(file); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("file changed since the page was drawn", func(t *testing.T) {
		e, sec, _ := macEnv(t)
		_, err := e.col.UseClaudeFileLogin(context.Background(), ClaudeAccountKey("tok-other"))
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != 409 {
			t.Fatalf("err = %v", err)
		}
		if len(sec.argvs) != 0 || len(sec.items) != 1 {
			t.Fatalf("security calls = %q", sec.argvs)
		}
	})
	t.Run("no macOS keychain", func(t *testing.T) {
		e, _, _ := macEnv(t)
		e.col.ClaudeSecurity = nil
		if _, err := e.col.UseClaudeFileLogin(context.Background(), ClaudeAccountKey("tok-new")); err == nil {
			t.Fatal("no error on a machine without a keychain")
		}
	})
}

// TestClaudeWebSignInSwitchesKeychain: the end of a web sign-in that landed
// in the file switches Claude Code to it with no further step; a file older
// than the sign-in (a leftover) never replaces the keychain.
func TestClaudeWebSignInSwitchesKeychain(t *testing.T) {
	e, sec, file := macEnv(t)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	e.col.claudeLoginAt = time.Now().Add(-time.Minute)
	e.runner.relayUp, e.runner.paneDead = true, true // the CLI ended with status 0
	if f := e.col.loginFlow(context.Background(), "claude"); f != nil {
		t.Fatalf("flow = %+v", f)
	}
	if v, _ := sec.item(kcService); v != credsJSON("tok-old", "default_claude_max_20x") {
		t.Fatalf("a leftover file replaced the keychain: %q", v)
	}

	now := time.Now()
	if err := os.Chtimes(file, now, now); err != nil {
		t.Fatal(err)
	}
	e.col.claudeLoginAt = now.Add(-time.Minute)
	e.runner.relayUp = true
	_ = e.col.loginFlow(context.Background(), "claude")
	if got := inUse(t, e); got.Key != ClaudeAccountKey("tok-new") {
		t.Fatalf("in use after the web sign-in: %+v", got)
	}
}

// TestUseWebLoginRoute: the Accounts page's button, admin only, answers no
// secret.
func TestUseWebLoginRoute(t *testing.T) {
	e, _, _ := macEnv(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	code, _, raw := e.do(t, "POST", apiPrefix+"/accounts/claude/keychain", admin, `{"key":"`+ClaudeAccountKey("tok-new")+`"}`)
	if code != 200 || strings.Contains(raw, "tok-") || !strings.Contains(raw, `"where":"keychain"`) {
		t.Fatalf("%d %s", code, raw)
	}
}
