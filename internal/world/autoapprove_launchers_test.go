package world

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The admin's autoApproveStart switch has to reach the places that start an
// agent without going through spawnArgvForRole: the Claude room launcher
// (packaging/agent-loop.sh) and the Codex/Antigravity launcher
// (packaging/agent-box.sh). The service publishes the switch in
// <ModelDir>/autoapprove ("1" or "0"); the scripts read it and drop the mode
// flags when it says "0". A missing or unreadable file means "on", the
// behaviour before the switch existed.

func launcherScript(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "packaging", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRoomAutoApproveFileFollowsTheSwitch(t *testing.T) {
	e, _, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	_, _ = e.store.Enable("t")
	read := func() string {
		b, _ := os.ReadFile(filepath.Join(o.ModelDir, "autoapprove"))
		return strings.TrimSpace(string(b))
	}

	e.svc.StartRooms(context.Background())
	if got := read(); got != "1" {
		t.Fatalf("autoapprove after start = %q, want 1 (the switch defaults on)", got)
	}
	if _, err := e.svc.SetAutoApproveStart(false); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != "0" {
		t.Fatalf("autoapprove after switching off = %q, want 0", got)
	}
	// a restart of the service republishes what the policy says
	e.svc.StartRooms(context.Background())
	if got := read(); got != "0" {
		t.Fatalf("autoapprove after a restart with the switch off = %q, want 0", got)
	}
	if _, err := e.svc.SetAutoApproveStart(true); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != "1" {
		t.Fatalf("autoapprove after switching on = %q, want 1", got)
	}
}

// block returns the text between the autoapprove markers of a launcher script.
func autoApproveBlock(t *testing.T, script string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)# autoapprove:begin\n(.*?)# autoapprove:end`).FindStringSubmatch(script)
	if m == nil {
		t.Fatal("no # autoapprove:begin ... # autoapprove:end block")
	}
	return m[1]
}

func TestLauncherAutoApproveDecision(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	cases := []struct {
		name    string
		content *string // nil = no file
		want    bool
	}{
		{"on", ptr("1\n"), true},
		{"off", ptr("0\n"), false},
		{"missing file keeps the default", nil, true},
		{"empty file keeps the default", ptr(""), true},
		{"garbage keeps the default", ptr("x\n"), true},
	}
	for _, script := range []string{"agent-loop.sh", "agent-box.sh"} {
		block := autoApproveBlock(t, launcherScript(t, script))
		for _, c := range cases {
			t.Run(script+"/"+c.name, func(t *testing.T) {
				file := filepath.Join(t.TempDir(), "autoapprove")
				if c.content != nil {
					if err := os.WriteFile(file, []byte(*c.content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				cmd := exec.Command("bash", "-c", "set -eu\n"+block+"\nif autoapprove_on; then echo on; else echo off; fi")
				// an empty AUTOAPPROVE is no value (agent-box.sh lets a value passed
				// into the box win), so the file decides here
				cmd.Env = append(os.Environ(), "AIAGENT_AUTOAPPROVE_FILE="+file, "AUTOAPPROVE=")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				got := strings.TrimSpace(string(out)) == "on"
				if got != c.want {
					t.Fatalf("autoapprove_on = %v, want %v", got, c.want)
				}
			})
		}
	}
}

func ptr(s string) *string { return &s }

// Inside agent-box.sh's box the host file is not there; the root half of the
// script reads it and hands the answer in through the box's conf file, and a
// value there wins.
func TestAgentBoxValueFromTheBoxWins(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	block := autoApproveBlock(t, launcherScript(t, "agent-box.sh"))
	file := filepath.Join(t.TempDir(), "autoapprove") // says on
	if err := os.WriteFile(file, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(aa string) string {
		cmd := exec.Command("bash", "-c", "set -eu\n"+block+"\nif autoapprove_on; then echo on; else echo off; fi")
		cmd.Env = append(os.Environ(), "AIAGENT_AUTOAPPROVE_FILE="+file, "AUTOAPPROVE="+aa)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run("0"); got != "off" {
		t.Fatalf("AUTOAPPROVE=0 from the box with the host file on = %s, want off", got)
	}
	if got := run("1"); got != "on" {
		t.Fatalf("AUTOAPPROVE=1 = %s, want on", got)
	}
	if got := run(""); got != "on" {
		t.Fatalf("no value from the box falls back to the host file (on) = %s, want on", got)
	}
}

func TestLauncherModeFlagsAreAlwaysGuarded(t *testing.T) {
	flag := regexp.MustCompile(`--permission-mode auto|--approve-for-me|--mode accept-edits|--approval-mode`)
	for _, script := range []string{"agent-loop.sh", "agent-box.sh"} {
		for i, line := range strings.Split(launcherScript(t, script), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") || !flag.MatchString(line) {
				continue
			}
			if !strings.Contains(line, "autoapprove_on") {
				t.Errorf("%s:%d adds a mode flag without autoapprove_on: %s", script, i+1, strings.TrimSpace(line))
			}
			for _, bad := range refusedModeArgs {
				if strings.Contains(line, bad) {
					t.Errorf("%s:%d has refused flag %s", script, i+1, bad)
				}
			}
		}
	}
}

func TestAgentBoxHandsTheSwitchIntoTheBox(t *testing.T) {
	s := launcherScript(t, "agent-box.sh")
	if !strings.Contains(s, "AUTOAPPROVE) AUTOAPPROVE=$v") {
		t.Error("agent-box.sh does not read AUTOAPPROVE from its conf file")
	}
	if !regexp.MustCompile(`printf "CODE=%s\\nWORK=%s\\nAUTOAPPROVE=%s\\n"`).MatchString(s) {
		t.Error("agent-box.sh does not write AUTOAPPROVE into the box's conf file")
	}
}

func TestRoomClaudeLauncherOnlyCyclesToAutoWhenOn(t *testing.T) {
	s := launcherScript(t, "agent-loop.sh")
	i := strings.Index(s, "settle() {")
	j := strings.Index(s, "\nboxtext() {")
	if i < 0 || j < i {
		t.Fatal("settle() not found")
	}
	body := s[i:j]
	k := strings.Index(body, "BTab")
	if k < 0 {
		t.Fatal("settle() no longer presses Shift+Tab")
	}
	if !strings.Contains(body[:k], "autoapprove_on") {
		t.Error("settle() presses Shift+Tab toward auto mode without checking autoapprove_on")
	}
	// the mode flag comes from a value computed on every start, not once at the top
	if strings.Contains(s, "set -- \"$@\" --permission-mode auto") {
		t.Error("agent-loop.sh still fixes --permission-mode auto once at the top")
	}
}
