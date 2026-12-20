package web

import (
	"strings"
	"testing"
)

// The Dashboard replaced the Evening Brief tab: one view for every role (the
// server cuts a user's data), fed by GET /dashboard. The pure helpers run in
// node; the wiring is checked as text, like the other view tests.

func TestDashboardIsAViewForEveryRole(t *testing.T) {
	app := readWebFile(t, "app.js")
	html := readWebFile(t, "index.html")
	if !strings.Contains(app, "['viewDash', 'dash', 'dash']") {
		t.Error("views must have a row for the dashboard")
	}
	if strings.Contains(app, "viewBrief") || strings.Contains(html, "viewBrief") {
		t.Error("the Evening Brief tab is gone")
	}
	btn := html[strings.Index(html, `id="viewDash"`):]
	btn = btn[:strings.Index(btn, ">")]
	if strings.Contains(btn, "hidden") {
		t.Error("the dashboard button is shown to every role")
	}
	if strings.Contains(jsFunc(t, app, "showMenu"), "viewDash") {
		t.Error("showMenu must not hide the dashboard from users")
	}
	if !strings.Contains(app, "st.view === 'dash') renderDash()") {
		t.Error("render() must draw the dashboard")
	}
	if !strings.Contains(jsFunc(t, app, "loadDash"), "api('/dashboard?days=' + days)") {
		t.Error("loadDash must read GET /dashboard for the chosen range")
	}
}

// The page names itself as the web channel on every API call, so a command
// sent from it is counted under Web.
func TestWebCallsCarryTheClientHeader(t *testing.T) {
	if !strings.Contains(jsFunc(t, readWebFile(t, "app.js"), "authHeaders"), "'X-Aiagent-Client': 'web'") {
		t.Error("authHeaders must send X-Aiagent-Client: web")
	}
}

// Terminal turns are not measured: Unknown, never 0. The app's rows from an
// older release and other tokens show only when they have commands.
func TestDashboardChannelsShowUnknownForTheTerminal(t *testing.T) {
	var got []string
	runChipJS(t, []string{"dashChannelRows"}, `
const rows = d => JSON.stringify(dashChannelRows(d).map(r => [r.key, r.n]))
console.log(JSON.stringify([
  rows({ commands: { web: 3, ios: 1, android: 0, app: 0, api: 0 }, terminal: null }),
  rows({ commands: { web: 0, ios: 0, android: 0, app: 2, api: 1 }, terminal: null })
]))`, &got)
	want := []string{`[["web",3],["ios",1],["android",0],["terminal",null]]`, `[["web",0],["ios",0],["android",0],["app",2],["terminal",null],["api",1]]`}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("dashChannelRows = %q, want %q", got, want)
	}
}

// "Counted since" shows only while counting began inside the range.
func TestDashboardSinceShowsOnlyInsideTheRange(t *testing.T) {
	t.Setenv("TZ", "Asia/Bangkok")
	var got []string
	runChipJS(t, []string{"dashSince"}, `console.log(JSON.stringify([
  dashSince({ commandsSince: '2026-12-06T03:00:00Z', rangeStart: '2026-11-30T00:00:00Z' }),
  dashSince({ commandsSince: '2026-11-01T03:00:00Z', rangeStart: '2026-11-30T00:00:00Z' }),
  dashSince({ commandsSince: null, rangeStart: '2026-11-30T00:00:00Z' })
]))`, &got)
	// with the local time: counting that began this morning says when (owner,
	// 2026-12-06: Web 0 while the morning's commands predate counting)
	want := []string{"เริ่มเก็บตั้งแต่ 2026-12-06 10:00", "", "ไม่ทราบ"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("dashSince = %q, want %q", got, want)
	}
}

// Bars are sized through the CSSOM: the page's CSP has no unsafe-inline styles.
func TestDashboardSetsNoStyleAttribute(t *testing.T) {
	app := readWebFile(t, "app.js")
	for _, fn := range []string{"dashBar", "dashDayChart", "dashBody", "dashSessionTable"} {
		if strings.Contains(jsFunc(t, app, fn), "style:") {
			t.Errorf("%s passes a style attribute, which the CSP blocks", fn)
		}
	}
}

// A session row says how many sub-agents it ran; a sub-agent is never a row.
func TestDashboardRowCountsSubAgents(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "dashSessionTable"), "r.subAgents") {
		t.Error("the session table must show the row's sub-agent count")
	}
}
