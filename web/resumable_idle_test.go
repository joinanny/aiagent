package web

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// A main Claude agent the CLI has finished (a stopped background job) is idle
// when the server can wake it: resumable. It sits with the idle agents, not in
// the finished list, and a message to it is a valid send. A sub-agent that is
// done keeps its own "เสร็จแล้ว". The logic is pure, so it runs in node with the
// stubs below (Thai in, Thai out).
const wakeJSStub = `
var __lang = 'th'
function tr (s) { return s }
function openReviewsOf () { return [] }
function nameOf (s) { return s.displayName }
var roomOfActivity = { running: 'code' }
var activityLabel = { running: 'กำลังทำ' }
var statusLabel = { running: 'ทำงานอยู่', idle: 'ว่าง รอคำสั่ง', ended: 'จบ session แล้ว', needsInput: 'รอคุณตอบ', completed: 'เสร็จแล้ว' }
var st = { snap: { sessions: [], runs: [] } }
`

const wakeJSFixtures = `
const wake = { sessionId: 'wake1', displayName: 'Wake', live: false, resumable: true, kind: 'bg', agentState: 'done', status: 'completed', runtimeType: 'claudeCode', messageVia: '', watches: [], subAgents: [] }
const dead = { sessionId: 'dead1', displayName: 'Dead', live: false, kind: 'bg', agentState: 'done', status: 'completed', runtimeType: 'claudeCode', messageVia: '', watches: [], subAgents: [] }
const liveSess = { sessionId: 'live1', displayName: 'Live', live: true, kind: 'bg', status: 'running', activityType: 'running', messageVia: 'agcmd', dispatchVia: 'ws', watches: [], subAgents: [{ id: 's1', status: 'done', type: 'general-purpose', description: 'helper', activityType: 'running' }] }
st.snap.sessions = [wake, dead, liveSess]
const actors = actorsFor()
const find = id => actors.find(a => a.id === id)
const w = find('wake1')
const sub = find('live1:s1')
console.log(JSON.stringify({
  cliDoneWake: cliDone(wake), cliDoneDead: cliDone(dead),
  usableWake: usable(wake), usableDead: usable(dead),
  canWake: canMessage(wake), canDead: canMessage(dead),
  stateWake: stateText(wake), stateDead: stateText(dead),
  routeWake: routeName(wake),
  wakeActor: w ? { room: w.room, mood: w.mood, canTake: w.canTake, label: w.label } : null,
  deadActor: !!find('dead1'),
  subActor: sub ? { mood: sub.mood, label: sub.label } : null
}))
`

type wakeResult struct {
	CliDoneWake bool   `json:"cliDoneWake"`
	CliDoneDead bool   `json:"cliDoneDead"`
	UsableWake  bool   `json:"usableWake"`
	UsableDead  bool   `json:"usableDead"`
	CanWake     bool   `json:"canWake"`
	CanDead     bool   `json:"canDead"`
	StateWake   string `json:"stateWake"`
	StateDead   string `json:"stateDead"`
	RouteWake   string `json:"routeWake"`
	WakeActor   *struct {
		Room    string `json:"room"`
		Mood    string `json:"mood"`
		CanTake bool   `json:"canTake"`
		Label   string `json:"label"`
	} `json:"wakeActor"`
	DeadActor bool `json:"deadActor"`
	SubActor  *struct {
		Mood  string `json:"mood"`
		Label string `json:"label"`
	} `json:"subActor"`
}

func TestResumableFinishedMainAgentIsIdle(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH; the resumable logic cannot be run")
	}
	app := readWebFile(t, "app.js")
	var src strings.Builder
	src.WriteString(wakeJSStub)
	for _, fn := range []string{"cliDone", "resumable", "usable", "canMessage", "routeName", "stateText", "subTally", "actorsFor"} {
		src.WriteString(jsFunc(t, app, fn))
		src.WriteString("\n}\n")
	}
	src.WriteString(wakeJSFixtures)
	raw, err := exec.Command("node", "-e", src.String()).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	var got wakeResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &got); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}

	if got.CliDoneWake {
		t.Errorf("a resumable main agent must not count as finished (cliDone)")
	}
	if !got.CliDoneDead {
		t.Errorf("a non-resumable finished bg job must stay finished")
	}
	if !got.UsableWake || got.UsableDead {
		t.Errorf("usable: resumable true and non-resumable false, got wake=%v dead=%v", got.UsableWake, got.UsableDead)
	}
	if !got.CanWake {
		t.Errorf("a resumable session must be a valid send target")
	}
	if got.CanDead {
		t.Errorf("a non-resumable not-live session must stay read-only")
	}
	if got.StateWake != "พัก" {
		t.Errorf("a resumable session reads พัก, got %q", got.StateWake)
	}
	if got.StateDead != "เสร็จแล้ว" {
		t.Errorf("a finished non-resumable reads เสร็จแล้ว, got %q", got.StateDead)
	}
	// owner, 2026-12-06: plain words, never "wake"
	if got.RouteWake != "พัก · ส่งแล้วทำงานต่อเอง" {
		t.Errorf("a resumable session's route reads พัก · ส่งแล้วทำงานต่อเอง, got %q", got.RouteWake)
	}
	if got.WakeActor == nil {
		t.Fatalf("a resumable session must be an actor in the village")
	}
	if got.WakeActor.Room != "lounge" || got.WakeActor.Mood != "sleep" || !got.WakeActor.CanTake {
		t.Errorf("a resumable actor is an idle sleeper in the lounge that can take a message, got %+v", *got.WakeActor)
	}
	if got.DeadActor {
		t.Errorf("a non-resumable finished session must not be a village actor")
	}
	// owner, 2026-12-06: a sub-agent is never an actor of its own; it is
	// counted on its main agent (TestVillageDrawsNoSubAgentOfItsOwn)
	if got.SubActor != nil {
		t.Errorf("a sub-agent must not be a village actor, got %+v", *got.SubActor)
	}
}

// The list groups: a resumable session is in the online group and is not in
// the finished or the ended group. (String checks: renderList needs the DOM.)
func TestResumableSessionIsOutOfFinishedAndEndedLists(t *testing.T) {
	app := readWebFile(t, "app.js")
	list := jsFunc(t, app, "renderList")
	if !strings.Contains(list, "const live = st.snap.sessions.filter(usable)") {
		t.Errorf("the online group must include resumable sessions")
	}
	if !strings.Contains(list, "!usable(x) && !cliDone(x)") {
		t.Errorf("the ended group must exclude resumable sessions")
	}
	if !strings.Contains(list, "filter(cliDone)") {
		t.Errorf("non-resumable done bg jobs keep their finished group")
	}
}
