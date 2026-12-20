package web

import (
	"strings"
	"testing"
)

// The queue card above the composer read "Queue: 1 message(s)  null" for hours
// (owner, 2026-12-11): the collapsed card handed a null to replaceChildren,
// which writes it into the page as the text "null". The stub below behaves
// like the DOM in that one respect.
const queueCardStub = `
function tr (s) { return s }
const uploadRef = /\/uploads\/([0-9]{8}-[0-9]{6}-[0-9a-f]{16}\.(?:png|jpg|gif|webp))/g
const st = { sel: { id: 's1' }, queueOpen: false, editingSent: null, sent: { sid: 's1', list: [] } }
function sentOf (sid) { return st.sent.list }
function textOf (n) { return typeof n === 'object' && n !== null ? n.text : String(n) }
function h (tag, attrs, ...kids) { return { tag, text: kids.flat().filter(k => k != null).map(textOf).join('') } }
function sentFrom () { return '' }
function sentChip (m) { return h('span', null, m.status) }
function queueItem (m) { return h('li', null, m.text) }
const __bar = { text: '', replaceChildren (...kids) { this.text = kids.map(textOf).join('') } }
const __insp = { querySelector: () => __bar }
function $ () { return __insp }
`

func TestQueueCardNeverShowsNull(t *testing.T) {
	var got []string
	img := "/home/dev/.local/state/aiagent/uploads/20261211-105805-0123456789abcdef.png"
	runChipJSWith(t, queueCardStub, []string{"queuePreview", "queueBarParts", "drawQueueBar"}, `
const cases = [
  { text: 'ดูรูปนี้หน่อย\n\nรูปแนบ 1: `+img+`\nรูปแนบ 2: `+img+`', status: 'sending' },
  { text: 'รูปแนบ 1: `+img+`\nรูปแนบ 2: `+img+`', status: 'sending' },
  { text: 'x'.repeat(200), status: 'queued' },
  { text: 'ข้อความสั้น', status: 'queued' },
  { text: '', status: 'queued' }
]
const out = []
for (const c of cases) {
  st.sent.list = [c]
  st.queueOpen = false
  drawQueueBar()
  out.push(__bar.text)
}
console.log(JSON.stringify(out))`, &got)
	want := []string{
		"🕓 คิว 1 ข้อความ · ดูรูปนี้หน่อย",
		"🕓 คิว 1 ข้อความ · 🖼 2 รูป",
		"🕓 คิว 1 ข้อความ · " + strings.Repeat("x", 80) + "…",
		"🕓 คิว 1 ข้อความ · ข้อความสั้น",
		"🕓 คิว 1 ข้อความ",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("card %d = %q, want %q", i, got[i], want[i])
		}
		if strings.Contains(got[i], "null") {
			t.Errorf("card %d shows the text null: %q", i, got[i])
		}
	}
}

// Nothing in app.js may pass a conditional null to replaceChildren.
func TestQueueBarDoesNotPassNullToReplaceChildren(t *testing.T) {
	body := jsFunc(t, readWebFile(t, "app.js"), "drawQueueBar")
	if strings.Contains(body, ": null)") {
		t.Error("drawQueueBar hands a null to replaceChildren; it writes the text null into the card")
	}
}

// A failed message sent again keeps its entry and says so; it offers no second
// Send again.
func TestResendKeepsTheFailedEntry(t *testing.T) {
	app := readWebFile(t, "app.js")
	re := jsFunc(t, app, "resendSent")
	if !strings.Contains(re, "resendOf: m.id") || strings.Contains(re, "/cancel") {
		t.Error("resendSent must send resendOf and must not cancel the failed entry")
	}
	if !strings.Contains(jsFunc(t, app, "drawOutgoing"), "!m.resentAs") {
		t.Error("a message already sent again must not offer Send again")
	}
}
