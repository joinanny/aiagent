package world

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// barState runs reviewFrameScript on two sections, then after, and prints
// what a page's script can read from each bar: the inline outline of its two
// buttons, their aria-pressed, the bar's data-verdict, and how many reports
// went to the parent.
func barState(t *testing.T, after string) (bars []map[string]string, posts int) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	src := `var TITLES = ["ข้อ A", "ข้อ B"];` + "\n" + frameDOM + reviewFrameScript + "\n" + after + `
console.log(JSON.stringify({ posts: posted.length, bars: body.kids.map(function (b) {
  return { okOutline: b.kids[0].style.outline, fixOutline: b.kids[1].style.outline,
    okPressed: b.kids[0].getAttribute('aria-pressed'), fixPressed: b.kids[1].getAttribute('aria-pressed'),
    verdict: b.getAttribute('data-verdict') }
}) }))`
	raw, err := exec.Command("node", "-e", src).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	var got struct {
		Posts int                 `json:"posts"`
		Bars  []map[string]string `json:"bars"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &got); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}
	return got.Bars, got.Posts
}

// Owner, 2026-12-05: in the phone app (and Safari) a click on a review page's
// picture never stuck. The page read the verdict from the bar buttons' inline
// outline; WebKit reads outline 'none' back as "medium", so the page saw both
// buttons lit and reset the answer, over and over. An unchosen button now has
// no inline outline at all, and the choice is also said in attributes a page
// can read the same way in every browser.
func TestReviewFrameUnchosenButtonHasNoOutline(t *testing.T) {
	bars, _ := barState(t, `
body.kids[0].kids[1].on.click()`)
	b := bars[0]
	if b["okOutline"] != "" {
		t.Fatalf("unchosen ผ่าน outline = %q, want empty (WebKit reads 'none' back as 'medium')", b["okOutline"])
	}
	if b["fixOutline"] == "" {
		t.Fatalf("the chosen ต้องแก้ไข has no outline")
	}
	if b["okPressed"] != "false" || b["fixPressed"] != "true" || b["verdict"] != "revise" {
		t.Fatalf("bar attributes = %+v, want ผ่าน aria-pressed=false, ต้องแก้ไข true, data-verdict=revise", b)
	}
	u := bars[1]
	if u["okOutline"] != "" || u["fixOutline"] != "" || u["okPressed"] != "false" || u["fixPressed"] != "false" || u["verdict"] != "" {
		t.Fatalf("an unjudged bar = %+v, want no outline, both aria-pressed=false, data-verdict empty", u)
	}
}

// The app hooks into the page only after it has loaded, after the frame's
// first report. It asks, and the frame reports again; a page's own window
// asking is the same window in the app, so the source is not checked.
func TestReviewFrameReportsAgainWhenAsked(t *testing.T) {
	_, before := barState(t, ``)
	_, after := barState(t, `
deliver(window, { aiagentReviewAsk: true })`)
	if after != before+1 {
		t.Fatalf("reports after an ask = %d, want %d", after, before+1)
	}
}

// The chosen button, pressed again, cancels the choice: the section is
// unjudged again (the host counts verdict "" as not judged), and the last
// report to the host says so. Pressing the other button switches.
func TestReviewFrameVerdictToggle(t *testing.T) {
	bars, _ := barState(t, `
body.kids[0].kids[0].on.click()
body.kids[0].kids[0].on.click()
body.kids[1].kids[1].on.click()
body.kids[1].kids[0].on.click()`)
	a, b := bars[0], bars[1]
	if a["verdict"] != "" || a["okPressed"] != "false" || a["fixPressed"] != "false" || a["okOutline"] != "" {
		t.Fatalf("ผ่าน pressed twice = %+v, want unjudged", a)
	}
	if b["verdict"] != "approve" || b["okPressed"] != "true" || b["fixPressed"] != "false" || b["fixOutline"] != "" {
		t.Fatalf("ต้องแก้ไข then ผ่าน = %+v, want approve", b)
	}
}

func TestReviewFrameCancelReportsUnjudged(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	src := `var TITLES = ["ข้อ A", "ข้อ B"];` + "\n" + frameDOM + reviewFrameScript + `
body.kids[0].kids[1].on.click()
body.kids[0].kids[1].on.click()
console.log(JSON.stringify(posted[posted.length-1].items.map(function (i) { return i.verdict + '|' + i.note })))`
	raw, err := exec.Command("node", "-e", src).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	if got := strings.TrimSpace(string(raw)); got != `["|","|"]` {
		t.Fatalf("last report = %s, want both unjudged with no note", got)
	}
}

// Marketing: the verdict bar in the framed page was Thai in every language.
// The parent knows the page language and the frame cannot read it (sandbox
// without same-origin), so the parent sends the words and only the parent is
// heard. Without them the bar stays Thai.
func TestReviewFrameTakesLabelsFromTheParent(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	src := `var TITLES = ["ข้อ A"];` + "\n" + frameDOM + reviewFrameScript + `
var bar = body.kids[0]
function words () { return [bar.kids[0].textContent, bar.kids[1].textContent, bar.kids[2].placeholder].join('|') }
var before = words()
var labels = { aiagentReviewLabels: { ok: 'Pass', fix: 'Needs changes', placeholder: 'What to change', here: 'Here' } }
deliver({}, labels)
var other = words()
deliver(parentWin, labels)
var n = posted.length
deliver(parentWin, { aiagentReviewLabels: { ok: 42, fix: {}, placeholder: null } })
console.log(JSON.stringify({ before: before, other: other, after: words(), kept: n === posted.length }))`
	raw, err := exec.Command("node", "-e", src).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	var got struct {
		Before, Other, After string
		Kept                 bool
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &got); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}
	if got.Before != "ผ่าน|ต้องแก้ไข|ต้องแก้อะไร (บังคับเมื่อเลือกต้องแก้ไข)" {
		t.Errorf("default bar = %q, want Thai", got.Before)
	}
	if got.Other != got.Before {
		t.Errorf("labels from another window were applied: %q", got.Other)
	}
	if got.After != "Pass|Needs changes|What to change" {
		t.Errorf("bar after the parent's labels = %q (a non-string must be ignored)", got.After)
	}
}

// Owner, 2026-12-15: a note box with no count and an almost invisible resize
// corner. The box now has a visible "n/4000" counter, the same limit the server
// applies (characters, not bytes), a maxlength, and a visible grip hint.
func TestReviewFrameNoteBoxShowsACounterAndAGripHint(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	src := `var TITLES = ["ข้อ A"];` + "\n" + frameDOM + reviewFrameScript + `
var bar = body.kids[0];
bar.kids[1].on.click();
var area = bar.kids[2];
var out = { max: area.maxLength, resize: /resize:\s*vertical/.test(area.attrs.style || '') };
function find(n, key) { if (n.attrs && n.attrs[key] !== undefined) return n; for (var i = 0; i < n.kids.length; i++) { var r = find(n.kids[i], key); if (r) return r } return null }
var c = find(bar, 'data-note-count'), g = find(bar, 'data-note-grip');
out.before = c && c.textContent; out.grip = g && g.textContent;
area.value = 'กขค😀'; area.on.input();
out.after = c && c.textContent;
area.value = 'ก'.repeat(3600); area.on.input();
out.near = c && c.attrs['data-near'];
console.log(JSON.stringify(out))`
	raw, err := exec.Command("node", "-e", src).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	var got struct {
		Max    int    `json:"max"`
		Resize bool   `json:"resize"`
		Before string `json:"before"`
		After  string `json:"after"`
		Near   string `json:"near"`
		Grip   string `json:"grip"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &got); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}
	if got.Max != 4000 || !got.Resize {
		t.Fatalf("textarea maxLength=%d resize-vertical=%v, want 4000 and true", got.Max, got.Resize)
	}
	if got.Before != "0/4000" || got.After != "4/4000" {
		t.Fatalf("counter before %q after %q, want 0/4000 and 4/4000 (an emoji is one character)", got.Before, got.After)
	}
	if got.Near != "1" {
		t.Fatalf("counter data-near at 3600/4000 = %q, want 1", got.Near)
	}
	if !strings.Contains(got.Grip, "⇲") {
		t.Fatalf("grip hint = %q, want it to show the grip symbol", got.Grip)
	}
}
