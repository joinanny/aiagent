// internal/world/quotadowngrade.go
//
// Automatic model downgrade by plan quota (owner, 2026-12-16). An earlier one,
// removed in v0.45.0, stopped sessions that then could not be woken and left
// sessions overnight. This one is safe by its rules:
//
//  1. A session is changed only while it RESTS (rested, modelrevert.go): never
//     working, never with a question on its screen, never with a message
//     waiting in the outbox. A hand-in in flight is a working session (its
//     turn is not over), so it is not touched either.
//  2. It NEVER types /clear. Context is cleared only by `aiagent job-done` and
//     the hand-in paths.
//  3. It only lowers a Claude model to the policy's small tier (Tiers), never
//     raises one, and leaves a model no tier names alone.
//  4. Off unless the admin sets quotaDowngrade (policy.json or
//     POST /policy/quota-downgrade).
//
// The cue ("downgrade now") is the Claude budget mode of the quota feed
// (quotafeed.go) being tight or stop, OR the 7-day used percent being at or
// above the policy's quotaDowngradePct when that is set; either one is enough.
// A reading that is stale (budget mode unknown) is no cue.
//
// A model a person set by hand (the web's model switch, or a raise typed in the
// pane after a downgrade) is left alone for quotaManualHold. A user room's
// instance never runs this: the host admin's switch and quota are the host's.
// Only a Claude session aiagent can type into is lowered (the same test as the
// revert); a terminal or VS Code session is never typed into and not told.
package world

import (
	"context"
	"time"
)

const (
	quotaDowngradeTick = time.Minute
	// a person's own model choice stands for this long
	quotaManualHold = 6 * time.Hour
)

// quotaDowngradeNow decides, from the policy and the Claude reading, whether
// resting sessions should go down to the small tier.
func quotaDowngradeNow(pol Policy, feed quotaFeedCLI, ok bool) bool {
	if !pol.QuotaDowngrade || !ok || feed.Budget.Mode == "unknown" || feed.Budget.Mode == "" {
		return false
	}
	switch feed.Budget.Mode {
	case "tight", "stop":
		return true
	}
	return pol.QuotaDowngradePct > 0 && feed.SevenDay != nil && feed.SevenDay.UsedPercent >= pol.QuotaDowngradePct
}

// StartQuotaDowngrade runs the downgrade check every minute while the service
// is up. It does nothing unless the admin turned the switch on.
func (s *Service) StartQuotaDowngrade(ctx context.Context) {
	if s.Collector == nil {
		return
	}
	go func() {
		t := time.NewTicker(quotaDowngradeTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.Store.Enabled() {
					s.applyQuotaDowngrade(ctx)
				}
			}
		}
	}()
}

func (s *Service) applyQuotaDowngrade(ctx context.Context) {
	c := s.Collector
	if c == nil || c.IsUserRoom {
		return
	}
	pol := s.LoadPolicy()
	if !pol.QuotaDowngrade {
		return
	}
	now := c.now()
	snap := c.Snapshot(ctx)
	feed, ok := buildQuotaFeed(snap.Quotas, now)["claude"]
	if !quotaDowngradeNow(pol, feed, ok) {
		return
	}
	_, small := pol.Tiers.of("claude")
	mid := pol.Defaults.midFor("claude", false)
	if !modelIDRE.MatchString(small) || !modelIDRE.MatchString(mid) {
		return
	}

	m := &s.reverts
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen == nil {
		m.seen, m.retry = map[string]seenModel{}, map[string]time.Time{}
	}
	if m.downRetry == nil {
		m.downRetry = map[string]time.Time{}
	}
	st, _ := c.updateModelReverts(func(st *revertState) {
		for id, at := range st.ManualAt {
			if now.Sub(at) > quotaManualHold {
				delete(st.ManualAt, id)
			}
		}
	})
	for i := range snap.Sessions {
		ss := &snap.Sessions[i]
		id := ss.SessionID
		if !ss.Live || ss.Room != "" || ss.RuntimeType != "claudeCode" || !typesInto(ss.MessageVia) {
			continue
		}
		model := ss.Model
		old, told := st.Reverts[id]
		if told && old.Applied == revertNow && model == old.From && (ss.LastEventAt == nil || ss.LastEventAt.Before(old.At.Add(modelRevertSettle))) {
			model = old.To // the reply this model is read from is older than the change
		}
		if at, held := st.ManualAt[id]; held && now.Sub(at) < quotaManualHold {
			continue
		}
		if told && old.Reason == "quota" && model != "" && model != old.To && modelRank("claude", model, mid, pol.Tiers) > 1 {
			// raised again after a downgrade (typed in the pane): a person's choice
			_, _ = c.updateModelReverts(func(st *revertState) {
				if st.ManualAt == nil {
					st.ManualAt = map[string]time.Time{}
				}
				st.ManualAt[id] = now
			})
			continue
		}
		switch {
		case model == "", modelRank("claude", model, mid, pol.Tiers) <= 1:
			continue // unknown to every tier, or already small: never raised
		case !rested(ss), now.Before(m.downRetry[id]), len(s.PendingFor(id)) > 0:
			continue
		}
		if err := s.changeModel(ctx, "aiagent.quotaDowngrade", "quota-downgrade", id, model, small, revertNow); err != nil {
			m.downRetry[id] = now.Add(modelRevertRetry)
			continue
		}
		delete(m.downRetry, id)
		if ss.Pid > 0 && ss.procStart != "" {
			// the process now runs the small model: a later /clear must not
			// read the old one and "return" it upward
			m.seen[procKey(ss.Pid, ss.procStart)] = seenModel{id, small}
		}
		_, _ = c.updateModelReverts(func(st *revertState) {
			delete(st.HandedIn, id)
			st.Reverts[id] = ModelRevert{From: model, To: small, At: now, Applied: revertNow, Reason: "quota"}
		})
		c.invalidate()
	}
}

// SetQuotaDowngrade stores the admin's quotaDowngrade switch and the optional
// 7-day percent line (0 = unset).
func (s *Service) SetQuotaDowngrade(on bool, pct float64) (Policy, error) {
	if pct < 0 || pct > 100 {
		return Policy{}, &APIError{400, "AIAGENT_BAD_REQUEST", "thresholdPct ต้องเป็น 0–100 (0 = ไม่ใช้)"}
	}
	policyMu.Lock()
	defer policyMu.Unlock()
	p := s.LoadPolicy()
	now := time.Now().UTC()
	p.QuotaDowngrade, p.QuotaDowngradePct, p.ChangedAt = on, pct, &now
	return p, s.savePolicy(p)
}
