package web

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// A Claude Code menu such as /mcp is driven with the arrows, Enter and Esc in
// the terminal, and the card used to show only its numbered options. The card
// now shows the whole screen and the keys (owner, 2026-12-01). These pure
// functions of app.js run in node, with no stubs.

// runMenuJS evaluates the named functions of app.js, then body, and decodes
// body's single console.log(JSON) line into out.
func runMenuJS(t *testing.T, names []string, body string, out interface{}) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH; the menu functions cannot be run")
	}
	app := readWebFile(t, "app.js")
	var src strings.Builder
	for _, fn := range names {
		// jsFunc stops before the closing brace at column 0
		src.WriteString(jsFunc(t, app, fn))
		src.WriteString("\n}\n")
	}
	src.WriteString(body)
	raw, err := exec.Command("node", "-e", src.String()).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), out); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}
}

// Each keyboard key maps to the key name the service takes; anything else
// maps to null so the key does nothing. Shift+Tab is BTab, plain Tab keeps
// its normal job of moving focus.
func TestMenuKeyForMapsEachKeyAndNothingElse(t *testing.T) {
	var got []interface{}
	runMenuJS(t, []string{"menuKeyFor"}, `
const events = [
  { key: 'ArrowUp' }, { key: 'ArrowDown' }, { key: 'ArrowLeft' }, { key: 'ArrowRight' },
  { key: 'Enter' }, { key: 'Escape' }, { key: 'Tab', shiftKey: true }, { key: 'Tab' },
  { key: 'PageUp' }, { key: 'PageDown' }, { key: 'a' }, { key: ' ' }
]
console.log(JSON.stringify(events.map(e => menuKeyFor(e))))
`, &got)
	want := []interface{}{"Up", "Down", "Left", "Right", "Enter", "Escape", "BTab", nil, "PageUp", "PageDown", nil, nil}
	if len(got) != len(want) {
		t.Fatalf("menuKeyFor returned %d results, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d: menuKeyFor = %v, want %v", i, got[i], want[i])
		}
	}
}

// The view decides what the card shows: the screen, whether the key row is
// there, and whether the numbered options are shown. A keypad menu whose
// options are not trustworthy (partial) shows no numbered buttons.
func TestPromptViewDecidesWhatTheCardShows(t *testing.T) {
	var got struct {
		Partial struct {
			Screen      string `json:"screen"`
			Keypad      bool   `json:"keypad"`
			ShowOptions bool   `json:"showOptions"`
		} `json:"partial"`
		Whole struct {
			Screen      string `json:"screen"`
			Keypad      bool   `json:"keypad"`
			ShowOptions bool   `json:"showOptions"`
		} `json:"whole"`
		Plain struct {
			Screen      string `json:"screen"`
			Keypad      bool   `json:"keypad"`
			ShowOptions bool   `json:"showOptions"`
		} `json:"plain"`
	}
	runMenuJS(t, []string{"promptView"}, `
const screen = 'Manage MCP servers\n> 1. User MCPs\n  2. producthunt'
console.log(JSON.stringify({
  partial: promptView({ keypad: true, partial: true, screen: screen, options: [] }),
  whole: promptView({ keypad: true, partial: false, screen: screen, options: [{ n: 1, label: 'x' }] }),
  plain: promptView({ question: 'Allow?', options: [{ n: 1, label: 'Yes' }] })
}))
`, &got)

	if got.Partial.Keypad != true || got.Partial.ShowOptions != false || got.Partial.Screen == "" {
		t.Errorf("keypad+partial = %+v; want keypad, the screen, and no numbered options", got.Partial)
	}
	if got.Whole.Keypad != true || got.Whole.ShowOptions != true || got.Whole.Screen == "" {
		t.Errorf("keypad without partial = %+v; want keypad, the screen, and the numbered options", got.Whole)
	}
	if got.Plain.Keypad != false || got.Plain.ShowOptions != true {
		t.Errorf("no keypad = %+v; want the numbered options as before and no key row", got.Plain)
	}
}

// promptBox renders the menu through menuKeys: a scrolling pre with the screen,
// a key row with the labels the owner named, and the numbered options only
// when promptView says so. The keys post to /keys through the page's onceFor
// and act-style error handling, and a 429 is a toast, not a failure.
func TestPromptBoxRendersTheMenuKeys(t *testing.T) {
	app := readWebFile(t, "app.js")
	pb := jsFunc(t, app, "promptBox")
	for _, want := range []string{
		"promptView(p)",
		"view.keypad ? menuKeys(sess, view.screen) : null",
		"view.showOptions ?",
	} {
		if !strings.Contains(pb, want) {
			t.Errorf("promptBox lacks %q", want)
		}
	}
	mk := jsFunc(t, app, "menuKeys")
	for _, want := range []string{
		"h('pre', { class: 'promptScreen', tabindex: 0",
		"menuKeyFor(e)",
		"e.preventDefault()",
		"'/sessions/' + encodeURIComponent(id) + '/keys'",
		"body: { key }",
		"onceFor('menu:' + id",
		"setTimeout(r, 400)",
		"poll()",
		"e.code === 'AIAGENT_SLOW_DOWN'",
		"e.status === 409",
		"b.disabled = true",
	} {
		if !strings.Contains(mk, want) {
			t.Errorf("menuKeys lacks %q", want)
		}
	}
	for _, label := range []string{"'↑'", "'↓'", "'←'", "'→'", "'⏎ Enter'", "'Back (Esc)'", "'Tab'", "'PgUp'", "'PgDn'"} {
		if !strings.Contains(mk, label) {
			t.Errorf("the key row lacks the label %s", label)
		}
	}
	if strings.Contains(mk, "style:") || strings.Contains(mk, ".style.") {
		t.Error("menuKeys sets inline styles; the CSP forbids them")
	}
}

// api must carry the HTTP status, so the menu can tell a 409 (no menu on the
// screen any more) from other failures.
func TestApiCarriesTheStatusOfAFailure(t *testing.T) {
	if !strings.Contains(jsFunc(t, readWebFile(t, "app.js"), "api"), "err.status = res.status") {
		t.Error("api must set err.status so the menu can tell a 409 from other failures")
	}
}
