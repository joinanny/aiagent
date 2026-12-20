package world

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

// usageLedgerFile is the token ledger in the state dir: one JSON line per
// change. It holds counters only, never a message, a prompt or a path, and it
// never leaves the machine.
const usageLedgerFile = "usage-ledger.jsonl"

const (
	usageLedgerDays  = 90
	usageLedgerTick  = 30 * time.Second
	usageDefaultDays = 7
	usageAgentCap    = 50
	usageNotCounted  = "notCounted"
)

// usageNow is the clock the summary reads. Tests replace it.
var usageNow = time.Now

// usageRecord is one ledger line. In, Out and Cache are the change since the
// session was last seen, not running totals.
type usageRecord struct {
	T     string `json:"t"`
	SID   string `json:"sid"`
	Prov  string `json:"prov"`
	Model string `json:"model"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
	Room  string `json:"room"`
	In    int64  `json:"in"`
	Out   int64  `json:"out"`
	Cache int64  `json:"cache"`
	// Parent is set on a sub-agent's line: the session that launched it.
	// SID is then "<parent>/agent-<id>" and Model is the sub-agent's own.
	Parent string `json:"parent,omitempty"`
}

func usageLedgerPath(stateDir string) string {
	return filepath.Join(stateDir, usageLedgerFile)
}

// usageLedger turns the collector's running counters into per-change deltas.
// The first sight of a session in this process only sets its baseline, so
// tokens used before aiagent saw the session, or while it was down, are not
// counted. A counter that goes down (a reset or a new transcript) re-baselines
// without a record.
type usageLedger struct {
	mu   sync.Mutex
	path string
	last map[string]Usage
	// subs reads the sub-agent transcripts of counted Claude sessions
	// (usage_subagents.go); their use is in no session's counters.
	subs *subUsageTracker
}

func newUsageLedger(stateDir string) *usageLedger {
	return &usageLedger{path: usageLedgerPath(stateDir), last: map[string]Usage{}, subs: newSubUsageTracker()}
}

// record compares every counted session with its baseline and appends one
// line for each session whose counters grew.
func (l *usageLedger) record(now time.Time, sessions []Session) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	at := now.UTC().Format(time.RFC3339)
	var recs []usageRecord
	for _, ss := range sessions {
		if ss.Usage.Source == usageNotCounted || ss.SessionID == "" {
			continue
		}
		cur := ss.Usage
		prev, seen := l.last[ss.SessionID]
		l.last[ss.SessionID] = cur
		recs = append(recs, l.subAgentRecords(at, ss, !seen)...)
		if !seen || cur.InputTokens < prev.InputTokens || cur.OutputTokens < prev.OutputTokens || cur.CachedTokens < prev.CachedTokens {
			continue
		}
		r := usageRecord{
			T: at, SID: ss.SessionID, Prov: ss.ProviderID, Model: ss.Model,
			Name: ss.DisplayName, Owner: ss.Owner, Room: ss.Room,
			In:    cur.InputTokens - prev.InputTokens,
			Out:   cur.OutputTokens - prev.OutputTokens,
			Cache: cur.CachedTokens - prev.CachedTokens,
		}
		if r.In > 0 || r.Out > 0 || r.Cache > 0 {
			recs = append(recs, r)
		}
	}
	if len(recs) == 0 {
		return nil
	}
	return appendUsageRecords(l.path, recs)
}

// prune drops lines older than usageLedgerDays, and corrupt lines, by
// rewriting the file atomically. A missing file is left alone.
func (l *usageLedger) prune(now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := os.Stat(l.path); os.IsNotExist(err) {
		return nil
	}
	cutoff := now.Add(-usageLedgerDays * 24 * time.Hour)
	var keep []usageRecord
	for _, r := range readUsageLedger(l.path) {
		if at, err := time.Parse(time.RFC3339, r.T); err == nil && !at.Before(cutoff) {
			keep = append(keep, r)
		}
	}
	return rewriteUsageLedger(l.path, keep)
}

func appendUsageRecords(path string, recs []usageRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("usage ledger dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open usage ledger: %w", err)
	}
	var buf []byte
	for _, r := range recs {
		line, err := json.Marshal(r)
		if err != nil {
			_ = f.Close()
			return fmt.Errorf("encode usage record: %w", err)
		}
		buf = append(append(buf, line...), '\n')
	}
	if _, err := f.Write(buf); err != nil {
		_ = f.Close()
		return fmt.Errorf("write usage ledger: %w", err)
	}
	return f.Close()
}

// rewriteUsageLedger replaces the file through a temp file in the same
// directory, so a crash leaves either the old or the new ledger, never half.
func rewriteUsageLedger(path string, recs []usageRecord) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "usage-ledger-*.tmp")
	if err != nil {
		return fmt.Errorf("usage ledger temp file: %w", err)
	}
	name := tmp.Name()
	done := false
	defer func() {
		if !done {
			_ = os.Remove(name)
		}
	}()
	for _, r := range recs {
		line, err := json.Marshal(r)
		if err != nil {
			_ = tmp.Close()
			return fmt.Errorf("encode usage record: %w", err)
		}
		if _, err := tmp.Write(append(line, '\n')); err != nil {
			_ = tmp.Close()
			return fmt.Errorf("write usage ledger: %w", err)
		}
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close usage ledger: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace usage ledger: %w", err)
	}
	done = true
	return nil
}

// readUsageLedger returns every line that parses. A corrupt line is skipped.
func readUsageLedger(path string) []usageRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var recs []usageRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var r usageRecord
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		recs = append(recs, r)
	}
	return recs
}

// UsageCounts is a token count split the way the ledger keeps it.
type UsageCounts struct {
	In    int64 `json:"in"`
	Out   int64 `json:"out"`
	Cache int64 `json:"cache"`
}

func (c *UsageCounts) add(r usageRecord) {
	c.In += r.In
	c.Out += r.Out
	c.Cache += r.Cache
}

// UsageAgentRow is one session's use over the window.
type UsageAgentRow struct {
	SID   string `json:"sid"`
	Name  string `json:"name"`
	Prov  string `json:"prov"`
	Model string `json:"model"`
	Room  string `json:"room"`
	UsageCounts
	LastAt string `json:"lastAt"`
}

// UsageProviderRow is one provider's use over the window.
type UsageProviderRow struct {
	Prov string `json:"prov"`
	UsageCounts
}

// UsageModelRow is one model's use over the window.
type UsageModelRow struct {
	Model string `json:"model"`
	Prov  string `json:"prov"`
	UsageCounts
}

// UsageDayRow is one local day's use. Days with no use are present, as zeros.
type UsageDayRow struct {
	Day string `json:"day"`
	UsageCounts
}

// UsageSummary is what GET /aiagent/api/usage answers.
type UsageSummary struct {
	Days        int                `json:"days"`
	GeneratedAt string             `json:"generatedAt"`
	Totals      UsageCounts        `json:"totals"`
	ByAgent     []UsageAgentRow    `json:"byAgent"`
	ByProvider  []UsageProviderRow `json:"byProvider"`
	ByModel     []UsageModelRow    `json:"byModel"`
	ByDay       []UsageDayRow      `json:"byDay"`
	NotCounted  []string           `json:"notCounted"`
}

type usageAgentAgg struct {
	row UsageAgentRow
	at  time.Time
}

// usageSummary groups the records of the last `days` local days (1..90) that
// visible allows. Only the ledger's counters are read.
func (s *Service) usageSummary(days int, visible func(usageRecord) bool) UsageSummary {
	days = min(max(days, 1), usageLedgerDays)
	now := usageNow()
	today := now.In(time.Local)
	start := time.Date(today.Year(), today.Month(), today.Day()-(days-1), 0, 0, 0, 0, time.Local)

	sum := UsageSummary{
		Days: days, GeneratedAt: now.UTC().Format(time.RFC3339),
		ByAgent: []UsageAgentRow{}, ByProvider: []UsageProviderRow{}, ByModel: []UsageModelRow{},
		ByDay: make([]UsageDayRow, days), NotCounted: []string{"antigravity"},
	}
	dayIdx := make(map[string]int, days)
	for i := range sum.ByDay {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		sum.ByDay[i].Day = d
		dayIdx[d] = i
	}
	agents := map[string]*usageAgentAgg{}
	provs := map[string]*UsageProviderRow{}
	models := map[string]*UsageModelRow{}

	for _, r := range readUsageLedger(usageLedgerPath(s.Store.dir)) {
		at, err := time.Parse(time.RFC3339, r.T)
		if err != nil || at.In(time.Local).Before(start) {
			continue
		}
		if visible != nil && !visible(r) {
			continue
		}
		sum.Totals.add(r)
		if i, ok := dayIdx[at.In(time.Local).Format("2006-01-02")]; ok {
			sum.ByDay[i].add(r)
		}
		a := agents[r.SID]
		if a == nil {
			a = &usageAgentAgg{row: UsageAgentRow{SID: r.SID}}
			agents[r.SID] = a
		}
		a.row.add(r)
		if !at.Before(a.at) {
			a.at = at
			a.row.Name, a.row.Prov, a.row.Model, a.row.Room = r.Name, r.Prov, r.Model, r.Room
			a.row.LastAt = at.UTC().Format(time.RFC3339)
		}
		p := provs[r.Prov]
		if p == nil {
			p = &UsageProviderRow{Prov: r.Prov}
			provs[r.Prov] = p
		}
		p.add(r)
		k := r.Prov + "\x00" + r.Model
		m := models[k]
		if m == nil {
			m = &UsageModelRow{Model: r.Model, Prov: r.Prov}
			models[k] = m
		}
		m.add(r)
	}

	for _, a := range agents {
		sum.ByAgent = append(sum.ByAgent, a.row)
	}
	sort.Slice(sum.ByAgent, func(i, j int) bool {
		x, y := sum.ByAgent[i], sum.ByAgent[j]
		if x.In+x.Out != y.In+y.Out {
			return x.In+x.Out > y.In+y.Out
		}
		return x.SID < y.SID
	})
	if len(sum.ByAgent) > usageAgentCap {
		sum.ByAgent = sum.ByAgent[:usageAgentCap]
	}
	for _, p := range provs {
		sum.ByProvider = append(sum.ByProvider, *p)
	}
	sort.Slice(sum.ByProvider, func(i, j int) bool {
		x, y := sum.ByProvider[i], sum.ByProvider[j]
		if x.In+x.Out != y.In+y.Out {
			return x.In+x.Out > y.In+y.Out
		}
		return x.Prov < y.Prov
	})
	for _, m := range models {
		sum.ByModel = append(sum.ByModel, *m)
	}
	sort.Slice(sum.ByModel, func(i, j int) bool {
		x, y := sum.ByModel[i], sum.ByModel[j]
		if x.In+x.Out != y.In+y.Out {
			return x.In+x.Out > y.In+y.Out
		}
		return x.Model+x.Prov < y.Model+y.Prov
	})
	return sum
}

// usageVisibleTo is the cut a user token gets. It is the snapshot's own rule
// (protected sessions are never a user's) and, on an --os-users host, the
// record must belong to the token's own OS-user room (Owner or Room).
func (s *Service) usageVisibleTo(ctx context.Context, who Identity) func(usageRecord) bool {
	p := s.protectionsFor(s.Collector.Snapshot(ctx).Sessions)
	return func(r usageRecord) bool {
		if usageRecordProtected(p, r) {
			return false
		}
		if who.OSUser == "" {
			return true
		}
		return r.Owner == who.OSUser || r.Room == who.OSUser
	}
}

// usageRecordProtected hides a protected session's rows and the rows of the
// sub-agents it launched.
func usageRecordProtected(p protections, r usageRecord) bool {
	return p.covers(r.SID) || (r.Parent != "" && p.covers(r.Parent))
}

// handleUsage answers GET /aiagent/api/usage?days=N. An admin sees every
// record; a user token sees its own (usageVisibleTo).
func (s *Service) handleUsage(c fiber.Ctx) error {
	days, err := strconv.Atoi(c.Query("days", strconv.Itoa(usageDefaultDays)))
	if err != nil {
		days = usageDefaultDays
	}
	who := identity(c)
	visible := func(usageRecord) bool { return true }
	if who.Role != RoleAdmin {
		visible = s.usageVisibleTo(c.Context(), who)
	}
	return c.JSON(okEnv(s.usageSummary(days, visible)))
}

// StartUsageLedger records the token deltas on every collector tick. The first
// tick comes one interval after start, and that tick also prunes the ledger
// (then again once a day). It stops with ctx. A failed write is logged and
// never breaks the snapshot.
func (s *Service) StartUsageLedger(ctx context.Context) {
	if s.Store == nil || s.Collector == nil {
		return
	}
	l := newUsageLedger(s.Store.dir)
	// the command ledger's start date is the day this release first ran
	cmds := s.commands()
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		t := time.NewTicker(usageLedgerTick)
		defer t.Stop()
		var pruned time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			now := usageNow()
			if pruned.IsZero() || now.Sub(pruned) >= 24*time.Hour {
				if err := l.prune(now); err != nil {
					log.Printf("usage ledger: prune: %v", err)
				}
				if err := cmds.prune(now); err != nil {
					log.Printf("command ledger: prune: %v", err)
				}
				pruned = now
			}
			if err := l.record(now, s.Collector.Snapshot(ctx).Sessions); err != nil {
				log.Printf("usage ledger: %v", err)
			}
		}
	}()
}
