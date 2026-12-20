package web

import (
	"strings"
	"testing"
)

// The session pane's header (owner, 2026-12-09): a quota bar, a back row, the
// session row and a mode hint stacked ~250px above the conversation on a
// 2000px desktop. The real layout is checked in a browser by
// internal/world/session_header_browser_test.go; these run sessionHeader,
// modeSwitch and renderBanner of app.js in node.
const headerJSStub = `
function tr (s) { return s }
function h (tag, attrs, ...kids) { return { tag, style: {}, attrs: attrs || {}, kids: kids.flat(Infinity).filter(k => k != null && k !== false) } }
const st = { snap: { quotas: [], warnings: [] } }
let __user = false
function isUser () { return __user }
function avatarFace () { return 'face' }
function agentColor () { return '#000' }
function stateText () { return 'running' }
function nameOf (s) { return s.displayName }
function pmBadge () { return null }
function creatorChip () { return null }
function remoteChip () { return null }
const runtimeName = { claudeCode: 'Claude Code' }
function adminToggle () { return { tag: 'button', attrs: { class: 'pill ask' }, kids: ['adminToggle'] } }
function pmToggle () { return { tag: 'button', attrs: { class: 'pill work' }, kids: ['pmToggle'] } }
function modelRow () { return { tag: 'div', attrs: { class: 'modelRow' }, kids: ['modelRow'] } }
function noticesCtl () { return { tag: 'div', attrs: { class: 'notices' }, kids: ['bell'] } }
function promptBox () { return null }
function back () {}
function switchMode () {}
const providerName = { anthropic: 'Claude' }
function windowName () { return '5 ชม.' }
function localeTag () { return 'th-TH' }
const __banner = { hidden: true, className: '', textContent: '' }
function $ () { return __banner }
function cls (n) { return (n && n.attrs && n.attrs.class) || '' }
function text (n) { return typeof n === 'string' ? n : (n.kids || []).map(text).join('') }
`

const headerSess = `{ sessionId: 's1', displayName: 'admin aiagent', runtimeType: 'claudeCode', repoId: 'Projects', live: true, status: 'running', messageVia: 'tmux' }`

// Everything above the tabs is one row container: the back arrow, the
// session, its chips, the model and mode controls and the bell are siblings,
// so a wide pane lays them out on one line.
func TestSessionHeaderIsOneRow(t *testing.T) {
	var got struct {
		Top     string   `json:"top"`
		Kids    []string `json:"kids"`
		Nested  int      `json:"nested"`
		Back    string   `json:"back"`
		BackTip string   `json:"backTip"`
	}
	runChipJSWith(t, headerJSStub, []string{"modeSwitch", "sessionHeader"}, `
const out = sessionHeader(`+headerSess+`)
const top = out[0]
const all = []
const walk = n => { if (n && typeof n === 'object') { all.push(n); (n.kids || []).forEach(walk) } }
walk(top)
const backBtn = all.find(n => n.attrs.onclick === back)
console.log(JSON.stringify({
  top: cls(top),
  kids: top.kids.map(k => cls(k) + ':' + text(k)),
  nested: all.filter(n => /\bsessBar\b/.test(cls(n))).length,
  back: backBtn ? text(backBtn) : '',
  backTip: backBtn ? (backBtn.attrs['aria-label'] || '') + '|' + (backBtn.attrs.title || '') : ''
}))`, &got)
	if !strings.Contains(got.Top, "sessTop") {
		t.Fatalf("the header's first node must be the .sessTop row, got %q", got.Top)
	}
	if got.Nested != 0 {
		t.Errorf("the back button must not sit on a row of its own (.sessBar)")
	}
	joined := strings.Join(got.Kids, " | ")
	for _, want := range []string{"modelRow", "notices", "state"} {
		if !strings.Contains(joined, want) {
			t.Errorf(".sessTop must hold %s directly, has %s", want, joined)
		}
	}
	if !strings.Contains(joined, "สลับโหมด (Shift+Tab)") {
		t.Errorf("the mode button must be in the same row, has %s", joined)
	}
	if got.Back != "←" {
		t.Errorf("the back button is an arrow only, got %q", got.Back)
	}
	if got.BackTip != "← ภาพรวม|← ภาพรวม" {
		t.Errorf("the back arrow must still be named for a screen reader and a tooltip, got %q", got.BackTip)
	}
}

