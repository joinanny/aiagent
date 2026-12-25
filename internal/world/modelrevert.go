// internal/world/modelrevert.go
//
// A raised model goes back to the session's default when its task is really
// finished (owner, 2026-12-09), so the top model is paid for only while the
// hard work lasts.
//
// There is no timer. An earlier automatic downgrade caused trouble (sessions
// left overnight), so nothing here depends on how long a session has rested.
// (The quota-driven downgrade, quotadowngrade.go, is a separate, opt-in loop:
// it reuses this file's rested/revertModel/SetModel safety and state.)
// A live session whose model ranks above its default (modeltiers.go) is
// lowered at exactly two points:
//
//   - its context was cleared (the same Claude Code process shows a new
//     session id with no reply yet), or
//   - it handed its work in: a review was filed for it (`aiagent review`, the
//     review tool, a room's spool). The loop finds new reviews itself
//     (Collector.Reviews), because a review is filed by the CLI's own
//     process, which has no service to call; revertModelAfterHandIn marks a
//     session by hand for a caller inside the service.
//
// Either way the change waits until the session is resting: it never types
// into a session that is working, has a question on its screen or has a
// message waiting in the outbox. It never raises a model and leaves a model
// no tier names alone.
//
// How the model is changed, per CLI:
//
//   - Claude Code in a pane this service types into (relay, agcmd, managed):
//     `/model <default>`, the same line the web's model switch types
//     (Collector.SetModel). Applied "now".
//   - Claude Code in a terminal or VS Code, Codex and Antigravity: nothing is
//     typed. No command of Codex or Antigravity takes a model id on one line,
//     and a terminal is never typed into. The session is only told (Applied
//     "nextStart"): a session aiagent starts begins on the default model.
//
// Every return is audited (aiagent.modelRevert, intent + result) and kept in
// model-reverts.json; a session carries its latest one as modelRevert for a
// day, which the web and the app show as a notice.
package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/joinanny/aiagent/internal/audit"
)

const (
	modelRevertsFile = "model-reverts.json"
	modelRevertTick  = 15 * time.Second
	// a refused try (the pane shows no prompt) waits this long
	modelRevertRetry = 2 * time.Minute
	// how long a session carries the notice, and a hand-in waits for its
	// session to rest
	modelRevertKeep = 24 * time.Hour

	// a session's model is read from its latest reply; for this long after a
	// typed return, the same model there is still the reply from before it
	modelRevertSettle = 30 * time.Second

	revertNow       = "now"
	revertNextStart = "nextStart"
)

// ModelRevert is one return of a session's model to its default.
type ModelRevert struct {
	From string    `json:"from"`
	To   string    `json:"to"`
	At   time.Time `json:"at"`
	// Applied: "now" (typed into the running session) or "nextStart" (the
	// running model could not be changed safely; see the file comment).
	Applied string `json:"applied"`
	// Reason is "quota" for a lowering by the quota downgrade
	// (quotadowngrade.go); empty for a return to the default.
	Reason string `json:"reason,omitempty"`
}

type revertState struct {
	Reverts map[string]ModelRevert `json:"reverts"`
	// HandedIn is when each session last handed work in and has not been
	// looked at since.
	HandedIn map[string]time.Time `json:"handedIn,omitempty"`
	// JobDone are the sessions whose agent said the job is done (jobdone.go)
	// and that have not been dealt with yet; the time is the marker's.
	JobDone map[string]time.Time `json:"jobDone,omitempty"`
	// Reviews are the reviews already counted as a hand-in. nil on a first
	// run: the reviews found then are old news and lower nothing.
	Reviews map[string]bool `json:"reviews"`
	// ManualAt is when a person last set a session's model by hand; the quota
	// downgrade leaves that session alone for quotaManualHold after it.
	ManualAt map[string]time.Time `json:"manualAt,omitempty"`
}

// modelReverts serialises the loop and holds what is not worth a file.
type modelReverts struct {
	mu    sync.Mutex
	retry map[string]time.Time
	// seen is the model last observed in each Claude Code process, which
	// outlives /clear: the cleared session has no reply to read it from.
	seen map[string]seenModel
	// downRetry is when a refused quota downgrade may be tried again.
	downRetry map[string]time.Time
}

type seenModel struct{ sessionID, model string }

var modelRevertsMu sync.Mutex

func (c *Collector) modelRevertsPath() string {
	return filepath.Join(c.stateDir(), modelRevertsFile)
}

