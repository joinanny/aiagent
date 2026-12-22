package world

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCLIOlderComparesVersionsNumerically(t *testing.T) {
	for _, tc := range []struct {
		running, installed string
		want               bool
	}{
		{"2.1.352", "2.1.354", true},
		{"2.1.99", "2.1.100", true},
		{"2.9.0", "2.10.0", true},
		{"2.1.354", "2.1.354", false},
		{"2.1.355", "2.1.354", false}, // a downgrade offers nothing
		{"", "2.1.354", false},
		{"2.1.352", "", false},
		{"claude", "2.1.354", false},
	} {
		if got := cliOlder(tc.running, tc.installed); got != tc.want {
			t.Errorf("cliOlder(%q, %q) = %v, want %v", tc.running, tc.installed, got, tc.want)
		}
	}
}

// restartEnv is one live idle background session still running 2.1.352 while
// the installed claude is 2.1.354.
func restartEnv(t *testing.T, status, running string) (*env, string) {
	t.Helper()
	e := newEnv(t)
	tok, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	real := filepath.Join(bin, "versions", "2.1.354")
	writeFile(t, real, "")
	if err := os.Symlink(real, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(bin) // ClaudePath is "claude", the name the fake runner answers to
	fakeProcPPID(t, e.proc, "5001", "51", "1")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
		`{"pid":5001,"sessionId":"`+outboxSession+`","cwd":"/root","procStart":"51","kind":"bg","status":"`+status+`","version":"`+running+`"}`)
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", outboxSession+".jsonl"),
		`{"type":"user","timestamp":"2026-11-04T10:00:00Z","message":{"role":"user","content":"ทำต่อ"}}`+"\n"+
			`{"type":"assistant","timestamp":"2026-11-04T10:00:05Z","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"ok"}]}}`+"\n")
	// the old process goes away while the service waits for it
	e.col.Sleep = func(time.Duration) {
		if slices.ContainsFunc(claudeRuns(e), func(r string) bool { return strings.HasPrefix(r, "stop ") }) {
			_ = os.RemoveAll(filepath.Join(e.proc, "5001"))
		}
	}
	return e, tok
}

func restartSession(t *testing.T, e *env) Session {
	t.Helper()
	for _, s := range e.col.Snapshot(t.Context()).Sessions {
		if s.SessionID == outboxSession {
			return s
		}
	}
	t.Fatal("session not listed")
	return Session{}
}

func TestSnapshotFlagsASessionOnAnOlderClaude(t *testing.T) {
	e, _ := restartEnv(t, "idle", "2.1.352")
	s := restartSession(t, e)
	if s.CLIVersion != "2.1.352" || s.CLIInstalled != "2.1.354" || !s.CLIOutdated || s.CLIRestart != "ready" {
		t.Fatalf("got version=%q installed=%q outdated=%v restart=%q", s.CLIVersion, s.CLIInstalled, s.CLIOutdated, s.CLIRestart)
	}
}

func TestSnapshotSaysBusyWhileTheOlderSessionWorks(t *testing.T) {
	e, _ := restartEnv(t, "busy", "2.1.352")
	if s := restartSession(t, e); !s.CLIOutdated || s.CLIRestart != "busy" {
		t.Fatalf("got outdated=%v restart=%q", s.CLIOutdated, s.CLIRestart)
	}
}

func TestSnapshotGivesNoHintWithoutBothVersions(t *testing.T) {
	for name, running := range map[string]string{"current": "2.1.354", "unknown running": ""} {
		e, _ := restartEnv(t, "idle", running)
		if s := restartSession(t, e); s.CLIOutdated || s.CLIInstalled != "" || s.CLIRestart != "" {
			t.Errorf("%s: got %q %v %q", name, s.CLIInstalled, s.CLIOutdated, s.CLIRestart)
		}
	}
	e, _ := restartEnv(t, "idle", "2.1.352")
	e.col.ClaudePath = "nowhere/claude" // installed version unknown
	if s := restartSession(t, e); s.CLIOutdated || s.CLIRestart != "" {
		t.Errorf("unknown installed: got %v %q", s.CLIOutdated, s.CLIRestart)
	}
}

func TestRestartStopsThenResumesTheSession(t *testing.T) {
	e, tok := restartEnv(t, "idle", "2.1.352")
	code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/restart", tok, "")
	if code != 200 {
		t.Fatalf("restart: %d %v", code, m)
	}
	want := []string{"stop aaaa1111", "--bg --resume " + outboxSession}
	if got := claudeRuns(e); !slices.Equal(got, want) {
		t.Fatalf("claude runs = %q, want %q", got, want)
	}
}

func TestRestartRefusesAWorkingSession(t *testing.T) {
	e, tok := restartEnv(t, "busy", "2.1.352")
	code, m, body := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/restart", tok, "")
	if code != 409 || !strings.Contains(body, "รอให้ทำงานเสร็จก่อน") {
		t.Fatalf("restart while working: %d %v", code, m)
	}
	if got := claudeRuns(e); len(got) != 0 {
		t.Fatalf("a working session was touched: %q", got)
	}
}

func TestRestartDoesNotResumeWhileTheOldProcessLives(t *testing.T) {
	e, tok := restartEnv(t, "idle", "2.1.352")
	e.col.Sleep = func(time.Duration) {}
	code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/restart", tok, "")
	if code == 200 {
		t.Fatalf("reported success: %v", m)
	}
	if got := claudeRuns(e); !slices.Equal(got, []string{"stop aaaa1111"}) {
		t.Fatalf("claude runs = %q", got)
	}
}

// Resume is the admin's, so restart is too.
func TestRestartIsNotForAUserToken(t *testing.T) {
	e, _ := restartEnv(t, "idle", "2.1.352")
	_, user, err := e.store.AddUser("u", "")
	if err != nil {
		t.Fatal(err)
	}
	code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/restart", user, "")
	if code != 403 {
		t.Fatalf("user restart: %d %v", code, m)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/restart", "", ""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if got := claudeRuns(e); len(got) != 0 {
		t.Fatalf("claude ran: %q", got)
	}
}
