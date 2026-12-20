package world

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// setupRunner answers the commands the setup status reads: the CLIs' version
// lines, the two sign-in status commands and tmux. It counts sign-in checks so
// a test can see whether the server ran them again.
type setupRunner struct {
	mu        sync.Mutex
	claudeOut string
	claudeErr error
	codexOut  string
	codexErr  error
	tmuxErr   error
	calls     []string
}

func (f *setupRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(append([]string{name}, args...), " "))
	if len(args) == 1 && args[0] == "--version" {
		return []byte("1.2.3 (test)\n"), nil
	}
	switch filepath.Base(name) {
	case "tmux":
		return []byte("tmux 3.4\n"), f.tmuxErr
	case "claude":
		if len(args) > 0 && args[0] == "auth" {
			return []byte(f.claudeOut), f.claudeErr
		}
	case "codex":
		if len(args) > 0 && args[0] == "login" {
			return []byte(f.codexOut), f.codexErr
		}
	}
	return nil, nil
}

// signInChecks counts how many times the sign-in status commands ran.
func (f *setupRunner) signInChecks() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c, " auth status") || strings.Contains(c, " login status") {
			n++
		}
	}
	return n
}

const claudeSignedIn = `{"loggedIn": true, "authMethod": "claude.ai", "email": "owner@example.com"}`

// setupRig is an env with claude and codex installed on PATH, the admin
// switch on, and the given sign-in answers.
func setupRig(t *testing.T, claudeOut string, claudeErr error, codexOut string, codexErr error) (*env, string, *setupRunner) {
	t.Helper()
	e := newEnv(t)
	bin := installedCLIs(t)
	f := &setupRunner{claudeOut: claudeOut, claudeErr: claudeErr, codexOut: codexOut, codexErr: codexErr}
	e.col.Runner = f
	e.col.ClaudePath = filepath.Join(bin, "claude")
	e.col.CodexPath = filepath.Join(bin, "codex")
	e.col.Workspaces = testWorkspaces()
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	return e, admin, f
}

func getSetup(t *testing.T, e *env, token, query string) (int, map[string]any, string) {
	t.Helper()
	return e.do(t, "GET", apiPrefix+"/setup/status"+query, token, "")
}

