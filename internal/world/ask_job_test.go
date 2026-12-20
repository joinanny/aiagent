package world

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The daemon keeps the pending AskUserQuestion block of a blocked background
// job in its state file while the dialog is open (measured 2026-11-29 on a
// Claude Code 2.1.33x job with four tabs): every tab's question and options,
// but no tab headers, no multiSelect and no cursor. A multi-tab dialog with no
// transcript question showed only the tab on screen, so the other tabs could
// not be answered from the web (owner, host-b).

// jobStatePath is where the daemon keeps the state file of job id under home.
func jobStatePath(home, id string) string {
	return filepath.Join(home, ".claude", "jobs", id, "state.json")
}

// jobStateJSON is a state file with the given questions, each as
// [question, option label, option label...].
func jobStateJSON(questions ...[]string) string {
	var qs []string
	for _, q := range questions {
		var opts []string
		for _, o := range q[1:] {
			opts = append(opts, `{"label":"`+o+`","description":"about `+o+`"}`)
		}
		qs = append(qs, `{"question":"`+q[0]+`","options":[`+strings.Join(opts, ",")+`]}`)
	}
	return `{"state":"blocked","needs":"answer: ...","block":{"questions":[` + strings.Join(qs, ",") + `]}}`
}

// fourTabScreen is the dialog of four questions with the first tab on screen,
// as capture-pane shows it (the highlight is the background colour of the tab).
func fourTabScreen() string {
	return strings.Join([]string{
		"────────────────────────────────────────────────────────────────",
		"←  \x1b[48;5;153m☐ Reinstall\x1b[49m  ☐ Handover  ☐ Old reports  ☐ Reunify  ✔ Submit  →",
		"",
		"Which part should the reinstall cover?",
		"",
		"❯ 1. Whole platform (Recommended)",
		"     Everything on the box",
		"  2. Only the app",
		"     The app alone",
		"  3. Type something.",
		"────────────────────────────────────────────────────────────────",
		"  4. Chat about this",
		"",
		"Enter to select · Tab/Arrow keys to navigate · Esc to cancel",
	}, "\n")
}

var fourTabs = [][]string{
	{"Which part should the reinstall cover?", "Whole platform (Recommended)", "Only the app"},
	{"Restore the handover backup now?", "Yes", "No"},
	{"Keep the old reports?", "Keep all", "Delete older"},
	{"Reunify the two branches first?", "Yes, first", "Not yet"},
}

func TestBlockedJobListsEveryTabFromItsStateFile(t *testing.T) {
	e := bgEnv(t, "blocked")
	writeFile(t, jobStatePath(e.home, "aaaa1111"), jobStateJSON(fourTabs...))
	e.runner.dialogScreen = fourTabScreen()
	s := bgSession(t, e)
	p := s.Prompt
	if p == nil || p.Ask == nil {
		t.Fatalf("no prompt (status %q)", s.Status)
	}
	if p.Ask.Source != "" || len(p.Ask.Tabs) != 4 || !p.Ask.HasSubmit {
		t.Fatalf("ask = %+v", p.Ask)
	}
	if len(p.Ask.Questions) != 4 {
		t.Fatalf("questions = %d, want 4 (one per tab)", len(p.Ask.Questions))
	}
	headers := []string{"Reinstall", "Handover", "Old reports", "Reunify"}
	for i, q := range p.Ask.Questions {
		if q.Header != headers[i] || q.Header != p.Ask.Tabs[i].Header {
			t.Errorf("tab %d header = %q, screen %q", i, q.Header, p.Ask.Tabs[i].Header)
		}
		if q.Question != fourTabs[i][0] {
			t.Errorf("tab %d question = %q", i, q.Question)
		}
		var got []string
		for _, o := range q.Options {
			got = append(got, o.Label)
			if o.Detail != "about "+o.Label {
				t.Errorf("tab %d option %q detail = %q", i, o.Label, o.Detail)
			}
		}
		if !slices.Equal(got, fourTabs[i][1:]) {
			t.Errorf("tab %d options = %q, want %q", i, got, fourTabs[i][1:])
		}
	}
	if p.Question != fourTabs[0][0] || len(labels(p)) != 3 {
		t.Errorf("the tab on screen changed: question %q options %q", p.Question, labels(p))
	}
	noKeysSent(t, e)
}

