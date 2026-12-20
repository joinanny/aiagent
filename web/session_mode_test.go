package web

import (
	"regexp"
	"strings"
	"testing"
)

// The Shift+Tab button is on the session header, posts one cycle to the mode
// endpoint, and is hidden from users. Every string it shows has an English entry.
func TestSessionModeButtonIsWired(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "sessionHeader"), "modeSwitch(sess)") {
		t.Fatal("the session header must show the mode button")
	}
	mode := jsFunc(t, app, "modeSwitch")
	if !strings.Contains(mode, "isUser()") {
		t.Errorf("the mode button must be hidden from users")
	}
	if !strings.Contains(mode, "sess.messageVia") || !strings.Contains(mode, "sess.live") {
		t.Errorf("the mode button must need a live session the message box can reach")
	}
	send := jsFunc(t, app, "switchMode")
	if !strings.Contains(send, "'/sessions/' + encodeURIComponent(sess.sessionId) + '/mode'") || !strings.Contains(send, "{ action: 'cycle' }") {
		t.Errorf("switchMode must POST {action: 'cycle'} to /sessions/:id/mode")
	}
	if !strings.Contains(send, "btn.disabled = true") || !strings.Contains(send, "btn.disabled = false") {
		t.Errorf("the button must be disabled while the request runs")
	}

	i18n := readWebFile(t, "i18n.js")
	lit := regexp.MustCompile(`tr\('([^']*)'\)`)
	for _, fn := range []string{mode, send} {
		for _, m := range lit.FindAllStringSubmatch(fn, -1) {
			if !strings.Contains(i18n, "'"+m[1]+"':") {
				t.Errorf("no English entry in i18n.js for %q", m[1])
			}
		}
	}
}
