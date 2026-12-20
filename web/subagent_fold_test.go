package web

import (
	"strings"
	"testing"
)

// Owner, 2026-12-06: sub-agents belong under their main agent. The village
// draws no character per sub-agent; the main agent's card and panel count
// them, running and finished.
func TestVillageDrawsNoSubAgentOfItsOwn(t *testing.T) {
	app := readWebFile(t, "app.js")
	if strings.Contains(jsFunc(t, app, "actorsFor"), "kind: 'sub'") {
		t.Error("actorsFor must not add an actor per sub-agent")
	}
	if !strings.Contains(jsFunc(t, app, "sessionCard"), "subTallyText(sess)") {
		t.Error("the List card must show the sub-agent tally")
	}
}

func TestSubAgentTallyText(t *testing.T) {
	var got []string
	runChipJS(t, []string{"subTally", "subTallyText"}, `console.log(JSON.stringify([
  subTallyText({ subAgentTally: { running: 1, done: 2 }, subAgents: [] }),
  subTallyText({ subAgentTally: { running: 0, done: 4 } }),
  subTallyText({ subAgents: [{ status: 'running' }, { status: 'done' }] }),
  subTallyText({})
]))`, &got)
	want := []string{"3 ตัวช่วย (ทำอยู่ 1)", "4 ตัวช่วย", "2 ตัวช่วย (ทำอยู่ 1)", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("subTallyText = %q, want %q", got, want)
	}
}

// Owner, 2026-12-06: a session another session opened is folded under it like
// a sub-agent. The card counts them; the panel lists them, each opening its
// own page (found among the folded sessions the server sends).
func TestChildSessionsAreCountedOnTheParent(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "sessionCard"), "childTallyText(sess)") {
		t.Error("the List card must show how many sessions it opened")
	}
	if !strings.Contains(jsFunc(t, app, "sessionHeader"), "childCards(sess)") {
		t.Error("the panel must list the sessions it opened")
	}
	if !strings.Contains(jsFunc(t, app, "allSessions"), "foldedSessions") {
		t.Error("a folded session's page must be found")
	}
	var got []string
	runChipJS(t, []string{"childTallyText"}, `console.log(JSON.stringify([
  childTallyText({ childTally: { running: 1, done: 1 } }),
  childTallyText({ childTally: { running: 0, done: 3 } }),
  childTallyText({})
]))`, &got)
	want := []string{"2 session ย่อย (ทำอยู่ 1)", "3 session ย่อย", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("childTallyText = %q, want %q", got, want)
	}
}
