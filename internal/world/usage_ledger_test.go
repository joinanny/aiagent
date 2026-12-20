package world

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// counted is a session whose token counters aiagent reads (Source is not
// "notCounted"), with the given running totals.
func counted(sid, prov string, in, out, cache int64) Session {
	return Session{
		SessionID: sid, ProviderID: prov, Model: "claude-opus-5-5", DisplayName: "agent " + sid,
		Owner: "dev", Room: "",
		Usage: Usage{InputTokens: in, OutputTokens: out, CachedTokens: cache, Source: "transcript"},
	}
}

func fixedUsageClock(t *testing.T, at time.Time) {
	t.Helper()
	old := usageNow
	usageNow = func() time.Time { return at }
	t.Cleanup(func() { usageNow = old })
}

func TestUsageLedgerBaselineWritesNothingOnFirstSight(t *testing.T) {
	dir := t.TempDir()
	l := newUsageLedger(dir)
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	if err := l.record(now, []Session{counted("s1", "anthropic", 500, 200, 50)}); err != nil {
		t.Fatal(err)
	}
	if recs := readUsageLedger(usageLedgerPath(dir)); len(recs) != 0 {
		t.Fatalf("first sight wrote %d records, want 0: %+v", len(recs), recs)
	}
}

func TestUsageLedgerWritesDeltaOnGrowth(t *testing.T) {
	dir := t.TempDir()
	l := newUsageLedger(dir)
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	_ = l.record(now, []Session{counted("s1", "anthropic", 500, 200, 50)})
	if err := l.record(now.Add(time.Minute), []Session{counted("s1", "anthropic", 800, 260, 90)}); err != nil {
		t.Fatal(err)
	}
	recs := readUsageLedger(usageLedgerPath(dir))
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.In != 300 || r.Out != 60 || r.Cache != 40 {
		t.Errorf("delta = in %d out %d cache %d; want 300 60 40", r.In, r.Out, r.Cache)
	}
	if r.SID != "s1" || r.Prov != "anthropic" || r.Model != "claude-opus-5-5" || r.Name != "agent s1" || r.Owner != "dev" {
		t.Errorf("record fields = %+v", r)
	}
	if r.T != now.Add(time.Minute).Format(time.RFC3339) {
		t.Errorf("t = %q", r.T)
	}
}

