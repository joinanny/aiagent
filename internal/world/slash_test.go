package world

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// Pane captures of Claude Code 2.1.325 (tmux 3.6, 180x50, `capture-pane -e -p`)
// with a slash command pasted the way the service does it (load-buffer, then
// paste-buffer -p). The command menu is drawn above the input box; one Enter
// on /do runs the menu's first row /done, not what was typed.
func slashScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/slash/" + name + ".screen")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const idleScreen = "● ok\n" + boxRule + "\n\x1b[39m❯ \n" + boxRule + "\n  ⏵⏵ auto mode on"

func TestSlashCommandName(t *testing.T) {
	for in, want := range map[string]string{
		"/done":           "done",
		"/done now":       "done",
		"/model opus":     "model",
		"/claude-mem:run": "claude-mem:run",
		"hello":           "",
		"/":               "",
		"/done\nmore":     "",
		"see /done":       "",
		"/a/b":            "",
		"":                "",
	} {
		if got, _ := slashCommand(in); got != want {
			t.Errorf("slashCommand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSlashMenuIsReadAndTheBoxIgnoresIt(t *testing.T) {
	for _, c := range []struct {
		fixture, selected, box string
		rows                   int
	}{
		{"claude-2.1.325-done-popup", "done", "/done", 1},
		{"claude-2.1.325-attach-done-popup", "done", "/done", 1},
		{"claude-2.1.325-do-ambiguous", "done", "/do", 5},
		{"claude-2.1.325-model-args", "", "/modelopus", 0},
		{"claude-2.1.325-no-match", "", "/zzz", 0},
	} {
		screen := slashScreen(t, c.fixture)
		sel, rows := slashMenu(screen)
		if sel != c.selected || len(rows) != c.rows {
			t.Errorf("%s: menu selected %q with %d rows, want %q and %d", c.fixture, sel, len(rows), c.selected, c.rows)
		}
		if box, ok := inputBox(screen); !ok || box != c.box {
			t.Errorf("%s: box = %q, %v, want %q", c.fixture, box, ok, c.box)
		}
	}
}

// slashPane is a pane that shows idleScreen until the text is typed, then the
// fixture, and idleScreen again after Enter (taken) or C-u (cleared).
type slashPane struct {
	t                     *testing.T
	fixture               string
	typed, enters, clears int
	gone                  bool
	now                   time.Duration
}

func (p *slashPane) typer() Typer {
	return Typer{Pane: "%1", Claude: true,
		Sleep: func(d time.Duration) { p.now += d },
		Type:  func(string) error { p.typed++; return nil },
		Tmux: func(args ...string) (string, error) {
			switch args[0] {
			case "capture-pane":
				if p.typed == 0 || p.gone {
					return idleScreen, nil
				}
				return slashScreen(p.t, p.fixture), nil
			}
			if args[len(args)-1] == "C-u" {
				p.clears++
				p.gone = true
			} else {
				p.enters++
				p.gone = true
			}
			return "", nil
		}}
}

func TestSubmitSlashCommands(t *testing.T) {
	for _, c := range []struct {
		name, fixture, text string
		enters, clears      int
		slash               string // ErrNotSubmitted.Slash, "" when it must go through
	}{
		{"/done goes with one Enter", "claude-2.1.325-done-popup", "/done", 1, 0, ""},
		{"/done over `claude attach`", "claude-2.1.325-attach-done-popup", "/done", 1, 0, ""},
		{"a command with arguments has no menu", "claude-2.1.325-model-args", "/model opus", 1, 0, ""},
		{"/do would run /done: refused", "claude-2.1.325-do-ambiguous", "/do", 0, 1, slashAmbiguous},
		// "/done/done" is now repaired (emptied, typed once): see
		// TestSubmitRepairsAMessageThatArrivedTwice; this fixture cannot be emptied
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &slashPane{t: t, fixture: c.fixture}
			err := p.typer().Submit(c.text)
			var ns *ErrNotSubmitted
			switch {
			case c.slash == "" && err != nil:
				t.Fatalf("err = %v", err)
			case c.slash != "" && (!errors.As(err, &ns) || ns.Slash != c.slash || !ns.Cleared):
				t.Fatalf("err = %v, want a cleared %q refusal", err, c.slash)
			}
			if p.enters != c.enters || p.clears < c.clears || p.typed != 1 {
				t.Errorf("%d Enters, %d C-u, typed %d times; want %d, >=%d, 1", p.enters, p.clears, p.typed, c.enters, c.clears)
			}
		})
	}
}

func TestSubmitNormalAndMultilineTextIsVerifiedAsBefore(t *testing.T) {
	// the fixture holds "/done": text that is not that command is a mismatch,
	// cleared, and is not reported as a command-menu problem
	for _, text := range []string{"hello", "/done\nand more", "see /done"} {
		p := &slashPane{t: t, fixture: "claude-2.1.325-done-popup"}
		var ns *ErrNotSubmitted
		if err := p.typer().Submit(text); !errors.As(err, &ns) || ns.Slash != "" || !ns.Cleared || p.enters != 0 {
			t.Errorf("%q: err = %v, %d Enters", text, err, p.enters)
		}
	}
}

func TestSlashRefusalsHaveTheirOwnMessage(t *testing.T) {
	for kind, code := range map[string]string{slashAmbiguous: "AIAGENT_SLASH_AMBIGUOUS", slashUnconfirmed: "AIAGENT_SLASH_UNCONFIRMED"} {
		e, ok := errNotSubmittedFor(&ErrNotSubmitted{Cleared: true, Slash: kind}).(*APIError)
		if !ok || e.Code != code || !strings.Contains(e.Msg, "/") {
			t.Errorf("%s: %#v", kind, e)
		}
	}
}
