package world

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// subFixture is a Claude Code project folder with one parent transcript and
// its subagents/ folder, all synthetic: no real transcript is ever copied in.
type subFixture struct {
	t      *testing.T
	parent string // <dir>/<sid>.jsonl
	subDir string
}

func newSubFixture(t *testing.T, sid string) *subFixture {
	t.Helper()
	proj := filepath.Join(t.TempDir(), "projects", "-tmp-repo")
	sub := filepath.Join(proj, sid, "subagents")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(proj, sid+".jsonl")
	if err := os.WriteFile(parent, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return &subFixture{t: t, parent: parent, subDir: sub}
}

// assistantLine is one streamed assistant line with usage and no text.
func assistantLine(msgID, model string, in, cc, out, cr int64) string {
	return fmt.Sprintf(`{"type":"assistant","isSidechain":true,"timestamp":"2026-12-02T17:00:00Z","message":{"id":%q,"model":%q,"role":"assistant","content":[],"usage":{"input_tokens":%d,"cache_creation_input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d}}}`+"\n",
		msgID, model, in, cc, out, cr)
}

func (f *subFixture) agent(id, agentType string) string {
	f.t.Helper()
	meta := filepath.Join(f.subDir, "agent-"+id+".meta.json")
	if err := os.WriteFile(meta, []byte(fmt.Sprintf(`{"agentType":%q,"description":"secret brief"}`, agentType)), 0o600); err != nil {
		f.t.Fatal(err)
	}
	p := filepath.Join(f.subDir, "agent-"+id+".jsonl")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func appendSubLine(t *testing.T, path, s string) {
	t.Helper()
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fh.WriteString(s); err != nil {
		t.Fatal(err)
	}
	_ = fh.Close()
}

// claudeParent is a counted live Claude session whose transcript is path.
func claudeParent(sid, path string, in, out, cache int64) Session {
	s := counted(sid, "anthropic", in, out, cache)
	s.RuntimeType = "claudeCode"
	s.sourcePath = path
	return s
}

func subRecords(recs []usageRecord) []usageRecord {
	var out []usageRecord
	for _, r := range recs {
		if r.Parent != "" {
			out = append(out, r)
		}
	}
	return out
}

func TestUsageLedgerCountsSubAgentOnceByItsOwnModel(t *testing.T) {
	dir := t.TempDir()
	f := newSubFixture(t, "p1")
	l := newUsageLedger(dir)
	now := time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)
	parent := claudeParent("p1", f.parent, 500, 200, 50)
	if err := l.record(now, []Session{parent}); err != nil {
		t.Fatal(err)
	}

	// a sub-agent started after the parent was first seen: all of it counts
	a := f.agent("a1", "general-purpose")
	appendSubLine(t, a, `{"type":"user","isSidechain":true,"message":{"role":"user","content":"do x"}}`+"\n")
	// two streamed lines of one message repeat the same usage: counted once
	appendSubLine(t, a, assistantLine("m1", "claude-sonnet-5-5", 10, 100, 20, 1000))
	appendSubLine(t, a, assistantLine("m1", "claude-sonnet-5-5", 10, 100, 20, 1000))
	appendSubLine(t, a, assistantLine("m2", "claude-sonnet-5-5", 5, 0, 7, 300))

	if err := l.record(now.Add(30*time.Second), []Session{parent}); err != nil {
		t.Fatal(err)
	}
	recs := readUsageLedger(usageLedgerPath(dir))
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1 sub-agent record (the parent did not grow): %+v", len(recs), recs)
	}
	r := recs[0]
	if r.In != 115 || r.Out != 27 || r.Cache != 1300 {
		t.Errorf("sub-agent delta = in %d out %d cache %d; want 115 27 1300", r.In, r.Out, r.Cache)
	}
	if r.Model != "claude-sonnet-5-5" || r.Prov != "anthropic" || r.Parent != "p1" || r.SID != "p1/agent-a1" {
		t.Errorf("attribution = %+v", r)
	}
	if r.Owner != "dev" || !strings.Contains(r.Name, "general-purpose") || strings.Contains(r.Name, "secret") {
		t.Errorf("name/owner = %q / %q; want the agent type, never the brief", r.Name, r.Owner)
	}

	// nothing new: nothing written; growth: only the growth
	if err := l.record(now.Add(60*time.Second), []Session{parent}); err != nil {
		t.Fatal(err)
	}
	appendSubLine(t, a, assistantLine("m3", "claude-sonnet-5-5", 1, 2, 3, 4))
	if err := l.record(now.Add(90*time.Second), []Session{parent}); err != nil {
		t.Fatal(err)
	}
	subs := subRecords(readUsageLedger(usageLedgerPath(dir)))
	if len(subs) != 2 || subs[1].In != 3 || subs[1].Out != 3 || subs[1].Cache != 4 {
		t.Fatalf("after growth got %+v; want a second record in=3 out=3 cache=4", subs)
	}
}

func TestUsageLedgerSubAgentSplitsByModel(t *testing.T) {
	dir := t.TempDir()
	f := newSubFixture(t, "p1")
	l := newUsageLedger(dir)
	now := time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)
	parent := claudeParent("p1", f.parent, 1, 1, 1)
	_ = l.record(now, []Session{parent})
	a := f.agent("a1", "fork")
	appendSubLine(t, a, assistantLine("m1", "claude-opus-5-5", 10, 0, 1, 0))
	appendSubLine(t, a, assistantLine("m2", "claude-haiku-5-5", 20, 0, 2, 0))
	if err := l.record(now.Add(time.Minute), []Session{parent}); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, r := range subRecords(readUsageLedger(usageLedgerPath(dir))) {
		got[r.Model] += r.In
	}
	if got["claude-opus-5-5"] != 10 || got["claude-haiku-5-5"] != 20 || len(got) != 2 {
		t.Fatalf("per-model input = %v; want opus 10, haiku 20", got)
	}
}

