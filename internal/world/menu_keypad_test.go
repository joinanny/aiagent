package world

import (
	"fmt"
	"strings"
	"testing"
)

// The /mcp menu of Claude Code: groups separated by blank lines, the cursor
// on the first row of the first group. The web must show the whole menu and
// be driven with keys; "1." would be the group heading, not a choice.
const mcpMenu = `Manage MCP servers
6 servers

  User MCPs (/Users/demo/.claude.json)
❯ ✔ producthunt                      30 tools

  claude.ai
  ✔ claude.ai Claude Docs          9 tools
  ✔ claude.ai Gmail               29 tools
  ✔ claude.ai Google Calendar      9 tools
  ✔ claude.ai Google Drive        15 tools

  Built-in MCPs (always available)
  ✔ plugin:claude-mem:mcp-search  19 tools

https://code.claude.com/docs/en/mcp for help
↑/↓ to navigate · Enter to confirm · Esc to cancel
`

func TestMenuKeypadShowsAGroupedMenuWhole(t *testing.T) {
	p := readPrompt(mcpMenu)
	if p == nil {
		t.Fatal("not read")
	}
	if !p.Keypad || !p.Partial || p.Options != nil || p.ReadOnly || p.Note != "" {
		t.Fatalf("keypad=%v partial=%v options=%v readOnly=%v note=%q", p.Keypad, p.Partial, p.Options, p.ReadOnly, p.Note)
	}
	for _, want := range []string{"Manage MCP servers", "User MCPs", "claude.ai", "Built-in MCPs", "↑/↓ to navigate · Enter to confirm · Esc to cancel"} {
		if !strings.Contains(p.Screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, p.Screen)
		}
	}
	if !strings.HasPrefix(p.Screen, "Manage MCP servers\n") || !strings.HasSuffix(p.Screen, "Esc to cancel") {
		t.Errorf("screen is not the menu region:\n%s", p.Screen)
	}
}

func TestMenuKeypadSingleGroupKeepsItsChoices(t *testing.T) {
	p := readPrompt(menuFixture(t, "theme"))
	if p == nil {
		t.Fatal("theme not read")
	}
	if !p.Keypad || p.Partial || len(p.Options) != 8 || p.ReadOnly {
		t.Errorf("keypad=%v partial=%v options=%d readOnly=%v", p.Keypad, p.Partial, len(p.Options), p.ReadOnly)
	}
	if !strings.Contains(p.Screen, "Dark mode") {
		t.Errorf("screen = %q", p.Screen)
	}
}

func TestMenuKeypadLeavesPermissionAndAskDialogsAlone(t *testing.T) {
	perm := "Bash command\n  ls /x\nDo you want to proceed?\n❯ 1. Yes\n  2. Yes, allow reading from /x\n  3. No\n\nEsc to cancel · Tab to amend"
	for name, s := range map[string]string{"permission": perm, "ask": askScreen} {
		p := readPrompt(s)
		if p == nil {
			t.Fatalf("%s not read", name)
		}
		if p.Keypad || p.Screen != "" || p.Partial {
			t.Errorf("%s: keypad=%v partial=%v screen=%q", name, p.Keypad, p.Partial, p.Screen)
		}
	}
}

func TestMenuKeypadRedactsTheScreen(t *testing.T) {
	secret := "sk-ant-api03-" + strings.Repeat("a", 40)
	p := readPrompt(strings.Replace(mcpMenu, "producthunt", secret, 1))
	if p == nil {
		t.Fatal("not read")
	}
	if strings.Contains(p.Screen, strings.Repeat("a", 40)) {
		t.Errorf("secret reached the screen:\n%s", p.Screen)
	}
}

func TestMenuKeypadScreenTextIsTrimmedAndCapped(t *testing.T) {
	var lines []string
	for i := 0; i < 100; i++ {
		lines = append(lines, fmt.Sprintf("row %d", i))
	}
	got := strings.Split(menuScreenText(lines), "\n")
	if len(got) != 61 || got[60] != "…" || got[59] != "row 59" {
		t.Errorf("lines = %d, tail %q", len(got), got[len(got)-2:])
	}
	long := make([]string, 50)
	for i := range long {
		long[i] = strings.Repeat("ก", 60) // 180 bytes a line
	}
	if out := menuScreenText(long); len(out) > 6000+len("\n…") || !strings.HasSuffix(out, "\n…") {
		t.Errorf("bytes = %d, tail %q", len(out), out[len(out)-5:])
	}
	if out := menuScreenText([]string{"a  ", "b", "", ""}); out != "a\nb" {
		t.Errorf("trim = %q", out)
	}
}
