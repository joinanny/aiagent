package web

import (
	"strings"
	"testing"
)

// A room user's Accounts panel always offers their own AI sign-ins: it no
// longer stops at "shared with the admin" when Business Mode is off, and a
// room on the root admin's handed-down Claude is told so.
func TestUserAccountsOfferOwnSignInWhateverBusinessMode(t *testing.T) {
	app := readWebFile(t, "app.js")
	draw := jsFunc(t, app, "drawUserAccounts")
	if strings.Contains(draw, "biz.enabled") || strings.Contains(app, "sharedWithAdmin") {
		t.Error("the user's sign-ins are still gated on Business Mode")
	}
	if !strings.Contains(draw, "api('/accounts')") {
		t.Error("the panel does not read the room's accounts")
	}
	if !strings.Contains(jsFunc(t, app, "accountCard"), "a.shared ?") {
		t.Error("the card does not say root's Claude is in use")
	}
}

// An admin-duty account's home view comes from the server (its own room,
// every session in reach); the page may list every user's phones. A room's
// Claude card says a sign-in or sign-out restarts the room's main session.
func TestRoomAdminPhonesAndClaudeRestartNotes(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "drawDevices"), "'?scope=all'") {
		t.Error("an admin-duty account cannot list every user's phones")
	}
	card := jsFunc(t, app, "accountCard")
	for _, want := range []string{"a.roomRestart ? h('p'", "tr(' — กำลังเริ่ม session หลักของห้องใหม่')", "tr(' — เมื่อสำเร็จ session หลักของห้องจะเริ่มใหม่')"} {
		if !strings.Contains(card, want) {
			t.Errorf("accountCard is missing %s", want)
		}
	}
	for _, f := range []string{"drawAccounts", "drawUserAccounts"} {
		if !strings.Contains(jsFunc(t, app, f), "noteClaudeSwitch(accs)") {
			t.Errorf("%s does not say the room restarts", f)
		}
	}
}
