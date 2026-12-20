package web

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// The per-session command counts and the header's token chip are small pure
// functions of app.js, run in node with the same stubs as the usage panel.
const chipJSStub = `
function tr (s) { return s }
let __now = 1000000
Date.now = () => __now
let __calls = []
let __renders = 0
let __fail = null
let __admin = true
function isUser () { return !__admin }
function api (path) {
  __calls.push(path)
  if (__fail) return Promise.reject(__fail)
  return Promise.resolve({ totals: { in: 9000, out: 3300, cache: 500000 } })
}
function renderEnergy () { __renders++ }
`

func runChipJS(t *testing.T, fns []string, body string, out interface{}) {
	t.Helper()
	runChipJSWith(t, chipJSStub, fns, body, out)
}

// runChipJSWith runs functions of app.js in node after the given stubs.
func runChipJSWith(t *testing.T, stub string, fns []string, body string, out interface{}) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	app := readWebFile(t, "app.js")
	var src strings.Builder
	src.WriteString(stub)
	for _, fn := range fns {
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

func TestCommandsLineShowsBothCountsOnlyWhenPresent(t *testing.T) {
	var got []string
	runChipJS(t, []string{"commandsLine"}, `console.log(JSON.stringify([
	  commandsLine({ commands: { human: 3, pm: 5 } }),
	  commandsLine({ commands: { human: 0, pm: 2 } }),
	  commandsLine({}),
	  commandsLine(null)
	]))`, &got)
	want := []string{"คุณพิมพ์ 3 · PM ส่งให้ 5", "คุณพิมพ์ 0 · PM ส่งให้ 2", "", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("commandsLine = %q, want %q", got, want)
	}
}

func TestCommandCountsAreOnTheDetailPanelAndTheListRow(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "sessionPanel"), "commandsLine(") {
		t.Error("the Details tab must show commandsLine(sess)")
	}
	if !strings.Contains(jsFunc(t, app, "sessionCard"), "commandsLine(") {
		t.Error("the list row must show a quiet commandsLine(sess)")
	}
}

func TestTokenChipTextIsInputPlusOutputOnly(t *testing.T) {
	var got []string
	runChipJS(t, []string{"tokenText", "tokensOf", "tokenChipText"}, `console.log(JSON.stringify([
	  tokenChipText({ totals: { in: 9000, out: 3300, cache: 500000 } }),
	  tokenChipText({ totals: { in: 950, out: 0, cache: 0 } }),
	  tokenChipText({ totals: { in: 1000000, out: 200000, cache: 0 } }),
	  tokenChipText(null)
	]))`, &got)
	want := []string{"12.3k", "950", "1.2M", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("tokenChipText = %q, want %q", got, want)
	}
}

func TestTokenChipPollsAtMostEverySixtySecondsAndHidesOn403(t *testing.T) {
	var got struct {
		Calls1, Calls2, Calls3, Calls4 int
		Text                           string
		Denied                         bool
		CallsUser                      int
	}
	runChipJS(t, []string{"tokenText", "tokensOf", "tokenChipText", "pollTokenChip"}, `
const usageTtlMs = 60000
const tokenChip = { at: 0, loading: false, denied: false, text: '' }
;(async () => {
  pollTokenChip(); await new Promise(r => setTimeout(r, 5))
  const c1 = __calls.length
  __now += 30000; pollTokenChip(); await new Promise(r => setTimeout(r, 5))
  const c2 = __calls.length
  __now += 31000; pollTokenChip(); await new Promise(r => setTimeout(r, 5))
  const c3 = __calls.length
  const text = tokenChip.text
  __fail = Object.assign(new Error('no'), { status: 403 })
  __now += 61000; pollTokenChip(); await new Promise(r => setTimeout(r, 5))
  const denied = tokenChip.denied
  __now += 61000; pollTokenChip(); await new Promise(r => setTimeout(r, 5))
  const c4 = __calls.length
  __admin = false; tokenChip.denied = false; __now += 61000
  const before = __calls.length
  pollTokenChip(); await new Promise(r => setTimeout(r, 5))
  console.log(JSON.stringify({ Calls1: c1, Calls2: c2, Calls3: c3, Calls4: c4, Text: text, Denied: denied, CallsUser: __calls.length - before }))
})()`, &got)
	if got.Calls1 != 1 || got.Calls2 != 1 || got.Calls3 != 2 {
		t.Errorf("calls = %d,%d,%d, want 1,1,2 (a second fetch only after 60 s)", got.Calls1, got.Calls2, got.Calls3)
	}
	if got.Text != "12.3k" {
		t.Errorf("chip text = %q, want 12.3k", got.Text)
	}
	if !got.Denied {
		t.Error("a 403 must hide the chip")
	}
	if got.Calls4 != 3 {
		t.Errorf("after a 403 the poll must stop asking: calls = %d, want 3", got.Calls4)
	}
	if got.CallsUser != 0 {
		t.Error("a user token must never call /usage")
	}
}

func TestTokenChipSitsBesideTheQuotaBadgeAndOpensTheTokenPanel(t *testing.T) {
	app := readWebFile(t, "app.js")
	energy := jsFunc(t, app, "renderEnergy")
	if !strings.Contains(energy, "tokenChipNode(") || !strings.Contains(energy, "pollTokenChip(") {
		t.Error("renderEnergy must draw the token chip beside the Quota badge and poll it")
	}
	node := jsFunc(t, app, "tokenChipNode")
	if !strings.Contains(node, "openTokenPanel") {
		t.Error("the chip must open the Token use panel")
	}
}
