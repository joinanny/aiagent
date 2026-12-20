package web

import (
	"strings"
	"testing"
)

// Marketing: the review frame's verdict bar follows the page language. The
// app sends the frame its words (the frame is sandboxed and cannot read the
// language), and every language has them.
func TestReviewFrameGetsLabelsInThePageLanguage(t *testing.T) {
	app := readWebFile(t, "app.js")
	dlg := jsFunc(t, app, "openReview")
	for _, want := range []string{"aiagentReviewLabels", "tr('ผ่าน')", "tr('ต้องแก้ไข')", "tr('ต้องแก้อะไร (บังคับเมื่อเลือกต้องแก้ไข)')", "tr('ตรงนี้')"} {
		if !strings.Contains(dlg, want) {
			t.Errorf("openReview does not send %q to the frame", want)
		}
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		src := readWebFile(t, f)
		for _, k := range []string{"'ต้องแก้อะไร (บังคับเมื่อเลือกต้องแก้ไข)':", "'ตรงนี้':"} {
			if !strings.Contains(src, "  "+k) {
				t.Errorf("%s has no translation for %s", f, k)
			}
		}
	}
}