func TestUsageLedgerSubAgentHistoryBeforeFirstSightIsBaselined(t *testing.T) {
	dir := t.TempDir()
	f := newSubFixture(t, "p1")
	a := f.agent("old", "general-purpose")
	appendSubLine(t, a, assistantLine("m1", "claude-opus-5-5", 1000, 0, 1000, 0))
	appendSubLine(t, a, assistantLine("m2", "claude-opus-5-5", 1000, 0, 1000, 0))
	l := newUsageLedger(dir)
	now := time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)
	parent := claudeParent("p1", f.parent, 1, 1, 1)
	if err := l.record(now, []Session{parent}); err != nil {
		t.Fatal(err)
	}
	if recs := readUsageLedger(usageLedgerPath(dir)); len(recs) != 0 {
		t.Fatalf("tokens before aiagent saw the session were written: %+v", recs)
	}
	// the last streamed line of m2 repeats after the baseline: still not counted
	appendSubLine(t, a, assistantLine("m2", "claude-opus-5-5", 1000, 0, 1000, 0))
	appendSubLine(t, a, assistantLine("m3", "claude-opus-5-5", 7, 0, 8, 0))
	if err := l.record(now.Add(time.Minute), []Session{parent}); err != nil {
		t.Fatal(err)
	}
	subs := subRecords(readUsageLedger(usageLedgerPath(dir)))
	if len(subs) != 1 || subs[0].In != 7 || subs[0].Out != 8 {
		t.Fatalf("after baseline got %+v; want only m3 (in 7 out 8)", subs)
	}
}

func TestUsageLedgerSubAgentsDoNotChangeParentRows(t *testing.T) {
	dir := t.TempDir()
	f := newSubFixture(t, "p1")
	l := newUsageLedger(dir)
	now := time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)
	_ = l.record(now, []Session{claudeParent("p1", f.parent, 500, 200, 50)})
	a := f.agent("a1", "general-purpose")
	appendSubLine(t, a, assistantLine("m1", "claude-sonnet-5-5", 40, 0, 4, 0))
	if err := l.record(now.Add(time.Minute), []Session{claudeParent("p1", f.parent, 800, 260, 90)}); err != nil {
		t.Fatal(err)
	}
	var main []usageRecord
	for _, r := range readUsageLedger(usageLedgerPath(dir)) {
		if r.Parent == "" {
			main = append(main, r)
		}
	}
	if len(main) != 1 || main[0].SID != "p1" || main[0].In != 300 || main[0].Out != 60 || main[0].Cache != 40 {
		t.Fatalf("parent rows = %+v; want exactly the parent's own delta 300/60/40", main)
	}
}

func TestUsageLedgerSubAgentsOfUncountedSessionsAreSkipped(t *testing.T) {
	dir := t.TempDir()
	f := newSubFixture(t, "p1")
	l := newUsageLedger(dir)
	now := time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)
	ended := claudeParent("p1", f.parent, 0, 0, 0)
	ended.Usage.Source = usageNotCounted
	_ = l.record(now, []Session{ended})
	a := f.agent("a1", "general-purpose")
	appendSubLine(t, a, assistantLine("m1", "claude-sonnet-5-5", 40, 0, 4, 0))
	_ = l.record(now.Add(time.Minute), []Session{ended})
	if recs := readUsageLedger(usageLedgerPath(dir)); len(recs) != 0 {
		t.Fatalf("an uncounted session's sub-agents wrote %+v", recs)
	}
}

func TestUsageLedgerSubAgentLeavesPartialLineForNextTick(t *testing.T) {
	dir := t.TempDir()
	f := newSubFixture(t, "p1")
	l := newUsageLedger(dir)
	now := time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)
	parent := claudeParent("p1", f.parent, 1, 1, 1)
	_ = l.record(now, []Session{parent})
	a := f.agent("a1", "general-purpose")
	line := assistantLine("m1", "claude-sonnet-5-5", 9, 0, 1, 0)
	appendSubLine(t, a, line[:len(line)/2])
	_ = l.record(now.Add(time.Minute), []Session{parent})
	appendSubLine(t, a, line[len(line)/2:])
	_ = l.record(now.Add(2*time.Minute), []Session{parent})
	subs := subRecords(readUsageLedger(usageLedgerPath(dir)))
	if len(subs) != 1 || subs[0].In != 9 {
		t.Fatalf("got %+v; want the line counted once it is complete", subs)
	}
}

func TestUsageVisibleToHidesSubAgentsOfProtectedSessions(t *testing.T) {
	p := protections{ids: map[string]bool{"p1": true}}
	r := usageRecord{SID: "p1/agent-a1", Parent: "p1"}
	if !usageRecordProtected(p, r) {
		t.Fatal("a protected session's sub-agent row must be hidden too")
	}
	if usageRecordProtected(p, usageRecord{SID: "p2/agent-a1", Parent: "p2"}) {
		t.Fatal("another session's sub-agent was hidden")
	}
}
