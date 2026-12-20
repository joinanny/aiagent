package web

import (
	"strings"
	"testing"
)

const subModelStub = `
function modelName (id) {
  if (!id) return tr('ไม่ทราบ')
  const m = /^claude-([a-z]+)-(\d+)(?:-(\d+))?/.exec(id)
  if (m) return m[1][0].toUpperCase() + m[1].slice(1) + ' ' + m[2] + (m[3] && m[3].length < 3 ? '.' + m[3] : '')
  return id
}
`

// Owner, 2026-12-10: each sub-agent shows the model it really ran on, as a
// chip coloured by tier, so the quota / right-model skills can be checked.
func TestSubAgentModelChipText(t *testing.T) {
	var got []string
	runChipJSWith(t, chipJSStub+subModelStub, []string{"subModelShort", "subModelTier"}, `console.log(JSON.stringify([
  subModelShort({ model: 'claude-haiku-5-5' }),
  subModelShort({ model: 'claude-sonnet-5-5[1m]' }),
  subModelShort({ model: 'claude-opus-5-5' }),
  subModelShort({ model: 'claude-fable-5-2' }),
  subModelShort({ model: 'claude-haiku-5-5-20261201' }),
  subModelShort({ model: 'gpt-5.5-codex' }),
  subModelShort({ model: '' }),
  subModelShort({ model: '<synthetic>' }),
  subModelShort({}),
  subModelTier({ model: 'claude-haiku-5-5', modelTier: 'small' }),
  subModelTier({ model: 'claude-fable-5-2', modelTier: '' }),
  subModelTier({ model: 'claude-fable-5-2' }),
  subModelTier({ model: 'claude-haiku-5-5' }),
  subModelTier({ model: 'claude-sonnet-5-5' }),
  subModelTier({ model: 'claude-opus-5-5' }),
  subModelTier({ model: 'gpt-5.5' }),
  subModelTier({ model: '<synthetic>', modelTier: 'top' }),
  subModelTier({})
]))`, &got)
	want := []string{"Haiku 5.5", "Sonnet 5.5", "Opus 5.5", "Fable 5.2", "Haiku 5.5", "gpt-5.5-codex", "", "", "",
		"small", "", "top", "small", "mid", "top", "", "", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestSubAgentTierTallyText(t *testing.T) {
	var got []string
	runChipJSWith(t, chipJSStub+subModelStub, []string{"subModelShort", "subModelTier", "subTierText"}, `console.log(JSON.stringify([
  subTierText({ subAgentTally: { running: 1, done: 3, tiers: { small: 3, mid: 1, top: 0 } }, subAgents: [{ model: 'claude-haiku-5-5' }] }),
  subTierText({ subAgents: [{ model: 'claude-haiku-5-5', modelTier: 'small' }, { model: 'claude-opus-5-5' }, { model: '' }] }),
  subTierText({ subAgentTally: { running: 1, done: 0 }, subAgents: [{ model: 'claude-sonnet-5-5' }] }),
  subTierText({ subAgents: [{ model: '' }] }),
  subTierText({})
]))`, &got)
	want := []string{"small 3 · mid 1 · top 0", "small 1 · mid 0 · top 1", "small 0 · mid 1 · top 0", "", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestSubAgentRowsShowTheModelChip(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "subCards"), "subModelChip(sa)") || !strings.Contains(jsFunc(t, app, "subCards"), "subTierText(sess)") {
		t.Error("subCards must show the model chip and the tier tally")
	}
	if !strings.Contains(jsFunc(t, app, "subList"), "subTierText(sess)") {
		t.Error("subList heading must show the tier tally")
	}
	css := readWebFile(t, "styles.css")
	for _, c := range []string{".modelChip.tier-small", ".modelChip.tier-mid", ".modelChip.tier-top"} {
		if !strings.Contains(css, c) {
			t.Errorf("styles.css lacks %s", c)
		}
	}
}
