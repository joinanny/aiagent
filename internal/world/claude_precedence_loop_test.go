package world

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// The room's main Claude session (packaging/agent-loop.sh) never runs on a
// token left in its environment (claude.env from before v1.25.0): its own
// sign-in or root's handed-down login, both in its credentials file, are.
func TestRoomLoopNeverUsesATokenInItsEnvironment(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	m := regexp.MustCompile(`(?s)# owntoken:begin\n(.*?)# owntoken:end`).FindStringSubmatch(launcherScript(t, "agent-loop.sh"))
	if m == nil {
		t.Fatal("no # owntoken:begin ... # owntoken:end block in agent-loop.sh")
	}
	cmd := exec.Command("bash", "-c", "set -eu\n"+m[1]+"\nclaude_env; echo \"${CLAUDE_CODE_OAUTH_TOKEN:-none}\"")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "CLAUDE_CODE_OAUTH_TOKEN=shared")
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "none" {
		t.Fatalf("token = %q %v", out, err)
	}
}

// The room's main session is restarted at once, on the account now in use,
// when the room moves to root's login or back (its switch, applied in its
// home), and when its own sign-in comes or goes. Each change does it again.
func TestRoomLoopRestartsWhenItsClaudeAccountChanges(t *testing.T) {
	for _, tool := range []string{"bash", "pkill", "sleep"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	m := regexp.MustCompile(`(?s)# owntoken:begin\n(.*?)# owntoken:end`).FindStringSubmatch(launcherScript(t, "agent-loop.sh"))
	if m == nil {
		t.Fatal("no owntoken block")
	}
	home, bin := t.TempDir(), t.TempDir()
	// a stand-in named claude: the watcher ends the loop's child by that name
	sleepBin, _ := exec.LookPath("sleep")
	if err := os.Symlink(sleepBin, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	creds := filepath.Join(home, ".claude", ".credentials.json")
	mark := filepath.Join(home, ".claude", ".aiagent-inherited")
	script := "set -u\n" + m[1] + `
for i in 1 2 3; do
	start=$(claude_state)
	watch_login "$start" $$ &
	w=$!
	"$BIN/claude" 20 && echo "ran-out" || echo "restarted:$start"
	kill $w 2>/dev/null
	wait $w 2>/dev/null
done
`
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+home, "BIN="+bin, "AIAGENT_LOGIN_POLL=0.2")
	out := &lockedBuf{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor := func(n int) {
		t.Helper()
		for i := 0; i < 100 && strings.Count(out.String(), "restarted") < n; i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
	time.Sleep(500 * time.Millisecond)
	writeFile(t, creds, `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-own","refreshToken":"r"}}`) // signed in itself
	waitFor(1)
	time.Sleep(500 * time.Millisecond)
	writeFile(t, mark, "root\n") // switch off: root's login handed down
	waitFor(2)
	time.Sleep(500 * time.Millisecond)
	// root's next token is no switch
	writeFile(t, creds, `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-root-2"}}`)
	time.Sleep(700 * time.Millisecond)
	if strings.Count(out.String(), "restarted") != 2 {
		t.Fatalf("root's next token restarted the session: %q", out.String())
	}
	if err := os.Remove(mark); err != nil { // switch on again
		t.Fatal(err)
	}
	waitFor(3)
	_ = cmd.Wait()
	if got := out.String(); !strings.Contains(got, "restarted:none") || !strings.Contains(got, "restarted:own") || !strings.Contains(got, "restarted:root") || strings.Contains(got, "ran-out") {
		t.Fatalf("loop output: %q", got)
	}
}

// lockedBuf is a strings.Builder the command writes while the test reads.
type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
