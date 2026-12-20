package web

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// The quota pace line and the quota band alerts are pure functions of app.js.
// They run in node with a stub tr (Thai in, Thai out, so the expected text is
// the text the page shows in Thai) and a stub currentLang.
const quotaJSStub = `
var __lang = 'th'
function currentLang () { return __lang }
function tr (s) { return s }
`

// runQuotaJS evaluates the named functions of app.js with the stubs, then the
// body, and decodes the body's single console.log(JSON) line into out.
func runQuotaJS(t *testing.T, body string, out interface{}) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH; the pure quota functions cannot be run")
	}
	app := readWebFile(t, "app.js")
	var src strings.Builder
	src.WriteString(quotaJSStub)
	for _, fn := range []string{"durationText", "paceLine", "quotaBandCrossings", "localeTag"} {
		// jsFunc stops before the closing brace at column 0
		src.WriteString(jsFunc(t, app, fn))
		src.WriteString("\n}\n")
	}
	src.WriteString(body)
	raw, err := exec.Command("node", "-e", src.String()).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), out); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}
}

// Shorthand for the quota fixtures the tests build in JS.
const quotaJSFixtures = `
function Q (rem, state) {
  return [{ providerId: 'anthropic', windowMinutes: 300, confidence: 'actual', remainingPercent: rem,
    usedPercent: 100 - rem, pace: state ? { elapsedPercent: 50, projectedPercent: 90, minutesToReset: 100, state: state,
      minutesToExhaust: state === 'over' ? 60 : undefined } : undefined }]
}
function run (seq) {
  let b = null
  const kinds = []
  for (const s of seq) {
    const r = quotaBandCrossings(b, Q(s[0], s[1]))
    b = r.next
    kinds.push(r.events.map(e => e.kind))
  }
  return kinds
}
`

func TestPaceLineIsNullWithoutAPace(t *testing.T) {
	var got interface{}
	runQuotaJS(t, `console.log(JSON.stringify(paceLine({ confidence: 'actual', remainingPercent: 50 })))`, &got)
	if got != nil {
		t.Fatalf("paceLine without q.pace must be null, got %v", got)
	}
}

func TestPaceLineSaysUnderOnAndOverInThePageLanguage(t *testing.T) {
	var got struct {
		Text string `json:"text"`
		Cls  string `json:"cls"`
	}
	body := `
const p = (state, projected, reset, exhaust) => paceLine({ confidence: 'actual',
  pace: { elapsedPercent: 40, projectedPercent: projected, minutesToReset: reset, minutesToExhaust: exhaust, state: state } })
console.log(JSON.stringify(p('under', 60, 130)))`
	runQuotaJS(t, body, &got)
	if got.Cls != "pace-under" {
		t.Errorf("under: cls = %q, want pace-under", got.Cls)
	}
	if want := "รีเซ็ตใน 2 ชม. 10 นาที · ตามจังหวะนี้จะใช้ทั้งรอบประมาณ 60% — เหลือให้ใช้เพิ่มได้"; got.Text != want {
		t.Errorf("under text = %q, want %q", got.Text, want)
	}

	var on struct {
		Text string `json:"text"`
		Cls  string `json:"cls"`
	}
	runQuotaJS(t, strings.Replace(body, "console.log(JSON.stringify(p('under', 60, 130)))",
		"console.log(JSON.stringify(p('on', 92, 35)))", 1), &on)
	if on.Cls != "pace-on" {
		t.Errorf("on: cls = %q, want pace-on", on.Cls)
	}
	if want := "รีเซ็ตใน 35 นาที · ตามจังหวะนี้จะใช้ทั้งรอบประมาณ 92%"; on.Text != want {
		t.Errorf("on text = %q, want %q", on.Text, want)
	}

	var over struct {
		Text string `json:"text"`
		Cls  string `json:"cls"`
	}
	runQuotaJS(t, strings.Replace(body, "console.log(JSON.stringify(p('under', 60, 130)))",
		"console.log(JSON.stringify(p('over', 120, 200, 150)))", 1), &over)
	if over.Cls != "pace-over" {
		t.Errorf("over: cls = %q, want pace-over", over.Cls)
	}
	// 200 minutes to reset, 150 minutes to exhaust: runs out 50 minutes early.
	if want := "รีเซ็ตใน 3 ชม. 20 นาที · ตามจังหวะนี้จะหมดประมาณ 50 นาที ก่อนรีเซ็ต"; over.Text != want {
		t.Errorf("over text = %q, want %q", over.Text, want)
	}

	// The server drops minutesToExhaust from the JSON when it is 0 (a plan already
	// at 100%): `over` without it still needs a line, not silence.
	var full struct {
		Text string `json:"text"`
		Cls  string `json:"cls"`
	}
	runQuotaJS(t, strings.Replace(body, "console.log(JSON.stringify(p('under', 60, 130)))",
		"console.log(JSON.stringify(p('over', 999, 200, undefined)))", 1), &full)
	if full.Cls != "pace-over" {
		t.Errorf("over without minutesToExhaust: cls = %q, want pace-over (the line must not vanish)", full.Cls)
	}
	if want := "รีเซ็ตใน 3 ชม. 20 นาที · ตามจังหวะนี้จะหมดประมาณ 3 ชม. 20 นาที ก่อนรีเซ็ต"; full.Text != want {
		t.Errorf("over without minutesToExhaust text = %q, want %q", full.Text, want)
	}
}

