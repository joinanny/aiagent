package world

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const boxRule = "\x1b[38;5;244m────────────────────────────────\x1b[39m"

// fakeBox draws a Claude Code prompt and reacts to the keys typed into it.
type fakeBox struct {
	now, showAt time.Duration // when the typed text appears
	slow        time.Duration
	drawnAt     time.Duration // the box is drawn only from here on
	box         string
	pending     string
	typed       []string
	enters      int
	dropEnters  int // Enters lost, as by a CLI that is still starting
	sent        []string
	suggestion  string
	dialogAfter int  // a dialog covers the box after this many Enters
	dialogAtTyp bool // a dialog opens as the text is typed
	vanish      bool
	clearAt     time.Duration // text somebody else typed leaves the box
	// what Claude Code makes of the text: keepTail keeps only its last runes
	// (a typed burst over 800 characters), chip folds it into a paste chip,
	// image shows a pasted image path as an image
	keepTail    int
	chip, image bool
	full        string // what Enter sends when the box shows a chip
	pendingFull string
	clears      int
	clearsLost  bool // C-u does nothing, as in a box that cannot be cleared
	// a busy session takes pastes late: every paste waits in queue and they
	// all land together at lateAt, in order, as stdin is read again
	lateAt time.Duration
	queue  []string
	busy   bool // the status line changes every moment, as a spinner does
	narrow int  // the box wraps at this many runes a row (a small detached pane)
	pane   string
}

// fakeEpoch is the date the fake clock counts from.
var fakeEpoch = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

func (f *fakeBox) draw() string {
	if len(f.queue) > 0 && f.now >= f.lateAt {
		for _, q := range f.queue {
			f.box, f.full = f.box+q, f.full+q
		}
		f.queue = nil
	}
	if f.pending != "" && f.now >= f.showAt {
		f.box, f.pending = f.box+f.pending, ""
		f.full, f.pendingFull = f.full+f.pendingFull, ""
	}
	if f.clearAt > 0 && f.now >= f.clearAt {
		f.box, f.clearAt = "", 0
	}
	if f.dialogAtTyp && len(f.typed) > 0 || f.dialogAfter > 0 && f.enters >= f.dialogAfter {
		return "Do you want to proceed?\n ❯ 1. Yes\n   2. No\n Esc to cancel"
	}
	if f.vanish && len(f.typed) > 0 {
		return boxRule + "\n! " + f.box + "\n" + boxRule
	}
	if f.now < f.drawnAt {
		return " ▐▛███▛█   Claude Code"
	}
	in := f.box
	if f.narrow > 0 {
		in = wrapRunes(in, f.narrow)
	}
	if in == "" && f.suggestion != "" {
		in = "\x1b[7mT\x1b[0m\x1b[2m" + f.suggestion + "\x1b[0m"
	}
	return "❯ an earlier message\n● ok\n" + boxRule + "\n\x1b[39m❯\u00a0" + in + "\n" + boxRule + "\n  ⏵⏵ auto mode on" + f.spinner()
}

func (f *fakeBox) spinner() string {
	if f.busy {
		return " · thinking " + f.now.String()
	}
	return ""
}

