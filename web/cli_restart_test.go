package web

import (
	"strings"
	"testing"
)

// A session still on an older Claude Code says so under its model, with one
// button that restarts it on the installed version.
func TestAnOutdatedSessionOffersARestartOnItsModelRow(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "modelRow"), "cliStaleNote(sess)") {
		t.Error("modelRow does not show the note")
	}
	note := jsFunc(t, app, "cliStaleNote")
	for _, want := range []string{"sess.cliOutdated", "sess.cliInstalled", "sess.cliVersion", "sess.cliRestart === 'busy'", "tr('รอให้ทำงานเสร็จก่อน')", "tr('เริ่มใหม่ด้วยเวอร์ชันใหม่')", "isUser()", "sess.readOnly"} {
		if !strings.Contains(note, want) {
			t.Errorf("cliStaleNote lacks %s", want)
		}
	}
	do := jsFunc(t, app, "doRestart")
	for _, want := range []string{"confirmBox(", "'/restart'", "act("} {
		if !strings.Contains(do, want) {
			t.Errorf("doRestart lacks %s", want)
		}
	}
	// the panel redraws when the session finishes its work or is restarted
	panel := jsFunc(t, app, "renderInspector")
	for _, want := range []string{"sess.cliRestart", "sess.cliInstalled"} {
		if !strings.Contains(panel, want) {
			t.Errorf("renderInspector's key lacks %s", want)
		}
	}
}
