package web

import (
	"strings"
	"testing"
)

// Owner, 2026-12-10: a click on an item in the review window's list did
// nothing. The card is now a real button that asks the framed page to scroll
// to its section, and a verdict pressed in the page marks its card current.

const reviewJumpStubs = `
function tr (s) { return s }
function h (tag, attrs, ...kids) {
  const e = { tag, attrs: attrs || {}, kids: kids.flat(Infinity).filter(k => k !== null && k !== false && k !== undefined) }
  return e
}
`

func TestReviewCardIsARealButtonThatPicksItsItem(t *testing.T) {
	var got struct {
		Outer, Inner, Type, Class, Current string
		Picked                             []int
		HasKeyHandler                      bool
		Marker                             bool
	}
	runMenuJS(t, []string{"reviewCard"}, reviewJumpStubs+`
const picked = []
const card = reviewCard({ title: 'ทำอะไร', verdict: 'approve' }, 3, true, i => picked.push(i))
const btn = card.kids[0]
btn.attrs.onclick()
console.log(JSON.stringify({ Outer: card.tag, Inner: btn.tag, Type: btn.attrs.type, Class: card.attrs.class,
  Current: btn.attrs['aria-current'] || '', Picked: picked,
  HasKeyHandler: !!(btn.attrs.onkeydown || card.attrs.onkeydown),
  Marker: JSON.stringify(card).includes('revHere') }))
`, &got)
	if got.Outer != "li" || got.Inner != "button" || got.Type != "button" {
		t.Errorf("card = <%s><%s type=%s>, want li > button type=button (Enter and Space then work natively)", got.Outer, got.Inner, got.Type)
	}
	if got.HasKeyHandler {
		t.Errorf("a key handler beside a native button would fire twice")
	}
	if len(got.Picked) != 1 || got.Picked[0] != 3 {
		t.Errorf("click picked %v, want [3]", got.Picked)
	}
	if !strings.Contains(got.Class, "revCheck") || !strings.Contains(got.Class, "approve") || !strings.Contains(got.Class, "cur") {
		t.Errorf("class = %q, want revCheck approve cur", got.Class)
	}
	if got.Current != "true" || !got.Marker {
		t.Errorf("current card: aria-current=%q marker=%v, want true and a text marker (not colour only)", got.Current, got.Marker)
	}
}

// Only a whole number that names an item is a focus; the page is sandboxed
// and its words are not trusted.
func TestReviewFocusOfAcceptsOnlyAnItemNumber(t *testing.T) {
	var got []int
	runMenuJS(t, []string{"reviewFocusOf"}, `
console.log(JSON.stringify([
  reviewFocusOf({ focus: 0 }, 3), reviewFocusOf({ focus: 2 }, 3), reviewFocusOf({}, 3),
  reviewFocusOf({ focus: 3 }, 3), reviewFocusOf({ focus: -1 }, 3), reviewFocusOf({ focus: 1.5 }, 3),
  reviewFocusOf({ focus: '1' }, 3), reviewFocusOf({ focus: null }, 3), reviewFocusOf({ focus: NaN }, 3)
]))`, &got)
	want := []int{0, 2, -1, -1, -1, -1, -1, -1, -1}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("case %d = %d, want %d", i, got[i], want[i])
		}
	}
}

func TestReviewJumpWiringInOpenReview(t *testing.T) {
	app := readWebFile(t, "app.js")
	dlg := jsFunc(t, app, "openReview")
	for _, want := range []string{
		"aiagentReviewJump: i",                   // the message the frame understands
		"w.postMessage({ aiagentReviewJump: i }", // sent to the frame, not broadcast
		"reviewFocusOf(e.data, items.length)",    // the reverse direction is validated
		"prefers-reduced-motion",                 // smooth scroll respects it
		"max-width: 900px",                       // stacked layout: bring the frame into view first
		"scrollIntoView",
	} {
		if !strings.Contains(dlg, want) {
			t.Errorf("openReview is missing %q", want)
		}
	}
	if !strings.Contains(dlg, "e.source !== $('reviewFrame').contentWindow") {
		t.Errorf("the message handler must still check the sender is the review frame")
	}
	html := readWebFile(t, "index.html")
	if !strings.Contains(html, `sandbox="allow-scripts allow-popups"`) {
		t.Errorf("the review frame must stay sandboxed without same-origin")
	}
	css := readWebFile(t, "styles.css")
	for _, want := range []string{".revCheckBtn:focus-visible", ".revCheck.cur"} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q (visible focus and current marker)", want)
		}
	}
}
