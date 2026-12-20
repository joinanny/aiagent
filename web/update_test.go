package web

import (
	"strings"
	"testing"
)

// The admin can see whether a newer aiagent is out and install it from the
// page; the page reloads itself once the service comes back on the new version.
func TestTheServiceCanBeUpdatedFromThePage(t *testing.T) {
	page := readWebFile(t, "index.html")
	if !strings.Contains(page, `id="updateBody"`) {
		t.Error("the accounts dialog needs an update section")
	}
	app := readWebFile(t, "app.js")
	draw := jsFunc(t, app, "drawUpdate")
	for _, want := range []string{"api('/update", "confirmBox(", "method: 'POST'", "canUpdate", "commits", "status.running"} {
		if !strings.Contains(draw, want) {
			t.Errorf("drawUpdate is missing %q", want)
		}
	}
	if !strings.Contains(jsFunc(t, app, "waitForNewVersion"), "location.reload()") {
		t.Error("the page must reload when the new version answers")
	}
	if !strings.Contains(jsFunc(t, app, "openAccounts"), "drawUpdate()") {
		t.Error("opening the accounts dialog checks for an update")
	}
}

// The admin sees a 🔔 with a dot when a newer release is published, and one
// click installs it from the release's signed files.
func TestTheBellOffersANewerRelease(t *testing.T) {
	page := readWebFile(t, "index.html")
	for _, want := range []string{`id="releaseBtn" hidden`, `id="releaseDot" hidden`, `id="releaseDlg"`, `id="releaseBody"`} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html is missing %q", want)
		}
	}
	app := readWebFile(t, "app.js")
	menu := jsFunc(t, app, "showMenu")
	if !strings.Contains(menu, "'releaseBtn'") || !strings.Contains(menu, "checkRelease(true)") || !strings.Contains(menu, "st.relChecked") {
		t.Error("the bell is shown to admins only, and fetches a fresh release check once on page load")
	}
	check := jsFunc(t, app, "checkRelease")
	if !strings.Contains(check, "api('/update/release' + (fresh ? '?fresh=1' : ''))") || !strings.Contains(check, "$('releaseDot').hidden = !r.newer") {
		t.Error("the dot follows release.newer and supports a fresh check on reload")
	}
	if !strings.Contains(check, "setTimeout(() => checkRelease(false), 60 * 60 * 1000)") {
		t.Error("hourly follow-up release checks must not pass fresh=1")
	}
	draw := jsFunc(t, app, "drawRelease")
	for _, want := range []string{"body: { release: r.latest }", "method: 'POST'", "waitForNewVersion(", "confirmBox(", "status.running", "'relNotes' }, r.notes)"} {
		if !strings.Contains(draw, want) {
			t.Errorf("drawRelease is missing %q", want)
		}
	}
	// the notes come from GitHub: text, never markup
	for _, bad := range []string{"innerHTML", "insertAdjacentHTML", "outerHTML"} {
		if strings.Contains(draw, bad) || strings.Contains(check, bad) {
			t.Errorf("release notes must not be rendered as HTML (%s)", bad)
		}
	}
	if !strings.Contains(app, "$('releaseBtn').addEventListener('click', openRelease)") {
		t.Error("clicking the bell opens the release panel")
	}
}

func TestAdminCanOpenANewWorktreeSessionFromThePage(t *testing.T) {
	page := readWebFile(t, "index.html")
	for _, want := range []string{`id="newSessBtn" hidden`, `id="newSessDlg"`, `id="newSessForm"`, `id="nsWs"`, `id="nsProv"`, `id="nsWt"`, `value="claude"`, `value="codex"`, `value="agy"`} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html is missing %q", want)
		}
	}
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "showMenu"), "'newSessBtn'") {
		t.Error("newSessBtn must be shown to admins only")
	}
	submit := jsFunc(t, app, "submitNewSession")
	for _, want := range []string{"api('/sessions'", "method: 'POST'", "worktree:", "provider:"} {
		if !strings.Contains(submit, want) {
			t.Errorf("submitNewSession is missing %q", want)
		}
	}
}

func TestUserCanOpenAccountsToLogoutAndBusinessModeHasPerAIToggles(t *testing.T) {
	app := readWebFile(t, "app.js")
	menu := jsFunc(t, app, "showMenu")
	if !strings.Contains(menu, "$('accountsBtn').hidden = !role") {
		t.Error("accountsBtn must stay visible for user tokens so users can log out")
	}
	open := jsFunc(t, app, "openAccounts")
	if !strings.Contains(open, "isUser()") || !strings.Contains(open, "drawUserAccounts()") {
		t.Error("openAccounts must render the user account / logout / Business Mode view for user tokens")
	}
	rooms := jsFunc(t, app, "drawRooms")
	for _, want := range []string{"bizOn", "bizClaude", "bizCodex", "bizAgy", "business"} {
		if !strings.Contains(rooms, want) {
			t.Errorf("drawRooms is missing Business Mode control %q", want)
		}
	}
}
