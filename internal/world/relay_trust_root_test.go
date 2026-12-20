package world

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
)

// The relay of "aiagent admin" on the Mac mini (2026-12-06) stopped at Claude
// Code's folder-trust question for a worktree under the trusted root
// /home/user/Projects, although ~/.claude.json already had that folder
// (both path forms) trusted: aiagent wrote nothing new, so it kept the pane
// for the owner and said the folder was "ไม่อยู่ใต้ trusted root", which was
// false. testdata/menus/trust-worktree-attach.ansi is that question, captured
// with `tmux capture-pane -e -p` from `claude attach` (2.1.325) in a worktree
// under .claude/worktrees.

const worktreeTrustFolder = "/home/user/Projects/zz-trustrepro/.claude/worktrees/T-1"

// worktreeTrustAfterDown is the captured question with the cursor on Yes.
func worktreeTrustAfterDown(t *testing.T) string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(menuFixture(t, "trust-worktree-attach"), "\n") {
		switch strings.TrimSpace(sgrRE.ReplaceAllString(l, "")) {
		case "❯ No, exit":
			l = "   No, exit"
		case "Yes, I trust this folder":
			l = " ❯ Yes, I trust this folder"
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func TestTrustDialogFolder(t *testing.T) {
	cases := []struct {
		name, screen, want string
	}{
		{"worktree", menuFixture(t, "trust-worktree-attach"), worktreeTrustFolder},
		{"home folder", menuFixture(t, "trust-home-attach"), "/root"},
		{"no folder line", " Accessing workspace:\n\n ❯ No, exit", ""},
		{"relative path", " Accessing workspace:\n some/where\n ❯ No, exit", ""},
		// a path wider than the pane wraps: its first row alone is not the folder
		{"wrapped path", " Accessing workspace:\n\n /home/user/Projects\n evil\n\n Quick safety check", ""},
		{"not the question", "──\n❯ \n──", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := trustDialogFolder(sgrRE.ReplaceAllString(c.screen, "")); got != c.want {
				t.Fatalf("folder = %q, want %q", got, c.want)
			}
		})
	}
}

func TestASendPastTheTrustQuestion(t *testing.T) {
	cases := []struct {
		name  string
		roots []string
		// down: pressing Down moves the cursor to Yes, as the real CLI does
		down bool
		// wantKeys pressed on the relay pane before the message is typed
		wantKeys []string
		// wantErr: the send is refused with this code and a message that
		// contains wantIn and not wantNot; "" means delivered
		wantErr, wantIn, wantNot string
	}{
		{
			name:     "under a trusted root: aiagent answers yes",
			roots:    []string{"/home/user/Projects"},
			down:     true,
			wantKeys: []string{"Down", "Enter"},
		},
		{
			name:    "outside every root: kept for the owner",
			roots:   []string{"/srv"},
			down:    true,
			wantErr: "AIAGENT_RELAY_DIALOG",
			wantIn:  "ไม่อยู่ใต้ trusted root",
		},
		{
			name:    "under a root but the cursor will not move: says so truthfully",
			roots:   []string{"/home/user/Projects"},
			wantErr: "AIAGENT_RELAY_DIALOG",
			wantIn:  "อยู่ใต้ trusted root /home/user/Projects",
			wantNot: "ไม่อยู่ใต้",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := doneJobEnv(t)
			e.runner.relayUp = true
			e.runner.paneStart = "new-session -d -s aiagent-bbbb2222 -x 220 -y 150 -c " + worktreeTrustFolder + " claude attach bbbb2222"
			e.runner.dialogScreen = menuFixture(t, "trust-worktree-attach")
			if c.down {
				e.runner.keyScreens = map[string]string{"Down": worktreeTrustAfterDown(t), "Enter": ""}
			}
			e.col.TrustedRoots = func() []string { return c.roots }
			_, err := e.col.SendToSession(context.Background(), doneJob, "ทำต่อ")
			keys := relayKeys(e)
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("send: %v", err)
				}
				if len(keys) < len(c.wantKeys) || !slices.Equal(keys[:len(c.wantKeys)], c.wantKeys) {
					t.Fatalf("keys = %q, want first %q", keys, c.wantKeys)
				}
				if timesTyped(e, "ทำต่อ") != 1 {
					t.Fatal("the message was not typed")
				}
				if relayKilled(e) {
					t.Fatal("the pane was replaced instead of answered")
				}
				if b, _ := os.ReadFile(e.auditFP); !strings.Contains(string(b), "aiagent.autoTrust") {
					t.Fatal("the automatic Yes was not audited")
				}
				return
			}
			ae, ok := err.(*APIError)
			if !ok || ae.Code != c.wantErr || !strings.HasPrefix(ae.Msg, trustReasonPrefix) {
				t.Fatalf("err = %v, want %s with the trust reason", err, c.wantErr)
			}
			if !strings.Contains(ae.Msg, worktreeTrustFolder) || !strings.Contains(ae.Msg, c.wantIn) || (c.wantNot != "" && strings.Contains(ae.Msg, c.wantNot)) {
				t.Fatalf("msg = %q, want the folder and %q, not %q", ae.Msg, c.wantIn, c.wantNot)
			}
			if slices.Contains(keys, "Enter") {
				t.Fatalf("Enter pressed on a question aiagent may not answer: %q", keys)
			}
			if timesTyped(e, "ทำต่อ") != 0 {
				t.Fatal("the message was typed into the question")
			}
		})
	}
}
