package web

import (
	"strings"
	"testing"
)

// A room's Accounts page (the web token's own room, or one an admin acts in)
// carries the "use my own AI accounts" switch, which posts to /accounts/own
// for that room; a Claude card on root's handed-down login offers no sign-in
// of its own. "Claude for every room" is gone.
func TestRoomAccountsCarryTheOwnAccountsSwitch(t *testing.T) {
	app := readWebFile(t, "app.js")
	for _, f := range []string{"drawAccounts", "drawUserAccounts"} {
		if !strings.Contains(jsFunc(t, app, f), "ownAccountsCard(d)") {
			t.Errorf("%s does not show the switch", f)
		}
	}
	card := jsFunc(t, app, "ownAccountsCard")
	for _, want := range []string{"typeof d.ownAccounts !== 'boolean'", "api('/accounts/own', { method: 'POST', body: { on: want, room: d.room } })", "confirmBox("} {
		if !strings.Contains(card, want) {
			t.Errorf("ownAccountsCard is missing %s", want)
		}
	}
	acc := jsFunc(t, app, "accountCard")
	if !strings.Contains(acc, "const inheriting = a.inherit === 'root' || a.inherit === 'waiting'") || !strings.Contains(acc, ": inheriting ? null : h('div', { class: 'accRow' }") {
		t.Error("a card on root's login still offers Login and Logout")
	}
	for _, gone := range []string{"drawRoomClaude", "/claude-token", "roomClaudeBody"} {
		if strings.Contains(app, gone) || strings.Contains(readWebFile(t, "index.html"), gone) {
			t.Errorf("%s is still in the page", gone)
		}
	}
}
