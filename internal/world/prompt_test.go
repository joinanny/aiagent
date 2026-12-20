package world

import (
	"context"
	"testing"
)

const askScreen = ` Ran 2 shell commands · 1 failed
────────────────────────────────────────────────────────────
 ☐ ที่ทำงาน
│ Brief สั่งให้สร้าง repo ใหม่ แต่มี repo อยู่แล้ว
│ จะให้ทำที่ไหนครับ?
❯ 1. clone repo เดิม (แนะนำ)
     git clone แล้วทำบน branch feat/landing
  2. repo ใหม่ตาม brief
     git init แยก
  3. Type something.
────────────────────────────────────────────────────────────
  4. Chat about this
Enter to select · ↑/↓ to navigate · Esc to cancel
`

func TestParsePromptReadsTheQuestionAndItsChoices(t *testing.T) {
	p := parsePrompt(askScreen)
	if p == nil || len(p.Options) != 4 {
		t.Fatalf("%+v", p)
	}
	if p.Question != "ที่ทำงาน Brief สั่งให้สร้าง repo ใหม่ แต่มี repo อยู่แล้ว จะให้ทำที่ไหนครับ?" {
		t.Errorf("question = %q", p.Question)
	}
	o := p.Options
	if !o[0].Current || o[1].Current || o[0].Label != "clone repo เดิม (แนะนำ)" || o[0].Detail != "git clone แล้วทำบน branch feat/landing" {
		t.Errorf("first = %+v", o[0])
	}
	if o[1].NeedsText || !o[2].NeedsText || !o[3].NeedsText {
		t.Errorf("needsText = %v %v %v", o[1].NeedsText, o[2].NeedsText, o[3].NeedsText)
	}
}

func TestParsePromptIgnoresAListThatIsNotAQuestion(t *testing.T) {
	for _, s := range []string{
		"แผนคือ\n  1. เพิ่มปุ่ม\n  2. เขียน test\n❯ \n────────\n  ? for shortcuts",
		"Do you want to proceed?\n❯ 1. Yes\nEsc to cancel", // one choice is not a list
		"",
	} {
		if p := parsePrompt(s); p != nil {
			t.Errorf("%q parsed as %+v", s, p)
		}
	}
	perm := "Bash command\n  ls /x\nDo you want to proceed?\n❯ 1. Yes\n  2. Yes, allow reading from /x\n  3. No\n\nEsc to cancel · Tab to amend"
	if p := parsePrompt(perm); p == nil || len(p.Options) != 3 || p.Options[2].Label != "No" {
		t.Errorf("permission prompt = %+v", p)
	}
}

func TestParsePromptAgyReportAndRealMenus(t *testing.T) {
	// (a) An Antigravity screen whose report contains a numbered list and ends
	// with the persistent "esc to cancel" input-box footer must yield NO prompt.
	agyReport := `Done! Summary of changes:
  1. Avatar icons added for Claude, Codex, and Gemini
  2. Suggestion badges added for stuck messages
  3. Keep only 5 newest releases

────────────────────────────────────────────────────────────
> Type your message...
  ? for shortcuts · esc to cancel    Gemini 4`
	if p := parsePrompt(agyReport); p != nil {
		t.Fatalf("agy report list mistaken for prompt: %+v", p)
	}

	// Same when an old permission question scrolled above a horizontal rule before
	// the assistant's numbered report.
	agyAfterAnswer := `Requesting permission for: git status
Run this command?
────────────────────────────────────────────────────────────
Report:
  1. First item in report
  2. Second item in report

> 
  ? for shortcuts · esc to cancel`
	if p := parsePrompt(agyAfterAnswer); p != nil {
		t.Fatalf("post-answer agy report mistaken for prompt: %+v", p)
	}

	// (b) Real Antigravity permission screen (4 options + footer) still yields a
	// prompt with 4 options, both with '>' cursor and via the permission header.
	agyPerm := `Requesting permission for: go test ./...
Run this command?
> 1. Yes, run command
  2. Yes, allow in this session
  3. Edit command
  4. No, cancel

  ↑/↓ Navigate · Enter to select · esc to cancel    Gemini 4`
	p := parsePrompt(agyPerm)
	if p == nil || len(p.Options) != 4 {
		t.Fatalf("agy permission prompt = %+v, want 4 options", p)
	}
	if !p.Options[0].Current || p.Options[0].Label != "Yes, run command" || p.Options[3].Label != "No, cancel" {
		t.Errorf("agy permission options = %+v", p.Options)
	}

	agyPermNoCursor := `Requesting permission for: go vet ./...
Run this command?
  1. Yes, run command
  2. Yes, allow in this session
  3. Edit command
  4. No, cancel
  esc to cancel`
	if p2 := parsePrompt(agyPermNoCursor); p2 == nil || len(p2.Options) != 4 {
		t.Fatalf("agy permission prompt without cursor glyph = %+v, want 4 options", p2)
	}

	// (c) Claude Code menu with the cursor on option 2 still works.
	claudeOpt2 := `Bash command
  git commit -m "fix"
Do you want to proceed?
  1. Yes
❯ 2. Yes, and don't ask again for git commit commands
  3. No

Esc to cancel · Tab to amend`
	pc := parsePrompt(claudeOpt2)
	if pc == nil || len(pc.Options) != 3 {
		t.Fatalf("claude menu with cursor on option 2 = %+v", pc)
	}
	if pc.Options[0].Current || !pc.Options[1].Current || pc.Options[2].Current {
		t.Errorf("cursor flags = [%v, %v, %v], want [false, true, false]",
			pc.Options[0].Current, pc.Options[1].Current, pc.Options[2].Current)
	}

	// End-to-end: agySessions must stay idle (Prompt == nil) on the report screen
	// and switch to needsInput with 4 options on the real permission screen.
	e := newEnv(t)
	e.col.Workspaces = []workspaceEntry{{name: "agy", session: "agy", dir: e.dir, provider: "gemini"}}
	e.runner.sessions = "agy\t1760000000\n"
	e.runner.panes = "agy\tagent\t1\tagy\t4242\n"
	e.runner.dialogScreen = agyReport
	snap := e.col.Snapshot(context.Background())
	if len(snap.Sessions) != 1 || snap.Sessions[0].Prompt != nil || snap.Sessions[0].Status != StatusIdle {
		t.Fatalf("agy snapshot on report screen = %+v", snap.Sessions)
	}
	e.runner.dialogScreen = agyPerm
	e.col.invalidate()
	snap = e.col.Snapshot(context.Background())
	if len(snap.Sessions) != 1 || snap.Sessions[0].Prompt == nil || len(snap.Sessions[0].Prompt.Options) != 4 || snap.Sessions[0].Status != StatusNeedsInput {
		t.Fatalf("agy snapshot on permission screen = %+v", snap.Sessions)
	}
}
