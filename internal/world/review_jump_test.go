package world

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// jumpRun runs reviewFrameScript on three sections laid out 1000px apart in a
// 600px window, then after, and prints what the frame did: the scrollTo calls,
// the sections' inline outlines and the reports that went to the parent.
func jumpRun(t *testing.T, after string) (out struct {
	Scrolls []map[string]any `json:"scrolls"`
	Outline []string         `json:"outline"`
	Marks   []int            `json:"marks"`
	Focus   []any            `json:"focus"`
}) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	src := `var TITLES = ["ข้อ A", "ข้อ B", "ข้อ C"];` + "\n" + frameDOM + `
var timers = []; setTimeout = function (f) { timers.push(f); return timers.length };
clearTimeout = function () {};
var scrolls = [];
window.innerHeight = 600; window.pageYOffset = 0;
window.scrollTo = function (o) { scrolls.push(o) };
window.matchMedia = function (q) { return { matches: !!window.reduce } };
heads.forEach(function (h, i) { h.getBoundingClientRect = function () { return { top: 1000 * i + 100 - window.pageYOffset, bottom: 1000 * i + 140 - window.pageYOffset } } });
` + reviewFrameScript + `
body.kids.forEach(function (b, i) { b.getBoundingClientRect = function () { return { top: 1000 * i + 150 - window.pageYOffset, bottom: 1000 * i + 200 - window.pageYOffset } } });
` + after + `
console.log(JSON.stringify({ scrolls: scrolls, outline: heads.map(function (h) { return h.style.outline || '' }),
  marks: body.kids.map(function (b) { return b.kids.length }),
  focus: posted.map(function (m) { return m.focus === undefined ? null : m.focus }) }))`
	raw, err := exec.Command("node", "-e", src).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &out); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}
	return out
}

// Owner, 2026-12-10: a click on an item in the review window's list did
// nothing. The host now asks the frame (aiagentReviewJump + the item's number)
// and the frame scrolls the Nth section to the middle of its view.
func TestReviewFrameJumpScrollsTheNthSectionToTheMiddle(t *testing.T) {
	got := jumpRun(t, `deliver(parentWin, { aiagentReviewJump: 1 })`)
	if len(got.Scrolls) != 1 {
		t.Fatalf("scrolls = %v, want one scrollTo", got.Scrolls)
	}
	// section 1 spans 1100..1200; centered in 600px: 1100 - (600-100)/2 = 850
	if top, _ := got.Scrolls[0]["top"].(float64); top != 850 {
		t.Fatalf("scrolled to %v, want 850 (section centered, heading in view)", got.Scrolls[0]["top"])
	}
	if got.Scrolls[0]["behavior"] != "smooth" {
		t.Fatalf("behavior = %v, want smooth", got.Scrolls[0]["behavior"])
	}
}

func TestReviewFrameJumpRespectsReducedMotion(t *testing.T) {
	got := jumpRun(t, `window.reduce = true; deliver(parentWin, { aiagentReviewJump: 2 })`)
	if len(got.Scrolls) != 1 || got.Scrolls[0]["behavior"] != "auto" {
		t.Fatalf("scrolls = %v, want one jump with behavior auto", got.Scrolls)
	}
}

// The section is marked for 1.2 s with an outline and a small "here" marker
// (not colour only), then both are removed.
func TestReviewFrameJumpMarksTheSectionForAMoment(t *testing.T) {
	got := jumpRun(t, `deliver(parentWin, { aiagentReviewJump: 0 })`)
	if got.Outline[0] == "" || got.Outline[1] != "" {
		t.Fatalf("outlines = %q, want only section 0 outlined", got.Outline)
	}
	if got.Marks[0] != 5 || got.Marks[1] != 4 {
		t.Fatalf("bar children = %v, want a marker added to bar 0 only (2 buttons + note + counter line + marker)", got.Marks)
	}
	after := jumpRun(t, `deliver(parentWin, { aiagentReviewJump: 0 }); timers.forEach(function (f) { f() })`)
	if after.Outline[0] != "" {
		t.Fatalf("outline after 1.2 s = %q, want it gone", after.Outline[0])
	}
}

func TestReviewFrameJumpIgnoresWhatIsNotAJump(t *testing.T) {
	for name, send := range map[string]string{
		"a sibling window":   `deliver({}, { aiagentReviewJump: 1 })`,
		"no source":          `deliver(null, { aiagentReviewJump: 1 })`,
		"negative index":     `deliver(parentWin, { aiagentReviewJump: -1 })`,
		"index past the end": `deliver(parentWin, { aiagentReviewJump: 3 })`,
		"fraction":           `deliver(parentWin, { aiagentReviewJump: 1.5 })`,
		"a string":           `deliver(parentWin, { aiagentReviewJump: "1" })`,
		"NaN":                `deliver(parentWin, { aiagentReviewJump: NaN })`,
		"an array":           `deliver(parentWin, { aiagentReviewJump: [1] })`,
		"a flag, not number": `deliver(parentWin, { aiagentReviewJump: true })`,
	} {
		got := jumpRun(t, send)
		if len(got.Scrolls) != 0 || got.Outline[0]+got.Outline[1]+got.Outline[2] != "" {
			t.Errorf("%s: the frame scrolled or marked (%v %q)", name, got.Scrolls, got.Outline)
		}
	}
}

// The other way: a press on ผ่าน / ต้องแก้ไข reports which section it was, so
// the list can show the card as the current item. A restore reports none.
func TestReviewFrameReportsTheSectionAVerdictWasPressedIn(t *testing.T) {
	got := jumpRun(t, `body.kids[2].kids[0].on.click()`)
	last := got.Focus[len(got.Focus)-1]
	if n, ok := last.(float64); !ok || n != 2 {
		t.Fatalf("focus of the report after the click = %v, want 2 (all: %v)", last, got.Focus)
	}
	got = jumpRun(t, `deliver(parentWin, { aiagentReviewRestore: true, items: [{title:"ข้อ A",verdict:"approve"}] })`)
	if last := got.Focus[len(got.Focus)-1]; last != nil {
		t.Fatalf("a restore reported focus %v, want none", last)
	}
}
