package web

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// The token usage panel and its recommendations are pure functions of app.js
// plus one cached loader. They run in node with a stub tr (Thai in, Thai out),
// a stub currentLang, a stub api() that records the paths it is asked for, and
// a stub render() that counts redraws. Date.now is stubbed so the 60 second
// cache can be walked through without waiting.
const usageJSStub = `
var __lang = 'th'
function currentLang () { return __lang }
function tr (s) { return s }
const providerName = { openai: 'Codex', anthropic: 'Claude', google: 'Antigravity' }
const usageCache = {}
const usageTtlMs = 60000
let __now = 1000000
Date.now = () => __now
let __calls = []
let __renders = 0
function api (path) { __calls.push(path); return Promise.resolve({ days: 7, byAgent: [] }) }
function render () { __renders++ }
`

// runUsageJS evaluates the named functions of app.js with the stubs, then the
// body, and decodes the body's single console.log(JSON) line into out.
func runUsageJS(t *testing.T, body string, out interface{}) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH; the pure usage functions cannot be run")
	}
	app := readWebFile(t, "app.js")
	var src strings.Builder
	src.WriteString(usageJSStub)
	for _, fn := range []string{"tokenText", "tokensOf", "topUsers", "adviceRows", "usageKey", "loadUsage"} {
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

func TestTokenTextFormatsCountsCompactly(t *testing.T) {
	var got []string
	runUsageJS(t, `console.log(JSON.stringify([tokenText(999), tokenText(1200), tokenText(12300), tokenText(4500000), tokenText(0)]))`, &got)
	want := []string{"999", "1.2k", "12.3k", "4.5M", "0"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("tokenText = %q, want %q", got, want)
	}
}

func TestTopUsersOrdersByTokensAndCapsTheList(t *testing.T) {
	var got []string
	runUsageJS(t, `
const rows = [
  { sid: 'a', in: 10, out: 5 },
  { sid: 'b', in: 900, out: 300 },
  { sid: 'c', in: 50, out: 0 },
  { sid: 'd', in: 2000, out: 1 },
  { sid: 'e', in: 1, out: 1 }
]
console.log(JSON.stringify(topUsers(rows, 3).map(r => r.sid)))`, &got)
	want := []string{"d", "b", "c"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("topUsers(…, 3) = %q, want %q (largest first, capped at 3)", got, want)
	}

	var none []string
	runUsageJS(t, `console.log(JSON.stringify(topUsers(null, 3).map(r => r.sid)))`, &none)
	if len(none) != 0 {
		t.Errorf("topUsers(null) = %q, want an empty list", none)
	}
}

// adviceRows fixtures: one quota reading per provider, used percent as given.
const usageAdviceFixtures = `
function Qu (provider, used) {
  return { providerId: provider, windowMinutes: 300, confidence: 'actual', usedPercent: used, remainingPercent: 100 - used }
}
function Ag (sid, prov, model, inTok, outTok) {
  return { sid: sid, name: sid, prov: prov, model: model, room: '', in: inTok, out: outTok, cache: 0, lastAt: '2026-11-30T00:00:00Z' }
}
`

type adviceRow struct {
	SID    string `json:"sid"`
	Button bool   `json:"button"`
	Empty  bool   `json:"empty"`
}

func TestAdviceRowsIsEmptyBelowSixtyPercent(t *testing.T) {
	var got []interface{}
	runUsageJS(t, usageAdviceFixtures+`
const rows = adviceRows([Qu('anthropic', 59), Qu('openai', 12)], [Ag('x', 'anthropic', 'claude-opus-4-1', 1, 1)])
console.log(JSON.stringify(rows))`, &got)
	if len(got) != 0 {
		t.Errorf("no quota at 60%% used must give no advice rows, got %v", got)
	}
	var at []adviceRow
	runUsageJS(t, usageAdviceFixtures+`
console.log(JSON.stringify(adviceRows([Qu('openai', 60)], [Ag('x', 'openai', 'gpt-5', 1, 1)])))`, &at)
	if len(at) != 1 || at[0].SID != "x" {
		t.Errorf("a quota at exactly 60%% must give the advice rows, got %+v", at)
	}
}

func TestAdviceRowsCountsEveryProviderNotOnlyClaude(t *testing.T) {
	var got []adviceRow
	runUsageJS(t, usageAdviceFixtures+`
console.log(JSON.stringify(adviceRows([Qu('anthropic', 5), Qu('openai', 75)], [Ag('c1', 'openai', 'gpt-5', 900, 100)])))`, &got)
	if len(got) != 1 || got[0].SID != "c1" {
		t.Errorf("a Codex quota at 75%% must produce advice even when Claude is low, got %+v", got)
	}
}

func TestAdviceRowsGivesTheButtonOnlyToAClaudeOpusOrFableSession(t *testing.T) {
	var got []adviceRow
	runUsageJS(t, usageAdviceFixtures+`
console.log(JSON.stringify(adviceRows([Qu('anthropic', 80)], [
  Ag('opus', 'anthropic', 'claude-opus-4-1', 500, 500),
  Ag('fable', 'anthropic', 'fable', 400, 100),
  Ag('sonnet', 'anthropic', 'claude-sonnet-4-5', 300, 100),
  Ag('codex', 'openai', 'gpt-5', 200, 100)
])))`, &got)
	button := map[string]bool{}
	for _, r := range got {
		button[r.SID] = r.Button
	}
	if len(got) != 3 {
		t.Fatalf("want the top 3 agents, got %d rows: %+v", len(got), got)
	}
	if !button["opus"] || !button["fable"] {
		t.Errorf("a Claude opus or fable session must get the switch button flag, got %v", button)
	}
	if button["sonnet"] {
		t.Errorf("a Claude sonnet session must not get the switch button flag")
	}
	if button["codex"] {
		t.Errorf("a Codex session must get text only, never the button")
	}
}

func TestAdviceRowsWithNoAgentIsAnEmptyStateRow(t *testing.T) {
	var got []adviceRow
	runUsageJS(t, usageAdviceFixtures+`
console.log(JSON.stringify(adviceRows([Qu('anthropic', 90)], [])))`, &got)
	if len(got) != 1 || !got[0].Empty {
		t.Errorf("no agent with tokens must give one empty-state row, got %+v", got)
	}
}

func TestUsageKeyDiffersPerPeriod(t *testing.T) {
	var got []string
	runUsageJS(t, `console.log(JSON.stringify([usageKey(1), usageKey(7), usageKey(30), usageKey(7)]))`, &got)
	if got[0] == got[1] || got[1] == got[2] || got[0] == got[2] {
		t.Errorf("each period needs its own cache key, got %q", got)
	}
	if got[1] != got[3] {
		t.Errorf("the same period must give the same cache key, got %q and %q", got[1], got[3])
	}
}

// loadUsage fetches each period at most once while a request is in flight and
// again only after the 60 second cache has run out.
func TestLoadUsageCachesEachPeriodForSixtySeconds(t *testing.T) {
	var got struct {
		AfterFirst int      `json:"afterFirst"`
		Renders    int      `json:"renders"`
		Within60   int      `json:"within60"`
		After60    int      `json:"after60"`
		Other      int      `json:"other"`
		Paths      []string `json:"paths"`
	}
	runUsageJS(t, `
(async () => {
  const out = {}
  loadUsage(7)
  loadUsage(7)
  await new Promise(r => setTimeout(r, 0))
  out.afterFirst = __calls.length
  out.renders = __renders
  __now += 30000
  loadUsage(7)
  out.within60 = __calls.length
  __now += 31000
  loadUsage(7)
  out.after60 = __calls.length
  loadUsage(1)
  out.other = __calls.length
  out.paths = __calls
  console.log(JSON.stringify(out))
})()`, &got)
	if got.AfterFirst != 1 {
		t.Errorf("two loads while in flight must fetch once, fetched %d", got.AfterFirst)
	}
	if got.Renders < 1 {
		t.Errorf("the loader must redraw when the answer arrives, renders = %d", got.Renders)
	}
	if got.Within60 != 1 {
		t.Errorf("a load 30 seconds later must use the cache, fetches = %d", got.Within60)
	}
	if got.After60 != 2 {
		t.Errorf("a load after 61 seconds must fetch again, fetches = %d", got.After60)
	}
	if got.Other != 3 {
		t.Errorf("another period must fetch on its own, fetches = %d", got.Other)
	}
	if strings.Join(got.Paths, "|") != "/usage?days=7|/usage?days=7|/usage?days=1" {
		t.Errorf("paths = %q, want the /usage?days= contract", got.Paths)
	}
}

func TestUsagePanelFetchesTheContractAndRendersNotCounted(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(app, "api('/usage?days=' + days)") {
		t.Errorf("the usage loader must fetch api('/usage?days=' + days)")
	}
	if !strings.Contains(app, "const usageTtlMs = 60000") {
		t.Errorf("the usage cache must last 60 seconds: const usageTtlMs = 60000")
	}
	panel := jsFunc(t, app, "usagePanel")
	if !strings.Contains(panel, "notCounted") {
		t.Errorf("usagePanel must render the notCounted providers")
	}
	if !strings.Contains(panel, "loadUsage(") {
		t.Errorf("usagePanel must load through loadUsage, so the cache applies")
	}
	if !strings.Contains(jsFunc(t, app, "overviewPanel"), "usagePanel()") {
		t.Errorf("overviewPanel must show usagePanel()")
	}
}

// The 60% rule reads every provider's actual quota. Only the Claude
// reading card (the unknown case) may still look at providerId === 'anthropic'.
func TestQuotaAdviceNoLongerReadsOnlyClaudeForTheSixtyPercentRule(t *testing.T) {
	app := readWebFile(t, "app.js")
	advice := jsFunc(t, app, "quotaAdvice")
	i := strings.Index(advice, "const worst")
	if i < 0 {
		t.Fatalf("quotaAdvice has no `const worst` line; update this test with the rewrite")
	}
	if strings.Contains(advice[i:], "anthropic") {
		t.Errorf("the 60%% rule in quotaAdvice must look at every provider, not only anthropic")
	}
}
