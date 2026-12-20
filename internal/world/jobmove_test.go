package world

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A background job keeps its short id and its first session id when its
// conversation moves on (a resume): Claude Code then writes a new transcript
// and records it as resumeSessionId in ~/.claude/jobs/<job>/state.json. While
// the job has no process (the daemon retired it after an idle spell), `claude
// agents --json` still reports the FIRST session id, whose transcript stopped
// days ago. Seen on example-aiagent-host-2, 2026-12-03: job 3ef9360e, first session
// 3ef9360e-… (transcript last written 26 Nov), resumed on 28 Nov into
// 13c52b46-….
const (
	movedJob   = "3ef9360e"
	movedFirst = "3ef9360e-e900-4b56-a4a6-a041ecf2cc97"
	movedNow   = "13c52b46-8701-43f2-9eeb-01d89932b63d"
)

func movedJobEnv(t *testing.T, oldTouchedToday bool) *env {
	t.Helper()
	e := newEnv(t)
	e.now = time.Date(2026, 12, 3, 13, 10, 0, 0, time.UTC)
	proj := filepath.Join(e.home, ".claude", "projects", "-home-example-assistant")
	oldPath := filepath.Join(proj, movedFirst+".jsonl")
	writeFile(t, oldPath,
		`{"type":"ai-title","aiTitle":"old title"}`+"\n"+
			`{"type":"user","timestamp":"2026-11-26T09:19:00Z","cwd":"/home/example-assistant","entrypoint":"cli","message":{"role":"user","content":"old"}}`+"\n"+
			`{"type":"assistant","timestamp":"2026-11-26T09:19:30Z","cwd":"/home/example-assistant","entrypoint":"cli","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"old reply"}]}}`+"\n")
	oldAt := time.Date(2026, 11, 26, 9, 19, 38, 0, time.UTC)
	if oldTouchedToday {
		oldAt = e.now.Add(-time.Hour)
	}
	if err := os.Chtimes(oldPath, oldAt, oldAt); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(proj, movedNow+".jsonl")
	writeFile(t, newPath,
		`{"type":"ai-title","aiTitle":"current work"}`+"\n"+
			`{"type":"user","timestamp":"2026-12-03T12:59:00Z","cwd":"/home/example-assistant","entrypoint":"cli","message":{"role":"user","content":"go on"}}`+"\n"+
			`{"type":"assistant","timestamp":"2026-12-03T13:00:52Z","cwd":"/home/example-assistant","entrypoint":"cli","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"which one?"}]}}`+"\n")
	newAt := e.now.Add(-5 * time.Minute)
	if err := os.Chtimes(newPath, newAt, newAt); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(e.home, ".claude", "jobs", movedJob, "state.json"),
		`{"state":"blocked","sessionId":"`+movedFirst+`","resumeSessionId":"`+movedNow+`","linkScanPath":"`+newPath+`","cwd":"/home/example-assistant","name":"admin"}`)
	return e
}

func claudeSessionsByID(ss []Session) map[string]Session {
	out := map[string]Session{}
	for _, s := range ss {
		if s.RuntimeType == "claudeCode" {
			out[s.SessionID] = s
		}
	}
	return out
}