func (c *Collector) loadModelReverts() revertState {
	st := revertState{}
	if b, err := os.ReadFile(c.modelRevertsPath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Reverts == nil {
		st.Reverts = map[string]ModelRevert{}
	}
	if st.HandedIn == nil {
		st.HandedIn = map[string]time.Time{}
	}
	return st
}

func (c *Collector) saveModelReverts(st revertState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.stateDir(), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(c.modelRevertsPath(), b, 0o600)
}

// updateModelReverts changes the stored state under the file's lock.
func (c *Collector) updateModelReverts(fn func(*revertState)) (revertState, error) {
	modelRevertsMu.Lock()
	defer modelRevertsMu.Unlock()
	st := c.loadModelReverts()
	fn(&st)
	return st, c.saveModelReverts(st)
}

// markModelReverts puts each session's latest return on it, while it is fresh.
func (c *Collector) markModelReverts(sessions []Session) {
	b, err := os.ReadFile(c.modelRevertsPath())
	if err != nil {
		return
	}
	var st revertState
	if json.Unmarshal(b, &st) != nil {
		return
	}
	now := c.now()
	for i := range sessions {
		if r, ok := st.Reverts[sessions[i].SessionID]; ok && now.Sub(r.At) < modelRevertKeep && validModelName(r.From) && validModelName(r.To) {
			sessions[i].ModelRevert = &r
		}
	}
}

// modelSetOnWeb notes a model change a person made from the web or app: an
// earlier return's notice no longer describes the session, and a hand-in
// from before the change does not undo it.
func (s *Service) modelSetOnWeb(id string) {
	now := s.Collector.now()
	_, _ = s.Collector.updateModelReverts(func(st *revertState) {
		delete(st.Reverts, id)
		delete(st.HandedIn, id)
		if st.ManualAt == nil {
			st.ManualAt = map[string]time.Time{}
		}
		st.ManualAt[id] = now
	})
	s.Collector.invalidate()
}

// revertModelAfterHandIn marks a session as having handed its work in: its
// model goes back to the default as soon as the session rests. It types
// nothing itself, so it is safe to call from wherever a hand-in is noticed.
func (s *Service) revertModelAfterHandIn(sessionID string) {
	if s.Collector == nil || sessionID == "" {
		return
	}
	now := s.Collector.now()
	_, _ = s.Collector.updateModelReverts(func(st *revertState) { st.HandedIn[sessionID] = now })
}

// noteHandIns counts each review not seen before as a hand-in by its session
// and returns the state after it. A review names its session itself, so it
// counts only for a session of the home it was filed in.
func (s *Service) noteHandIns(sessions []Session) revertState {
	reviews := s.Collector.Reviews()
	homeOf := map[string]string{}
	for i := range sessions {
		homeOf[sessions[i].SessionID] = sessions[i].home
	}
	now := s.Collector.now()
	st, _ := s.Collector.updateModelReverts(func(st *revertState) {
		first := st.Reviews == nil
		seen := map[string]bool{}
		for _, r := range reviews {
			seen[r.ID] = true
			if first || st.Reviews[r.ID] {
				continue
			}
			if home, ok := homeOf[r.SessionID]; ok && (home == "" || home == r.home) {
				st.HandedIn[r.SessionID] = now
			}
		}
		st.Reviews = seen
		for id, at := range st.HandedIn {
			if now.Sub(at) > modelRevertKeep {
				delete(st.HandedIn, id)
			}
		}
		for id, r := range st.Reverts {
			if now.Sub(r.At) > 7*modelRevertKeep {
				delete(st.Reverts, id)
			}
		}
	})
	return st
}

func providerOfRuntime(runtime string) string {
	switch runtime {
	case "claudeCode":
		return "claude"
	case "codexCli":
		return "codex"
	case "agyCli":
		return "agy"
	}
	return ""
}

// rested: the session is live and its turn is finished; nothing is running
// in it and it waits for no answer.
func rested(ss *Session) bool {
	switch {
	case !ss.Live, ss.ReadOnly, ss.Prompt != nil, ss.turnInProgress:
		return false
	case ss.Status != StatusIdle && ss.Status != StatusCompleted:
		return false
	case ss.AgentState == "working", ss.AgentState == "blocked":
		return false
	}
	return true
}

// revertPlan decides, for a session at one of the two finished points, what
// its model (as last observed) goes back to and how; "" when it stays.
func revertPlan(ss *Session, model string, pol Policy, userRoom bool) (to, how string) {
	provider := providerOfRuntime(ss.RuntimeType)
	mid := pol.Defaults.midFor(provider, userRoom)
	def := modelRank(provider, mid, mid, pol.Tiers)
	if !modelIDRE.MatchString(mid) || def == 0 || modelRank(provider, model, mid, pol.Tiers) <= def {
		return "", ""
	}
	if provider == "claude" && typesInto(ss.MessageVia) {
		return mid, revertNow
	}
	return mid, revertNextStart
}

// StartModelReverts looks for finished points while the service is up.
func (s *Service) StartModelReverts(ctx context.Context) {
	if s.Collector == nil {
		return
	}
	go func() {
		t := time.NewTicker(modelRevertTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.Store.Enabled() {
					s.applyModelReverts(ctx)
				}
			}
		}
	}()
}

