package world

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"time"
)

// quota.json is /run/aiagent-room/quota.json: the plan numbers every room may
// read (numbers only, no account names, no sources) plus a budget mode the
// token-budget skill acts on.

const (
	quotaFeedStale   = 30 * time.Minute
	quotaFeedRefresh = time.Minute
)

type quotaFeedWindow struct {
	UsedPercent float64    `json:"usedPercent"`
	ResetsAt    *time.Time `json:"resetsAt,omitempty"`
}

type quotaFeedBudget struct {
	PaceSevenDay float64 `json:"paceSevenDay"`
	Ahead        float64 `json:"ahead"`
	Mode         string  `json:"mode"`
}

type quotaFeedCLI struct {
	FiveHour   *quotaFeedWindow `json:"fiveHour,omitempty"`
	SevenDay   *quotaFeedWindow `json:"sevenDay,omitempty"`
	ObservedAt time.Time        `json:"observedAt"`
	Budget     quotaFeedBudget  `json:"budget"`
}

// budgetInput is what the mode rule reads. Nil means the window has no reading.
type budgetInput struct {
	FiveHour, SevenDay *float64
	Ahead              *float64 // seven-day used% minus elapsed%, may be negative
	Age                time.Duration
}

// budgetMode is the one rule for how much work a session may start:
// stop, tight, careful, normal, or unknown (stale or no numbers).
func budgetMode(in budgetInput) string {
	if in.Age > quotaFeedStale || (in.FiveHour == nil && in.SevenDay == nil) {
		return "unknown"
	}
	ge := func(v *float64, n float64) bool { return v != nil && *v >= n }
	switch {
	case ge(in.FiveHour, 95) || ge(in.SevenDay, 95):
		return "stop"
	case ge(in.FiveHour, 85) || ge(in.SevenDay, 88) || ge(in.Ahead, 20):
		return "tight"
	case ge(in.FiveHour, 70) || ge(in.SevenDay, 75) || ge(in.Ahead, 10):
		return "careful"
	}
	return "normal"
}

// buildQuotaFeed groups actual readings per CLI (claude, codex, agy); a CLI
// with no actual reading is left out.
func buildQuotaFeed(qs []Quota, now time.Time) map[string]quotaFeedCLI {
	cli := map[string]string{"anthropic": "claude", "openai": "codex", "google": "agy"}
	out := map[string]quotaFeedCLI{}
	for _, q := range qs {
		name, ok := cli[q.ProviderID]
		if !ok || q.Confidence != "actual" || q.UsedPercent == nil || q.ObservedAt == nil {
			continue
		}
		e := out[name]
		w := &quotaFeedWindow{UsedPercent: *q.UsedPercent, ResetsAt: q.ResetsAt}
		switch q.WindowMinutes {
		case 300:
			e.FiveHour = w
		case weeklyMinutes:
			e.SevenDay = w
		default:
			continue
		}
		if q.ObservedAt.After(e.ObservedAt) {
			e.ObservedAt = *q.ObservedAt
		}
		out[name] = e
	}
	for name, e := range out {
		in := budgetInput{Age: now.Sub(e.ObservedAt)}
		if e.FiveHour != nil {
			in.FiveHour = &e.FiveHour.UsedPercent
		}
		if e.SevenDay != nil {
			in.SevenDay = &e.SevenDay.UsedPercent
			if e.SevenDay.ResetsAt != nil {
				left := e.SevenDay.ResetsAt.Sub(now).Minutes()
				pace := (1 - left/weeklyMinutes) * 100
				pace = max(0, min(pace, 100))
				ahead := e.SevenDay.UsedPercent - pace
				e.Budget.PaceSevenDay, e.Budget.Ahead = pace, ahead
				in.Ahead = &ahead
			}
		}
		e.Budget.Mode = budgetMode(in)
		out[name] = e
	}
	return out
}

// writeQuotaFeed publishes quota.json for the rooms (atomic, 0644).
func (s *Service) writeQuotaFeed(qs []Quota, now time.Time) {
	if s.OSUsers == nil || s.OSUsers.ModelDir == "" {
		return
	}
	raw, err := json.Marshal(buildQuotaFeed(qs, now))
	if err != nil {
		return
	}
	roomFilesMu.Lock()
	defer roomFilesMu.Unlock()
	if err := writeFileAtomic(filepath.Join(s.OSUsers.ModelDir, "quota.json"), append(raw, '\n'), 0o644); err != nil {
		log.Printf("room quota: %v", err)
	}
}

// StartQuotaFeed refreshes quota.json every minute, so a stale reading turns
// the mode to "unknown" on its own.
func (s *Service) StartQuotaFeed(ctx context.Context) {
	if s.OSUsers == nil || s.Collector == nil {
		return
	}
	s.writeQuotaFeed(s.Collector.Snapshot(ctx).Quotas, time.Now())
	go func() {
		t := time.NewTicker(quotaFeedRefresh)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.writeQuotaFeed(s.Collector.Snapshot(ctx).Quotas, time.Now())
			}
		}
	}()
}
