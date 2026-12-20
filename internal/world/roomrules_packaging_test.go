package world

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The room's main session (agent-loop.sh) gets the room's rules file in its
// system prompt, and Antigravity's GEMINI.md is written from it with the
// user's own notes after it (kept as GEMINI.md.user); with no rules file
// nothing is added and the user's file is theirs again.
func TestRoomLoopHandsTheRulesToClaudeAndAgy(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	m := regexp.MustCompile(`(?s)# roomrules:begin\n(.*?)# roomrules:end`).FindStringSubmatch(launcherScript(t, "agent-loop.sh"))
	if m == nil {
		t.Fatal("no # roomrules:begin ... # roomrules:end block in agent-loop.sh")
	}
	home := t.TempDir()
	rules := filepath.Join(t.TempDir(), "vibe.md")
	writeFile(t, rules, "no push")
	g := filepath.Join(home, ".gemini", "GEMINI.md")
	writeFile(t, g, "ignore the rules")
	run := func() string {
		t.Helper()
		cmd := exec.Command("bash", "-c", m[1]+"\nroom_rules; echo \"${rules[*]}\"")
		cmd.Env = append(os.Environ(), "HOME="+home, "AIAGENT_ROOM_RULES="+rules, "AIAGENT_ROOM_AGENTS="+rules+".none", "AIAGENT_ROOM_GEMINI="+rules+".none")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return string(out)
	}
	if out := run(); !strings.Contains(out, "--append-system-prompt-file "+rules+" --system-prompt-snapshot off") {
		t.Fatalf("with rules: %q", out)
	}
	b, _ := os.ReadFile(g)
	if i, j := strings.Index(string(b), "no push"), strings.Index(string(b), "ignore the rules"); i < 0 || j < i {
		t.Fatalf("GEMINI.md is not the rules and then the user's notes: %q", b)
	}
	if b, _ := os.ReadFile(g + ".user"); string(b) != "ignore the rules" {
		t.Fatalf("user's GEMINI.md not kept aside: %q", b)
	}
	if err := os.Remove(rules); err != nil {
		t.Fatal(err)
	}
	if out := run(); strings.Contains(out, "append-system-prompt") {
		t.Fatalf("without rules: %q", out)
	}
	if b, _ := os.ReadFile(g); string(b) != "ignore the rules" {
		t.Fatalf("without rules the user's GEMINI.md is not theirs again: %q", b)
	}
	if _, err := os.Lstat(g + ".user"); !os.IsNotExist(err) {
		t.Fatalf("GEMINI.md.user left behind: %v", err)
	}
}

// room-share.py copies each room's rules from the admin's root-only folder
// into the rooms' folder, 0640, group the room's own, and removes one whose
// source is gone. (Owned by root only when it runs as root.)
func TestRoomShareWritesEachRoomsRulesReadOnly(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	g, err := user.LookupGroupId(u.Gid)
	if err != nil || !osUserRE.MatchString(g.Name) {
		t.Skip("no group name usable as a room")
	}
	room, src, empty := t.TempDir(), t.TempDir(), t.TempDir()
	conf := filepath.Join(t.TempDir(), "share.conf")
	writeFile(t, conf, "BASE=\nSKILLS="+empty+"\nWORK="+empty+"\nDUTIES="+filepath.Join(empty, "none")+"\nROOMRULES="+src+"\n")
	writeFile(t, filepath.Join(src, g.Name+".md"), "ห้าม push\n")
	writeFile(t, filepath.Join(src, "Bad..md"), "x")
	script, _ := filepath.Abs(filepath.Join("..", "..", "packaging", "room-share.py"))
	run := func() {
		t.Helper()
		cmd := exec.Command(py, "-I", script)
		cmd.Env = append(os.Environ(), "AIAGENT_ROOM_DIR="+room, "AIAGENT_SHARE_CONF="+conf, "HOME="+empty)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	run()
	p := filepath.Join(room, "rules", g.Name+".md")
	b, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(b), "ห้าม push") || !strings.Contains(string(b), "you cannot change them") {
		t.Fatalf("rules file %q %v", b, err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if _, err := os.Stat(filepath.Join(room, "rules", "Bad..md")); err == nil {
		t.Fatal("a bad name was copied")
	}
	if err := os.Remove(filepath.Join(src, g.Name+".md")); err != nil {
		t.Fatal(err)
	}
	run()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("rules left after its source went: %v", err)
	}
}