// With no process behind the job, the agent view's session id is the job's
// first one. The job must be listed once, under the session id it writes now,
// with that transcript's state, not as an agent idle since 26 Nov next to an
// ended copy of its real conversation.
func TestParkedJobIsListedUnderTheSessionItWritesNow(t *testing.T) {
	for _, oldToday := range []bool{false, true} {
		name := "old transcript untouched today"
		if oldToday {
			name = "old transcript also touched today"
		}
		t.Run(name, func(t *testing.T) {
			e := movedJobEnv(t, oldToday)
			e.runner.agentsJSON = `[{"id":"` + movedJob + `","sessionId":"` + movedFirst + `","name":"admin","kind":"background","state":"blocked","cwd":"/home/example-assistant"}]`
			got := claudeSessionsByID(e.col.Snapshot(context.Background()).Sessions)
			if _, dup := got[movedFirst]; dup {
				t.Errorf("the job's first session id %s is listed: the job shows twice or under a transcript it stopped writing", movedFirst)
			}
			s, ok := got[movedNow]
			if !ok {
				t.Fatalf("the job is not listed under %s; got %v", movedNow, sessionIDs(got))
			}
			if !s.Live || s.Kind != "bg" || s.AgentState != "blocked" || s.Status != StatusNeedsInput {
				t.Errorf("live=%v kind=%q agentState=%q status=%q, want a live bg job waiting for input", s.Live, s.Kind, s.AgentState, s.Status)
			}
			if s.DisplayName != "admin" || s.Title != "current work" {
				t.Errorf("name=%q title=%q, want the job's name and the current transcript's title", s.DisplayName, s.Title)
			}
			if s.jobShort() != movedJob {
				t.Errorf("jobShort = %q, want %q (attach and stop know the job by it)", s.jobShort(), movedJob)
			}
			if s.LastEventAt == nil || s.LastEventAt.Before(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)) {
				t.Errorf("lastEventAt = %v, want today's event from the current transcript", s.LastEventAt)
			}
		})
	}
}

// A live job's registry entry already carries the session id it writes now.
// The old transcript must still not come back as a second, ended session, and
// the job's own status line (jobs/<job>/timeline.jsonl) is found by the job id,
// not by the first eight characters of the current session id.
func TestLiveMovedJobIsListedOnceWithItsStatusLine(t *testing.T) {
	e := movedJobEnv(t, true)
	fakeProc(t, e.proc, "2803518", "16351653")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "2803518.json"),
		`{"pid":2803518,"sessionId":"`+movedNow+`","cwd":"/home/example-assistant","startedAt":1796288652602,"procStart":"16351653","kind":"bg","entrypoint":"cli","name":"admin","jobId":"`+movedJob+`","status":"idle"}`)
	timeline := filepath.Join(e.home, ".claude", "jobs", movedJob, "timeline.jsonl")
	writeFile(t, timeline, `{"at":"2026-12-03T13:00:55Z","state":"blocked","detail":"asks which one"}`+"\n")
	at := e.now.Add(-time.Minute)
	if err := os.Chtimes(timeline, at, at); err != nil {
		t.Fatal(err)
	}
	e.runner.agentsJSON = `[{"id":"` + movedJob + `","sessionId":"` + movedNow + `","name":"admin","kind":"background","state":"blocked","cwd":"/home/example-assistant","pid":2803518}]`
	got := claudeSessionsByID(e.col.Snapshot(context.Background()).Sessions)
	if _, dup := got[movedFirst]; dup {
		t.Errorf("the job's old transcript %s is listed as a second session", movedFirst)
	}
	s, ok := got[movedNow]
	if !ok {
		t.Fatalf("the live job is not listed; got %v", sessionIDs(got))
	}
	if !s.Live || s.Status != StatusNeedsInput {
		t.Errorf("live=%v status=%q, want live and waiting for input", s.Live, s.Status)
	}
	if s.Doing == nil || s.Doing.Detail != "asks which one" {
		t.Errorf("doing = %+v, want the job's latest status line", s.Doing)
	}
}

// A job that never moved is untouched: its session id is its first one.
func TestUnmovedJobKeepsItsSessionID(t *testing.T) {
	const id = "efef5656-0000-0000-0000-000000000000"
	e := newEnv(t)
	writeFile(t, filepath.Join(e.home, ".claude", "jobs", "efef5656", "state.json"),
		`{"state":"blocked","sessionId":"`+id+`","resumeSessionId":"`+id+`","cwd":"/root"}`)
	e.runner.agentsJSON = `[{"id":"efef5656","sessionId":"` + id + `","name":"plain job","kind":"background","state":"blocked"}]`
	got := claudeSessionsByID(e.col.Snapshot(context.Background()).Sessions)
	if s, ok := got[id]; !ok || !s.Live {
		t.Fatalf("job not listed live under its own id; got %v", sessionIDs(got))
	}
}

func sessionIDs(m map[string]Session) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