// The runtime's hint about Shift+Tab is the button's tooltip, not a line.
func TestModeHintIsTheButtonTitle(t *testing.T) {
	var got []struct {
		Tag   string `json:"tag"`
		Title string `json:"title"`
		Kids  int    `json:"kids"`
	}
	runChipJSWith(t, headerJSStub, []string{"modeSwitch"}, `
const b = rt => modeSwitch(Object.assign(`+headerSess+`, { runtimeType: rt }))
console.log(JSON.stringify(['claudeCode', 'codexCli', 'agyCli'].map(rt => { const n = b(rt); return { tag: n.tag, title: n.attrs.title, kids: n.kids.length } })))`, &got)
	want := []string{"Claude Code: สลับโหมดสิทธิ์ของ Claude Code ตามที่ CLI กำหนด", "Codex: ปุ่มนี้สลับ plan mode ไม่ใช่โหมดการอนุมัติ", "Antigravity: กดแล้วสลับ accept-edits → auto → plan"}
	for i, g := range got {
		if g.Tag != "button" {
			t.Errorf("modeSwitch must be the button alone, got a %s", g.Tag)
		}
		if !strings.Contains(g.Title, "ส่ง Shift+Tab เข้า session นี้ครั้งเดียว") || !strings.Contains(g.Title, want[i]) {
			t.Errorf("the button's title must keep what it does and add the hint %q, got %q", want[i], g.Title)
		}
	}
}

// The full-width quota bar showed at 69% (eco). It shows from critical
// (30% or less left) and is a slim pill; below that the top bar's Quota badge
// carries the number.
func TestQuotaBannerOnlyFromCritical(t *testing.T) {
	var got []struct {
		Hidden bool   `json:"hidden"`
		Class  string `json:"class"`
		Text   string `json:"text"`
	}
	runChipJSWith(t, headerJSStub, []string{"quotaLevel", "renderBanner"}, `
const QUOTA_PILL_MS = 8000, quotaSeenKey = 'aiagentQuotaSeen'
const localStorage = { getItem: () => null, setItem () {} }
setTimeout = () => 0
__banner.replaceChildren = (...k) => { __banner.textContent = k.map(text).join('') }
const q = (mode, used) => ({ providerId: 'anthropic', confidence: 'actual', mode, usedPercent: used, windowMinutes: 300 })
const res = []
for (const qs of [[q('normal', 20)], [q('eco', 69)], [q('critical', 80)], [q('reserve', 95)]]) {
  st.snap.quotas = qs
  renderBanner()
  res.push({ hidden: __banner.hidden, class: __banner.className, text: __banner.textContent })
}
st.snap.quotas = [q('eco', 69)]; st.snap.warnings = ['a warning']
renderBanner()
res.push({ hidden: __banner.hidden, class: __banner.className, text: __banner.textContent })
console.log(JSON.stringify(res))`, &got)
	if !got[0].Hidden || !got[1].Hidden {
		t.Errorf("normal and eco quotas must not show the bar: %+v", got[:2])
	}
	for _, g := range got[2:4] {
		if g.Hidden || !strings.Contains(g.Class, "quotaPill") || !strings.Contains(g.Text, "Claude ใช้ไป") {
			t.Errorf("a critical or reserve quota must show as a slim pill: %+v", g)
		}
	}
	if got[4].Hidden || got[4].Text != "a warning" || strings.Contains(got[4].Class, "quotaPill") {
		t.Errorf("a service warning still shows as the bar: %+v", got[4])
	}
}
