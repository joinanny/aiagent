package web

import (
	"strings"
	"testing"
)

// Claude Code's folder-trust question is drawn in the "agent asks" card as two
// real buttons and a warning that names the folder. The buttons answer through
// the same endpoint as every other menu: no new privileged route.
func TestTheTrustQuestionIsTwoButtonsAndAWarning(t *testing.T) {
	app := readWebFile(t, "app.js")
	pb := jsFunc(t, app, "promptBox")
	if !strings.Contains(pb, "if (p.trust && !p.readOnly) return trustBox(p, pick)") {
		t.Fatal("promptBox must hand the trust question to trustBox with its own pick")
	}
	if !strings.Contains(pb, "'/answer', { option: o.n") {
		t.Fatal("promptBox answers through /sessions/:id/answer")
	}
	box := jsFunc(t, app, "trustBox")
	for _, want := range []string{
		"'Yes, I trust this folder'", "'No, exit'", // the CLI's own words
		"p.trust.folder", "p.trust.home",
		"tr('นี่คือโฟลเดอร์หลักของผู้ใช้ (home): Yes มีผลเฉพาะ session นี้เท่านั้น')",
		"onclick: () => pick(yes)", "onclick: () => pick(no)",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("trustBox lacks %q", want)
		}
	}
	if strings.Contains(box, "act(") || strings.Contains(box, "fetch(") || strings.Contains(box, "style:") || strings.Contains(box, ".style.") {
		t.Error("trustBox must not call the network itself nor set inline styles (CSP)")
	}
	css := readWebFile(t, "styles.css")
	for _, c := range []string{".trustFolder", ".trustWarn", ".trustHome", ".trustBtns"} {
		if !strings.Contains(css, c) {
			t.Errorf("styles.css lacks %s", c)
		}
	}
}
