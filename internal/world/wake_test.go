package world

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A finished Claude Code session of this machine: its transcript is on disk
// (with the folder it ran in), and the daemon does not list it. Nothing runs
// behind it, so a message has to wake it first.
const wakeSession = "cccc3333-0000-4000-8000-000000000000"

// wakeEnv is that session. The fake daemon lists it as an idle job as soon as
// `claude --bg --resume` starts it, which is what the real CLI does.
func wakeEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", wakeSession+".jsonl"),
		`{"type":"user","cwd":"/root","timestamp":"2026-11-04T03:00:00Z","message":{"role":"user","content":"ทำต่อ"}}`+"\n")
	e.runner.onWake = func(f *fakeRunner) {
		f.agentsJSON = `[{"id":"cccc3333","sessionId":"` + wakeSession + `","name":"exampleApp","kind":"background","state":"idle"}]`
	}
	return e
}

// wakeRuns lists the `claude --bg --resume` starts, by session id.
func wakeRuns(e *env) []string {
	var got []string
	for _, r := range claudeRuns(e) {
		if strings.HasPrefix(r, "--bg --resume ") {
			got = append(got, r)
		}
	}
	return got
}

// A message to a finished session wakes it, waits until it is reachable, and
// then delivers the text through the normal relay. The reply says it woke.
func TestAMessageToAFinishedSessionWakesItAndIsDelivered(t *testing.T) {
	e := wakeEnv(t)
	admin, _ := e.store.Enable("test")

	code, m, raw := e.do(t, "POST", apiPrefix+"/sessions/"+wakeSession+"/message", admin, `{"message":"ทำต่อ"}`)
	if code != 200 {
		t.Fatalf("message to a finished session: %d %s", code, raw)
	}
	d := m["details"].(map[string]any)
	if d["woken"] != true {
		t.Fatalf("woken = %v, want true; reply %s", d["woken"], raw)
	}
	if via, _ := d["via"].(string); !strings.HasPrefix(via, "relay ") {
		t.Fatalf("via = %v, want the relay", d["via"])
	}
	if runs := wakeRuns(e); len(runs) != 1 || runs[0] != "--bg --resume "+wakeSession {
		t.Fatalf("wake runs = %q, want exactly one resume of the session", runs)
	}
	if timesTyped(e, "ทำต่อ") != 1 {
		t.Fatal("the message was not typed exactly once into the woken session")
	}
	audit, _ := os.ReadFile(e.auditFP)
	if !strings.Contains(string(audit), "aiagent.sessionWake") {
		t.Fatalf("the wake is not audited: %s", audit)
	}
	if strings.Contains(string(audit), "ทำต่อ") {
		t.Fatal("the audit log holds the message text")
	}
}

// A session that is already running is never woken, and the reply says so.
func TestAMessageToALiveSessionDoesNotWake(t *testing.T) {
	e := outboxEnv(t)
	admin, _ := e.store.Enable("test")

	code, m, raw := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/message", admin, `{"message":"ทำต่อ"}`)
	if code != 200 {
		t.Fatalf("message to a live session: %d %s", code, raw)
	}
	if woken := m["details"].(map[string]any)["woken"]; woken == true {
		t.Fatalf("a live session was reported woken: %s", raw)
	}
	if runs := wakeRuns(e); len(runs) != 0 {
		t.Fatalf("a live session was resumed: %q", runs)
	}
}

// A protected session is never woken, for a user (refused by the route) nor
// for the admin (refused by the wake itself).
func TestAProtectedFinishedSessionIsNeverWoken(t *testing.T) {
	e := wakeEnv(t)
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("a", "")
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+wakeSession+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions/"+wakeSession+"/message", user, `{"message":"ทำต่อ"}`); code != 403 {
		t.Fatalf("user message to a protected session = %d, want 403", code)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions/"+wakeSession+"/message", admin, `{"message":"ทำต่อ"}`); code == 200 {
		t.Fatal("admin woke a protected session")
	}
	if runs := wakeRuns(e); len(runs) != 0 {
		t.Fatalf("a protected session was resumed: %q", runs)
	}
	if timesTyped(e, "ทำต่อ") != 0 {
		t.Fatal("a protected session was typed into")
	}
}

// When the daemon never lists the woken session, the message is refused with
// a clear timeout and is not typed into anything.
func TestAWakeThatNeverBecomesReachableTimesOut(t *testing.T) {
	e := wakeEnv(t)
	e.runner.onWake = nil
	admin, _ := e.store.Enable("test")

	code, m, raw := e.do(t, "POST", apiPrefix+"/sessions/"+wakeSession+"/message", admin, `{"message":"ทำต่อ"}`)
	if code != statusShown || m["code"] != "AIAGENT_WAKE_TIMEOUT" {
		t.Fatalf("timeout = %d %s, want %d AIAGENT_WAKE_TIMEOUT", code, raw, statusShown)
	}
	if timesTyped(e, "ทำต่อ") != 0 {
		t.Fatal("the message was typed although the session never woke")
	}
}

