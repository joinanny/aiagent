package web

import (
	"strings"
	"testing"
)

// After a rename the web says plainly where the name went: into Claude Code
// too, or kept on the web until the session runs again and takes /rename
// (internal/world/names_deferred.go). The owner was left guessing before.
func TestRenameSaysWhetherClaudeCodeGotTheName(t *testing.T) {
	const (
		synced  = "เปลี่ยนชื่อใน Claude Code ด้วยแล้ว — ถ้า agent กำลังทำงานอยู่ จะมีผลเมื่อรอบนี้จบ"
		pending = "บันทึกชื่อในเว็บแล้ว — จะเปลี่ยนชื่อใน Claude Code ให้เมื่อ session กลับมาทำงานและว่าง"
		webOnly = "เปลี่ยนเฉพาะในเว็บ — ส่งเข้า CLI ไม่ได้ (agent รับข้อความจากเว็บไม่ได้)"
	)
	fn := jsFunc(t, readWebFile(t, "app.js"), "renameSession")
	if !strings.Contains(fn, "r.cliPending") {
		t.Errorf("renameSession must read cliPending from the rename reply")
	}
	for _, k := range []string{synced, pending, webOnly} {
		if !strings.Contains(fn, "tr('"+k+"')") {
			t.Errorf("renameSession does not show %q", k)
		}
		for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js"} {
			if !strings.Contains(readWebFile(t, f), "'"+k+"':") {
				t.Errorf("%s has no entry for %q", f, k)
			}
		}
	}
}
