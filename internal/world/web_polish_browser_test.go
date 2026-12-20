//go:build browser

// The owner's polish pass (2026-12-09, desktop Chrome ~2000px, Thai UI), in a
// real browser at the desktop and tablet widths:
//
//  1. the version beside the machine name is always readable;
//
//  2. the List starts under the top bar, with no empty block above it;
//
//  3. the quota pill warns, then goes: ✕ or a few seconds, and it stays gone
//     until the level changes; it never takes a row of the page;
//
//  4. the session header keeps its 48px avatar on one row;
//
//  5. the task board's columns wrap on a tablet instead of squeezing.
//
//     go test -tags browser -run TestWebPolishInBrowser ./internal/world/ -count=1
//
// POLISH_SHOTS=<dir> saves a screenshot of each page at each width.
package world

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// the quota the owner saw: Claude at 73% of its weekly window (critical)
const polishQuotaJS = `window.__q = st.snap.quotas = [{ providerId: 'anthropic', confidence: 'actual', mode: '%s', usedPercent: %d, remainingPercent: %d, windowMinutes: 10080, resetsAt: '2026-12-13T15:00:00Z' }]`

const polishTasksJS = `(() => {
  const now = Date.now()
  const at = m => new Date(now - m * 60000).toISOString()
  const t = (id, status, title, m) => ({ taskId: id, status, title, projectId: 'aiagent', provider: 'claude', kind: 'ux',
    attempts: status === 'queued' ? [] : [{ attemptId: id + '-a1', status: status === 'running' ? 'running' : 'ended' }], maxAttempts: 3,
    updatedAt: at(m), taskRevision: 1, acceptanceCriteria: ['it works'] })
  st.tasks = [
    t('T-101', 'queued', 'Polish the list page header spacing', 5),
    t('T-102', 'running', 'Restore the session avatar size on the one-row header', 9),
    t('T-103', 'running', 'Quota pill: dismiss and remember per level', 12),
    t('T-104', 'awaitingReview', 'Tasks page layout redesign with clear sections', 30),
    t('T-105', 'completed', 'Version chip beside the machine name', 60),
    t('T-106', 'failed', 'Browser test for the tablet layout', 90),
    t('T-107', 'cancelled', 'Old experiment that is no longer needed', 200)
  ]
  return true
})()`

type polishNav struct {
	Ver      string  `json:"ver"`
	VerShown bool    `json:"verShown"`
	VerClip  bool    `json:"verClip"`
	NameTip  string  `json:"nameTip"`
	TopH     float64 `json:"topH"`
}

type polishList struct {
	Gap     float64 `json:"gap"`
	Heading string  `json:"heading"`
}

type polishPill struct {
	Shown   bool    `json:"shown"`
	Close   bool    `json:"close"`
	Shift   float64 `json:"shift"`
	Width   float64 `json:"width"`
	PillH   float64 `json:"pillH"`
	Visible bool    `json:"visible"`
}

type polishTasks struct {
	Gap      float64 `json:"gap"`
	Cols     int     `json:"cols"`
	MinColW  float64 `json:"minColW"`
	Overflow bool    `json:"overflow"`
	Toolbar  bool    `json:"toolbar"`
	LaneHead string  `json:"laneHead"`
	Empty    string  `json:"empty"`
}