// Two messages at once for one finished session resume it once; the second
// waits for the first and then finds the session already reachable.
func TestConcurrentWakesResumeOnce(t *testing.T) {
	e := wakeEnv(t)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = e.col.WakeSession(context.Background(), wakeSession)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("wake %d: %v", i, err)
		}
	}
	if runs := wakeRuns(e); len(runs) != 1 {
		t.Fatalf("two wakes at once resumed %d times, want 1: %q", len(runs), runs)
	}
}

// Wakes are limited per caller: three in a minute, then 429 with a Thai message.
func TestWakesAreLimitedPerCaller(t *testing.T) {
	e := wakeEnv(t)
	e.runner.onWake = nil
	admin, _ := e.store.Enable("test")

	for i := 0; i < 3; i++ {
		e.svc.lastWrite = time.Time{} // the one-write-a-second limit is not under test
		if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/"+wakeSession+"/message", admin, `{"message":"ทำต่อ"}`); code != statusShown {
			t.Fatalf("wake %d = %d %s, want %d (timeout)", i+1, code, raw, statusShown)
		}
	}
	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/sessions/"+wakeSession+"/message", admin, `{"message":"ทำต่อ"}`)
	if code != 429 || m["code"] != "AIAGENT_SLOW_DOWN" {
		t.Fatalf("fourth wake = %d %s, want 429 AIAGENT_SLOW_DOWN", code, raw)
	}
	if runs := wakeRuns(e); len(runs) != 3 {
		t.Fatalf("the limited wake still ran: %d resumes", len(runs))
	}
}

// The limit is counted per identity and per minute.
func TestAllowWakeCountsPerIdentityAndMinute(t *testing.T) {
	s := &Service{}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	admin, user := Identity{Role: RoleAdmin}, Identity{Role: RoleUser, Name: "a"}
	for i := 0; i < 3; i++ {
		if !s.allowWake(admin, now) {
			t.Fatalf("wake %d refused inside the limit", i+1)
		}
	}
	if s.allowWake(admin, now.Add(59*time.Second)) {
		t.Fatal("a fourth wake in the same minute was allowed")
	}
	if !s.allowWake(user, now) {
		t.Fatal("one caller's wakes slowed another caller")
	}
	if !s.allowWake(admin, now.Add(61*time.Second)) {
		t.Fatal("the limit did not reset after a minute")
	}
}

// Only a finished Claude Code session of this machine may be woken.
func TestOnlyAFinishedClaudeCodeSessionOfThisMachineIsWakeable(t *testing.T) {
	e := newEnv(t)
	const id = "eeee5555-0000-4000-8000-000000000000"
	ok := Session{SessionID: id, RuntimeType: "claudeCode", Cwd: "/root", home: e.home}
	cases := []struct {
		name string
		edit func(s *Session)
		want bool
	}{
		{"finished claude code", func(s *Session) {}, true},
		{"running", func(s *Session) { s.Live = true }, false},
		{"codex", func(s *Session) { s.RuntimeType = "codexCli" }, false},
		{"agy", func(s *Session) { s.RuntimeType = "agy" }, false},
		{"read only teammate", func(s *Session) { s.ReadOnly = true }, false},
		{"another machine", func(s *Session) { s.home = "/elsewhere" }, false},
		{"no folder", func(s *Session) { s.Cwd = "" }, false},
		{"not a session id", func(s *Session) { s.SessionID = "../etc" }, false},
	}
	for _, tc := range cases {
		s := ok
		tc.edit(&s)
		if got := e.col.wakeable(&s); got != tc.want {
			t.Errorf("%s: wakeable = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The snapshot marks only the sessions a message can wake.
func TestResumableIsReportedOnlyForWakeableSessions(t *testing.T) {
	e := wakeEnv(t)
	admin, _ := e.store.Enable("test")
	const protectedID = "dddd4444-0000-4000-8000-000000000000"
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", protectedID+".jsonl"),
		`{"type":"user","cwd":"/root","timestamp":"2026-11-04T03:00:00Z","message":{"role":"user","content":"x"}}`+"\n")
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+protectedID+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	code, m, raw := e.do(t, "GET", apiPrefix+"/snapshot", admin, "")
	if code != 200 {
		t.Fatalf("snapshot: %d %s", code, raw)
	}
	seen := map[string]any{}
	for _, s := range m["details"].(map[string]any)["sessions"].([]any) {
		sm := s.(map[string]any)
		seen[sm["sessionId"].(string)] = sm["resumable"]
	}
	if seen[wakeSession] != true {
		t.Fatalf("finished session resumable = %v, want true; %s", seen[wakeSession], raw)
	}
	if v := seen[protectedID]; v != nil {
		t.Fatalf("a protected session is marked resumable: %v", v)
	}
}
