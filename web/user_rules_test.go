package web

import (
	"os"
	"strings"
	"testing"
)

// A lone "null" stood above the Claude card on a machine with no rooms
// (v1.28.x): replaceChildren(null) puts the text "null" in the page, and
// ownAccountsCard is null outside a room. Every Accounts body is built from
// a list with the empty entries taken out.
func TestAccountsPageNeverRendersNull(t *testing.T) {
	app := readWebFile(t, "app.js")
	for _, f := range []string{"drawAccounts", "drawUserAccounts"} {
		body := jsFunc(t, app, f)
		if strings.Contains(body, "replaceChildren(ownAccountsCard(d)") || strings.Contains(body, "replaceChildren(profile, ownAccountsCard(d)") {
			t.Errorf("%s hands ownAccountsCard's null to replaceChildren", f)
		}
		if !strings.Contains(body, ".filter(Boolean))") {
			t.Errorf("%s does not drop empty entries", f)
		}
	}
}

// One "AI Account" list: only the providers signed in (or inherited), and
// "+ เพิ่มบัญชี AI" for the others, on every Accounts page.
func TestAccountsAreOneListOfSignedInProviders(t *testing.T) {
	app := readWebFile(t, "app.js")
	list := jsFunc(t, app, "accountList")
	for _, want := range []string{"accountShown", "tr('+ เพิ่มบัญชี AI')", "st.accAdd", "codexKeyBox("} {
		if !strings.Contains(list, want) {
			t.Errorf("accountList is missing %s", want)
		}
	}
	shown := jsFunc(t, app, "accountShown")
	for _, want := range []string{"a.loggedIn", "a.shared", "a.inherit === 'root'", "st.accAdd === a.provider"} {
		if !strings.Contains(shown, want) {
			t.Errorf("accountShown is missing %s", want)
		}
	}
	for _, f := range []string{"drawAccounts", "drawUserAccounts"} {
		if !strings.Contains(jsFunc(t, app, f), "accountList(accs)") {
			t.Errorf("%s does not use the one list", f)
		}
	}
	if strings.Contains(jsFunc(t, app, "accountCard"), "codexKeyBox(") {
		t.Error("the rooms' Codex key is still inside the Codex card, hidden when Codex is not signed in")
	}
}

// An external room's switch is shown on and cannot be changed.
func TestExternalRoomSwitchIsLocked(t *testing.T) {
	app := readWebFile(t, "app.js")
	card := jsFunc(t, app, "ownAccountsCard")
	if !strings.Contains(card, "d.ownAccountsLocked") || !strings.Contains(card, "disabled: locked") {
		t.Error("ownAccountsCard does not lock an external room's switch")
	}
	if !strings.Contains(jsFunc(t, app, "dutySelect"), "'external'") || !strings.Contains(jsFunc(t, app, "dutyLabel"), "external:") {
		t.Error("the duty picker has no external")
	}
}

// Room users open sessions; the form follows their rules.
func TestUsersOpenSessionsWithinTheirRules(t *testing.T) {
	app := readWebFile(t, "app.js")
	if strings.Contains(jsFunc(t, app, "showMenu"), "'newSessBtn']) $(id).hidden = role !== 'admin'") {
		t.Error("the new-session button is still admin only")
	}
	open := jsFunc(t, app, "openNewSession")
	for _, want := range []string{"api('/rules/mine')", "r.workspaces", "r.providers", "r.models", "allowNewSessions"} {
		if !strings.Contains(open, want) {
			t.Errorf("openNewSession is missing %s", want)
		}
	}
	if !strings.Contains(jsFunc(t, app, "submitNewSession"), "$('nsModel').value") {
		t.Error("the form does not send the chosen model")
	}
	if !strings.Contains(readWebFile(t, "index.html"), `id="nsModel"`) {
		t.Error("index.html has no model picker")
	}
}

