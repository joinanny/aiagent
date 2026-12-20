package world

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// The relay of "Example Project" on example-aiagent-host-2 (2026-12-05) stuck on Claude Code's
// folder-trust question: the session was started in /root, the home folder,
// and Claude Code 2.1.337 keeps a Yes there "for this session only", so every
// new `claude attach` asks again. The job was "done" with no process (not
// Live), so the web and the phone could not answer it ("session นี้ไม่มี
// หน้าต่างที่เว็บเข้าถึงได้"), and every send killed the pane and opened a new
// one that asked the same question. testdata/menus/trust-home-attach.ansi is
// that pane, captured read-only with `tmux capture-pane -e -p`.

// trustAfterDown is the captured screen with the cursor moved to Yes.
func trustAfterDown(t *testing.T) string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(menuFixture(t, "trust-home-attach"), "\n") {
		plain := sgrRE.ReplaceAllString(l, "")
		switch strings.TrimSpace(plain) {
		case "❯ No, exit":
			l = "   No, exit"
		case "Yes, I trust this folder":
			l = " ❯ Yes, I trust this folder"
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func TestTheTrustQuestionOnARelayIsReadAsAMenu(t *testing.T) {
	p := readPrompt(menuFixture(t, "trust-home-attach"))
	if p == nil {
		t.Fatal("trust question not read")
	}
	if got := labels(p); !slices.Equal(got, []string{"❯1.No, exit", "2.Yes, I trust this folder"}) {
		t.Fatalf("options = %q", got)
	}
	if p.ReadOnly {
		t.Fatalf("read only: %q", p.Note)
	}
}

// relayKeys lists the keys pressed on the relay pane.
func relayKeys(e *env) []string {
	var got []string
	for _, c := range e.runner.callsTo("tmux") {
		if c[0] == "send-keys" && slices.Contains(c, "=aiagent-bbbb2222:") {
			got = append(got, c[len(c)-1])
		}
	}
	return got
}

func TestTheTrustQuestionOnARelayCanBeAnsweredFromTheWeb(t *testing.T) {
	cases := []struct {
		name   string
		option int
		keys   []string
	}{
		{"yes, I trust this folder", 2, []string{"Down", "Enter"}},
		{"no, exit", 1, []string{"Enter"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := doneJobEnv(t) // done, no process: not Live
			e.runner.relayUp = true
			e.runner.sessions = "aiagent-bbbb2222\t1760000000\n"
			e.runner.paneStart = "new-session -d -s aiagent-bbbb2222 -x 220 -y 150 -c /root claude attach bbbb2222"
			e.runner.dialogScreen = menuFixture(t, "trust-home-attach")
			e.runner.keyScreens = map[string]string{"Down": trustAfterDown(t)}
			if err := e.col.AnswerPrompt(context.Background(), doneJob, c.option); err != nil {
				t.Fatalf("answer: %v", err)
			}
			if got := relayKeys(e); !slices.Equal(got, c.keys) {
				t.Fatalf("keys = %q, want %q", got, c.keys)
			}
			if relayKilled(e) || len(relayStarts(e)) != 0 {
				t.Fatalf("the pane showing the question was replaced (killed %v, starts %q)", relayKilled(e), relayStarts(e))
			}
		})
	}
}

// A send while the question is up neither kills the pane the owner is about to
// answer nor types into it: it waits in the outbox (AIAGENT_RELAY_DIALOG).
func TestASendKeepsTheTrustQuestionForTheOwner(t *testing.T) {
	e := doneJobEnv(t)
	e.runner.relayUp = true
	e.runner.paneStart = "new-session -d -s aiagent-bbbb2222 -x 220 -y 150 -c /root claude attach bbbb2222"
	e.runner.dialogScreen = menuFixture(t, "trust-home-attach")
	_, err := e.col.SendToSession(context.Background(), doneJob, "ทำต่อ")
	ae, ok := err.(*APIError)
	if !ok || ae.Code != "AIAGENT_RELAY_DIALOG" || !strings.HasPrefix(ae.Msg, trustReasonPrefix) {
		t.Fatalf("err = %v, want AIAGENT_RELAY_DIALOG with the trust reason", err)
	}
	if relayKilled(e) || len(relayStarts(e)) != 0 {
		t.Fatalf("the pane showing the question was replaced (killed %v, starts %q)", relayKilled(e), relayStarts(e))
	}
	if len(relayKeys(e)) != 0 {
		t.Fatalf("keys pressed: %q", relayKeys(e))
	}
}

// A session that is not live and has no relay pane still has nothing to answer.
func TestANotLiveRelaySessionWithoutAPaneIsNotAnAnswerTarget(t *testing.T) {
	e := doneJobEnv(t)
	err := e.col.AnswerPrompt(context.Background(), doneJob, 1)
	if err == nil || !strings.Contains(err.Error(), "ไม่มีหน้าต่าง") {
		t.Fatalf("err = %v", err)
	}
	if len(relayStarts(e)) != 0 {
		t.Fatalf("a relay was opened just to answer: %q", relayStarts(e))
	}
}
