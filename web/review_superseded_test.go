package web

import (
	"strings"
	"testing"
)

// A page a newer one replaced (status superseded) is out of what waits for
// the owner, shows a badge and a link to the page that replaced it, and the
// newer page lists the earlier rounds and what they asked to fix.
func TestSupersededReviewsShowABadgeAndTheNewPageItsRounds(t *testing.T) {
	app := readWebFile(t, "app.js")
	list := jsFunc(t, app, "reviewList")
	for _, want := range []string{"r.status === 'open'", "supersededBy", "revBadge", "แทนที่ด้วย "} {
		if !strings.Contains(list, want) {
			t.Errorf("reviewList is missing %q", want)
		}
	}
	rounds := jsFunc(t, app, "reviewRounds")
	for _, want := range []string{"r.supersedes", "r.carried", "รวมรอบก่อนหน้า ", "openReview(", "aiagentReviewDraft:"} {
		if !strings.Contains(rounds, want) {
			t.Errorf("reviewRounds is missing %q", want)
		}
	}
	dlg := jsFunc(t, app, "openReview")
	for _, want := range []string{"reviewRounds(r)", "r.status === 'superseded'", "ถูกแทนที่แล้ว"} {
		if !strings.Contains(dlg, want) {
			t.Errorf("openReview is missing %q", want)
		}
	}
	// nothing counts a replaced page as waiting
	if strings.Contains(app, "status !== 'approved' && r.status !== 'revise'") {
		t.Errorf("a pending count must test status === 'open', so superseded pages are left out")
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js"} {
		src := readWebFile(t, f)
		for _, key := range []string{"'รวมรอบก่อนหน้า {n} รอบ'", "'แทนที่ด้วย '", "'ถูกแทนที่แล้ว'", "'สิ่งที่ขอแก้ในรอบก่อน (ตรวจว่าแก้ครบ)'"} {
			if !strings.Contains(src, key) {
				t.Errorf("%s has no translation for %s", f, key)
			}
		}
	}
}
