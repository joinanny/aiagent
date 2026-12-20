package world

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Claude Code 2.1.325 writes a background job's AskUserQuestion tool_use to
// the transcript only once the question is answered (measured 2026-11-28 with
// a throwaway `claude --bg` job: the dialog was on screen, the agent view said
// "blocked", and the transcript stopped at the API request until Submit). With
// no relay pane up there was then nothing to read, and the web and the phone
// showed the job as waiting with nothing to answer (owner, host-b). The
// snapshot now opens the relay itself to read the screen, and only reads.

func relayAttaches(e *env) []string {
	var out []string
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "new-session" {
			out = append(out, strings.Join(c, " "))
		}
	}
	return out
}

func noKeysSent(t *testing.T, e *env) {
	t.Helper()
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "send-keys" {
			t.Fatalf("pressed %q while only reading", c)
		}
	}
}

func TestBlockedBackgroundJobWithNoTranscriptAskIsReadFromARelay(t *testing.T) {
	e := bgEnv(t, "blocked")
	e.runner.dialogScreen = fixture(t, "tabs_first")
	s := bgSession(t, e)
	if got := relayAttaches(e); len(got) != 1 || !strings.HasSuffix(got[0], "claude attach aaaa1111") {
		t.Fatalf("attaches = %q, want one `claude attach aaaa1111`", got)
	}
	p := s.Prompt
	if p == nil || p.Ask == nil {
		t.Fatalf("no prompt from the relay screen (status %q)", s.Status)
	}
	if p.Ask.Source != "" || len(p.Ask.Tabs) < 2 || p.Question != "Which color do you prefer?" {
		t.Fatalf("prompt = %+v ask=%+v", p, p.Ask)
	}
	noKeysSent(t, e)
	// the pane is kept: the next look reads it again without a new attach
	if s := bgSession(t, e); s.Prompt == nil || len(relayAttaches(e)) != 1 {
		t.Fatalf("second look: prompt=%v attaches=%q", s.Prompt, relayAttaches(e))
	}
	noKeysSent(t, e)
}

func TestNoRelayIsOpenedToLookAtAJobThatIsNotBlocked(t *testing.T) {
	for _, state := range []string{"working", "idle", "done"} {
		t.Run(state, func(t *testing.T) {
			e := bgEnv(t, state)
			e.runner.dialogScreen = fixture(t, "tabs_first")
			if s := bgSession(t, e); s.Prompt != nil {
				t.Fatalf("prompt = %+v", s.Prompt)
			}
			if got := relayAttaches(e); len(got) != 0 {
				t.Fatalf("attaches = %q", got)
			}
		})
	}
}

// A transcript that already has the question needs no attach.
func TestNoRelayIsOpenedWhenTheTranscriptHasTheQuestion(t *testing.T) {
	e := bgEnv(t, "blocked", askUse("toolu_1", askSizeInput))
	if s := bgSession(t, e); s.Prompt == nil || s.Prompt.Ask.Source != "transcript" {
		t.Fatalf("prompt = %+v", s.Prompt)
	}
	if got := relayAttaches(e); len(got) != 0 {
		t.Fatalf("attaches = %q", got)
	}
}

func TestNoRelayIsOpenedToLookAtAJobHeldElsewhere(t *testing.T) {
	e := bgEnv(t, "blocked")
	e.runner.dialogScreen = fixture(t, "tabs_first")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "7777.json"), `{"pid":7777,"sessionId":"`+bgID+`","cwd":"/root","procStart":"555","kind":"interactive","status":"idle"}`)
	fakeProc(t, e.proc, "7777", "555")
	if s := bgSession(t, e); s.Prompt != nil {
		t.Fatalf("prompt = %+v", s.Prompt)
	}
	if got := relayAttaches(e); len(got) != 0 {
		t.Fatalf("attaches = %q", got)
	}
}

// A refused attach, or a job drawing no dialog, shows nothing and is not
// retried on every poll.
func TestRelayLookBacksOff(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *env)
		after int // attaches once the backoff is over
	}{
		// a dead pane is replaced
		{"attach refused", func(e *env) { e.runner.deadScreen = "Error: could not attach" }, 2},
		// a live one is kept and read again
		{"no dialog on screen", func(e *env) {}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := bgEnv(t, "blocked")
			c.setup(e)
			for i := 0; i < 5; i++ {
				if s := bgSession(t, e); s.Prompt != nil {
					t.Fatalf("prompt = %+v", s.Prompt)
				}
				e.now = e.now.Add(time.Second)
			}
			if got := relayAttaches(e); len(got) != 1 {
				t.Fatalf("attaches in 5s = %q, want 1", got)
			}
			e.now = e.now.Add(relayLookBackoff)
			bgSession(t, e)
			if got := relayAttaches(e); len(got) != c.after {
				t.Fatalf("attaches after the backoff = %q", got)
			}
			noKeysSent(t, e)
		})
	}
}
