package world

import (
	"regexp"
	"strings"
)

// Slash commands (owner, 2026-12-10: "/done" typed in the web composer was
// refused with "ข้อความในช่องพิมพ์ของ agent ไม่ครบหรือไม่ตรงกับที่ส่ง").
//
// Claude Code draws a command menu in the rows right above the input box as
// soon as the text starts with "/" (measured on 2.1.325, also through
// `claude attach`): the selected row is "  ❯ /done   <description>", the
// others are indented the same, and the box itself keeps only what was typed.
// One Enter with the menu open runs the SELECTED row, so "/do" runs "/done":
// a different command from the one that was sent. The menu is gone once the
// text has an argument ("/model opus"). What was measured is kept as pane
// fixtures in testdata/slash.

// ErrNotSubmitted.Slash values: why a "/..." message was refused.
const (
	// slashUnconfirmed: the box was not exactly the command, or the menu
	// could not be read, so it was cleared and nothing was sent.
	slashUnconfirmed = "unconfirmed"
	// slashAmbiguous: the menu would have run another command than the one
	// typed, so it was cleared and nothing was sent.
	slashAmbiguous = "ambiguous"
)

var (
	slashNameRE = regexp.MustCompile(`^/([A-Za-z0-9][A-Za-z0-9_.:-]*)(?:\s|$)`)
	oscRE       = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
	// a menu row: indented, "❯ " on the selected one, then "/name"
	menuRowRE = regexp.MustCompile(`^[ \x{00a0}]+(❯[ \x{00a0}]+)?/([^\s]+)(?:[ \x{00a0}]{2,}\S.*)?$`)
)

// slashCommand returns the command name of a one-line message that starts
// with "/name". Multi-line text, and text that does not start with a command,
// is not one: it is verified like any other message.
func slashCommand(text string) (name string, ok bool) {
	if strings.ContainsAny(text, "\n\r") {
		return "", false
	}
	m := slashNameRE.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// slashMenu reads the command menu above the input box: the name of the
// selected row ("" when no row is selected or no menu is drawn) and the names
// of all rows.
func slashMenu(screen string) (selected string, rows []string) {
	lines := strings.Split(oscRE.ReplaceAllString(sgrRE.ReplaceAllString(screen, ""), ""), "\n")
	upper, seen := -1, 0
	for i := len(lines) - 1; i >= 0; i-- {
		if boxRuleRE.MatchString(strings.TrimSpace(lines[i])) {
			if seen++; seen == 2 {
				upper = i
				break
			}
		}
	}
	if upper < 0 {
		return "", nil
	}
	for i := upper - 1; i >= 0; i-- {
		m := menuRowRE.FindStringSubmatch(strings.TrimRight(lines[i], " "))
		if m == nil {
			break
		}
		rows = append([]string{m[2]}, rows...)
		if m[1] != "" {
			selected = m[2]
		}
	}
	return selected, rows
}

// slashRefusal checks, with the box holding exactly the command, that the
// menu would run that command. It returns "" to go on, or slashAmbiguous.
func (t Typer) slashRefusal(name string) string {
	screen, err := t.Tmux("capture-pane", "-e", "-p", "-t", t.Pane)
	if err != nil {
		return slashUnconfirmed
	}
	if sel, _ := slashMenu(screen); sel != "" && sel != name {
		return slashAmbiguous
	}
	return ""
}
