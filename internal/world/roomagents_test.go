package world

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// codexInstructions is the developer_instructions value of a Codex argv,
// still TOML-quoted, or "" when the argv has none.
func codexInstructions(args []string) string {
	for i, a := range args {
		if a == "-c" && i+1 < len(args) && strings.HasPrefix(args[i+1], "developer_instructions=") {
			return strings.TrimPrefix(args[i+1], "developer_instructions=")
		}
	}
	return ""
}

// roomAgentsEnv is a room whose shared folder holds rules/ and AGENTS.md.
func roomAgentsEnv(t *testing.T, agents string) (*env, string) {
	t.Helper()
	e, _ := roomSpawnEnv(t)
	room := t.TempDir()
	e.col.RoomRulesDir = filepath.Join(room, "rules")
	if err := os.MkdirAll(e.col.RoomRulesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if agents != "" {
		writeFile(t, filepath.Join(room, "AGENTS.md"), agents)
	}
	return e, room
}

// A room's Codex session is told about the shared skills and the base rules
// (ROOM/AGENTS.md) whether or not the admin gave the room rules; the room's
// rules, when there are some, come first.
func TestRoomCodexGetsTheSkillsIndexAndBaseRules(t *testing.T) {
	const agents = "# Skills\n\n- `/r/skills/lean-work/SKILL.md`: spend few tokens\n\nbase rule"
	e, _ := roomAgentsEnv(t, agents)
	_, args := e.col.spawnArgv("codex", "", "")
	if got, want := codexInstructions(args), tomlString(agents); got != want {
		t.Fatalf("without rules: %q, want %q", got, want)
	}
	writeFile(t, filepath.Join(e.col.RoomRulesDir, "vibe.md"), "no push\n")
	_, args = e.col.spawnArgv("codex", "", "")
	if got, want := codexInstructions(args), tomlString("no push\n\n"+agents); got != want {
		t.Fatalf("with rules: %q, want %q", got, want)
	}
	// the main service (not a room) adds nothing: root's Codex has its own AGENTS.md
	e.col.IsUserRoom = false
	if _, args = e.col.spawnArgv("codex", "", ""); codexInstructions(args) != "" {
		t.Fatalf("outside a room: %v", args)
	}
}

// developer_instructions travels in argv, so it is capped: the rules are
// never cut, the shared text is cut at its end (the skills index is at its
// start) and the agent is told where the whole file is.
func TestRoomCodexInstructionsAreCapped(t *testing.T) {
	index := "# Skills\n\n- `/r/skills/lean-work/SKILL.md`: spend few tokens\n\n"
	e, room := roomAgentsEnv(t, index+strings.Repeat("ก", 20000)+"TAIL")
	rules := strings.Repeat("r", 3000)
	writeFile(t, filepath.Join(e.col.RoomRulesDir, "vibe.md"), rules)
	text := e.col.roomInstructions()
	if len(text) > maxRoomInstructions {
		t.Fatalf("%d bytes, over the cap of %d", len(text), maxRoomInstructions)
	}
	if !strings.HasPrefix(text, rules+"\n\n"+index) {
		t.Fatalf("rules and index not kept at the start: %.200q", text)
	}
	if strings.Contains(text, "TAIL") || !strings.Contains(text, filepath.Join(room, "AGENTS.md")) || !strings.Contains(text, "ก\n\n(") {
		t.Fatalf("not cut at the end with a pointer to the file: %.200q", text[len(text)-200:])
	}
	// rules that fill the cap alone are still whole, with only the pointer
	big := strings.Repeat("R", maxRoomInstructions)
	writeFile(t, filepath.Join(e.col.RoomRulesDir, "vibe.md"), big)
	text = e.col.roomInstructions()
	if !strings.HasPrefix(text, big) || strings.Contains(text, "# Skills") || !strings.Contains(text, filepath.Join(room, "AGENTS.md")) {
		t.Fatalf("oversized rules: %d bytes, tail %q", len(text), text[len(big):])
	}
}

// room-share.py writes ROOM/AGENTS.md for every room's Codex and Antigravity:
// the skills index (path and description only) before the base rules, world
// readable; and for a room with rules ROOM/gemini/<room>.md, the rules above
// that same text, 0640, removed with the rules. The rules file itself does
// not change when only the skills do (a change of it restarts the room).
func TestRoomShareWritesTheSkillsIndexForCodexAndAgy(t *testing.T) {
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
	room, src, skills, empty := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	base := filepath.Join(empty, "base.md")
	writeFile(t, base, "BASE RULE: ask before a push\n")
	writeFile(t, filepath.Join(skills, "lean-work", "SKILL.md"), "---\nname: lean-work\ndescription: How to spend few tokens.\n---\n\n# Lean work\n\nBODY OF THE SKILL\n")
	conf := filepath.Join(t.TempDir(), "share.conf")
	writeFile(t, conf, "BASE="+base+"\nSKILLS="+skills+"\nWORK="+empty+"\nDUTIES="+filepath.Join(empty, "none")+"\nROOMRULES="+src+"\n")
	script, _ := filepath.Abs(filepath.Join("..", "..", "packaging", "room-share.py"))
	run := func() {
		t.Helper()
		cmd := exec.Command(py, "-I", script)
		cmd.Env = append(os.Environ(), "AIAGENT_ROOM_DIR="+room, "AIAGENT_SHARE_CONF="+conf, "HOME="+empty)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	run()
	agentsPath := filepath.Join(room, "AGENTS.md")
	agents := read(agentsPath)
	line := "- `" + room + "/skills/lean-work/SKILL.md`: How to spend few tokens."
	i, j := strings.Index(agents, line), strings.Index(agents, "BASE RULE: ask before a push")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("AGENTS.md wants the index line, then the base rules: %q", agents)
	}
	if strings.Contains(agents, "BODY OF THE SKILL") || strings.Contains(agents, "no network") {
		t.Fatalf("AGENTS.md holds more than the index and the base rules: %q", agents)
	}
	if fi, _ := os.Stat(agentsPath); fi.Mode().Perm() != 0o644 {
		t.Fatalf("AGENTS.md mode %v", fi.Mode())
	}
	combined := filepath.Join(room, "gemini", g.Name+".md")
	if _, err := os.Stat(combined); !os.IsNotExist(err) {
		t.Fatalf("a room without rules got its own file: %v", err)
	}

	writeFile(t, filepath.Join(src, g.Name+".md"), "ห้าม push\n")
	run()
	rulesPath := filepath.Join(room, "rules", g.Name+".md")
	rules := read(rulesPath)
	if got := read(combined); got != rules+"\n"+agents {
		t.Fatalf("gemini file is not the rules above AGENTS.md: %q", got)
	}
	if fi, _ := os.Stat(combined); fi.Mode().Perm() != 0o640 {
		t.Fatalf("gemini file mode %v", fi.Mode())
	}
	if strings.Contains(rules, "lean-work") {
		t.Fatalf("the rules file names the skills: %q", rules)
	}

	// a new skill reaches AGENTS.md and the gemini file, not the rules file
	writeFile(t, filepath.Join(skills, "tdd", "SKILL.md"), "---\nname: tdd\ndescription: Tests first.\n---\n")
	run()
	if got := read(rulesPath); got != rules {
		t.Fatalf("the rules file changed with the skills: %q", got)
	}
	if !strings.Contains(read(agentsPath), "/skills/tdd/SKILL.md`: Tests first.") || !strings.Contains(read(combined), "/skills/tdd/SKILL.md`: Tests first.") {
		t.Fatal("the new skill is not in the index")
	}

	if err := os.Remove(filepath.Join(src, g.Name+".md")); err != nil {
		t.Fatal(err)
	}
	run()
	if _, err := os.Stat(combined); !os.IsNotExist(err) {
		t.Fatalf("gemini file left after the rules went: %v", err)
	}
}

// The room's loop writes Antigravity's GEMINI.md: the shared AGENTS.md in a
// room without rules, the room's own file (rules above that text) in a room
// with rules, and after either the user's own notes, which stay in effect
// (owner, 2026-12-09: v1.29.2 moved them aside and linked over them). The
// user's file is theirs again when nothing is shared. Claude's arguments are
// the rules file only, as before.
func agyLoop(t *testing.T) (run func() string, home, rules, agents, combined string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	m := regexp.MustCompile(`(?s)# roomrules:begin\n(.*?)# roomrules:end`).FindStringSubmatch(launcherScript(t, "agent-loop.sh"))
	if m == nil {
		t.Fatal("no # roomrules:begin ... # roomrules:end block in agent-loop.sh")
	}
	home = t.TempDir()
	dir := t.TempDir()
	rules, agents, combined = filepath.Join(dir, "rules.md"), filepath.Join(dir, "AGENTS.md"), filepath.Join(dir, "gemini.md")
	run = func() string {
		t.Helper()
		cmd := exec.Command("bash", "-c", m[1]+"\nroom_rules; echo \"${rules[*]}\"")
		cmd.Env = append(os.Environ(), "HOME="+home, "AIAGENT_ROOM_RULES="+rules, "AIAGENT_ROOM_AGENTS="+agents, "AIAGENT_ROOM_GEMINI="+combined)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	return run, home, rules, agents, combined
}

// inOrder reports whether parts appear in text one after the other.
func inOrder(text string, parts ...string) bool {
	for _, p := range parts {
		i := strings.Index(text, p)
		if i < 0 {
			return false
		}
		text = text[i+len(p):]
	}
	return true
}

func TestRoomLoopWritesAgyTheSharedTextAndTheUsersNotes(t *testing.T) {
	run, home, rules, agents, combined := agyLoop(t)
	g := filepath.Join(home, ".gemini", "GEMINI.md")
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	writeFile(t, g, "my own")
	// nothing shared yet: the user's file is left alone
	if out := run(); out != "" || read(g) != "my own" {
		t.Fatalf("nothing shared: argv %q GEMINI.md %q", out, read(g))
	}
	writeFile(t, agents, "index")
	if out := run(); out != "" || !inOrder(read(g), "index", "my own") {
		t.Fatalf("no rules: argv %q GEMINI.md %q", out, read(g))
	}
	if fi, err := os.Lstat(g); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("GEMINI.md is not a plain file: %v", err)
	}
	if read(g+".user") != "my own" {
		t.Fatalf("user's notes not kept as GEMINI.md.user: %q", read(g+".user"))
	}
	writeFile(t, rules, "no push")
	writeFile(t, combined, "no push\nindex")
	if out := run(); !strings.HasPrefix(out, "--append-system-prompt-file "+rules+" ") || !inOrder(read(g), "no push\nindex", "my own") {
		t.Fatalf("rules: argv %q GEMINI.md %q", out, read(g))
	}
	// the user edits their notes, or the admin's text changes: written again
	writeFile(t, g+".user", "my new notes")
	writeFile(t, combined, "no merge\nindex")
	run()
	if got := read(g); !inOrder(got, "no merge\nindex", "my new notes") || strings.Contains(got, "my own") || strings.Contains(got, "no push") {
		t.Fatalf("after a change: %q", got)
	}
	// a file the user wrote over the generated one is notes too, added to theirs
	writeFile(t, g, "written over")
	run()
	if got := read(g); !inOrder(got, "no merge\nindex", "my new notes", "written over") {
		t.Fatalf("a file written over the generated one was lost: %q", got)
	}
	// rules gone: back to the shared text
	for _, p := range []string{rules, combined} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if got := read(g); !inOrder(got, "index", "my new notes") || strings.Contains(got, "no merge") {
		t.Fatalf("rules gone: %q", got)
	}
	if err := os.Remove(agents); err != nil {
		t.Fatal(err)
	}
	run()
	if got := read(g); !inOrder(got, "my new notes", "written over") || strings.Contains(got, "index") {
		t.Fatalf("nothing shared any more: the user's file is not theirs again: %q", got)
	}
	if _, err := os.Lstat(g + ".user"); !os.IsNotExist(err) {
		t.Fatalf("GEMINI.md.user left behind: %v", err)
	}
	// and with no notes of the user's, nothing is left when the sharing ends
	if err := os.Remove(g); err != nil {
		t.Fatal(err)
	}
	writeFile(t, agents, "index")
	run()
	if got := read(g); !strings.Contains(got, "index") {
		t.Fatalf("no notes: %q", got)
	}
	if err := os.Remove(agents); err != nil {
		t.Fatal(err)
	}
	run()
	if _, err := os.Lstat(g); !os.IsNotExist(err) {
		t.Fatalf("generated GEMINI.md left with nothing shared: %v", err)
	}
}

// A room as v1.29.2 left it: GEMINI.md a link to root's text and the user's
// notes in GEMINI.md.user, out of effect. The next start puts them back.
func TestRoomLoopBringsBackNotesThatV1292MovedAside(t *testing.T) {
	run, home, _, agents, _ := agyLoop(t)
	g := filepath.Join(home, ".gemini", "GEMINI.md")
	writeFile(t, agents, "index")
	writeFile(t, g+".user", "my own")
	if err := os.Symlink(agents, g); err != nil {
		t.Fatal(err)
	}
	run()
	fi, err := os.Lstat(g)
	if err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("GEMINI.md is still not a plain file: %v", err)
	}
	b, _ := os.ReadFile(g)
	if !inOrder(string(b), "index", "my own") {
		t.Fatalf("the user's notes are not back in effect: %q", b)
	}
	if b, _ := os.ReadFile(agents); string(b) != "index" {
		t.Fatalf("root's text was written through the old link: %q", b)
	}
}

