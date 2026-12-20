package web

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// The owner (2026-12-03) lost a Codex session he opened from the web: it was
// not on the List, and the tmux names meant nothing to him. A spawned session
// that stopped, and a configured workspace whose agent is not running, must
// both show on the List by the name the user knows, with what happened.

const endedJSStub = `
function tr (s) { return s }
`

const endedJSFixtures = `
const out = {
  exit2: endedState({ exitStatus: 2 }),
  exit0: endedState({ exitStatus: 0 }),
  gone: endedState({ gone: true }),
  shell: endedState({ command: 'zsh' }),
  off: notRunningWorkspaces([
    { name: 'wD1', tmuxSession: 'w-d1', dir: '/src/a', dirExists: true, tmuxAlive: false, agentReady: false },
    { name: 'agy', tmuxSession: 'main:agy', dir: '/src/b', dirExists: true, tmuxAlive: true, agentReady: false, agentCommand: 'zsh' },
    { name: 'ok', tmuxSession: 'ok', dir: '/src/c', dirExists: true, tmuxAlive: true, agentReady: true, agentCommand: 'claude' },
    { name: 'lost', tmuxSession: 'lost', dir: '/src/gone', dirExists: false, tmuxAlive: false, agentReady: false }
  ])
}
console.log(JSON.stringify(out))
`

type endedOff struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Hint    string `json:"hint"`
	Command string `json:"command"`
}

func TestEndedAndNotRunningLabels(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	app := readWebFile(t, "app.js")
	var src strings.Builder
	src.WriteString(endedJSStub)
	for _, fn := range []string{"endedState", "notRunningWorkspaces", "restartCommand"} {
		src.WriteString(jsFunc(t, app, fn))
		src.WriteString("\n}\n")
	}
	src.WriteString(endedJSFixtures)
	out, err := exec.Command("node", "-e", src.String()).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var got struct {
		Exit2, Exit0, Gone, Shell string
		Off                       []endedOff
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.Contains(got.Exit2, "exit 2") || strings.Contains(got.Exit0, "exit") || got.Gone == got.Exit0 || !strings.Contains(got.Shell, "zsh") {
		t.Errorf("ended states = %+v", got)
	}
	if len(got.Off) != 3 {
		t.Fatalf("want the three workspaces without a running agent, got %+v", got.Off)
	}
	byName := map[string]endedOff{}
	for _, w := range got.Off {
		byName[w.Name] = w
	}
	wd := byName["wD1"]
	if wd.State == "" || !strings.Contains(wd.Hint, "+ New session") {
		t.Errorf("wD1 = %+v: a plain state and how to start it again", wd)
	}
	// the tmux name is for Details only: never the label, never the hint
	for _, w := range got.Off {
		if strings.Contains(w.Name, "w-d1") || strings.Contains(w.Hint, "w-d1") || strings.Contains(w.State, "w-d1") {
			t.Errorf("tmux name shown as a label: %+v", w)
		}
	}
	if !strings.Contains(wd.Command, "new-session -d -s w-d1 -n agent -c '/src/a'") {
		t.Errorf("wD1 restart command = %q", wd.Command)
	}
	if !strings.Contains(byName["agy"].Command, "new-window -t main -n agy -c '/src/b'") {
		t.Errorf("agy restart command = %q", byName["agy"].Command)
	}
	if byName["agy"].State == wd.State {
		t.Errorf("a session with no agent in it reads the same as one that is gone: %q", wd.State)
	}
	if !strings.Contains(byName["lost"].Hint, "workspaces.json") {
		t.Errorf("a workspace whose folder is gone must say what to fix: %+v", byName["lost"])
	}
}

func TestListShowsEndedSessionsAndNotRunningWorkspaces(t *testing.T) {
	app := readWebFile(t, "app.js")
	list := jsFunc(t, app, "renderList")
	for _, want := range []string{"st.snap.endedSessions", "endedCard", "notRunningWorkspaces(", "workspaceOffCard"} {
		if !strings.Contains(list, want) {
			t.Errorf("renderList does not use %s", want)
		}
	}
	card := jsFunc(t, app, "endedCard")
	for _, want := range []string{"e.displayName", "e.lastLines", "e.branch", "e.workDir", "isUser()", "doRemoveEnded(e)"} {
		if !strings.Contains(card, want) {
			t.Errorf("endedCard lacks %s", want)
		}
	}
	// the tmux name only inside Details
	if i, j := strings.Index(card, "'details'"), strings.Index(card, "e.tmuxSession"); i < 0 || j < i {
		t.Errorf("endedCard must show the tmux name only inside <details>")
	}
	rm := jsFunc(t, app, "doRemoveEnded")
	if !strings.Contains(rm, "'/sessions/' + encodeURIComponent(e.sessionId) + '/remove'") || !strings.Contains(rm, "confirmBox(") {
		t.Errorf("doRemoveEnded must confirm and POST /sessions/:id/remove")
	}
}