func TestWebPolishInBrowser(t *testing.T) {
	e := doneJobEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()

	p := startChrome(t)
	shots := os.Getenv("POLISH_SHOTS")
	read := func(js string, out any) {
		t.Helper()
		var raw string
		p.eval(t, "JSON.stringify("+js+")", &raw)
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			t.Fatal(err)
		}
	}

	for _, size := range []struct {
		name string
		w, h int
	}{{"desktop-2000", 2000, 1100}, {"laptop-1280", 1280, 800}, {"tablet-1024", 1024, 768}} {
		t.Run(size.name, func(t *testing.T) {
			p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": size.w, "height": size.h, "deviceScaleFactor": 1, "mobile": false})
			p.signIn(t, base, admin)
			p.call(t, "Page.navigate", map[string]any{"url": base + "/aiagent/?lang=th"})
			p.waitFor(t, "the Thai page", "document.readyState === 'complete' && typeof st !== 'undefined' && st.me && st.snap")
			p.waitFor(t, "the done job in the snapshot", "st.snap.sessions.some(x => x.sessionId === '"+doneJob+"')")
			p.eval(t, fmt.Sprintf(`(() => {
  stopEvents(); window.poll = () => {}
  // the page still refreshes its snapshot: every copy gets the same scene
  window.__q = []
  window.__fix = snap => {
    snap.host = 'Supachais-MacBook-Pro-M4-Max.local'
    const s = snap.sessions.find(x => x.sessionId === '%s')
    s.live = true; s.status = 'running'; s.activityType = 'reading'; s.messageVia = 'tmux'
    s.pinnable = true; s.role = 'admin'; s.model = 'claude-opus-5-5'; s.displayName = 'admin aiagent'; s.repoId = 'Projects'
    snap.quotas = window.__q; snap.warnings = []
    return snap
  }
  if (!window.__api) { window.__api = api; api = async (path, ...rest) => { const r = await window.__api(path, ...rest); return path === '/snapshot' ? window.__fix(r) : r } }
  window.__fix(st.snap)
  localStorage.removeItem('aiagentQuotaSeen')
  goView('list'); render(); renderBanner()
  return true
})()`, doneJob), nil)
			p.waitFor(t, "the list", "document.querySelector('#list h3')")
			time.Sleep(300 * time.Millisecond)

			// 1. the version chip
			var nav polishNav
			read(`(() => {
  const v = document.querySelector('#host .verChip'), n = document.querySelector('#host .hostName')
  const r = v ? v.getBoundingClientRect() : null
  return { ver: v ? v.textContent : '', verShown: !!r && r.width > 0 && getComputedStyle(v).visibility !== 'hidden',
    verClip: !!v && (v.scrollWidth > v.clientWidth + 1 || (r.width > 0 && (r.right > v.parentNode.getBoundingClientRect().right + 0.5 || r.right > document.querySelector('.top').getBoundingClientRect().right))), nameTip: n ? n.title : '', topH: document.querySelector('.top').getBoundingClientRect().height }
})()`, &nav)
			shot(t, p, shots, size.name+"-nav.png")
			t.Logf("%s: version %q shown %v clipped %v, name tooltip %q, top bar %.0fpx", size.name, nav.Ver, nav.VerShown, nav.VerClip, nav.NameTip, nav.TopH)
			// where the top bar has room (above 1320px) the version is there in
			// full; on a narrower bar it steps aside with the name, never half-shown
			if nav.Ver != "v"+Version || nav.VerClip || (size.w > 1320 && !nav.VerShown) {
				t.Errorf("the version chip must read v%s in full, got %q (shown %v, clipped %v)", Version, nav.Ver, nav.VerShown, nav.VerClip)
			}
			if size.w >= 1400 && nav.NameTip != "Supachais-MacBook-Pro-M4-Max.local" {
				t.Errorf("the machine name's tooltip must carry the full name, got %q", nav.NameTip)
			}

			// 2. the List starts under the top bar
			var list polishList
			read(`(() => {
  const h = document.querySelector('#list h3'), s = document.getElementById('stage')
  return { gap: h.getBoundingClientRect().top - s.getBoundingClientRect().top, heading: h.textContent }
})()`, &list)
			shot(t, p, shots, size.name+"-list-top.png")
			t.Logf("%s: %q starts %.0fpx under the top of the page", size.name, list.Heading, list.Gap)
			if list.Gap > 40 {
				t.Errorf("an empty block of %.0fpx sits above %q", list.Gap, list.Heading)
			}

			// 3. the quota pill at 73% weekly (critical)
			stageTop := func() float64 {
				var y float64
				p.eval(t, "document.getElementById('stage').getBoundingClientRect().top", &y)
				return y
			}
			before := stageTop()
			p.eval(t, fmt.Sprintf(polishQuotaJS, "critical", 73, 27)+`; renderBanner(); true`, nil)
			time.Sleep(200 * time.Millisecond)
			pill := func() polishPill {
				var v polishPill
				read(`(() => {
  const b = document.getElementById('banner'), r = b.getBoundingClientRect()
  return { shown: !b.hidden, close: !!b.querySelector('button.quotaClose'), width: r.width, pillH: r.height,
    visible: !b.hidden && r.height > 0 && b.classList.contains('quotaPill') }
})()`, &v)
				v.Shift = stageTop() - before
				return v
			}
			got := pill()
			shot(t, p, shots, size.name+"-list-quota.png")
			t.Logf("%s: quota pill shown %v, %.0fx%.0f, moved the page %.0fpx", size.name, got.Shown, got.Width, got.PillH, got.Shift)
			if !got.Visible || !got.Close {
				t.Errorf("a critical quota must warn with a ✕, got shown %v close %v", got.Visible, got.Close)
			}
			if got.Shift > 1 {
				t.Errorf("the quota pill pushed the page down %.0fpx; it must float, not take a row", got.Shift)
			}
			p.eval(t, "document.querySelector('#banner button.quotaClose') && document.querySelector('#banner button.quotaClose').click(), true", nil)
			p.eval(t, "renderBanner(), true", nil)
			if got = pill(); got.Visible {
				t.Errorf("the quota pill came back after ✕ at the same level")
			}
			// the next level brings it back
			p.eval(t, fmt.Sprintf(polishQuotaJS, "reserve", 92, 8)+`; renderBanner(); true`, nil)
			if got = pill(); !got.Visible {
				t.Errorf("a quota that crossed into reserve must warn again")
			}
			// and it goes by itself after a few seconds
			hid, shownAt := false, time.Now()
			for deadline := time.Now().Add(12 * time.Second); !hid && time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
				p.eval(t, "(b => b.hidden || !b.classList.contains('quotaPill'))(document.getElementById('banner'))", &hid)
			}
			var seen string
			p.eval(t, "localStorage.getItem('aiagentQuotaSeen') || ''", &seen)
			t.Logf("%s: the quota pill hid by itself after %.1fs, remembered %q", size.name, time.Since(shownAt).Seconds(), seen)
			if !hid || time.Since(shownAt) < 5*time.Second {
				t.Errorf("the quota pill must stay a few seconds, then hide by itself (hid %v after %s)", hid, time.Since(shownAt))
			}
			if !strings.Contains(seen, "|reserve|") {
				t.Errorf("hiding by itself must remember the reserve level, got %q", seen)
			}
			p.eval(t, "renderBanner(), true", nil)
			if got = pill(); got.Visible {
				t.Errorf("the quota pill came back after it hid by itself at the same level")
			}

			// 4. the session header keeps the avatar's size on one row
			p.eval(t, fmt.Sprintf(`(() => {
  if (innerWidth > 700) document.body.classList.add('typing')
  st.tab = 'chat'; select('session', '%s'); st.inspKey = ''; renderInspector()
  return true
})()`, doneJob), nil)
			p.waitFor(t, "the session pane", "document.querySelector('#insp .sessTop .ava')")
			time.Sleep(400 * time.Millisecond)
			var head struct {
				Ava  float64 `json:"ava"`
				Head float64 `json:"head"`
			}
			read(`(() => ({ ava: document.querySelector('#insp .sessTop .ava').getBoundingClientRect().width,
  head: document.querySelector('#insp .sessTop').getBoundingClientRect().height }))()`, &head)
			shot(t, p, shots, size.name+"-session-header.png")
			t.Logf("%s: avatar %.0fpx, header %.0fpx", size.name, head.Ava, head.Head)
			if head.Ava < 48 {
				t.Errorf("the session avatar is %.0fpx, want the list's 48px", head.Ava)
			}
			if size.w >= 1400 && head.Head > 80 {
				t.Errorf("the session header is %.0fpx tall, want one row (at most 80px)", head.Head)
			}
			p.eval(t, "document.body.classList.remove('typing'), st.sel = null, true", nil)

			// 5. the task board
			p.eval(t, polishTasksJS, nil)
			p.eval(t, "goView('tasks'), renderTasks(), true", nil)
			p.waitFor(t, "the task board", "document.querySelector('#tasks .tcol')")
			time.Sleep(300 * time.Millisecond)
			var tb polishTasks
			read(`(() => {
  const s = document.getElementById('stage'), box = document.getElementById('tasks')
  const cols = Array.from(box.querySelectorAll('.tboard > .tcol')).map(c => c.getBoundingClientRect())
  const rows = new Set(cols.map(r => Math.round(r.top)))
  const lane = box.querySelector('.tlane h3')
  const none = box.querySelector('.tnone')
  return { gap: box.querySelector('.tasksHead').getBoundingClientRect().top - s.getBoundingClientRect().top,
    cols: cols.length ? Math.round(cols.length / rows.size) : 0, minColW: Math.min(...cols.map(r => r.width)),
    overflow: box.scrollWidth > box.clientWidth + 1, toolbar: !!box.querySelector('.tasksToolbar .tfilters') && !!box.querySelector('.tasksToolbar .tpager'),
    laneHead: lane ? lane.textContent : '', empty: none ? none.textContent : '' }
})()`, &tb)
			shot(t, p, shots, size.name+"-tasks.png")
			t.Logf("%s: tasks %.0fpx under the top, %d columns a row, narrowest %.0fpx, sideways scroll %v", size.name, tb.Gap, tb.Cols, tb.MinColW, tb.Overflow)
			if tb.Gap > 40 {
				t.Errorf("an empty block of %.0fpx sits above the task board", tb.Gap)
			}
			if tb.Overflow || tb.MinColW < 200 {
				t.Errorf("the task columns are squeezed: narrowest %.0fpx, sideways scroll %v", tb.MinColW, tb.Overflow)
			}
			if !tb.Toolbar {
				t.Errorf("the filters and the pager must share one toolbar")
			}
			if tb.LaneHead == "" {
				t.Errorf("the blocked / failed / cancelled lane needs a heading")
			}
			if tb.Empty == "" || tb.Empty == "—" {
				t.Errorf("an empty column must say so in words, got %q", tb.Empty)
			}
		})
	}
	p.call(t, "Emulation.clearDeviceMetricsOverride", nil)
}