// wrapRunes breaks s into rows of n runes, the continuation rows indented two
// columns as Claude Code draws them.
func wrapRunes(s string, n int) string {
	r := []rune(s)
	var out []string
	for len(r) > n {
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	out = append(out, string(r))
	return strings.Join(out, "\n  ")
}

func (f *fakeBox) typer() Typer {
	pane := f.pane
	if pane == "" {
		pane = "%1"
	}
	return Typer{Pane: pane, PaneSize: func() string { return "80x24" }, Now: func() time.Time { return fakeEpoch.Add(f.now) }, Sleep: func(d time.Duration) { f.now += d },
		Tmux: func(args ...string) (string, error) {
			if args[0] == "capture-pane" {
				return f.draw(), nil
			}
			f.draw()
			if args[len(args)-1] == "C-u" {
				f.clears++
				if !f.clearsLost {
					f.box, f.full = "", ""
				}
				return "", nil
			}
			f.enters++
			switch {
			case f.enters <= f.dropEnters:
			case strings.HasSuffix(f.box, `\`):
				f.box = strings.TrimSuffix(f.box, `\`) + "\n"
			case f.full != "":
				f.sent = append(f.sent, f.full)
				f.box, f.full = "", ""
			case f.box != "":
				f.sent = append(f.sent, f.box)
				f.box = ""
			}
			return "", nil
		},
		Claude: true, Type: func(s string) error {
			if f.now < f.drawnAt {
				f.dropEnters++ // typed into a CLI not reading yet
			}
			f.typed = append(f.typed, s)
			if f.lateAt > 0 {
				f.queue = append(f.queue, s)
				return nil
			}
			f.pending, f.showAt = s, f.now+f.slow
			switch r := []rune(s); {
			case f.keepTail > 0 && len(r) > f.keepTail:
				f.pending = string(r[len(r)-f.keepTail:])
			case f.chip:
				f.pending, f.pendingFull = "[Pasted text #1 +"+strconv.Itoa(strings.Count(s, "\n"))+" lines]", s
			case f.image:
				f.pending, f.pendingFull = "[Image #1]", s
			}
			return nil
		}}
}

func TestSubmitSendsOnce(t *testing.T) {
	const msg = "แก้หน้าแรก\nบรรทัดสอง"
	for name, f := range map[string]*fakeBox{
		"prompt":                       {},
		"slow paste":                   {slow: 2 * time.Second},
		"still starting":               {drawnAt: 3 * time.Second},
		"one Enter lost":               {dropEnters: 1},
		"two Enters lost":              {dropEnters: 2},
		"a suggestion in the box":      {suggestion: "ry \"fix the tests\"", dropEnters: 1},
		"left there by an earlier try": {box: msg},
		"somebody else is typing":      {box: "/rename x", clearAt: time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			held := f.box == msg
			if err := f.typer().Submit(msg); err != nil {
				t.Fatal(err)
			}
			if len(f.sent) != 1 || f.sent[0] != msg {
				t.Fatalf("the agent received %q, want the message once", f.sent)
			}
			if want := 1; (held && len(f.typed) != 0) || (!held && len(f.typed) != want) {
				t.Fatalf("typed %d times", len(f.typed))
			}
			if f.enters != f.dropEnters+1 {
				t.Fatalf("Enter pressed %d times, want %d", f.enters, f.dropEnters+1)
			}
		})
	}
}

// ownerDraftMsg is the message the owner sent from the web on 2026-12-08
// (13:51 ICT) while the terminal of that Claude Code session held a picture
// pasted at 13:49 and never sent: the journal read the box back as
// "[Image#14]" followed by the whole message, 261 runes against 251.
const ownerDraftMsg = "ข้อความที่อาจทำให้งง: ในส่วน admin ยังมีข้อความ \"บัญชี AI ตั้งได้บนหน้าเว็บเท่านั้น\" ซึ่งหมายถึงบัญชีของเครื่องหลัก แต่ admin-duty จะเห็นข้อความนี้คู่กับเมนูใหม่ ผมแนะนำให้เปลี่ยนเป็น \"บัญชีของเครื่องหลักตั้งได้บนหน้าเว็บ\" เป็นงานเล็ก\nงั้นทำได้เลยครับ เอาตามคุณแนะนำ"

// A box that holds text nobody is sending (a picture pasted in the terminal
// and left there) is emptied before the message is typed, so the message is
// sent alone instead of being typed after it and then refused.
func TestSubmitClearsALeftDraftBeforeTyping(t *testing.T) {
	f := &fakeBox{box: "[Image #14] "}
	tp := f.typer()
	var told []string
	tp.OnCleared = func(draft string) { told = append(told, draft) }
	if err := tp.Submit(ownerDraftMsg); err != nil {
		t.Fatalf("err = %v; the box read %q", err, f.box)
	}
	if len(f.sent) != 1 || f.sent[0] != ownerDraftMsg || len(f.typed) != 1 {
		t.Fatalf("the agent received %q, typed %d times; want the message alone, typed once", f.sent, len(f.typed))
	}
	// owner, 2026-12-08: what was cleared never vanishes silently
	if len(told) != 1 || told[0] != "[Image #14]" {
		t.Fatalf("the sender was told %q was cleared, want [\"[Image #14]\"]", told)
	}
}

// An empty box, or the message an earlier try left there, is nothing cleared.
func TestSubmitTellsNothingWhenNothingWasCleared(t *testing.T) {
	for name, f := range map[string]*fakeBox{"empty": {}, "left by an earlier try": {box: "สวัสดี"}} {
		tp := f.typer()
		tp.OnCleared = func(draft string) { t.Errorf("%s: told %q was cleared", name, draft) }
		if err := tp.Submit("สวัสดี"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// What the sender is told is short, one line and redacted: at most 40 runes
// of the left text, never a secret, even one the box wrapped over two rows.
func TestClearedDraftNoteIsShortAndRedacted(t *testing.T) {
	secret := "sk-ant-api03-" + strings.Repeat("a", 90)
	for name, c := range map[string]struct {
		box  string
		want func(string) bool
	}{
		"picture": {"[Image #14]", func(s string) bool { return s == "[Image #14]" }},
		"long text": {strings.Repeat("ทำงานต่อ ", 20), func(s string) bool {
			return utf8.RuneCountInString(s) == 41 && strings.HasSuffix(s, "…") && !strings.Contains(s, "\n")
		}},
		"secret":         {"key " + secret, func(s string) bool { return !strings.Contains(s, "aaaaaaaa") }},
		"secret wrapped": {"key " + secret[:40] + "\n" + secret[40:], func(s string) bool { return !strings.Contains(s, "aaaaaaaa") }},
	} {
		if got := clearedDraftNote(c.box); !c.want(got) || utf8.RuneCountInString(got) > 41 {
			t.Errorf("%s: clearedDraftNote = %q", name, got)
		}
	}
}

// agcmd runs in its own process and says what it cleared on a line of its
// output; the service reads it back from there.
func TestClearedDraftFromAgcmdOutput(t *testing.T) {
	out := "warming up\n" + ClearedDraftPrefix + "[Image #14]\n"
	if got := clearedDraftFrom(out); got != "[Image #14]" {
		t.Errorf("clearedDraftFrom = %q", got)
	}
	if got := clearedDraftFrom("ok\n"); got != "" {
		t.Errorf("clearedDraftFrom(no line) = %q", got)
	}
}

// A draft that does not go away is never typed after: nothing is typed and
// the error says the box holds other text, not that the message was cut.
func TestSubmitDoesNotTypeAfterADraftThatStays(t *testing.T) {
	f := &fakeBox{box: "[Image #14] ", clearsLost: true}
	var ns *ErrNotSubmitted
	if err := f.typer().Submit(ownerDraftMsg); !errors.As(err, &ns) || ns.Cleared {
		t.Fatalf("err = %v, want ErrNotSubmitted not Cleared", err)
	}
	if len(f.typed) != 0 || len(f.sent) != 0 || f.enters != 0 {
		t.Fatalf("typed %d times, sent %q, %d Enters; want nothing", len(f.typed), f.sent, f.enters)
	}
}

func TestSubmitReportsTextThatStays(t *testing.T) {
	var ns *ErrNotSubmitted
	stuck := &fakeBox{dropEnters: 99}
	if err := stuck.typer().Submit("hello"); !errors.As(err, &ns) {
		t.Fatalf("err = %v, want ErrNotSubmitted", err)
	}
	if stuck.enters != 3 || len(stuck.typed) != 1 {
		t.Fatalf("%d Enters, typed %d times; want 3 and 1", stuck.enters, len(stuck.typed))
	}
	gone := &fakeBox{slow: time.Hour}
	if err := gone.typer().Submit("hello"); !errors.As(err, &ns) || gone.enters != 0 {
		t.Fatalf("err = %v, %d Enters; text that never showed must not be confirmed", err, gone.enters)
	}
}

func TestSubmitNeverAnswersADialog(t *testing.T) {
	// The message opened a dialog (as /model does): that Enter was enough.
	f := &fakeBox{dialogAfter: 1, dropEnters: 1}
	if err := f.typer().Submit("/model opus"); err != nil || f.enters != 1 {
		t.Fatalf("err = %v, %d Enters", err, f.enters)
	}
	open := &fakeBox{dialogAfter: 1, enters: 1}
	var od *ErrOnDialog
	if err := open.typer().Submit("hi"); !errors.As(err, &od) || len(open.typed) != 0 {
		t.Fatalf("err = %v, typed %v", err, open.typed)
	}
}

func TestSubmitDoesNotConfirmADialogThatOpensMeanwhile(t *testing.T) {
	f := &fakeBox{dialogAtTyp: true}
	var ns *ErrNotSubmitted
	if err := f.typer().Submit("hi"); !errors.As(err, &ns) || f.enters != 0 {
		t.Fatalf("err = %v, Enter pressed %d times into the dialog", err, f.enters)
	}
}

func TestSubmitTrailingBackslashIsNotANewline(t *testing.T) {
	f := &fakeBox{}
	if err := f.typer().Submit(`see C:\`); err != nil || len(f.sent) != 1 || f.enters != 1 {
		t.Fatalf("err = %v, sent %q in %d Enters", err, f.sent, f.enters)
	}
}

// Shell mode and CLIs drawn another way have no box to read: one Enter.
func TestSubmitWithoutABoxPressesEnterOnce(t *testing.T) {
	f := &fakeBox{vanish: true}
	if err := f.typer().Submit("!ls"); err != nil || f.enters != 1 {
		t.Fatalf("err = %v, %d Enters", err, f.enters)
	}
}

func TestInputBox(t *testing.T) {
	rule := "────────────────────"
	for name, c := range map[string]struct {
		screen, want string
		ok           bool
	}{
		"cursor on it":   {rule + "\n❯ \x1b[7mT\x1b[0m\x1b[2mry this\x1b[0m\n" + rule, "", true},
		"dim suggestion": {rule + "\n\x1b[38;5;246m❯\u00a0\x1b[2m\x1b[39mPress up to edit\x1b[0m\n" + rule, "", true},
		"paste block":    {rule + "\n❯\u00a0[Pasted text #1 +29 lines]\n" + rule + "\n paste again to expand", "[Pastedtext#1+29lines]", true},
		"two lines":      {rule + " name ─\n❯ ก ข\n  ค\n" + rule, "กขค", true},
		"grey 2 is text": {rule + "\n❯ \x1b[38;5;2mhello\x1b[0m\n" + rule, "hello", true},
		"no box":         {"› hello", "", false},
	} {
		if got, ok := inputBox(c.screen); got != c.want || ok != c.ok {
			t.Errorf("%s: inputBox = %q, %v; want %q, %v", name, got, ok, c.want, c.ok)
		}
	}
	if !holdsMessage("[Pastedtext#4+2lines]", "a\nb\nc") || holdsMessage("[Pastedtext#4+2lines]", "a\nb") {
		t.Error("a folded paste is recognised by its line count")
	}
}

type failRunner struct{ err error }

func (f failRunner) Run(context.Context, string, ...string) ([]byte, error) { return nil, f.err }

func TestAgcmdExitCodesReachTheUserAsMessages(t *testing.T) {
	for code, want := range map[string]string{"3": "AIAGENT_NOT_SUBMITTED", "4": "AIAGENT_DIALOG", "1": "AGCMD_BIN_FAILED"} {
		_, exit := exec.Command("sh", "-c", "exit "+code).Output()
		c := &Collector{AgcmdPath: "agcmd", Runner: failRunner{exit}}
		_, err := c.agcmd(t.Context(), "dispatch", "x", "y")
		var ae *APIError
		if !errors.As(err, &ae) || ae.Code != want {
			t.Errorf("exit %s: %v, want %s", code, err, want)
		}
	}
}

func TestAgyPaneOnDialogAllowsIdleAndBlocksRealDialogs(t *testing.T) {
	runTyper := func(agy bool, screen string) (typed []string, enters int, err error) {
		tp := Typer{
			Pane:  "%1",
			Agy:   agy,
			Sleep: func(time.Duration) {},
			Tmux: func(args ...string) (string, error) {
				if args[0] == "capture-pane" {
					return screen, nil
				}
				if args[0] == "send-keys" && args[len(args)-1] == "Enter" {
					enters++
				}
				return "", nil
			},
			Type: func(s string) error {
				typed = append(typed, s)
				return nil
			},
		}
		err = tp.Submit("ทำต่อได้เลย")
		return typed, enters, err
	}

	// (a) Idle agy screens with "esc to cancel" in the footer (with or without
	// "? for shortcuts" and with a numbered report above) are NOT dialogs and
	// allow typing.
	for name, screen := range map[string]string{
		"idle with shortcuts": "Welcome to Antigravity\n────────────────────────────────\n> \n  ? for shortcuts · esc to cancel    Gemini 4",
		"idle bare esc":       "Done!\n  1. Avatar icons\n  2. Suggestion badges\n────────────────────────────────\n> \n  esc to cancel    Gemini 4",
	} {
		t.Run(name, func(t *testing.T) {
			if paneOnDialog(screen, true) {
				t.Fatalf("paneOnDialog(%s, true) = true, want false", name)
			}
			typed, enters, err := runTyper(true, screen)
			if err != nil {
				t.Fatalf("Submit on idle agy screen: %v", err)
			}
			if len(typed) != 1 || typed[0] != "ทำต่อได้เลย" || enters != 1 {
				t.Fatalf("typed=%q enters=%d, want 1 message and 1 Enter", typed, enters)
			}
		})
	}

	// Managed agy session end-to-end via sendManaged also succeeds on idle "esc to cancel".
	e := newEnv(t)
	e.col.Sleep = func(time.Duration) {}
	e.runner.sessions = "aiagent-ws-agy1\t1760000000\n"
	e.runner.panes = "aiagent-ws-agy1\tagent\t1\tagy\t4242\t" + e.dir + "\n"
	e.runner.dialogScreen = "Summary:\n  1. Item one\n  2. Item two\n────────────────────────\n> \n  ? for shortcuts · esc to cancel"
	if err := e.col.sendManaged(context.Background(), "aiagent-ws-agy1", "สวัสดี"); err != nil {
		t.Fatalf("sendManaged on idle agy pane: %v", err)
	}

	// (b) Real agy permission prompt, (c) agy survey line, and agy setup picker
	// ARE dialogs and refuse typing with ErrOnDialog before any key is sent.
	agyDialogs := map[string]string{
		"permission prompt": `Requesting permission for: go test ./...
Run this command?
> 1. Yes, run command
  2. Yes, allow in this session
  3. Edit command
  4. No, cancel
  esc to cancel`,
		"survey line":  "Completed task.\n\n[1] Good [2] Fine [3] Bad [0] Skip",
		"setup picker": "Welcome to Antigravity CLI!\n\nChoose your color scheme:\n  > terminal\n    light\n  ↑/↓ Navigate · enter Confirm",
	}
	for name, screen := range agyDialogs {
		t.Run(name, func(t *testing.T) {
			if !paneOnDialog(screen, true) {
				t.Fatalf("paneOnDialog(%s, true) = false, want true", name)
			}
			typed, enters, err := runTyper(true, screen)
			var od *ErrOnDialog
			if !errors.As(err, &od) {
				t.Fatalf("%s: err = %v, want ErrOnDialog", name, err)
			}
			if len(typed) != 0 || enters != 0 {
				t.Fatalf("%s: typed=%q enters=%d, want nothing sent", name, typed, enters)
			}
		})
	}

	// Survey screen also marks an agy workspace session as StatusNeedsInput.
	e.col.Workspaces = []workspaceEntry{{name: "agy", session: "agy", dir: e.dir, provider: "gemini"}}
	e.runner.sessions = "agy\t1760000000\n"
	e.runner.panes = "agy\tagent\t1\tagy\t4242\n"
	e.runner.dialogScreen = agyDialogs["survey line"]
	e.col.invalidate()
	if snap := e.col.Snapshot(context.Background()); len(snap.Sessions) != 1 || snap.Sessions[0].Status != StatusNeedsInput {
		t.Fatalf("agy survey snapshot = %+v, want StatusNeedsInput", snap.Sessions)
	}

	// (d) Claude Code menus (agy == false) still count as dialogs.
	claudeMenu := "Select model\n  1. Default\n❯ 2. Opus\n  3. Sonnet\nEnter to select · Esc to cancel"
	if !paneOnDialog(claudeMenu, false) {
		t.Fatal("Claude Code menu was not seen as a dialog")
	}
	typed, enters, err := runTyper(false, claudeMenu)
	var od *ErrOnDialog
	if !errors.As(err, &od) || len(typed) != 0 || enters != 0 {
		t.Fatalf("Claude menu: err=%v typed=%q enters=%d", err, typed, enters)
	}
}

// Screens captured from Claude Code 2.1.332 in tmux 3.6 on example-aiagent-host-2 after a
// bracketed paste of the .msg file next to each (2026-12-05). tmux does not
// draw a zero-width space or an emoji skin tone, so the box read back lacks
// them; a box that differs only there still holds the message (owner,
// 2026-12-05: a Thai message with a picture to "Example Project" was cleared four
// times as "not the text that was sent").
func TestHoldsMessageOnCapturedScreens(t *testing.T) {
	for _, name := range []string{"example-aiagent-host-2-2.1.332-thai", "example-aiagent-host-2-2.1.332-invisible"} {
		screen, err := os.ReadFile(filepath.Join("testdata", "box", name+".screen"))
		if err != nil {
			t.Fatal(err)
		}
		msg, err := os.ReadFile(filepath.Join("testdata", "box", name+".msg"))
		if err != nil {
			t.Fatal(err)
		}
		box, ok := inputBox(string(screen))
		if !ok || !holdsMessage(box, string(msg)) {
			t.Errorf("%s: box %q (ok %v) does not hold the message", name, box, ok)
		}
	}
}

func TestHoldsMessage(t *testing.T) {
	for name, c := range map[string]struct {
		box, text string
		want      bool
	}{
		"same":                  {"กขค", "ก ข\nค", true},
		"zero-width space":      {"กข", "ก\u200bข", true},
		"joiners and bom":       {"ab", "a\u200d\u200c\ufeffb", true},
		"variation selector":    {"❤x", "❤\ufe0fx", true},
		"skin tone":             {"👍", "👍\U0001F3FD", true},
		"decomposed accent":     {"\u00e9", "e\u0301", true},
		"a letter lost":         {"กข", "กขค", false},
		"other text":            {"hello", "help", false},
		"head lost":             {"ng", "abc.png", false},
		"empty box":             {"", "\u200b", false},
		"text joined to before": {"oldกข", "กข", false},
	} {
		if got := holdsMessage(c.box, c.text); got != c.want {
			t.Errorf("%s: holdsMessage(%q, %q) = %v, want %v", name, c.box, c.text, got, c.want)
		}
	}
}

// The journal line for a cleared box is short and redacted.
func TestBoxDiff(t *testing.T) {
	got := boxDiff("ก ข ค sk-ant-api03-"+strings.Repeat("a", 90), "ก ข ค ง"+strings.Repeat("x", 500))
	if !strings.Contains(got, "first difference at 3") || strings.Contains(got, "aaaaaaaaaaaaaaaaaaaaaaaa") || len([]rune(got)) > 260 {
		t.Errorf("boxDiff = %s", got)
	}
}

// A long, busy session takes the paste late (log of 2026-12-13: the box held
// the message twice, 354 runes against 177). The first send gives up, and the
// retry used to find the box still empty and type the message again; the
// first paste then landed, with the second right behind it.
func TestSubmitDoesNotTypeAgainWhileALatePasteIsOnItsWay(t *testing.T) {
	const msg = "ทำต่อ ดูหน้าต่างไทยจริงๆ อยากส่งตัวนี้ไปโดยใช้ ai"
	f := &fakeBox{lateAt: 7 * time.Second, pane: "=late-paste:"}
	var ns *ErrNotSubmitted
	if err := f.typer().Submit(msg); !errors.As(err, &ns) || !ns.MayArrive || ns.Cleared {
		t.Fatalf("first send: err = %v, want ErrNotSubmitted with MayArrive", err)
	}
	if err := f.typer().Submit(msg); err != nil {
		t.Fatalf("second send: %v (the box read %q)", err, f.box)
	}
	if len(f.typed) != 1 || len(f.sent) != 1 || f.sent[0] != msg {
		t.Fatalf("typed %d times, the agent received %q; want the message typed once and received once", len(f.typed), f.sent)
	}
}

// With no memory of a first try (another process, such as agcmd, typed it),
// a box that holds the message twice is emptied and the message typed once,
// never sent twice and never refused.
func TestSubmitRepairsAMessageThatArrivedTwice(t *testing.T) {
	for _, msg := range []string{"ทำต่อ", "/done", strings.Repeat("ขอให้ตรวจหน้าต่างไทยจริงๆ ", 7)} {
		f := &fakeBox{lateAt: 3 * time.Second, queue: []string{msg}, pane: "=double" + strconv.Itoa(len(msg)) + ":"}
		if err := f.typer().Submit(msg); err != nil {
			t.Fatalf("%q: err = %v (the box read %q)", msg, err, f.box)
		}
		if len(f.sent) != 1 || f.sent[0] != msg || f.clears == 0 {
			t.Fatalf("%q: the agent received %q after %d clears, want the message once", msg, f.sent, f.clears)
		}
	}
}

// A busy session redraws all the time and may take longer than 5 s: the wait
// goes on while the screen is still changing.
func TestSubmitWaitsLongerWhileTheScreenKeepsChanging(t *testing.T) {
	f := &fakeBox{slow: 12 * time.Second, busy: true, pane: "=busy:"}
	if err := f.typer().Submit("hello"); err != nil {
		t.Fatal(err)
	}
	if len(f.typed) != 1 || len(f.sent) != 1 || f.sent[0] != "hello" {
		t.Fatalf("typed %d times, received %q", len(f.typed), f.sent)
	}
}

// A small detached pane wraps a long Thai message over many rows (with
// emoji and wide characters); the box is put back together without losing or
// repeating a rune.
func TestSubmitReadsALongMessageWrappedInANarrowPane(t *testing.T) {
	msg := strings.Repeat("ขอให้ตรวจหน้าต่างไทยจริงๆ 日本語 🙂 ", 8) + "\nบรรทัดสอง ผู้ใช้"
	for _, n := range []int{20, 33, 80} {
		f := &fakeBox{narrow: n, pane: "=narrow" + strconv.Itoa(n) + ":"}
		if err := f.typer().Submit(msg); err != nil {
			t.Fatalf("width %d: %v", n, err)
		}
		if len(f.sent) != 1 || f.sent[0] != msg || len(f.typed) != 1 {
			t.Fatalf("width %d: typed %d times, received %d messages", n, len(f.typed), len(f.sent))
		}
	}
}

func TestMismatchKind(t *testing.T) {
	for box, want := range map[string]string{"ทำต่อทำต่อ": "doubled", "/done/done/done": "doubled", "[Image#14]ทำต่อ": "chip", "ทำ": "other"} {
		text := "ทำต่อ"
		if strings.HasPrefix(box, "/done") {
			text = "/done"
		}
		if got := mismatchKind(box, text); got != want {
			t.Errorf("mismatchKind(%q) = %s, want %s", box, got, want)
		}
	}
}

// Each Submit leaves one journal line: lengths and a hash, never the text.
func TestSubmitWritesOneLineWithoutTheText(t *testing.T) {
	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	const msg = "ข้อความลับของผู้ใช้ secret-words"
	f := &fakeBox{pane: "=journal:"}
	if err := f.typer().Submit(msg); err != nil {
		t.Fatal(err)
	}
	line := buf.String()
	for _, want := range []string{"submit: pane==journal:", "text=", "sha=", "box_before=0", "typed=true", "pane_size=80x24", "box_rows_now=", "took=", "result=submitted"} {
		if !strings.Contains(line, want) {
			t.Errorf("journal line lacks %q: %s", want, line)
		}
	}
	if strings.Contains(line, "secret-words") || strings.Contains(line, "ข้อความลับ") {
		t.Errorf("the journal line holds the message: %s", line)
	}
}

func TestMayArriveRefusalDoesNotInviteAResend(t *testing.T) {
	err := errNotSubmittedFor(&ErrNotSubmitted{MayArrive: true})
	ae, ok := err.(*APIError)
	if !ok || ae.Code != "AIAGENT_NOT_SUBMITTED" || strings.Contains(ae.Msg, "ลองกดส่ง") || !strings.Contains(ae.Msg, "ก่อนส่งซ้ำ") {
		t.Fatalf("err = %#v", err)
	}
}

// Log of 2026-12-13 (owner, marketing session): a paste given up on landed
// after the 2 minute window, in the middle of the edited resend, so the box
// held the old message and the start of the new one; it was cleared and
// refused, and the owner had to send a third time. A late paste on record for
// the pane makes such a box something to empty and retype once, not a refusal.
func TestSubmitRepairsALatePasteThatLandedAfterTheWindow(t *testing.T) {
	const first = "อนุมัติ ปิด PR เก่า และ deploy web ได้เลย"
	const second = "อนุมัติ ปิด PR และ deploy web ได้เลย"
	f := &fakeBox{lateAt: 2*time.Minute + 12*time.Second, pane: "=after-window:"}
	var ns *ErrNotSubmitted
	if err := f.typer().Submit(first); !errors.As(err, &ns) || !ns.MayArrive {
		t.Fatalf("first send: err = %v, want MayArrive", err)
	}
	f.now = 2*time.Minute + 8*time.Second // the window has just run out
	if err := f.typer().Submit(second); err != nil {
		t.Fatalf("second send: %v (the box read %q)", err, f.box)
	}
	if len(f.sent) != 1 || f.sent[0] != second {
		t.Fatalf("the agent received %q, want the second message once", f.sent)
	}
}
