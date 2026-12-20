package world

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// example-aiagent-host-2, 2026-12-11: a session woken in /root (the home folder) hit Claude
// Code's trust question, whose Yes there lasts one session. A root that merely
// contains the home folder must not make aiagent answer it; only a root that
// IS the home folder (an explicit choice of the owner) does.

func homeTrustScreen(t *testing.T, home string) string {
	t.Helper()
	return strings.ReplaceAll(menuFixture(t, "trust-home-attach"), "/root", home)
}

func homeTrustAfterDown(t *testing.T, home string) string {
	t.Helper()
	return strings.ReplaceAll(trustAfterDown(t), "/root", home)
}

func TestTheTrustQuestionOfTheHomeFolder(t *testing.T) {
	cases := []struct {
		name     string
		roots    func(home string) []string
		wantKeys []string // nil: kept for the owner
	}{
		{"root above the home folder: kept for the owner", func(h string) []string { return []string{filepath.Dir(h)} }, nil},
		{"root is the home folder itself: answered", func(h string) []string { return []string{h} }, []string{"Down", "Enter"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := doneJobEnv(t)
			home := e.col.serviceHome()
			e.runner.relayUp = true
			e.runner.paneStart = "new-session -d -s aiagent-bbbb2222 -x 220 -y 150 -c " + home + " claude attach bbbb2222"
			e.runner.dialogScreen = homeTrustScreen(t, home)
			e.runner.keyScreens = map[string]string{"Down": homeTrustAfterDown(t, home), "Enter": ""}
			e.col.TrustedRoots = func() []string { return c.roots(home) }
			_, err := e.col.SendToSession(context.Background(), doneJob, "ทำต่อ")
			keys := relayKeys(e)
			if c.wantKeys != nil {
				if err != nil || !slices.Equal(keys[:min(2, len(keys))], c.wantKeys) {
					t.Fatalf("err = %v keys = %q, want %q", err, keys, c.wantKeys)
				}
				return
			}
			ae, ok := err.(*APIError)
			if !ok || ae.Code != "AIAGENT_RELAY_DIALOG" || !strings.HasPrefix(ae.Msg, trustReasonPrefix) {
				t.Fatalf("err = %v, want the trust question kept for the owner", err)
			}
			if len(keys) != 0 {
				t.Fatalf("keys pressed on the home folder's question: %q", keys)
			}
			if strings.Contains(ae.Msg, "ทั้งที่โฟลเดอร์นี้อยู่ใต้ trusted root") {
				t.Fatalf("msg claims a root covers the home folder: %q", ae.Msg)
			}
			if b, _ := os.ReadFile(filepath.Join(home, ".claude.json")); strings.Contains(string(b), `"`+home+`"`) {
				t.Fatalf("the home folder was written into ~/.claude.json: %s", b)
			}
		})
	}
}

// The question names the folder on a line of its own. When it cannot be read
// (the path wraps), aiagent cannot know which folder is asked about, so it
// answers nothing and says that, rather than claiming the root covers it.
func TestAnUnreadableTrustFolderIsSaidTruthfully(t *testing.T) {
	e := doneJobEnv(t)
	e.runner.relayUp = true
	e.runner.paneStart = "new-session -d -s aiagent-bbbb2222 -x 220 -y 150 -c /root claude attach bbbb2222"
	e.runner.dialogScreen = strings.Replace(menuFixture(t, "trust-worktree-attach"), "T-1", "T-1\n continued-here", 1)
	e.col.TrustedRoots = func() []string { return []string{"/home/user/Projects", "/root"} }
	_, err := e.col.SendToSession(context.Background(), doneJob, "ทำต่อ")
	ae, ok := err.(*APIError)
	if !ok || !strings.HasPrefix(ae.Msg, trustReasonPrefix) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(ae.Msg, "ทั้งที่โฟลเดอร์นี้อยู่ใต้ trusted root") || !strings.Contains(ae.Msg, "อ่านชื่อโฟลเดอร์") {
		t.Fatalf("msg = %q, want it to say the folder could not be read", ae.Msg)
	}
	if slices.Contains(relayKeys(e), "Enter") {
		t.Fatalf("Enter pressed: %q", relayKeys(e))
	}
}

// The web draws the folder-trust question as two buttons with a warning, so
// the prompt carries the folder and whether it is the home folder.
func TestThePromptOfTheTrustQuestionNamesTheFolder(t *testing.T) {
	p := readPrompt(menuFixture(t, "trust-home-attach"))
	if p == nil || p.Trust == nil || p.Trust.Folder != "/root" || !p.Trust.Home {
		t.Fatalf("home: %+v", p)
	}
	p = readPrompt(menuFixture(t, "trust-worktree-attach"))
	if p == nil || p.Trust == nil || p.Trust.Folder != worktreeTrustFolder || p.Trust.Home {
		t.Fatalf("worktree: %+v", p)
	}
	if q := readPrompt(menuFixture(t, "theme")); q == nil || q.Trust != nil {
		t.Fatalf("another menu got a trust: %+v", q)
	}
}
