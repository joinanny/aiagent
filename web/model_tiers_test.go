package web

import (
	"strings"
	"testing"
)

// Owner, 2026-12-09: a session whose model was returned to its default says
// so on its model row, and the admin sets the top and small model of each
// CLI next to the defaults.
func TestASessionShowsItsModelWasReturnedToTheDefault(t *testing.T) {
	app := readWebFile(t, "app.js")
	row := jsFunc(t, app, "modelRow")
	for _, want := range []string{"sess.modelRevert", "tr('ปรับ model กลับเป็นค่าเริ่มต้น')", "nextStart", "tr('มีผลเมื่อเริ่ม session ครั้งถัดไป')"} {
		if !strings.Contains(row, want) {
			t.Errorf("modelRow lacks %s", want)
		}
	}
}

func TestTheAdminSetsTheTiersInThePolicyBox(t *testing.T) {
	app := readWebFile(t, "app.js")
	box := jsFunc(t, app, "policyBox")
	for _, want := range []string{"'/policy/tiers'", "claudeTop", "claudeSmall", "codexTop", "codexSmall", "agyTop", "agySmall"} {
		if !strings.Contains(box, want) {
			t.Errorf("policyBox lacks %s", want)
		}
	}
	// the seeded room default is the mid model now, as the server's
	if strings.Contains(box, "defs.claudeNew || 'claude-haiku-5-5'") {
		t.Error("the room default falls back to Haiku; the server seeds Sonnet")
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js"} {
		dict := readWebFile(t, f)
		for _, key := range []string{"'ปรับ model กลับเป็นค่าเริ่มต้น'", "'มีผลเมื่อเริ่ม session ครั้งถัดไป'", "'บันทึกระดับ model แล้ว'"} {
			if !strings.Contains(dict, key) {
				t.Errorf("%s lacks %s", f, key)
			}
		}
	}
}

// Owner, 2026-12-13: the sub-agent cap is a select (Off / Sonnet / Haiku /
// custom id) in the tiers area, posted with the tiers, in every language.
func TestTheAdminSetsTheSubagentCapNextToTheTiers(t *testing.T) {
	box := jsFunc(t, readWebFile(t, "app.js"), "policyBox")
	for _, want := range []string{"claudeSubagentCap", "capSel", "capCustom", "tr('ไม่ใช้เพดาน')", "tr('กำหนดเอง')", "value: 'sonnet'", "value: 'haiku'"} {
		if !strings.Contains(box, want) {
			t.Errorf("policyBox lacks %s", want)
		}
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		dict := readWebFile(t, f)
		for _, key := range []string{"'ไม่ใช้เพดาน'", "'กำหนดเอง'", "'เพดาน model ของ sub-agent (Claude) →'"} {
			if strings.Count(dict, key+":") != 1 {
				t.Errorf("%s must have %s exactly once", f, key)
			}
		}
	}
}

// Owner, 2026-12-26: the context cap is a select (no limit / 200K-600K) in the
// tiers area, posted with the tiers, in every language.
func TestTheAdminSetsTheContextCapNextToTheTiers(t *testing.T) {
	box := jsFunc(t, readWebFile(t, "app.js"), "policyBox")
	for _, want := range []string{"claudeCompactWindow", "winSel", "tr('ไม่จำกัด')", "400000"} {
		if !strings.Contains(box, want) {
			t.Errorf("policyBox lacks %s", want)
		}
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		dict := readWebFile(t, f)
		for _, key := range []string{"'ไม่จำกัด'", "'เพดาน context ของ session (Claude) →'"} {
			if strings.Count(dict, key+":") != 1 {
				t.Errorf("%s must have %s exactly once", f, key)
			}
		}
	}
}
