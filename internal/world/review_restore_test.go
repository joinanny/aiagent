package world

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// frameDOM is just enough of a browser for reviewFrameScript: a page of h2
// sections, a parent window that records what the frame posts, and a way to
// deliver a message to the frame as if the parent had sent it.
const frameDOM = `
function node (tag, text) {
  var n = { tagName: tag, textContent: text || '', style: {}, attrs: {}, kids: [], on: {}, value: '' }
  n.setAttribute = function (k, v) { n.attrs[k] = v; if (k === 'style' && /display:none/.test(v)) n.style.display = 'none' }
  n.getAttribute = function (k) { return n.attrs[k] === undefined ? null : n.attrs[k] }
  n.addEventListener = function (k, f) { n.on[k] = f }
  n.appendChild = function (c) { n.kids.push(c) }
  n.insertBefore = function (c) { n.kids.push(c) }
  n.querySelector = function () { return null }
  n.focus = function () {}
  return n
}
var body = node('BODY')
var heads = TITLES.map(function (t) { var h = node('H2', t); h.parentNode = body; return h })
var document = {
  createElement: function (tag) { return node(tag.toUpperCase()) },
  querySelectorAll: function (sel) { return sel === 'h2' ? heads : [] }
}
var posted = []
var parentWin = { postMessage: function (m) { posted.push(JSON.parse(JSON.stringify(m))) } }
var listeners = []
var window = { parent: parentWin, addEventListener: function (k, f) { if (k === 'message') listeners.push(f) } }
function deliver (source, data) { listeners.forEach(function (f) { f({ source: source, data: data }) }) }
`

type frameRun struct {
	Items []ReviewItem `json:"items"`
	Areas []string     `json:"areas"`
	Shown []string     `json:"shown"`
}

func runFrame(t *testing.T, titles []string, after string) frameRun {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	tj, _ := json.Marshal(titles)
	src := "var TITLES = " + string(tj) + ";\n" + frameDOM + reviewFrameScript + "\n" + after + `
var bars = body.kids
console.log(JSON.stringify({
  items: posted[posted.length - 1].items,
  areas: bars.map(function (b) { return b.kids[2].value }),
  shown: bars.map(function (b) { return b.kids[2].style.display })
}))`
	raw, err := exec.Command("node", "-e", src).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	var got frameRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &got); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}
	return got
}

// Owner, 2026-12-05: verdicts vanished when the review modal was closed, so an
// agent built its own "copy result code / restore" panel. The web keeps a
// draft and hands it back to the frame; the frame shows it and reports it.
func TestReviewFrameRestoresADraftFromTheParent(t *testing.T) {
	got := runFrame(t, []string{"ข้อ A", "ข้อ B"}, `
deliver(parentWin, { aiagentReviewRestore: true, items: [
  { title: 'ข้อ B', verdict: 'revise', note: 'ปุ่มเล็กไป' },
  { title: 'ข้อ A', verdict: 'approve', note: '' } ] })`)
	want := []ReviewItem{{Title: "ข้อ A", Verdict: "approve"}, {Title: "ข้อ B", Verdict: "revise", Note: "ปุ่มเล็กไป"}}
	if len(got.Items) != 2 || got.Items[0] != want[0] || got.Items[1] != want[1] {
		t.Fatalf("restored report = %+v, want %+v", got.Items, want)
	}
	if got.Areas[1] != "ปุ่มเล็กไป" || got.Shown[1] != "block" || got.Shown[0] != "none" {
		t.Fatalf("the note box must show the restored note: areas=%q shown=%q", got.Areas, got.Shown)
	}
}

// The page was edited and its headings renamed, but it has the same number of
// sections: the draft is matched by position.
func TestReviewFrameRestoresByPositionWhenTitlesChanged(t *testing.T) {
	got := runFrame(t, []string{"ใหม่ 1", "ใหม่ 2"}, `
deliver(parentWin, { aiagentReviewRestore: true, items: [
  { title: 'เก่า 1', verdict: 'approve', note: '' },
  { title: 'เก่า 2', verdict: 'revise', note: 'สีผิด' } ] })`)
	if got.Items[0].Verdict != "approve" || got.Items[1].Verdict != "revise" || got.Items[1].Note != "สีผิด" {
		t.Fatalf("restored by position = %+v", got.Items)
	}
}

// Only the parent may restore: the page's own code or another window cannot
// set verdicts through this message.
func TestReviewFrameIgnoresARestoreNotFromTheParent(t *testing.T) {
	got := runFrame(t, []string{"ข้อ A"}, `
deliver({}, { aiagentReviewRestore: true, items: [{ title: 'ข้อ A', verdict: 'approve', note: '' }] })`)
	if got.Items[0].Verdict != "" {
		t.Fatalf("a restore from another window was applied: %+v", got.Items)
	}
}

// A draft that matches nothing reports the page unjudged again, and the parent
// answers an unjudged report with the draft: the frame takes one restore per
// load, so the two never ping-pong.
func TestReviewFrameTakesOneRestorePerLoad(t *testing.T) {
	got := runFrame(t, []string{"ข้อ A"}, `
var stale = { aiagentReviewRestore: true, items: [{ title: 'อื่น', verdict: 'approve', note: '' }, { title: 'อีก', verdict: 'approve', note: '' }] }
deliver(parentWin, stale)
var n = posted.length
deliver(parentWin, stale)
deliver(parentWin, { aiagentReviewRestore: true, items: [{ title: 'ข้อ A', verdict: 'approve', note: '' }] })
if (posted.length !== n) throw new Error('a second restore was taken: ' + posted.length + ' reports after ' + n)`)
	if got.Items[0].Verdict != "" {
		t.Fatalf("a non-matching draft set a verdict: %+v", got.Items)
	}
}
