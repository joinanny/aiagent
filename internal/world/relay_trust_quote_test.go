package world

import (
	"context"
	"strings"
	"testing"
)

// The admin session of the Mac (2026-12-11, tmux aiagent-d7cbf02b) was at its
// normal prompt, working, when the web refused to send: "Claude Code is asking
// whether to trust /home/user/Projects". No dialog was on screen. The
// agent had been talking about the dialog, so its own text above the prompt
// held "Accessing workspace:", "Yes, I trust this folder" and the footer, and
// the check looked for the phrase anywhere on the screen.
// testdata/menus/trust-quoted-idle.ansi is such a screen, rewritten from the
// capture (the real one has the owner's conversation).

func TestAScreenThatOnlyQuotesTheTrustQuestionIsNotTheQuestion(t *testing.T) {
	quoted := menuFixture(t, "trust-quoted-idle")
	if onTrustDialog(quoted) {
		t.Error("a conversation quoting the question was taken for it")
	}
	if onDialog(quoted) || readMenu(quoted) != nil {
		t.Error("the quoted footer made the idle prompt a menu")
	}
	if onAgentView(quoted + "\n● I typed: describe a task for a new session") {
		t.Error("a quoted placeholder was taken for the agent view")
	}
}

func TestTheRealTrustQuestionIsFoundWithAgentTextAboveIt(t *testing.T) {
	above := "● I will restart the session now.\n● The question may show up: Yes, I trust this folder\n\n"
	for _, name := range []string{"trust-home-attach", "trust-worktree-attach"} {
		if !onTrustDialog(above + menuFixture(t, name)) {
			t.Errorf("%s: the real question was not found under agent text", name)
		}
	}
	// a tall pane: the question sits at the top, blank rows below it
	if !onTrustDialog(menuFixture(t, "trust-home-attach") + strings.Repeat("\n", 100)) {
		t.Error("blank rows below the question hid it")
	}
	// the question gone: its own words left in the history above a prompt
	if onTrustDialog(menuFixture(t, "trust-home-attach") + "\n● Yes, I trust this folder was chosen\n──\n❯ \n──\n  ⏵⏵ auto mode on") {
		t.Error("an answered question was still found")
	}
}

func TestAFooterQuotedInAMessageIsNotADialog(t *testing.T) {
	for _, tail := range []string{
		"● Press Enter to confirm or Esc to cancel when the menu shows, and Esc to cancel closes it without a choice.",
		"● In the dialog the hint reads Enter to confirm · Esc to cancel, so Enter picks the highlighted row.",
		"● Esc to cancel closes the menu.",
		"● ↑/↓ Navigate and Esc to cancel are the keys, said the agent.",
	} {
		if onDialog("● text\n" + tail) {
			t.Errorf("%q was taken for a dialog footer", tail)
		}
	}
	for _, real := range []string{"Enter to confirm · Esc to cancel", " Esc to cancel", "Enter to select · ↑/↓ to navigate · Esc to cancel", "  ↑/↓ Navigate · tab Amend\nesc to cancel    Gemini 4"} {
		if !onDialog("❯ 1. Yes\n  2. No\n\n" + real) {
			t.Errorf("%q no longer counts as a footer", real)
		}
	}
}

// A send to a session at its prompt goes through although the conversation
// quotes the question (the web said "Could not send").
func TestASendIsNotRefusedForQuotedTrustText(t *testing.T) {
	e := doneJobEnv(t)
	e.runner.relayUp = true
	e.runner.paneStart = "new-session -d -s aiagent-bbbb2222 -x 220 -y 150 -c /root claude attach bbbb2222"
	e.runner.dialogScreen = menuFixture(t, "trust-quoted-idle")
	e.col.TrustedRoots = func() []string { return []string{"/home/user/Projects"} }
	ctx := context.Background()
	if e.col.relayOnTrust(ctx, "aiagent-bbbb2222") {
		t.Error("relayOnTrust: the pane would be killed")
	}
	if e.col.relayAwaitsTrust(ctx, "aiagent-bbbb2222", "/home/user/Projects") {
		t.Error("relayAwaitsTrust: the send would be refused")
	}
	if ready, why := e.col.relayWait(ctx, "aiagent-bbbb2222", "/home/user/Projects"); !ready {
		t.Errorf("relayWait: not ready: %q", why)
	}
}
