package web

import (
	"strings"
	"testing"
)

// Owner, 2026-12-08: when the agent's input box held other text (a picture
// pasted in the terminal and left there), the service clears it before typing
// the message and says so in the reply (clearedDraft). The web shows it, so it
// never vanishes silently.
func TestTheSendToastSaysWhatWasClearedFromTheBox(t *testing.T) {
	const key = "ลบข้อความ/รูปที่ค้างในช่องพิมพ์ของ agent ออกก่อนส่ง: "
	app := readWebFile(t, "app.js")
	fn := jsFunc(t, app, "clearedNote")
	if !strings.Contains(fn, "clearedDraft") || !strings.Contains(fn, "tr('"+key+"')") {
		t.Errorf("clearedNote must show r.clearedDraft after %q", key)
	}
	if n := strings.Count(app, "clearedNote(r)"); n < 4 {
		t.Errorf("clearedNote(r) is used %d times; every send to /message must show it", n)
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js"} {
		if !strings.Contains(readWebFile(t, f), "'"+key+"':") {
			t.Errorf("%s has no entry for %q", f, key)
		}
	}
}
