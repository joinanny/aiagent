package web

import (
	"strings"
	"testing"
)

// Owner, 2026-12-09: the quota pill warns, then goes, and does not come back
// until the level changes. quotaLevel is what a dismissal is remembered by: a
// new mode or a new window (a reset) is a new warning; the same reading again
// is not.
func TestQuotaLevelChangesOnlyWithTheLevel(t *testing.T) {
	var got []bool
	runChipJSWith(t, "", []string{"quotaLevel"}, `
const q = { providerId: 'anthropic', windowMinutes: 10080, mode: 'critical', usedPercent: 73, resetsAt: '2026-12-13T15:00:00Z' }
const same = Object.assign({}, q, { usedPercent: 76 })
const worse = Object.assign({}, q, { mode: 'reserve', usedPercent: 92 })
const reset = Object.assign({}, q, { resetsAt: '2026-12-20T15:00:00Z' })
const other = Object.assign({}, q, { windowMinutes: 300 })
console.log(JSON.stringify([quotaLevel(q) === quotaLevel(same), quotaLevel(q) === quotaLevel(worse), quotaLevel(q) === quotaLevel(reset), quotaLevel(q) === quotaLevel(other)]))
`, &got)
	want := []bool{true, false, false, false}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("quotaLevel comparisons = %v, want %v (same reading, next mode, reset, other window)", got, want)
			break
		}
	}
}

func TestQuotaPillIsDismissibleAndRemembered(t *testing.T) {
	app := readWebFile(t, "app.js")
	banner := jsFunc(t, app, "renderBanner")
	for _, want := range []string{"quotaLevel(", "quotaClose", "QUOTA_PILL_MS", "quotaSeenKey"} {
		if !strings.Contains(banner, want) {
			t.Errorf("renderBanner must use %s: a ✕, a timer, and the level it was dismissed at", want)
		}
	}
	if strings.Contains(banner, "b.textContent = providerName") {
		t.Errorf("the quota pill carries a ✕ now; its text goes in a span of its own")
	}
	css := readWebFile(t, "styles.css")
	i := strings.Index(css, ".banner.quotaPill {")
	if i < 0 || !strings.Contains(css[i:i+strings.Index(css[i:], "}")], "position: fixed") {
		t.Errorf(".banner.quotaPill must float over the page, not take a row of it")
	}
}

// The version is a chip of its own beside the machine name, so the name can
// shrink without taking the version with it.
func TestHostShowsAVersionChip(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(app, "class: 'verChip'") || !strings.Contains(app, "class: 'hostName', title:") {
		t.Errorf("the top bar needs a hostName (with its full name as the tooltip) and a verChip")
	}
	css := readWebFile(t, "styles.css")
	i := strings.Index(css, ".verChip {")
	if i < 0 || !strings.Contains(css[i:i+strings.Index(css[i:], "}")], "flex: none") {
		t.Errorf(".verChip must not shrink")
	}
}

// The list and the task board start under the top bar: the 72px inset was
// room for the village heading, which these views hide.
func TestListViewsStartUnderTheTopBar(t *testing.T) {
	css := readWebFile(t, "styles.css")
	if !strings.Contains(css, "body.listView .list, body.listView .tasksBoard { top: 16px }") {
		t.Errorf("the list and the task board must not keep the village heading's 72px")
	}
}

// v1.28.0 shrank the session avatar to 36px; the owner wants it back at 48.
func TestSessionAvatarKeepsItsSize(t *testing.T) {
	css := readWebFile(t, "styles.css")
	if strings.Contains(css, ".sessTop .ava { width: 36px") {
		t.Errorf("the session header must not shrink the avatar")
	}
}

// The task board in sections: a toolbar (filters and pager), the columns, and
// the lane, each with a heading; an empty column says so in words.
func TestTaskBoardHasSections(t *testing.T) {
	render := jsFunc(t, readWebFile(t, "app.js"), "renderTasks")
	for _, want := range []string{"tasksToolbar", "tr('ไม่มีงาน')", "h('h3', { class: 'tlaneHead' }"} {
		if !strings.Contains(render, want) {
			t.Errorf("renderTasks must have %s", want)
		}
	}
	css := readWebFile(t, "styles.css")
	if !strings.Contains(css, "grid-template-columns: repeat(auto-fit, minmax(220px, 1fr))") {
		t.Errorf("the task columns must wrap on a tablet rather than squeeze")
	}
}
