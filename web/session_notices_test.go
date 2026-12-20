package web

import (
	"strings"
	"testing"
)

// The session pane stacked one full-width row per open review and the agent's
// live line above the conversation, and left it three readable lines (owner,
// 2026-12-04). They are one bell with a number in the pane header now; the
// real layout is checked in a browser by
// internal/world/session_notices_browser_test.go.
func TestSessionNoticesAreOneBell(t *testing.T) {
	app := readWebFile(t, "app.js")
	head := jsFunc(t, app, "sessionHeader")
	if strings.Contains(head, "revAlert") || strings.Contains(head, "class: 'doing'") || strings.Contains(head, "openReviewsOf") {
		t.Errorf("sessionHeader must not stack review or live-line rows above the conversation")
	}
	// one header row since 2026-12-09 (session_header_test.go): the bell is its last item
	if !strings.Contains(head, "modeSwitch(sess), noticesCtl(sess))") {
		t.Errorf("sessionHeader must put noticesCtl at the end of the header row")
	}
	ctl := jsFunc(t, app, "noticesCtl")
	for _, want := range []string{"if (!items.length) return null", "noticesBadge", "'aria-expanded'", "'aria-haspopup'", "openReview(x.id)", "'Escape'", "tr('เปิดตรวจ →')"} {
		if !strings.Contains(ctl, want) {
			t.Errorf("noticesCtl must contain %s", want)
		}
	}
	// the badge counts open reviews and the live line only while it is new
	if !strings.Contains(jsFunc(t, app, "noticesUnread"), "x.kind === 'review' || x.at !== seen") {
		t.Errorf("noticesUnread must count every review and an unseen live line")
	}
	if !strings.Contains(jsFunc(t, app, "renderInspector"), "refreshNotices(sess)") {
		t.Errorf("a refresh that keeps the pane must still refresh the bell")
	}
	if !strings.Contains(app, "document.addEventListener('pointerdown'") {
		t.Errorf("a click outside must close the list")
	}
	css := readWebFile(t, "styles.css")
	for _, want := range []string{".noticesBadge", ".noticesPop", ".noticesPop { position: fixed"} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css must style %s", want)
		}
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js"} {
		if !strings.Contains(readWebFile(t, f), "'การแจ้งเตือนของ session นี้'") {
			t.Errorf("%s must translate the bell's label", f)
		}
	}
}