func TestDurationTextReadsMinutesHoursAndDays(t *testing.T) {
	var got []string
	runQuotaJS(t, `console.log(JSON.stringify([durationText(35), durationText(130), durationText(120), durationText(3*1440+4*60)]))`, &got)
	want := []string{"35 นาที", "2 ชม. 10 นาที", "2 ชม.", "3 วัน 4 ชม."}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("durationText = %q, want %q", got, want)
	}
}

func TestLocaleTagFollowsThePageLanguage(t *testing.T) {
	var got []string
	runQuotaJS(t, `
const out = []
for (const l of ['th', 'ja', 'ru', 'en']) { __lang = l; out.push(localeTag()) }
console.log(JSON.stringify(out))`, &got)
	want := []string{"th-TH", "ja-JP", "ru-RU", "en-GB"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("localeTag by language = %q, want %q", got, want)
	}
}

func TestQuotaBandFirstCallGivesNoEvents(t *testing.T) {
	var got struct {
		Events int `json:"events"`
		Keys   int `json:"keys"`
	}
	runQuotaJS(t, quotaJSFixtures+`
const r = quotaBandCrossings(null, Q(10, 'over'))
console.log(JSON.stringify({ events: r.events.length, keys: Object.keys(r.next).length }))`, &got)
	if got.Events != 0 {
		t.Errorf("first snapshot fired %d events, want 0 (a page that just opened must not alert)", got.Events)
	}
	if got.Keys != 1 {
		t.Errorf("first snapshot baseline has %d keys, want 1", got.Keys)
	}
}

func TestQuotaBandFiresLow40OnceWhileStayingBelow(t *testing.T) {
	var got [][]string
	runQuotaJS(t, quotaJSFixtures+`
console.log(JSON.stringify(run([[80], [50], [38], [36], [30]])))`, &got)
	want := [][]string{{}, {}, {"low40"}, {}, {}}
	assertKinds(t, got, want)
}

func TestQuotaBandLow40RearmsOnlyAboveFortyFivePercent(t *testing.T) {
	var got [][]string
	runQuotaJS(t, quotaJSFixtures+`
console.log(JSON.stringify(run([[50], [38], [44], [39]])))`, &got)
	assertKinds(t, got, [][]string{{}, {"low40"}, {}, {}})

	runQuotaJS(t, quotaJSFixtures+`
console.log(JSON.stringify(run([[50], [38], [46], [39]])))`, &got)
	assertKinds(t, got, [][]string{{}, {"low40"}, {}, {"low40"}})
}

