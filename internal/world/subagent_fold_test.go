package world

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testdata/subagent-fold holds redacted copies of transcripts Claude Code
// 2.1.325 wrote on the Mac mini (2026-12-06), every text replaced:
//
//	-home-dev-proj/1111aaaa-….jsonl                       a person's CLI session
//	-home-dev-proj/1111aaaa-…/subagents/agent-a490….jsonl  its Explore sub-agent
//	-home-dev-proj/1111aaaa-…/subagents/agent-a490….meta.json
//	-home-dev-proj/3333cccc-….jsonl                       a CLI session later continued
//	                                                      headlessly (sdk-cli lines appended)
//	-home-dev-proj/agent-a490….jsonl                      the same sub-agent transcript
//	                                                      written beside the sessions
//	-home-dev--claude-mem-observer-sessions/2222bbbb-….jsonl  a claude-mem observer (sdk-ts)
const (
	foldParent   = "1111aaaa-0000-0000-0000-000000000001"
	foldObserver = "2222bbbb-0000-0000-0000-000000000002"
	foldResumed  = "3333cccc-0000-0000-0000-000000000003"
	foldAgent    = "a490ae375aeb3294d"
)

// copyFoldFixtures puts the samples under home/.claude/projects, touched at
// `at` so they are today's.
func copyFoldFixtures(t *testing.T, home string, at time.Time) {
	t.Helper()
	src := filepath.Join("testdata", "subagent-fold")
	dst := filepath.Join(home, ".claude", "projects")
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(out, b, 0o644); err != nil {
			return err
		}
		return os.Chtimes(out, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Owner, 2026-12-06: the List and the village showed sub-agents as sessions
// of their own again. Since v1.9.1 a finished session started through the
// Agent SDK (claude-mem's observers: 40+ a day here) was still listed among
// "finished today", and the village drew every sub-agent as its own agent.
// No sub-agent transcript and no SDK-started run is ever a session; a
// person's session stays one even after a headless continuation.
func TestSubAgentTranscriptIsNeverItsOwnSession(t *testing.T) {
	e := newEnv(t)
	copyFoldFixtures(t, e.home, e.now.Add(-time.Hour))

	seen := map[string]bool{}
	for _, s := range e.svc.Collector.Snapshot(context.Background()).Sessions {
		seen[s.SessionID] = true
		if strings.Contains(s.SessionID, foldAgent) {
			t.Errorf("sub-agent transcript listed as session %q", s.SessionID)
		}
	}
	if seen[foldObserver] {
		t.Error("a claude-mem observer (entrypoint sdk-ts) is listed as a session")
	}
	if !seen[foldParent] {
		t.Error("the person's own CLI session is missing")
	}
	if !seen[foldResumed] {
		t.Error("a CLI session continued headlessly (sdk-cli lines at its end) is missing")
	}
}

// A live main agent carries every sub-agent it launched, finished ones too
// (for closeChildAfter),
// with type, description, status, start, finish and tokens, and a tally.
func TestLiveSessionCarriesItsSubAgentsWithDetail(t *testing.T) {
	e := newEnv(t)
	copyFoldFixtures(t, e.home, e.now.Add(-10*time.Minute))
	fakeProc(t, e.proc, "8001", "81")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "8001.json"),
		`{"pid":8001,"sessionId":"`+foldParent+`","cwd":"/home/dev/proj","procStart":"81","kind":"interactive","entrypoint":"cli","status":"idle"}`)

	var parent *Session
	snap := e.svc.Collector.Snapshot(context.Background())
	for i := range snap.Sessions {
		if snap.Sessions[i].SessionID == foldParent {
			parent = &snap.Sessions[i]
		}
	}
	if parent == nil {
		t.Fatal("live parent missing")
	}
	if parent.SubAgentTally == nil || parent.SubAgentTally.Done != 1 || parent.SubAgentTally.Running != 0 {
		t.Fatalf("tally = %+v, want 1 finished", parent.SubAgentTally)
	}
	if len(parent.SubAgents) != 1 {
		t.Fatalf("sub-agents = %+v, want the finished Explore one", parent.SubAgents)
	}
	sa := parent.SubAgents[0]
	if sa.ID != foldAgent || sa.Type != "Explore" || sa.Description != "Audit user strings" || sa.Status != "done" {
		t.Errorf("sub-agent = %+v", sa)
	}
	if sa.StartedAt == nil || sa.StartedAt.Format(time.RFC3339) != "2026-12-06T02:10:12Z" {
		t.Errorf("startedAt = %v, want the first line's time", sa.StartedAt)
	}
	if sa.FinishedAt == nil {
		t.Error("a finished sub-agent has no finishedAt")
	}
	if sa.In <= 0 || sa.Out <= 0 {
		t.Errorf("tokens in %d out %d, want both counted", sa.In, sa.Out)
	}
}

// Owner, 2026-12-06: Global PM's card said 143 sub-agents, every one long
// finished. A sub-agent finished for closeChildAfter leaves the card: neither
// listed nor counted (its tokens stay on the Dashboard).
func TestAFinishedSubAgentLeavesTheCardAfterAWhile(t *testing.T) {
	e := newEnv(t)
	copyFoldFixtures(t, e.home, e.now.Add(-closeChildAfter-time.Minute))
	makeLive(t, e, "8001", foldParent)
	for _, s := range e.svc.Collector.Snapshot(context.Background()).Sessions {
		if s.SessionID == foldParent {
			if len(s.SubAgents) != 0 || s.SubAgentTally != nil {
				t.Fatalf("sub-agents %+v tally %+v; a long-finished one is still on the card", s.SubAgents, s.SubAgentTally)
			}
			return
		}
	}
	t.Fatal("live parent missing")
}