func (s *Service) applyModelReverts(ctx context.Context) {
	m := &s.reverts
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen == nil {
		m.seen, m.retry = map[string]seenModel{}, map[string]time.Time{}
	}
	c := s.Collector
	now := c.now()
	pol := s.LoadPolicy()
	sessions := c.Snapshot(ctx).Sessions
	st := s.noteHandIns(sessions)
	live := map[string]bool{}
	defer s.applyJobDones(ctx, sessions, now)
	for i := range sessions {
		ss := &sessions[i]
		if !ss.Live || ss.Room != "" {
			continue // a room's session is its own instance's to look after
		}
		model, cleared, proc := ss.Model, false, ""
		old, told := st.Reverts[ss.SessionID]
		if told && old.Applied == revertNow && model == old.From && (ss.LastEventAt == nil || ss.LastEventAt.Before(old.At.Add(modelRevertSettle))) {
			// the reply this model is read from is older than the return
			model = old.To
		}
		if ss.RuntimeType == "claudeCode" && ss.Pid > 0 && ss.procStart != "" {
			proc = procKey(ss.Pid, ss.procStart)
			live[proc] = true
			if w, ok := m.seen[proc]; ok && w.sessionID != ss.SessionID && model == "" {
				model, cleared = w.model, true
			} else if model != "" {
				m.seen[proc] = seenModel{ss.SessionID, model}
			}
		}
		_, handedIn := st.HandedIn[ss.SessionID]
		switch {
		case !cleared && !handedIn:
			continue // not a finished point: nothing else lowers a model
		case model == "", !rested(ss):
			continue
		case now.Before(m.retry[ss.SessionID]):
			continue
		case len(s.PendingFor(ss.SessionID)) > 0:
			continue
		}
		to, how := revertPlan(ss, model, pol, c.IsUserRoom)
		if to != "" && how == revertNow {
			to = c.offeredClaudeModel(to)
		}
		// a session that can only be told is told once per model
		again := told && how == revertNextStart && old.Applied == how && old.From == model && old.To == to
		if to != "" && !again {
			if err := s.revertModel(ctx, ss.SessionID, model, to, how); err != nil {
				m.retry[ss.SessionID] = now.Add(modelRevertRetry)
				continue
			}
		}
		delete(m.retry, ss.SessionID)
		if proc != "" {
			// the point is dealt with; the process now runs `to` if it was typed
			m.seen[proc] = seenModel{ss.SessionID, model}
			if to != "" && how == revertNow {
				m.seen[proc] = seenModel{ss.SessionID, to}
			}
		}
		_, _ = c.updateModelReverts(func(st *revertState) {
			delete(st.HandedIn, ss.SessionID)
			if to != "" && !again {
				st.Reverts[ss.SessionID] = ModelRevert{From: model, To: to, At: now, Applied: how}
			}
		})
		c.invalidate()
	}
	for proc := range m.seen {
		if !live[proc] {
			delete(m.seen, proc)
		}
	}
}

// revertModel lowers one session's model (how == revertNow) or only records
// that it will start on the default, with an audit intent before and a result
// after. No intent, no typing — as mutate.
func (s *Service) revertModel(ctx context.Context, id, from, to, how string) error {
	return s.changeModel(ctx, "aiagent.modelRevert", "model-revert", id, from, to, how)
}

// changeModel is revertModel under the audit name of its caller. The audit
// record holds a hash of the parameters, never a key or a token.
func (s *Service) changeModel(ctx context.Context, rpc, sub, id, from, to, how string) error {
	ph := paramsHash(id, from, to, how)
	if s.Auditor != nil {
		if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: sub, ParamsHash: ph}); err != nil {
			return err
		}
	}
	var err error
	if how == revertNow {
		_, err = s.Collector.SetModel(ctx, id, to)
	}
	if s.Auditor != nil {
		rec := audit.Record{Event: "result", RPC: rpc, AdminSub: sub, ParamsHash: ph, Result: "ok"}
		if err != nil {
			rec.Result, rec.Err = "error", trimErr(err.Error())
		}
		_ = s.Auditor.Write(rec)
	}
	return err
}
