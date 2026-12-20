package web

import (
	"strings"
	"testing"
)

// Owner, 2026-12-05: a review page's enlarge view squeezed its picture to a
// strip inside the dialog's frame. When the framed page says it covers its
// view (aiagentReviewFull), the frame fills the window until it says it no
// longer does, and a page may use the real Fullscreen API.
func TestReviewFrameFillsTheWindowWhenThePageEnlarges(t *testing.T) {
	app := readWebFile(t, "app.js")
	dlg := jsFunc(t, app, "openReview")
	for _, want := range []string{"aiagentReviewFull", "classList.toggle('rvFull'", "classList.remove('rvFull')"} {
		if !strings.Contains(dlg, want) {
			t.Errorf("openReview is missing %q", want)
		}
	}
	css := readWebFile(t, "styles.css")
	if !strings.Contains(css, ".reviewWrap iframe.rvFull") {
		t.Errorf("styles.css has no rule for the enlarged review frame")
	}
	html := readWebFile(t, "index.html")
	if !strings.Contains(html, `id="reviewFrame" title="หน้าตรวจงาน" sandbox="allow-scripts allow-popups" allow="fullscreen"`) {
		t.Errorf("the review frame must allow fullscreen, still sandboxed as before")
	}
}
