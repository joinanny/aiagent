package world

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAutoApproveTableHasTheFourModes(t *testing.T) {
	want := map[string]string{
		"claude": "--permission-mode auto",
		"codex":  "--approve-for-me",
		"agy":    "--mode accept-edits",
		"gemini": "--approval-mode auto_edit",
	}
	for p, w := range want {
		if got := strings.Join(autoApproveArgs(p, true), " "); got != w {
			t.Errorf("mode for %s = %q, want %q", p, got, w)
		}
		if got := autoApproveArgs(p, false); len(got) != 0 {
			t.Errorf("mode for %s when off = %v, want none", p, got)
		}
	}
	for p, args := range autoApproveModes {
		for _, a := range args {
			if isRefusedModeArg(a) {
				t.Errorf("table entry %s has refused arg %q", p, a)
			}
		}
	}
}

func TestSpawnArgvEveryPathHasModeAndNeverARefusedFlag(t *testing.T) {
	e := newEnv(t)
	for _, on := range []bool{true, false} {
		e.col.AutoApprove = func() bool { return on }
		for _, prov := range []string{"claude", "codex", "agy"} {
			for _, model := range []string{"", "haiku", "gpt-6.1-terra"} {
				_, args := e.col.spawnArgvModel(prov, "my-app", "do the work", model)
				joined := " " + strings.Join(args, " ") + " "
				for _, bad := range refusedModeArgs {
					for _, a := range args {
						if a == bad {
							t.Fatalf("%s argv has refused %q: %v", prov, bad, args)
						}
					}
				}
				mode := strings.Join(autoApproveArgs(prov, true), " ")
				if on && !strings.Contains(joined, " "+mode+" ") {
					t.Errorf("%s argv missing %q: %v", prov, mode, args)
				}
				if !on && strings.Contains(joined, " "+mode+" ") {
					t.Errorf("%s argv has %q while off: %v", prov, mode, args)
				}
			}
		}
	}
	// model flags keep working next to the mode
	e.col.AutoApprove = func() bool { return true }
	_, args := e.col.spawnArgvModel("codex", "", "", "gpt-6.1-terra")
	if got := strings.Join(args, " "); !strings.Contains(got, "--approve-for-me") || !strings.Contains(got, "-m gpt-6.1-terra") {
		t.Fatalf("codex argv = %q", got)
	}
	_, args = e.col.spawnArgvModel("claude", "", "", "sonnet")
	if got := strings.Join(args, " "); !strings.Contains(got, "--permission-mode auto") || !strings.Contains(got, "--model sonnet") {
		t.Fatalf("claude argv = %q", got)
	}
}

func TestAutoApproveStartPolicyDefaultAdminOnlyAndOff(t *testing.T) {
	e := newEnv(t)
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("anna", "")

	if !e.svc.LoadPolicy().AutoApproveStart {
		t.Fatal("autoApproveStart must default to true")
	}
	if _, args := e.col.spawnArgv("claude", "", ""); !strings.Contains(strings.Join(args, " "), "--permission-mode auto") {
		t.Fatalf("default spawn has no mode: %v", args)
	}

	if code, _, _ := e.do(t, "POST", apiPrefix+"/policy/autoapprove", user, `{"enabled":false}`); code != 403 {
		t.Fatalf("user POST /policy/autoapprove = %d, want 403", code)
	}
	if !e.svc.LoadPolicy().AutoApproveStart {
		t.Fatal("a user changed autoApproveStart")
	}

	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/policy/autoapprove", admin, `{}`); code != 400 {
		t.Fatalf("missing enabled = %d %s, want 400", code, raw)
	}
	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/policy/autoapprove", admin, `{"enabled":false}`); code != 200 {
		t.Fatalf("admin POST /policy/autoapprove = %d %s", code, raw)
	}
	if e.svc.LoadPolicy().AutoApproveStart {
		t.Fatal("autoApproveStart still true after switching off")
	}
	for _, prov := range []string{"claude", "codex", "agy"} {
		_, args := e.col.spawnArgv(prov, "", "")
		for _, bad := range []string{"--permission-mode", "--approve-for-me", "--mode", "--approval-mode"} {
			for _, a := range args {
				if a == bad {
					t.Errorf("%s argv has %q while off: %v", prov, bad, args)
				}
			}
		}
	}

	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/policy/autoapprove", admin, `{"enabled":true}`); code != 200 {
		t.Fatalf("admin switch on = %d %s", code, raw)
	}
	if _, args := e.col.spawnArgv("agy", "", ""); !strings.Contains(strings.Join(args, " "), "--mode accept-edits") {
		t.Fatalf("agy argv after switching on: %v", args)
	}
}
