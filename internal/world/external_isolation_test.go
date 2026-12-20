package world

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A room whose duty is external sees only its own home under /home (owner,
// 2026-12-09: a drop-in added by hand on example-aiagent-host for example-room). The main
// service cannot write systemd's folder, so it asks systemd to run osuser.sh
// isolate for the room whenever its duty is set; the script reads the duty.
func TestExternalDutyAsksForTheIsolation(t *testing.T) {
	e, root, _, _, _, devID := roomAdminEnv(t)
	r := e.svc.OSUsers.Runner.(*unitRunner)
	has := func(call string) bool {
		for _, c := range r.calls {
			if c == call {
				return true
			}
		}
		return false
	}
	const iso = "systemctl start aiagent-osuser-isolate@vibe.service"
	if !has(iso) {
		t.Fatalf("a new room is not isolated by its duty: %v", r.calls)
	}
	for _, duty := range []string{DutyExternal, DutyTester} {
		r.calls = nil
		next(e)
		if code, _, body := e.do(t, "POST", apiPrefix+"/tokens/"+devID+"/duty", root, `{"duty":"`+duty+`"}`); code != 200 {
			t.Fatalf("duty %s = %d %s", duty, code, body)
		}
		if !has(iso) {
			t.Fatalf("duty %s: calls = %v", duty, r.calls)
		}
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/tokens", root, `{"name":"example-room","duty":"external"}`); code != 200 || !has("systemctl start aiagent-osuser-isolate@example-room.service") {
		t.Fatalf("new external room = %d %s, calls %v", code, body, r.calls)
	}
}

// osuser.sh isolate: an external room's two units get ProtectHome=tmpfs and
// BindPaths=/home/<room>; another duty removes the drop-in; the units are
// reloaded and restarted only when something changed.
func TestOsuserIsolateWritesTheDropIn(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	m := regexp.MustCompile(`(?s)# isolate:begin\n(.*?)# isolate:end`).FindStringSubmatch(launcherScript(t, "osuser.sh"))
	if m == nil {
		t.Fatal("no # isolate:begin ... # isolate:end block in osuser.sh")
	}
	units := t.TempDir()
	duties := filepath.Join(t.TempDir(), "room-duties.conf")
	run := func() string {
		t.Helper()
		cmd := exec.Command("bash", "-c", "set -euo pipefail\nname=example-room\nsystemctl() { echo \"systemctl $*\"; }\n"+m[1]+"\nisolate")
		cmd.Env = append(os.Environ(), "AIAGENT_UNITDIR="+units, "AIAGENT_DUTIES="+duties)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return string(out)
	}
	dropIns := []string{
		filepath.Join(units, "aiagent-user@example-room.service.d", "10-external-isolation.conf"),
		filepath.Join(units, "aiagent-user-tmux@example-room.service.d", "10-external-isolation.conf"),
	}
	writeFile(t, duties, "example-roomx=external\nexample-room=external\n")
	out := run()
	for _, p := range dropIns {
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(b), "ProtectHome=tmpfs\n") || !strings.Contains(string(b), "BindPaths=/home/example-room\n") {
			t.Fatalf("%s = %q %v", p, b, err)
		}
	}
	if !strings.Contains(out, "systemctl daemon-reload") || !strings.Contains(out, "systemctl try-restart aiagent-user-tmux@example-room.service aiagent-user@example-room.service") {
		t.Fatalf("not restarted: %q", out)
	}
	if out := run(); strings.Contains(out, "systemctl") {
		t.Fatalf("restarted with nothing changed: %q", out)
	}
	writeFile(t, duties, "example-room=tester\n")
	out = run()
	for _, p := range dropIns {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s left after the duty changed", p)
		}
	}
	if !strings.Contains(out, "systemctl try-restart") {
		t.Fatalf("not restarted after removal: %q", out)
	}
}
