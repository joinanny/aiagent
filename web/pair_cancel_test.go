package web

import (
	"strings"
	"testing"
)

// Closing the phone dialog ends the pairing code it showed, so a code left in
// a photo or on another screen stops working at once instead of in ten
// minutes. It names that code by the id the issue answered with: another
// browser signed in with the same token keeps its own code (2026-12-08).
func TestClosingThePhoneDialogEndsItsCode(t *testing.T) {
	app := readWebFile(t, "app.js")
	i := strings.Index(app, "$('connectDlg').addEventListener('close', () => {")
	if i < 0 {
		t.Fatal("the phone dialog's close handler moved; update this test")
	}
	end := strings.Index(app[i:], "\n})")
	if end < 0 {
		t.Fatal("cannot find the end of the close handler")
	}
	closeHandler := app[i : i+end]
	if !strings.Contains(closeHandler, "cancelPairCode()") {
		t.Errorf("closing the dialog must end its pairing code:\n%s", closeHandler)
	}
	cancel := jsFunc(t, app, "cancelPairCode")
	if !strings.Contains(cancel, "api('/connect/pair/cancel', { method: 'POST', body: { id } })") {
		t.Errorf("cancel must name the dialog's own code:\n%s", cancel)
	}
	draw := jsFunc(t, app, "drawPair")
	for _, want := range []string{
		"cancelPairCode()", // "new code" ends the code this dialog showed before
		"st.pairId = p.id",
	} {
		if !strings.Contains(draw, want) {
			t.Errorf("drawPair is missing %q", want)
		}
	}
}