// While the session runs, a new skill or an edit of the user's notes reaches
// GEMINI.md without a restart (the link did that by itself for root's text).
func TestRoomLoopKeepsAgysFileCurrentWhileItRuns(t *testing.T) {
	_, home, rules, agents, combined := agyLoop(t)
	m := regexp.MustCompile(`(?s)# roomrules:begin\n(.*?)# roomrules:end`).FindStringSubmatch(launcherScript(t, "agent-loop.sh"))
	g := filepath.Join(home, ".gemini", "GEMINI.md")
	writeFile(t, agents, "index")
	cmd := exec.Command("bash", "-c", m[1]+"\nroom_rules; watch_gemini")
	cmd.Env = append(os.Environ(), "HOME="+home, "AIAGENT_ROOM_RULES="+rules, "AIAGENT_ROOM_AGENTS="+agents, "AIAGENT_ROOM_GEMINI="+combined, "AIAGENT_GEMINI_POLL=0.1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	wait := func(parts ...string) {
		t.Helper()
		var b []byte
		for i := 0; i < 100; i++ {
			if b, _ = os.ReadFile(g); inOrder(string(b), parts...) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("GEMINI.md never held %q: %q", parts, b)
	}
	wait("index")
	writeFile(t, agents, "index\nnew-skill")
	wait("new-skill")
	writeFile(t, g+".user", "my notes")
	wait("new-skill", "my notes")
}
