package web

import (
	"strings"
	"testing"
)

// In shared mode the Accounts panel warns the admin, and "create user" does
// not fail silently: the control is off and the server's 409 is shown.
func TestSharedModeWarningShowsInTheTokenPanel(t *testing.T) {
	app := readWebFile(t, "app.js")
	draw := jsFunc(t, app, "drawTokens")
	for _, want := range []string{"r.sharedMode", "r.sharedAllowed", "r.sharedUserTokens", "sharedModeBanner("} {
		if !strings.Contains(draw, want) && !strings.Contains(jsFunc(t, app, "openAccounts"), want) {
			t.Errorf("the token panel does not use %s", want)
		}
	}
	banner := jsFunc(t, app, "sharedModeBanner")
	for _, want := range []string{
		"tr('โหมดใช้ร่วม: บัญชีที่เป็น user สั่งงาน session ของ admin ได้ จึงสร้างไม่ได้ เปิด --os-users เพื่อให้แต่ละคนมีห้องของตัวเอง')",
		"tr('ตอนนี้มี token ของผู้ใช้ ')",
		"tr(' ใบที่ยังสั่งงาน session ของ admin ได้ ควรเพิกถอนทิ้ง')",
		"role: 'alert'",
	} {
		if !strings.Contains(banner, want) {
			t.Errorf("sharedModeBanner is missing %s", want)
		}
	}
}

func TestSharedModeCreateIsOffNotSilent(t *testing.T) {
	app := readWebFile(t, "app.js")
	draw := jsFunc(t, app, "drawTokens")
	if !strings.Contains(draw, "disabled: refusing") {
		t.Error("create user is disabled while shared mode refuses it")
	}
	if !strings.Contains(draw, "toast(tr('ไม่สำเร็จ: ') + e.message, true)") {
		t.Error("a refused create shows the server's message, not nothing")
	}
}

// The English table carries every new string, and the server's 409 text has
// an English entry in SERVER_PARTS so English users read it in English.
func TestSharedModeStringsHaveEnglish(t *testing.T) {
	i18n := readWebFile(t, "i18n.js")
	for _, want := range []string{
		"'โหมดใช้ร่วม: บัญชีที่เป็น user สั่งงาน session ของ admin ได้ จึงสร้างไม่ได้ เปิด --os-users เพื่อให้แต่ละคนมีห้องของตัวเอง':",
		"'ตอนนี้มี token ของผู้ใช้ ':",
		"' ใบที่ยังสั่งงาน session ของ admin ได้ ควรเพิกถอนทิ้ง':",
		"'โหมดใช้ร่วม: บัญชีที่เป็น user สั่งงาน session ของ admin ได้ จึงสร้างไม่ได้ เปิด --os-users เพื่อให้แต่ละคนมีห้องของตัวเอง (Linux, systemd: packaging/setup.sh ทำให้)'",
	} {
		if !strings.Contains(i18n, want) {
			t.Errorf("i18n.js is missing the English entry for %q", want)
		}
	}
}