// Without the state file the dialog is what the screen shows, as before.
func TestBlockedJobWithoutAStateFileKeepsTheScreenTab(t *testing.T) {
	e := bgEnv(t, "blocked")
	e.runner.dialogScreen = fourTabScreen()
	p := bgSession(t, e).Prompt
	if p == nil || p.Ask == nil || len(p.Ask.Tabs) != 4 || p.Ask.Questions != nil {
		t.Fatalf("prompt = %+v", p)
	}
}

// A state file that does not fit the dialog on screen is not used: the screen
// tab stays as it was, nothing is guessed.
func TestJobStateThatDoesNotFitIsNotUsed(t *testing.T) {
	long := strings.Repeat("x", 301)
	longQ := strings.Repeat("q", 1001)
	many := make([][]string, 11)
	for i := range many {
		many[i] = []string{"Question?", "A", "B"}
	}
	cases := map[string]string{
		"not json":                  `{"block":`,
		"no block":                  `{"state":"blocked"}`,
		"fewer questions than tabs": jobStateJSON(fourTabs[:3]...),
		"more than ten questions":   jobStateJSON(many...),
		"the tab on screen differs": jobStateJSON(append([][]string{{"Something else?", "Whole platform (Recommended)", "Only the app"}}, fourTabs[1:]...)...),
		"an option label differs":   jobStateJSON(append([][]string{{fourTabs[0][0], "Whole platform", "Only the app"}}, fourTabs[1:]...)...),
		"one option only":           jobStateJSON(append([][]string{{fourTabs[0][0], "Only the app"}}, fourTabs[1:]...)...),
		"a label over 300":          jobStateJSON(append([][]string{{fourTabs[0][0], long, "Only the app"}}, fourTabs[1:]...)...),
		"a question over 1000":      jobStateJSON(append([][]string{{longQ, "Whole platform (Recommended)", "Only the app"}}, fourTabs[1:]...)...),
		"more than twenty options":  jobStateJSON(append([][]string{append([]string{fourTabs[0][0]}, strings.Fields(strings.Repeat("o ", 21))...)}, fourTabs[1:]...)...),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			e := bgEnv(t, "blocked")
			writeFile(t, jobStatePath(e.home, "aaaa1111"), body)
			e.runner.dialogScreen = fourTabScreen()
			p := bgSession(t, e).Prompt
			if p == nil || p.Ask == nil || len(p.Ask.Tabs) != 4 {
				t.Fatalf("prompt = %+v", p)
			}
			if p.Ask.Questions != nil {
				t.Fatalf("questions = %+v, want none", p.Ask.Questions)
			}
			noKeysSent(t, e)
		})
	}
}

// A state file of another home (a room's) is never read.
func TestJobStateIsReadOnlyFromTheServiceHome(t *testing.T) {
	e := bgEnv(t, "blocked")
	writeFile(t, jobStatePath(e.home, "aaaa1111"), jobStateJSON(fourTabs...))
	s := Session{home: filepath.Join(e.dir, "home", "room"), Kind: "bg", RuntimeType: "claudeCode", jobID: "aaaa1111"}
	if got := e.col.jobAskQuestions(&s); got != nil {
		t.Fatalf("questions from a room home = %+v", got)
	}
	own := Session{home: e.home, Kind: "bg", RuntimeType: "claudeCode", jobID: "aaaa1111"}
	if got := e.col.jobAskQuestions(&own); len(got) != 4 {
		t.Fatalf("questions from the service home = %d, want 4", len(got))
	}
	bad := Session{home: e.home, Kind: "bg", RuntimeType: "claudeCode", jobID: "../../etc"}
	if got := e.col.jobAskQuestions(&bad); got != nil {
		t.Fatalf("a job id that is not a job id was read: %+v", got)
	}
}
