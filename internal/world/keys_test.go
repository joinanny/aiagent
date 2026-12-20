package world

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// nextKeys clears the key limiter, the way nextWrite clears the write one.
func nextKeys(e *env) {
	e.svc.mu.Lock()
	e.svc.keyHits = nil
	e.svc.mu.Unlock()
}

// sentKeys are the keys typed into the pane: send-keys with one key name and
// no -l (literal text).
func sentKeys(e *env) []string {
	var out []string
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "send-keys" && !slices.Contains(c, "-l") {
			out = append(out, c[len(c)-1])
		}
	}
	return out
}

// keysEnv is a background session whose relay pane shows screen.
func keysEnv(t *testing.T, screen string) *env {
	e := bgEnv(t, "working")
	e.runner.relayUp = true
	e.runner.sessions = "aiagent-aaaa1111\t1764290000\n"
	e.runner.paneStart = "new-session -d -s aiagent-aaaa1111 claude attach aaaa1111"
	e.runner.dialogScreen = screen
	return e
}

func keysPath(id string) string { return apiPrefix + "/sessions/" + id + "/keys" }

func TestKeysRouteSendsEachAllowedKeyToAMenu(t *testing.T) {
	e := keysEnv(t, menuFixture(t, "theme"))
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"Up", "Down", "Left", "Right", "Enter", "Escape", "Tab", "BTab", "Space", "PageUp", "PageDown", "Home", "End"} {
		nextKeys(e)
		code, _, body := e.do(t, "POST", keysPath(bgID), admin, `{"key":"`+k+`"}`)
		if code != 200 {
			t.Fatalf("%s = %d %s", k, code, body)
		}
		if got := sentKeys(e); len(got) == 0 || got[len(got)-1] != k {
			t.Fatalf("%s: sent %v", k, got)
		}
	}
	if a := auditText(t, e); !strings.Contains(a, "aiagent.menuKey") {
		t.Errorf("audit lacks the intent:\n%s", a)
	}
}

func TestKeysRouteRefusesKeysItDoesNotKnow(t *testing.T) {
	e := keysEnv(t, menuFixture(t, "theme"))
	admin, _ := e.store.Enable("test")
	for _, body := range []string{`{"key":"F1"}`, `{"key":"ctrl-c"}`, `{"key":"a"}`, `{"key":"Enter; ls"}`, `{}`} {
		nextKeys(e)
		if code, _, _ := e.do(t, "POST", keysPath(bgID), admin, body); code != 400 {
			t.Errorf("%s = %d, want 400", body, code)
		}
	}
	if got := sentKeys(e); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

// The route must never type into a normal input box: with no menu on the
// screen, and with a permission prompt (which keeps Keypad false), it sends
// nothing.
func TestKeysRouteSendsNothingWithoutAMenu(t *testing.T) {
	perm := "Bash command\n  ls /x\nDo you want to proceed?\n❯ 1. Yes\n  2. Yes, allow reading from /x\n  3. No\n\nEsc to cancel · Tab to amend"
	for name, screen := range map[string]string{"idle": "──\n❯ \n──", "permission": perm} {
		e := keysEnv(t, screen)
		admin, _ := e.store.Enable("test")
		if code, _, body := e.do(t, "POST", keysPath(bgID), admin, `{"key":"Down"}`); code != 409 {
			t.Errorf("%s = %d %s, want 409", name, code, body)
		}
		if got := sentKeys(e); len(got) != 0 {
			t.Errorf("%s: sent %v", name, got)
		}
	}
}

func TestKeysRouteIsRateLimitedPerIdentity(t *testing.T) {
	e := keysEnv(t, menuFixture(t, "theme"))
	admin, _ := e.store.Enable("test")
	nextKeys(e)
	for i := 0; i < 10; i++ {
		if code, _, body := e.do(t, "POST", keysPath(bgID), admin, `{"key":"Down"}`); code != 200 {
			t.Fatalf("key %d = %d %s", i+1, code, body)
		}
	}
	if code, _, _ := e.do(t, "POST", keysPath(bgID), admin, `{"key":"Down"}`); code != 429 {
		t.Errorf("11th key = %d, want 429", code)
	}
	if got := sentKeys(e); len(got) != 10 {
		t.Errorf("sent %d keys, want 10", len(got))
	}
}

func TestKeysRouteRefusesAUserForAProtectedSession(t *testing.T) {
	e := keysEnv(t, menuFixture(t, "theme"))
	admin, _ := e.store.Enable("test")
	_, user, err := e.store.AddUser("a", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+bgID+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	nextKeys(e)
	if code, _, _ := e.do(t, "POST", keysPath(bgID), user, `{"key":"Down"}`); code != 403 {
		t.Errorf("user = %d, want 403", code)
	}
	if got := sentKeys(e); len(got) != 0 {
		t.Errorf("user sent %v", got)
	}
	if code, _, body := e.do(t, "POST", keysPath(bgID), admin, `{"key":"Down"}`); code != 200 {
		t.Errorf("admin = %d %s", code, body)
	}
}
