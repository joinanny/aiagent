package world

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode"
	"unicode/utf8"
)

const modeSession = "agy-agy"

// modeRunner is a fake pane for the session's tmux window. Only a BTab moves
// the footer on (next); every send-keys is recorded so a test can assert the
// exact keys sent. Everything else goes to the env's fake tmux.
type modeRunner struct {
	mu     sync.Mutex
	base   Runner
	mode   string            // footer mode on the pane now; "" means no footer
	dialog string            // when set, the pane shows this instead
	next   map[string]string // what one BTab does to the footer mode
	sends  [][]string
}

func (r *modeRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name != "tmux" || len(args) == 0 {
		return r.base.Run(ctx, name, args...)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch args[0] {
	case "capture-pane":
		return []byte(r.screen()), nil
	case "send-keys":
		r.sends = append(r.sends, append([]string(nil), args...))
		if args[len(args)-1] == "BTab" {
			if n, ok := r.next[r.mode]; ok {
				r.mode = n
			}
		}
		return nil, nil
	}
	return r.base.Run(ctx, name, args...)
}

func (r *modeRunner) screen() string {
	if r.dialog != "" {
		return r.dialog
	}
	if r.mode == "" {
		return "starting agy\n"
	}
	return "some chat text\n" + r.mode + " · gemini-4-hydrogen-medium · high\n"
}

func modeEnv(t *testing.T, mode string) (*env, *modeRunner, string) {
	t.Helper()
	e := newEnv(t)
	tok, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	e.col.Workspaces = []workspaceEntry{{name: "agy", session: "agy", dir: e.home, provider: "gemini"}}
	e.runner.sessions = "agy\t1760000000\n"
	e.runner.panes = "agy\tagent\t1\tagy\t4242\n"
	r := &modeRunner{base: e.runner, mode: mode, next: map[string]string{"accept-edits": "auto", "auto": "plan", "plan": "accept-edits"}}
	e.col.Runner = r
	return e, r, tok
}

func postMode(t *testing.T, e *env, id, token, body string) (int, map[string]any) {
	t.Helper()
	code, m, _ := e.do(t, "POST", "/aiagent/api/sessions/"+id+"/mode", token, body)
	return code, m
}

// One admin press: exactly one BTab reaches the pane, nothing else is typed,
// and the footer that came back is the one that is reported.
func TestModeCycleSendsOneBTabAndReadsTheFooter(t *testing.T) {
	e, r, tok := modeEnv(t, "accept-edits")
	code, m := postMode(t, e, modeSession, tok, `{"action":"cycle"}`)
	if code != 200 {
		t.Fatalf("cycle: %d %v", code, m)
	}
	d, _ := m["details"].(map[string]any)
	if d["mode"] != "auto" || d["provider"] != "agyCli" {
		t.Fatalf("details = %v, want mode auto on agyCli", d)
	}
	if footer, _ := d["footer"].(string); footer != "auto · gemini-4-hydrogen-medium · high" {
		t.Fatalf("footer = %q", footer)
	}
	if len(r.sends) != 1 {
		t.Fatalf("sent %d key calls, want exactly one: %q", len(r.sends), r.sends)
	}
	if got := r.sends[0]; len(got) != 4 || got[0] != "send-keys" || got[1] != "-t" || got[3] != "BTab" {
		t.Fatalf("key call = %q, want send-keys -t <pane> BTab", got)
	}
}

func TestModeCycleRefusesAnOpenDialogAndSendsNoKey(t *testing.T) {
	e, r, tok := modeEnv(t, "accept-edits")
	r.dialog = "Run this command?\n> 1. Yes\n  ↑/↓ Navigate · tab Amend\nesc to cancel    Gemini 4"
	code, m := postMode(t, e, modeSession, tok, `{"action":"cycle"}`)
	if code != 409 || m["code"] != "AIAGENT_DIALOG" {
		t.Fatalf("dialog open: %d %v, want 409 AIAGENT_DIALOG", code, m)
	}
	if len(r.sends) != 0 {
		t.Fatalf("a key reached a pane with a question open: %q", r.sends)
	}
}

func TestModeIsAdminOnly(t *testing.T) {
	e, r, _ := modeEnv(t, "accept-edits")
	_, userTok, err := e.store.AddUser("nok", "")
	if err != nil {
		t.Fatal(err)
	}
	code, m := postMode(t, e, modeSession, userTok, `{"action":"cycle"}`)
	if code != 403 || m["code"] != "AIAGENT_ADMIN_ONLY" {
		t.Fatalf("user token: %d %v, want 403 AIAGENT_ADMIN_ONLY", code, m)
	}
	if len(r.sends) != 0 {
		t.Fatalf("a user token sent keys: %q", r.sends)
	}
}

func TestModeRefusesAProtectedSession(t *testing.T) {
	e, r, tok := modeEnv(t, "accept-edits")
	writeFile(t, filepath.Join(e.store.dir, protectedFile), `{"sessions":["`+modeSession+`"],"explicit":true}`)
	code, _ := postMode(t, e, modeSession, tok, `{"action":"cycle"}`)
	if code != 403 {
		t.Fatalf("protected session: %d, want 403", code)
	}
	if len(r.sends) != 0 {
		t.Fatalf("a protected session was typed into: %q", r.sends)
	}
}

func TestModeUnknownSessionIs404(t *testing.T) {
	e, r, tok := modeEnv(t, "accept-edits")
	code, m := postMode(t, e, "no-such-session", tok, `{"action":"cycle"}`)
	if code != 404 || m["code"] != "AIAGENT_NOT_FOUND" {
		t.Fatalf("unknown session: %d %v, want 404", code, m)
	}
	if len(r.sends) != 0 {
		t.Fatalf("keys sent for an unknown session: %q", r.sends)
	}
}

func TestModeWithoutATmuxPaneIs422(t *testing.T) {
	e, r, tok := modeEnv(t, "accept-edits")
	// pane pid 0: the agent is not a process aiagent can find under the pane,
	// so the live session has no pane it can reach
	e.runner.panes = "agy\tagent\t1\tagy\t0\n"
	code, m := postMode(t, e, modeSession, tok, `{"action":"cycle"}`)
	if code != 422 {
		t.Fatalf("unreachable session: %d %v, want 422", code, m)
	}
	if len(r.sends) != 0 {
		t.Fatalf("keys sent to an unreachable session: %q", r.sends)
	}
}

func TestModeRejectsAnyActionButCycle(t *testing.T) {
	e, r, tok := modeEnv(t, "accept-edits")
	for _, body := range []string{``, `{"action":"plan"}`, `{"action":"BTab"}`, `{"key":"Enter"}`, `not json`} {
		if code, _ := postMode(t, e, modeSession, tok, body); code != 400 {
			t.Fatalf("body %q: %d, want 400", body, code)
		}
	}
	if len(r.sends) != 0 {
		t.Fatalf("a bad body sent keys: %q", r.sends)
	}
}

func TestFooterModeReadsEachProvider(t *testing.T) {
	cases := []struct {
		name, runtime, screen, mode, footer string
	}{
		{"agy accept-edits", "agyCli", "chat\naccept-edits · gemini-4-hydrogen-medium · high\n", "accept-edits", "accept-edits · gemini-4-hydrogen-medium · high"},
		{"agy auto", "agyCli", "auto · gemini · high\n", "auto", "auto · gemini · high"},
		{"agy no footer", "agyCli", "starting agy\n", "unknown", ""},
		{"claude plan", "claudeCode", "chat\n  ⏸ plan mode on (shift+tab to cycle)\n", "plan", "⏸ plan mode on (shift+tab to cycle)"},
		{"claude accept edits", "claudeCode", "⏵⏵ accept edits on (shift+tab to cycle)\n", "accept-edits", "⏵⏵ accept edits on (shift+tab to cycle)"},
		{"claude auto", "claudeCode", "⏵⏵ auto mode on (shift+tab to cycle)\n", "auto", "⏵⏵ auto mode on (shift+tab to cycle)"},
		{"claude default", "claudeCode", "? for shortcuts\n", "", "? for shortcuts"},
		{"claude unreadable", "claudeCode", "some chat\n", "unknown", ""},
		{"codex plan", "codexCli", "← for agents · ? for shortcuts Plan mode (⇧tab to cycle) · ⚠ 1 warning · f2 to view\n", "plan", "← for agents · ? for shortcuts Plan mode (⇧tab to cycle) · ⚠ 1 warning · f2 to v"},
		{"codex default", "codexCli", "gpt chat\n← for agents · ? for shortcuts ⚠ 1 warning · f2 to view\n", "default", "← for agents · ? for shortcuts ⚠ 1 warning · f2 to view"},
		{"codex no status line", "codexCli", "gpt chat\n", "unknown", ""},
		{"unknown runtime", "other", "accept-edits · x\n", "unknown", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, footer := footerMode(tc.runtime, tc.screen)
			if mode != tc.mode || footer != tc.footer {
				t.Fatalf("footerMode = (%q, %q), want (%q, %q)", mode, footer, tc.mode, tc.footer)
			}
		})
	}
}