func TestSetupStatusShape(t *testing.T) {
	e, admin, _ := setupRig(t, claudeSignedIn, nil, "Logged in using ChatGPT\n", nil)

	code, m, body := getSetup(t, e, admin, "")
	if code != 200 {
		t.Fatalf("status = %d: %s", code, body)
	}
	raw, _ := json.Marshal(m["details"])
	var st struct {
		Server struct {
			Version string `json:"version"`
			OS      string `json:"os"`
			OSUsers bool   `json:"osUsers"`
			Tmux    bool   `json:"tmux"`
		} `json:"server"`
		Providers []struct {
			Provider  string `json:"provider"`
			Label     string `json:"label"`
			Installed bool   `json:"installed"`
			Path      string `json:"path"`
			Version   string `json:"version"`
			LoggedIn  bool   `json:"loggedIn"`
			Email     string `json:"email"`
			Detail    string `json:"detail"`
		} `json:"providers"`
		Workspaces      int    `json:"workspaces"`
		CanStartSession bool   `json:"canStartSession"`
		Next            string `json:"next"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if st.Server.Version != Version || st.Server.OS == "" || st.Server.OSUsers || !st.Server.Tmux {
		t.Errorf("server = %+v", st.Server)
	}
	if len(st.Providers) != 3 {
		t.Fatalf("providers = %+v; want claude, codex, agy", st.Providers)
	}
	want := []struct{ name, label string }{{"claude", "Claude Code"}, {"codex", "Codex"}, {"agy", "Gemini (Antigravity)"}}
	for i, w := range want {
		if st.Providers[i].Provider != w.name || st.Providers[i].Label != w.label {
			t.Errorf("provider %d = %+v; want %s %q", i, st.Providers[i], w.name, w.label)
		}
	}
	if !st.Providers[0].Installed || !st.Providers[0].LoggedIn || st.Providers[0].Email != "owner@example.com" {
		t.Errorf("claude = %+v", st.Providers[0])
	}
	if st.Providers[2].Installed {
		t.Errorf("agy reported installed on a machine without it: %+v", st.Providers[2])
	}
	if st.Workspaces != len(testWorkspaces()) || !st.CanStartSession || st.Next != "ready" {
		t.Errorf("workspaces=%d canStartSession=%v next=%q", st.Workspaces, st.CanStartSession, st.Next)
	}
	if strings.Contains(body, admin) {
		t.Fatal("the admin token reached the status body")
	}
}

func TestSetupNextFourCases(t *testing.T) {
	ready := []setupProvider{{Provider: "claude", Installed: true, LoggedIn: true}}
	for name, c := range map[string]struct {
		providers  []setupProvider
		workspaces int
		want       string
	}{
		"nothing installed":        {nil, 1, "install_cli"},
		"installed, not signed in": {[]setupProvider{{Provider: "codex", Installed: true}}, 1, "login"},
		"signed in, no workspace":  {ready, 0, "add_workspace"},
		"all set":                  {ready, 2, "ready"},
	} {
		if got := setupNext(c.providers, c.workspaces, true); got != c.want {
			t.Errorf("%s: next = %q; want %q", name, got, c.want)
		}
	}
}

// A CLI is installed when its binary is found. The Thai detail that the CLI
// is missing is only text: it never decides installed either way.
func TestSetupInstalledNeverDerivedFromDetail(t *testing.T) {
	missing := &exec.Error{Name: "claude", Err: exec.ErrNotFound}
	e, admin, _ := setupRig(t, "", missing, "", nil)

	_, m, body := getSetup(t, e, admin, "")
	raw, _ := json.Marshal(m["details"])
	var st struct {
		Providers []setupProvider `json:"providers"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	claude := st.Providers[0]
	if !claude.Installed {
		t.Errorf("claude has a binary on PATH but reports installed=false: %+v", claude)
	}
	if claude.LoggedIn {
		t.Errorf("claude reports loggedIn with no status: %+v", claude)
	}
}

func TestSetupInstalledFalseWhenNotOnPath(t *testing.T) {
	e := newEnv(t)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	e.col.Runner = &setupRunner{claudeOut: claudeSignedIn}
	e.col.ClaudePath = ""
	e.col.CodexPath = ""
	admin, _ := e.store.Enable("t")

	// the status text says signed in, but nothing is on PATH: not installed
	_, m, body := getSetup(t, e, admin, "")
	raw, _ := json.Marshal(m["details"])
	var st struct {
		Providers []setupProvider `json:"providers"`
		Next      string          `json:"next"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	for _, p := range st.Providers {
		if p.Installed {
			t.Errorf("%s installed with nothing on PATH: %+v", p.Provider, p)
		}
	}
	if st.Next != "install_cli" {
		t.Errorf("next = %q; want install_cli", st.Next)
	}
}

func TestSetupStatusIsAdminOnly(t *testing.T) {
	e, _, _ := setupRig(t, claudeSignedIn, nil, "", nil)
	_, user, _ := e.store.AddUser("anna", "")

	if code, _, _ := getSetup(t, e, user, ""); code != 403 {
		t.Fatalf("a user token got %d for the setup status; want 403", code)
	}
	for _, re := range append(userRoutes["GET"], userRoutes["POST"]...) {
		if re.MatchString("/setup/status") {
			t.Fatalf("userRoutes lets a user reach the setup status: %s", re)
		}
	}
}

func TestSetupStatusCachesForFiveSeconds(t *testing.T) {
	e, admin, f := setupRig(t, claudeSignedIn, nil, "", nil)
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	e.svc.setup.clock = func() time.Time { return now }

	getSetup(t, e, admin, "")
	first := f.signInChecks()
	if first == 0 {
		t.Fatal("the first call ran no sign-in check")
	}
	now = now.Add(2 * time.Second)
	getSetup(t, e, admin, "")
	if got := f.signInChecks(); got != first {
		t.Fatalf("a call within 5 s re-ran the checks: %d -> %d", first, got)
	}
	now = now.Add(6 * time.Second)
	getSetup(t, e, admin, "")
	if got := f.signInChecks(); got <= first {
		t.Fatalf("a call after the cache expired did not re-run the checks (%d)", got)
	}
}

func TestSetupStatusFreshIsLimitedToOncePerFiveSeconds(t *testing.T) {
	e, admin, f := setupRig(t, claudeSignedIn, nil, "", nil)
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	e.svc.setup.clock = func() time.Time { return now }

	getSetup(t, e, admin, "?fresh=1")
	first := f.signInChecks()
	now = now.Add(time.Second)
	getSetup(t, e, admin, "?fresh=1")
	if got := f.signInChecks(); got != first {
		t.Fatalf("a second fresh call within 5 s re-ran the checks: %d -> %d", first, got)
	}
	now = now.Add(6 * time.Second)
	getSetup(t, e, admin, "?fresh=1")
	if got := f.signInChecks(); got <= first {
		t.Fatalf("a fresh call after 5 s did not re-run the checks (%d)", got)
	}
}
