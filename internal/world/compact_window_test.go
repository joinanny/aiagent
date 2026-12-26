package world

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const envCompact = "CLAUDE_CODE_AUTO_COMPACT_WINDOW="

// Owner, 2026-12-26: a context cap. Every Claude Code session aiagent starts
// compacts itself at this many tokens instead of growing to the model's whole
// window. 0 is off; a value outside the range is never passed on.
func TestTheContextCapIsPassedToEverySessionAiagentStarts(t *testing.T) {
	small := envSubModel + "claude-haiku-5-5"
	if got := subagentEnv(ModelTiers{ClaudeSmall: "claude-haiku-5-5", ClaudeCompactWindow: 400000}); !slices.Equal(got, []string{small, envCompact + "400000"}) {
		t.Fatalf("cap on = %q", got)
	}
	if got := subagentEnv(ModelTiers{ClaudeSmall: "claude-haiku-5-5"}); !slices.Equal(got, []string{small}) {
		t.Fatalf("cap off = %q", got)
	}
	for _, bad := range []int{-1, 1, 99999, 1000001} {
		if got := subagentEnv(ModelTiers{ClaudeSmall: "claude-haiku-5-5", ClaudeCompactWindow: bad}); !slices.Equal(got, []string{small}) {
			t.Fatalf("window %d = %q, want it left out", bad, got)
		}
		tt := ModelTiers{ClaudeCompactWindow: bad}
		tt.clean()
		if tt.ClaudeCompactWindow != 0 {
			t.Fatalf("clean kept %d", bad)
		}
	}
}

// The tiers form posts the context cap. Admin only, range-checked; a page
// that does not send the field leaves it alone.
func TestContextCapRoundTripAndGuard(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, user, err := e.store.AddUser("bob", "")
	if err != nil {
		t.Fatal(err)
	}
	post := func(tok, body string) (int, string) {
		e.svc.lastWrite = time.Time{}
		code, _, raw := e.do(t, "POST", apiPrefix+"/policy/tiers", tok, body)
		return code, raw
	}
	window := func() int { return e.svc.LoadPolicy().Tiers.ClaudeCompactWindow }
	base := `"claudeTop":"claude-opus-5-5","claudeSmall":"claude-haiku-5-5"`
	if code, raw := post(user, `{`+base+`,"claudeCompactWindow":400000}`); code != 403 {
		t.Fatalf("a user set the context cap: %d %s", code, raw)
	}
	for _, bad := range []string{"50000", "2000000", "-400000"} {
		if code, raw := post(admin, `{`+base+`,"claudeCompactWindow":`+bad+`}`); code != 400 {
			t.Fatalf("window %s = %d %s, want 400", bad, code, raw)
		}
	}
	if window() != 0 {
		t.Fatalf("a refused window was stored: %d", window())
	}
	if code, raw := post(admin, `{`+base+`,"claudeCompactWindow":400000}`); code != 200 || !strings.Contains(raw, `"claudeCompactWindow":400000`) {
		t.Fatalf("set: %d %s", code, raw)
	}
	if code, raw := post(admin, `{`+base+`}`); code != 200 || window() != 400000 {
		t.Fatalf("a post without the field changed the window: %d %s, %d", code, raw, window())
	}
	// setting the window does not touch the sub-agent cap, and the reverse
	if code, raw := post(admin, `{`+base+`,"claudeSubagentCap":"sonnet"}`); code != 200 || window() != 400000 {
		t.Fatalf("cap post: %d %s, window %d", code, raw, window())
	}
	if code, raw := post(admin, `{`+base+`,"claudeCompactWindow":0}`); code != 200 || window() != 0 {
		t.Fatalf("off: %d %s, %d", code, raw, window())
	}
	if got := e.svc.LoadPolicy().Tiers.ClaudeSubagentCap; got != "sonnet" {
		t.Fatalf("the window post dropped the sub-agent cap: %q", got)
	}
}

// Rooms: the launcher reads the window from a file next to subagent-cap.
func TestRoomPublishesTheContextCapFile(t *testing.T) {
	e, _, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	e.svc.StartRooms(context.Background())
	read := func() string {
		b, err := os.ReadFile(filepath.Join(o.ModelDir, "compact-window"))
		if err != nil {
			t.Fatalf("compact-window: %v", err)
		}
		return strings.TrimSpace(string(b))
	}
	if got := read(); got != "" {
		t.Fatalf("file with the cap off = %q", got)
	}
	tiers := e.svc.LoadPolicy().Tiers
	tiers.ClaudeCompactWindow = 400000
	if _, err := e.svc.SetModelTiers(tiers); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != "400000" {
		t.Fatalf("file = %q", got)
	}
}

// packaging/agent-loop.sh: a number in range is exported; anything else
// unsets the variable (also one inherited from the service), and nothing from
// the file is ever run.
func TestRoomLoopReadsTheContextCapSafely(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	m := regexp.MustCompile(`(?s)# compact:begin\n(.*?)# compact:end`).FindStringSubmatch(launcherScript(t, "agent-loop.sh"))
	if m == nil {
		t.Fatal("no # compact:begin ... # compact:end block in agent-loop.sh")
	}
	for _, tt := range []struct{ file, want string }{
		{"400000\n", "400000"}, {"100000", "100000"}, {"1000000", "1000000"},
		{"", "unset"}, {"-", "unset"}, {"99999", "unset"}, {"1000001", "unset"}, {"4e5", "unset"},
		{"400000; touch $PWNED", "unset"}, {"$(touch $PWNED)", "unset"}, {"0400000", "unset"},
	} {
		dir := t.TempDir()
		f := filepath.Join(dir, "compact-window")
		if tt.file != "-" {
			writeFile(t, f, tt.file)
		}
		cmd := exec.Command("bash", "-c", "set -u\n"+m[1]+"\ncompact_env\necho \"${CLAUDE_CODE_AUTO_COMPACT_WINDOW-unset}\"")
		cmd.Env = append(os.Environ(), "AIAGENT_COMPACT_WINDOW_FILE="+f, "PWNED="+filepath.Join(dir, "pwned"), "CLAUDE_CODE_AUTO_COMPACT_WINDOW=777777")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v: %s", tt.file, err, out)
		}
		if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
			t.Fatalf("%q ran a command", tt.file)
		}
		if got := strings.TrimSpace(string(out)); got != tt.want {
			t.Errorf("file %q: window = %s, want %s", tt.file, got, tt.want)
		}
	}
}
