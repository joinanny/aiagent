package world

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const handleC = "aph_CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"

// A user's new rule-change request is pushed to the admins (the root admin
// and admin-duty accounts), normal tier, opening the requests page; never to
// the user. It is pushed once, and a decided request is not pushed again.
func TestRuleRequestIsPushedToAdminsOnly(t *testing.T) {
	e, root, boss, vibe, _, _ := roomAdminEnv(t)
	rulesRooms(t, e)
	relay := newFakeRelay(t)
	e.svc.PushRelay = relay.srv.URL
	for h, tok := range map[string]string{handleA: root, handleB: boss, handleC: vibe} {
		if err := e.svc.addPushDevice(h, tok); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	e.svc.PushTick(ctx) // first seen: nothing waiting is pushed
	relay.take()

	next(e)
	code, m, body := e.do(t, "POST", apiPrefix+"/rules/requests", vibe, `{"message":"ขอใช้ codex ด้วย"}`)
	if code != 200 {
		t.Fatalf("request = %d %s", code, body)
	}
	rid := m["details"].(map[string]any)["request"].(map[string]any)["id"].(string)
	e.svc.PushTick(ctx)
	got := relay.take()
	byHandle := map[string]map[string]string{}
	for _, p := range got {
		byHandle[p["handle"]] = p
	}
	if len(got) != 2 || byHandle[handleC] != nil {
		t.Fatalf("pushed %v", got)
	}
	for _, h := range []string{handleA, handleB} {
		p := byHandle[h]
		if p["kind"] != "rules" || p["ref"] != rid || p["name"] != "vibe" || p["level"] != PushNormal || p["page"] != "rules" || p["text"] != "ขอใช้ codex ด้วย" {
			t.Fatalf("%s got %v", h, p)
		}
	}
	e.svc.pushTickAt(ctx, time.Now().Add(pushCoalesce))
	if got := relay.take(); len(got) != 0 {
		t.Fatalf("pushed twice: %v", got)
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/rules/requests/"+rid+"/reject", root, `{"note":"no"}`); code != 200 {
		t.Fatalf("reject = %d %s", code, body)
	}
	e.svc.pushTickAt(ctx, time.Now().Add(2*pushCoalesce))
	if got := relay.take(); len(got) != 0 {
		t.Fatalf("a decided request pushed: %v", got)
	}
}

// Rules are for role user only: an admin-duty account with rules set on its
// token is not held to them, and its room is not told a limit.
func TestAdminDutyIsNotHeldToRules(t *testing.T) {
	e, root, boss, _, bossID, _ := roomAdminEnv(t)
	log := rulesRooms(t, e)
	if code, b := setRules(t, e, root, bossID, `{"allowNewSessions":false,"workspaces":["web"],"providers":["codex"],"models":["gpt-5"],"maxSessions":1}`); code != 200 {
		t.Fatalf("set rules = %d %s", code, b)
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/sessions", boss, `{"workspace":"api","provider":"claude","model":"claude-opus-5"}`); code != 200 {
		t.Fatalf("admin-duty held to rules: %d %s", code, body)
	}
	if h := log.of("boss"); len(h) != 1 || h[0].Get(maxSessionsHeader) != "" {
		t.Fatalf("boss room got %v", h)
	}
}

// Changing a room's rules (set, or approve with rules) says the room's main
// session restarts; the same rules again change nothing and do not.
func TestChangingRulesRestartsTheRoom(t *testing.T) {
	e, root, boss, vibe, _, vibeID := roomAdminEnv(t)
	rulesRooms(t, e)
	restart := func(tok, path, body string) any {
		t.Helper()
		next(e)
		code, m, b := e.do(t, "POST", apiPrefix+path, tok, body)
		if code != 200 {
			t.Fatalf("%s = %d %s", path, code, b)
		}
		return m["details"].(map[string]any)["roomRestart"]
	}
	if got := restart(root, "/tokens/"+vibeID+"/rules", `{"allowNewSessions":true,"text":"ห้าม push"}`); got != true {
		t.Fatalf("set: roomRestart %v", got)
	}
	if got := restart(root, "/tokens/"+vibeID+"/rules", `{"allowNewSessions":true,"text":"ห้าม push"}`); got != false {
		t.Fatalf("same rules: roomRestart %v", got)
	}
	next(e)
	_, m, _ := e.do(t, "POST", apiPrefix+"/rules/requests", vibe, `{"message":"ขอ push"}`)
	rid := m["details"].(map[string]any)["request"].(map[string]any)["id"].(string)
	if got := restart(boss, "/rules/requests/"+rid+"/approve", `{"rules":{"allowNewSessions":true}}`); got != true {
		t.Fatalf("approve with rules: roomRestart %v", got)
	}
	next(e)
	_, m, _ = e.do(t, "POST", apiPrefix+"/rules/requests", vibe, `{"message":"อีกเรื่อง"}`)
	rid = m["details"].(map[string]any)["request"].(map[string]any)["id"].(string)
	if got := restart(boss, "/rules/requests/"+rid+"/approve", `{"note":"ok"}`); got != nil && got != false {
		t.Fatalf("approve without rules: roomRestart %v", got)
	}
}

// The room's main session (agent-loop.sh) is restarted when its rules file
// changes or goes, not when it is written again unchanged.
func TestRoomLoopRestartsWhenItsRulesChange(t *testing.T) {
	for _, tool := range []string{"bash", "pkill", "sleep", "cksum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	m := regexp.MustCompile(`(?s)# roomrules:begin\n(.*?)# roomrules:end`).FindStringSubmatch(launcherScript(t, "agent-loop.sh"))
	if m == nil {
		t.Fatal("no roomrules block")
	}
	home, bin := t.TempDir(), t.TempDir()
	sleepBin, _ := exec.LookPath("sleep")
	if err := os.Symlink(sleepBin, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	rules := filepath.Join(t.TempDir(), "vibe.md")
	script := "set -u\n" + m[1] + `
for i in 1 2 3; do
	start=$(rules_state)
	watch_rules "$start" $$ &
	w=$!
	"$BIN/claude" 20 && echo "ran-out" || echo "restarted"
	kill $w 2>/dev/null
	wait $w 2>/dev/null
done
`
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+home, "BIN="+bin, "AIAGENT_ROOM_RULES="+rules, "AIAGENT_LOGIN_POLL=0.2")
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
	writeFile(t, rules, "ห้าม push\n") // rules set
	waitFor(1)
	time.Sleep(500 * time.Millisecond)
	writeFile(t, rules, "ห้าม push\n") // written again, unchanged
	time.Sleep(700 * time.Millisecond)
	if n := strings.Count(out.String(), "restarted"); n != 1 {
		t.Fatalf("unchanged rules restarted it: %q", out.String())
	}
	writeFile(t, rules, "ห้าม push และห้าม deploy\n") // changed
	waitFor(2)
	time.Sleep(500 * time.Millisecond)
	if err := os.Remove(rules); err != nil { // back to no rules
		t.Fatal(err)
	}
	waitFor(3)
	_ = cmd.Wait()
	if got := out.String(); strings.Count(got, "restarted") != 3 || strings.Contains(got, "ran-out") {
		t.Fatalf("loop output: %q", got)
	}
}