// The footer is the one line the mode came from, never other pane text.
func TestFooterIsOnlyTheModeLine(t *testing.T) {
	screen := "secret chat text the child typed\nmore output\nauto · gemini-4-hydrogen-medium · high\n"
	_, footer := footerMode("agyCli", screen)
	if footer != "auto · gemini-4-hydrogen-medium · high" {
		t.Fatalf("footer = %q, want only the mode line", footer)
	}
}

func TestSanitizeFooterStripsControlsAndCutsTo80(t *testing.T) {
	got := sanitizeFooter("auto\x1b[2J · x\x07\t\r\n")
	if got != "auto · x" {
		t.Fatalf("sanitizeFooter = %q, want %q", got, "auto · x")
	}
	for _, r := range got {
		if unicode.IsControl(r) {
			t.Fatalf("control character %U survived", r)
		}
	}
	long := sanitizeFooter(strings.Repeat("ก", 300))
	if n := utf8.RuneCountInString(long); n != 80 {
		t.Fatalf("long footer has %d characters, want 80", n)
	}
}

// The phone allowlist lets a paired phone reach the route; the admin check in
// the handler still decides what it may do.
func TestModeRouteIsInThePhoneAllowlist(t *testing.T) {
	ok := false
	for _, re := range deviceRouteRE["POST"] {
		ok = ok || re.MatchString("/sessions/"+modeSession+"/mode")
	}
	if !ok {
		t.Fatal("POST /sessions/:id/mode is not in the phone allowlist (devicegate.go)")
	}
}