func TestQuotaBandFiresLow15AndLow40Once(t *testing.T) {
	var got [][]string
	runQuotaJS(t, quotaJSFixtures+`
console.log(JSON.stringify(run([[50], [38], [14], [10]])))`, &got)
	assertKinds(t, got, [][]string{{}, {"low40"}, {"low15"}, {}})

	runQuotaJS(t, quotaJSFixtures+`
console.log(JSON.stringify(run([[50], [12]])))`, &got)
	assertKinds(t, got, [][]string{{}, {"low15", "low40"}})
}

func TestQuotaBandFiresOverOnceAndRearmsWhenPaceRecovers(t *testing.T) {
	var got [][]string
	runQuotaJS(t, quotaJSFixtures+`
console.log(JSON.stringify(run([[80, 'under'], [80, 'over'], [80, 'over'], [80, 'under'], [80, 'over']])))`, &got)
	assertKinds(t, got, [][]string{{}, {"over"}, {}, {}, {"over"}})
}

func TestQuotaBandWindowResetDoesNotFire(t *testing.T) {
	var got [][]string
	runQuotaJS(t, quotaJSFixtures+`
console.log(JSON.stringify(run([[50], [12], [35], [14]])))`, &got)
	// 12 fired both; the window reset to 35 is a jump up and stays silent;
	// 14 is below 15 again and low15 had not fired in the new window.
	assertKinds(t, got, [][]string{{}, {"low15", "low40"}, {}, {"low15"}})
}

func TestQuotaBandIgnoresQuotasWithoutAReading(t *testing.T) {
	var got struct {
		Events int `json:"events"`
		Keys   int `json:"keys"`
	}
	runQuotaJS(t, `
const quotas = [
  { providerId: 'anthropic', windowMinutes: 300, confidence: 'stale', remainingPercent: 5 },
  { providerId: 'openai', windowMinutes: 300, confidence: 'unknown', remainingPercent: null },
  { providerId: 'google', windowMinutes: 300, confidence: 'actual', remainingPercent: null }
]
const r = quotaBandCrossings(null, quotas)
console.log(JSON.stringify({ events: r.events.length, keys: Object.keys(r.next).length }))`, &got)
	if got.Events != 0 || got.Keys != 0 {
		t.Errorf("quotas without a reading gave events=%d keys=%d, want 0 and 0", got.Events, got.Keys)
	}
}

func assertKinds(t *testing.T, got, want [][]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d steps, want %d", len(got), len(want))
	}
	for i := range want {
		if strings.Join(got[i], ",") != strings.Join(want[i], ",") {
			t.Errorf("step %d: events %v, want %v", i, got[i], want[i])
		}
	}
}

// The panel shows the pace line under each actual quota, and the reset time
// follows the page language rather than a fixed Thai locale.
func TestQuotaPanelShowsPaceAndTheResetInThePageLanguage(t *testing.T) {
	app := readWebFile(t, "app.js")
	panel := jsFunc(t, app, "overviewPanel")
	if !strings.Contains(panel, "paceLine(") {
		t.Errorf("overviewPanel must show each quota's pace through paceLine")
	}
	if strings.Contains(panel, "'th-TH'") {
		t.Errorf("overviewPanel must not format the reset time with a fixed 'th-TH' locale; use localeTag()")
	}
	if !strings.Contains(panel, "localeTag()") {
		t.Errorf("overviewPanel must format the reset time with localeTag()")
	}
	if !strings.Contains(jsFunc(t, app, "localeTag"), "currentLang()") {
		t.Errorf("localeTag must read the page language through currentLang()")
	}
}

// The alerts are raised where a new snapshot is applied, so both the poll and
// the snapshot refresh call the same hook, and nothing else in the page does.
func TestQuotaAlertsAreRaisedWhereSnapshotsArrive(t *testing.T) {
	app := readWebFile(t, "app.js")
	if strings.Count(app, "noteQuotaAlerts()") < 2 {
		t.Errorf("noteQuotaAlerts() must be called from poll() and refreshSnapshot()")
	}
	if !strings.Contains(app, "let quotaBaseline = null") {
		t.Errorf("the alert baseline must be a module variable: let quotaBaseline = null")
	}
	if !strings.Contains(jsFunc(t, app, "noteQuotaAlerts"), "toast(") {
		t.Errorf("noteQuotaAlerts must show the alerts with toast()")
	}
}
