package web

import (
	"regexp"
	"strings"
	"testing"
)

// A CLI that fails on its terminal only (Antigravity, Codex) used to leave the
// web at "agent started it" and then "Idle, awaiting orders" (owner,
// 2026-12-10). The server now sends lastError, a cli_error conversation entry
// and a failed message with cliError; the page shows them in red, with the
// words composed here from kind and resetsAt so every language gets them.
func TestPageShowsACLIErrorInRed(t *testing.T) {
	app := readWebFile(t, "app.js")
	css := readWebFile(t, "styles.css")

	if !strings.Contains(jsFunc(t, app, "stateText"), "sess.lastError") {
		t.Error("the header state must show lastError instead of the idle label")
	}
	card := jsFunc(t, app, "sessionCard")
	if !strings.Contains(card, "sess.lastError") || !strings.Contains(card, "'err'") {
		t.Error("the list row must show lastError as a red chip")
	}
	if !strings.Contains(jsFunc(t, app, "msgNode"), "m.type === 'cli_error'") {
		t.Error("the conversation must draw a cli_error entry as a banner")
	}
	if !strings.Contains(jsFunc(t, app, "sentChip"), "m.cliError") {
		t.Error("a message the CLI refused must not read agent started it")
	}
	for _, fn := range []string{"cliErrChip", "cliErrBanner", "cliErrReason", "cliErrOptions", "cliErrDur", "msgNode", "stateText"} {
		if body := jsFunc(t, app, fn); strings.Contains(body, "innerHTML") {
			t.Errorf("%s must put text in as text nodes", fn)
		}
	}
	// no action on an account: the banner only names the options
	if strings.Contains(jsFunc(t, app, "msgNode"), "button") {
		t.Error("the banner must not carry buttons that act on accounts")
	}
	for _, sel := range []string{".pill.err", ".msg.cliErr", ".state.err"} {
		if !strings.Contains(css, sel) {
			t.Errorf("styles.css lacks %s", sel)
		}
	}
	html := readWebFile(t, "index.html")
	if !strings.Contains(html, `id="ic-alert-s"`) || !strings.Contains(html, `id="ic-alert"`) {
		t.Error("the sprite lacks the alert icon")
	}
}

// Every Thai key the CLI-error text uses has an entry in all four tables
// (English, Japanese, Russian, Chinese; Thai is the key itself).
func TestCLIErrorTextIsTranslated(t *testing.T) {
	app := readWebFile(t, "app.js")
	from := strings.Index(app, "// ----- a CLI's own failure")
	to := strings.Index(app, "function stateText")
	if from < 0 || to < from {
		t.Fatal("CLI error helpers not found")
	}
	trRE := regexp.MustCompile(`tr\('((?:[^'\\]|\\.)*)'\)`)
	keys := map[string]bool{}
	for _, m := range trRE.FindAllStringSubmatch(app[from:to], -1) {
		keys[m[1]] = true
	}
	for _, m := range trRE.FindAllStringSubmatch(jsFunc(t, app, "msgNode"), -1) {
		keys[m[1]] = true
	}
	keys["agent ตอบไม่ได้: "] = true
	keys["ยังไม่มีค่าโควต้าของบัญชีนี้"] = true
	if len(keys) < 15 {
		t.Fatalf("found only %d keys", len(keys))
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		src := readWebFile(t, f)
		for k := range keys {
			if !strings.Contains(src, "'"+k+"':") {
				t.Errorf("%s has no entry for %q", f, k)
			}
		}
	}
}

// "Unknown" in the quota popover says why (owner, 2026-12-10).
func TestUnknownQuotaSaysWhy(t *testing.T) {
	app := readWebFile(t, "app.js")
	if got := strings.Count(app, "tr('ยังไม่มีค่าโควต้าของบัญชีนี้')"); got < 2 {
		t.Errorf("the popover and the overview must both explain Unknown, found %d", got)
	}
}