func TestUsageLedgerNoGrowthWritesNothing(t *testing.T) {
	dir := t.TempDir()
	l := newUsageLedger(dir)
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	_ = l.record(now, []Session{counted("s1", "anthropic", 500, 200, 50)})
	if err := l.record(now.Add(time.Minute), []Session{counted("s1", "anthropic", 500, 200, 50)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(usageLedgerPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("no growth must not create the file, stat err = %v", err)
	}
}

func TestUsageLedgerCounterDropRebaselinesWithoutRecord(t *testing.T) {
	dir := t.TempDir()
	l := newUsageLedger(dir)
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	_ = l.record(now, []Session{counted("s1", "anthropic", 500, 200, 50)})
	// transcript replaced: counters went down, no negative record
	if err := l.record(now.Add(time.Minute), []Session{counted("s1", "anthropic", 40, 10, 0)}); err != nil {
		t.Fatal(err)
	}
	if recs := readUsageLedger(usageLedgerPath(dir)); len(recs) != 0 {
		t.Fatalf("a drop wrote %+v, want nothing", recs)
	}
	// the new baseline is 40/10/0: growth from there is counted from it
	if err := l.record(now.Add(2*time.Minute), []Session{counted("s1", "anthropic", 100, 10, 0)}); err != nil {
		t.Fatal(err)
	}
	recs := readUsageLedger(usageLedgerPath(dir))
	if len(recs) != 1 || recs[0].In != 60 || recs[0].Out != 0 {
		t.Fatalf("after re-baseline got %+v, want one record in=60 out=0", recs)
	}
}

func TestUsageLedgerNotCountedSessionsAreNeverWritten(t *testing.T) {
	dir := t.TempDir()
	l := newUsageLedger(dir)
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	agy := counted("agy1", "antigravity", 0, 0, 0)
	agy.Usage.Source = "notCounted"
	cl := counted("cl1", "anthropic", 0, 0, 0)
	cl.Usage.Source = "notCounted"
	for i := 1; i <= 2; i++ {
		agy.Usage.InputTokens = int64(i * 100)
		cl.Usage.InputTokens = int64(i * 100)
		if err := l.record(now.Add(time.Duration(i)*time.Minute), []Session{agy, cl}); err != nil {
			t.Fatal(err)
		}
	}
	if recs := readUsageLedger(usageLedgerPath(dir)); len(recs) != 0 {
		t.Fatalf("notCounted sessions wrote %+v", recs)
	}
}

func TestUsageLedgerFileIs0600(t *testing.T) {
	dir := t.TempDir()
	l := newUsageLedger(dir)
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	_ = l.record(now, []Session{counted("s1", "anthropic", 1, 1, 1)})
	_ = l.record(now.Add(time.Minute), []Session{counted("s1", "anthropic", 2, 1, 1)})
	fi, err := os.Stat(usageLedgerPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %v, want 0600", got)
	}
}

func TestUsageLedgerSkipsCorruptLine(t *testing.T) {
	dir := t.TempDir()
	good := usageRecord{T: "2026-11-30T09:00:00Z", SID: "s1", Prov: "anthropic", In: 7}
	b, _ := json.Marshal(good)
	body := string(b) + "\n{not json\n" + string(b) + "\n"
	if err := os.WriteFile(usageLedgerPath(dir), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	recs := readUsageLedger(usageLedgerPath(dir))
	if len(recs) != 2 || recs[0].In != 7 || recs[1].In != 7 {
		t.Fatalf("got %+v, want the two good lines", recs)
	}
}

func TestUsageLedgerRetentionDropsOldKeepsNew(t *testing.T) {
	dir := t.TempDir()
	l := newUsageLedger(dir)
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	old := now.Add(-usageLedgerDays*24*time.Hour - time.Hour)
	recent := now.Add(-usageLedgerDays*24*time.Hour + time.Hour)
	var lines []string
	for _, at := range []time.Time{old, recent, now} {
		b, _ := json.Marshal(usageRecord{T: at.Format(time.RFC3339), SID: "s1", Prov: "anthropic", In: 1})
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(usageLedgerPath(dir), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.prune(now); err != nil {
		t.Fatal(err)
	}
	recs := readUsageLedger(usageLedgerPath(dir))
	if len(recs) != 2 {
		t.Fatalf("after prune got %d records, want 2: %+v", len(recs), recs)
	}
	if recs[0].T != recent.Format(time.RFC3339) || recs[1].T != now.Format(time.RFC3339) {
		t.Errorf("kept %+v", recs)
	}
	fi, err := os.Stat(usageLedgerPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("rewritten mode = %v, want 0600", fi.Mode().Perm())
	}
}

func TestUsageLedgerRecordIsRaceFree(t *testing.T) {
	dir := t.TempDir()
	l := newUsageLedger(dir)
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			sid := fmt.Sprintf("s%d", g)
			for i := int64(0); i < 20; i++ {
				_ = l.record(now.Add(time.Duration(i)*time.Second), []Session{counted(sid, "openai", i*10, i, 0)})
			}
		}(g)
	}
	wg.Wait()
	if n := len(readUsageLedger(usageLedgerPath(dir))); n != 8*19 {
		t.Fatalf("got %d records, want %d", n, 8*19)
	}
}

func TestUsageLedgerWriteErrorDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l := newUsageLedger(blocker) // the state dir is a file: every write fails
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	_ = l.record(now, []Session{counted("s1", "anthropic", 1, 1, 1)})
	if err := l.record(now.Add(time.Minute), []Session{counted("s1", "anthropic", 9, 1, 1)}); err == nil {
		t.Fatal("expected a write error to be returned, not swallowed")
	}
}

// writeUsageLedger puts records straight into the ledger file, so the summary
// is tested on its own, without the recording rules.
func writeUsageLedger(t *testing.T, dir string, recs ...usageRecord) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range recs {
		j, _ := json.Marshal(r)
		b.Write(j)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(usageLedgerPath(dir), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUsageSummaryGroupsClampsOrdersAndCaps(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	fixedUsageClock(t, now)
	at := func(d, h int) string {
		return time.Date(2026, 11, d, h, 0, 0, 0, time.Local).Format(time.RFC3339)
	}
	writeUsageLedger(t, e.store.dir,
		usageRecord{T: at(30, 10), SID: "a", Prov: "anthropic", Model: "claude-opus-5-5", Name: "agent a", In: 100, Out: 10},
		usageRecord{T: at(29, 10), SID: "a", Prov: "anthropic", Model: "claude-opus-5-5", Name: "agent a", In: 50, Out: 5},
		usageRecord{T: at(29, 11), SID: "b", Prov: "openai", Model: "gpt-5", Name: "agent b", In: 30},
		usageRecord{T: at(1, 10), SID: "z", Prov: "anthropic", Model: "claude-opus-5-5", In: 999},
	)

	s := e.svc.usageSummary(7, func(usageRecord) bool { return true })
	if s.Days != 7 || s.GeneratedAt != now.UTC().Format(time.RFC3339) {
		t.Errorf("days=%d generatedAt=%q", s.Days, s.GeneratedAt)
	}
	if s.Totals.In != 180 || s.Totals.Out != 15 {
		t.Errorf("totals = %+v, want in 180 out 15 (the 1st-of-month record is outside 7 days)", s.Totals)
	}
	if len(s.ByAgent) != 2 || s.ByAgent[0].SID != "a" || s.ByAgent[0].In != 150 || s.ByAgent[1].SID != "b" {
		t.Fatalf("byAgent = %+v", s.ByAgent)
	}
	if want := at(30, 10); s.ByAgent[0].LastAt != time.Date(2026, 11, 30, 10, 0, 0, 0, time.Local).UTC().Format(time.RFC3339) {
		t.Errorf("lastAt = %q, want %q", s.ByAgent[0].LastAt, want)
	}
	if len(s.ByProvider) != 2 || len(s.ByModel) != 2 {
		t.Errorf("byProvider=%+v byModel=%+v", s.ByProvider, s.ByModel)
	}
	if len(s.ByDay) != 7 || s.ByDay[6].Day != "2026-11-30" || s.ByDay[0].Day != "2026-11-24" {
		t.Fatalf("byDay window wrong: %+v", s.ByDay)
	}
	for _, r := range s.ByDay {
		if r.Day == "2026-11-29" && r.In != 80 {
			t.Errorf("2026-11-29 in = %d, want 80 (50+30)", r.In)
		}
	}
	if len(s.NotCounted) != 1 || s.NotCounted[0] != "antigravity" {
		t.Errorf("notCounted = %v", s.NotCounted)
	}

	if got := e.svc.usageSummary(0, func(usageRecord) bool { return true }).Days; got != 1 {
		t.Errorf("days=0 clamped to %d, want 1", got)
	}
	if got := e.svc.usageSummary(500, func(usageRecord) bool { return true }).Days; got != usageLedgerDays {
		t.Errorf("days=500 clamped to %d, want %d", got, usageLedgerDays)
	}
}

func TestUsageSummaryCapsByAgentAt50(t *testing.T) {
	e := newEnv(t)
	fixedUsageClock(t, time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local))
	at := time.Date(2026, 11, 30, 11, 0, 0, 0, time.Local).Format(time.RFC3339)
	var recs []usageRecord
	for i := 0; i < 60; i++ {
		recs = append(recs, usageRecord{T: at, SID: fmt.Sprintf("s%02d", i), Prov: "anthropic", In: int64(i + 1)})
	}
	writeUsageLedger(t, e.store.dir, recs...)
	s := e.svc.usageSummary(7, func(usageRecord) bool { return true })
	if len(s.ByAgent) != 50 {
		t.Fatalf("byAgent rows = %d, want 50", len(s.ByAgent))
	}
	if s.ByAgent[0].In != 60 || s.ByAgent[0].SID != "s59" {
		t.Errorf("first row = %+v, want the biggest (s59, 60)", s.ByAgent[0])
	}
}

func TestUsageVisibleToUserSeesOnlyItsOwnAndAdminSeesAll(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	_, user, err := e.store.AddUser("ทีมหนึ่ง", "alice")
	if err != nil {
		t.Fatal(err)
	}
	who, ok := e.store.Identify(user)
	if !ok || who.Role != RoleUser {
		t.Fatalf("identify user = %+v %v", who, ok)
	}
	visible := e.svc.usageVisibleTo(context.Background(), who)
	if !visible(usageRecord{SID: "mine", Owner: "alice"}) {
		t.Error("user must see a record of its own room")
	}
	if visible(usageRecord{SID: "theirs", Owner: "bob", Room: "bob"}) {
		t.Error("user must not see another room's record")
	}
}

func TestUsageRouteReturnsTheSummaryShape(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	fixedUsageClock(t, time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local))
	code, body, raw := e.do(t, "GET", apiPrefix+"/usage?days=3", admin, "")
	if code != 200 {
		t.Fatalf("status %d: %s", code, raw)
	}
	d, _ := body["details"].(map[string]any)
	for _, k := range []string{"days", "generatedAt", "totals", "byAgent", "byProvider", "byModel", "byDay", "notCounted"} {
		if _, ok := d[k]; !ok {
			t.Errorf("response lacks %q: %s", k, raw)
		}
	}
	if d["days"] != float64(3) {
		t.Errorf("days = %v, want 3", d["days"])
	}
	if days, _ := d["byDay"].([]any); len(days) != 3 {
		t.Errorf("byDay rows = %d, want 3", len(days))
	}
}