// Who opened a session is a chip on its card, its header and its ended card.
func TestCreatorChipOnSessions(t *testing.T) {
	app := readWebFile(t, "app.js")
	for _, f := range []string{"sessionCard", "endedCard", "sessionHeader"} {
		if !strings.Contains(jsFunc(t, app, f), "creatorChip(") {
			t.Errorf("%s has no creator chip", f)
		}
	}
	chip := jsFunc(t, app, "creatorChip")
	if !strings.Contains(chip, "createdBy") || strings.Contains(chip, "innerHTML") {
		t.Error("creatorChip is wrong")
	}
}

// Admins edit each user token's rules and answer requests; users read
// their own and ask for a change. Text only through textContent.
func TestRulesEditorAndRequests(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "drawTokens"), "openRulesEditor(t") {
		t.Error("the token list has no rules button")
	}
	ed := jsFunc(t, app, "rulesEditor")
	for _, want := range []string{"'/tokens/' + t.id + '/rules'", "allowNewSessions", "workspaces", "providers", "models", "maxSessions", "h('textarea'"} {
		if !strings.Contains(ed, want) {
			t.Errorf("rulesEditor is missing %s", want)
		}
	}
	inbox := jsFunc(t, app, "drawRuleRequests")
	for _, want := range []string{"api('/rules/requests')", "/approve'", "/reject'"} {
		if !strings.Contains(inbox, want) {
			t.Errorf("drawRuleRequests is missing %s", want)
		}
	}
	mine := jsFunc(t, app, "drawMyRules")
	for _, want := range []string{"api('/rules/mine')", "api('/rules/requests', { method: 'POST'", "tr('กฎของฉัน')", "tr('ขอเปลี่ยนกฎ')"} {
		if !strings.Contains(mine, want) {
			t.Errorf("drawMyRules is missing %s", want)
		}
	}
	if !strings.Contains(jsFunc(t, app, "render"), "snap.ruleRequests") {
		t.Error("no badge for waiting requests")
	}
	for _, f := range []string{"rulesEditor", "drawRuleRequests", "drawMyRules"} {
		if strings.Contains(jsFunc(t, app, f), "innerHTML") {
			t.Errorf("%s uses innerHTML", f)
		}
	}
}

// Saving a room's rules (or approving with rules) restarts the room's main
// session; the web says so when the server answers roomRestart.
func TestSavingRulesSaysTheRoomRestarts(t *testing.T) {
	app := readWebFile(t, "app.js")
	save := jsFunc(t, app, "rulesEditor")
	if !strings.Contains(save, ".roomRestart ? tr(' — ห้องกำลังเริ่มใหม่')") {
		t.Error("rulesEditor does not say the room restarts")
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js"} {
		if !strings.Contains(readWebFile(t, f), "' — ห้องกำลังเริ่มใหม่':") {
			t.Errorf("%s has no translation for the restart note", f)
		}
	}
}

// The copy of the SOW template that ships inside the binary is the doc.
func TestSOWTemplateCopyMatchesDoc(t *testing.T) {
	doc, err := os.ReadFile("../docs/SOW_TEMPLATE.md")
	if err != nil {
		t.Fatal(err)
	}
	if readWebFile(t, "docs/SOW_TEMPLATE.md") != string(doc) {
		t.Fatal("web/docs/SOW_TEMPLATE.md differs from docs/SOW_TEMPLATE.md: cp docs/SOW_TEMPLATE.md web/docs/")
	}
}

// The PM view lets a person download the template next to "send a SOW".
func TestPMViewHasSOWTemplateDownload(t *testing.T) {
	app := readWebFile(t, "app.js")
	body := jsFunc(t, app, "sowPicker")
	for _, want := range []string{"/sow-template", "ดาวน์โหลดแม่แบบ SOW", "SOW_TEMPLATE.md"} {
		if !strings.Contains(body, want) {
			t.Errorf("sowPicker is missing %s", want)
		}
	}
}
