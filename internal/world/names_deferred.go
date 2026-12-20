// internal/world/names_deferred.go
//
// A web rename that waits for the CLI.
//
// Renaming a session that is not running (or is busy) could only store a web
// alias, and the CLI kept its old name: when the session ran again the web and
// Claude Code disagreed for good (owner, 2026-12-03). Such an alias is now kept
// Pending, and typed in with the same `/rename` the direct path uses
// (Collector.RenameInCLI) the first time the session can safely take it:
//
//   - right after a Resume from the web (handleResume), and
//   - on a slow poll, which also covers a wake by message and a session the
//     owner started again some other way.
//
// "Safely" is strict: a live Claude Code session, idle, with no question on
// its screen, reached through a pane this service types into itself (relay,
// agcmd, managed). A terminal or VS Code session is never typed into, and a
// channel session is left alone too: a channel delivers a message to the
// model, not a command line. The alias simply keeps waiting.
//
// An alias stored before 1.15.0 has no Pending mark. It counts as pending
// (legacyRename) while the CLI still has the name it was chosen over, and only
// for a session that is ready now: a finished session lists a placeholder,
// not the CLI's name, so there is nothing to compare until it runs.
//
// It is typed in once. After that the entry stays as an ordinary alias over
// the CLI's old name, so the web keeps showing the new name until Claude Code
// reports it, and then steps aside as names.go describes.
package world

import (
	"context"
	"sync"
	"time"

	"github.com/hotkhwan/aiagent/internal/audit"
)

const (
	// deferredRenameTick is how often waiting renames are looked at.
	deferredRenameTick = 15 * time.Second
	// deferredRenameRetry is the pause after a refused try (the relay found
	// no prompt, the session is held elsewhere), so a stuck session does not
	// fill the audit log with a try every tick.
	deferredRenameRetry = 2 * time.Minute
)

// deferredRenames serialises the typing, so a poll and a Resume never type
// the same rename twice, and remembers when a refused one may try again.
type deferredRenames struct {
	mu    sync.Mutex
	retry map[string]time.Time
}

// typesInto: the ways of reaching a session that type into a pane this
// service owns and can read back (relay.go decideMessage).
func typesInto(via string) bool {
	return via == "relay" || via == "agcmd" || via == "managed"
}

// canDeferRename: a Claude Code session that will be able to take /rename
// later — finished and resumable from here, or live in a pane of ours but not
// ready right now. A terminal or VS Code session is not one: nothing will
// ever type into it from here, and the web must not promise otherwise.
func canDeferRename(ss *Session) bool {
	if ss == nil || ss.RuntimeType != "claudeCode" || ss.ReadOnly {
		return false
	}
	return ss.Resumable || (ss.Live && typesInto(ss.MessageVia))
}

// legacyRename: an alias from before 1.15.0, never offered to the CLI.
// Without the CLI name it was chosen over there is no evidence the CLI still
// holds the old name, so such an entry is left alone.
func (a nameAlias) legacyRename() bool {
	return !a.Pending && !a.Settled && a.Over != "" && a.Alias != a.Over
}

// readyForRename: the session can take /rename now without it landing in
// the middle of work or on a question.
func readyForRename(ss *Session) bool {
	switch {
	case ss == nil, !ss.Live, ss.RuntimeType != "claudeCode", ss.ReadOnly:
		return false
	case !typesInto(ss.MessageVia):
		return false
	case ss.Prompt != nil, ss.turnInProgress:
		return false
	case ss.Status == StatusRunning, ss.Status == StatusNeedsInput:
		return false
	case ss.AgentState == "working", ss.AgentState == "blocked":
		return false
	}
	return true
}

// StartDeferredRenames looks at waiting renames while the service is up.
func (s *Service) StartDeferredRenames(ctx context.Context) {
	if s.Collector == nil {
		return
	}
	go func() {
		t := time.NewTicker(deferredRenameTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.Store.Enabled() {
					s.applyDeferredRenames(ctx)
				}
			}
		}
	}()
}

// applyDeferredRenames types every waiting rename whose session is ready.
func (s *Service) applyDeferredRenames(ctx context.Context) {
	s.applyDeferred(ctx, "")
}

// applyDeferredRename does the same for one session, from a fresh snapshot:
// what handleResume calls once the session is started.
func (s *Service) applyDeferredRename(ctx context.Context, id string) {
	s.applyDeferred(ctx, id)
}

func (s *Service) applyDeferred(ctx context.Context, only string) {
	s.renames.mu.Lock()
	defer s.renames.mu.Unlock()
	names := s.loadNames()
	waiting := false
	for _, a := range names {
		waiting = waiting || a.Pending || a.legacyRename()
	}
	if !waiting {
		return
	}
	if only != "" {
		s.Collector.invalidate()
	}
	sessions := s.Collector.Snapshot(ctx).Sessions
	now := s.Collector.now()
	for i := range sessions {
		ss := &sessions[i]
		if only != "" && ss.SessionID != only {
			continue
		}
		// under its own id, or under the job it belongs to (names.go lookup)
		key, a, ok := names.lookup(ss)
		if !ok {
			continue
		}
		cli := ss.DisplayName // the CLI's own name: no alias is applied here
		switch {
		case a.Pending:
		case !a.legacyRename(), !readyForRename(ss):
			continue
		}
		switch {
		case a.Over != "" && a.Over != cli:
			// renamed in the CLI since: that is newer, and it wins
			s.settleRename(key, a.Alias, a.Over)
			continue
		case cli == a.Alias:
			s.settleRename(key, a.Alias, cli)
			continue
		case !readyForRename(ss):
			continue
		case now.Before(s.renames.retry[ss.SessionID]):
			continue
		}
		if err := s.typeDeferredRename(ctx, ss.SessionID, a.Alias); err != nil {
			if s.renames.retry == nil {
				s.renames.retry = map[string]time.Time{}
			}
			s.renames.retry[ss.SessionID] = now.Add(deferredRenameRetry)
			continue
		}
		delete(s.renames.retry, ss.SessionID)
		s.settleRename(key, a.Alias, cli)
	}
}

// typeDeferredRename types /rename the way handleSessionName does, with an
// audit intent before and a result after. No intent, no typing — as mutate.
// Only the session id is hashed into the record, never the name.
func (s *Service) typeDeferredRename(ctx context.Context, id, name string) error {
	const rpc = "aiagent.renameSessionDeferred"
	// The name was cleaned when it was set, but it is read back from a file
	// now: clean it again, so nothing but one plain line is ever typed.
	clean, err := cleanSessionName(name)
	if err != nil || clean != name || clean == "" {
		return ErrBadRequest("ชื่อที่รอเปลี่ยนใช้ไม่ได้")
	}
	ph := paramsHash(id)
	if s.Auditor != nil {
		if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: "deferred-rename", ParamsHash: ph}); err != nil {
			return err
		}
	}
	_, err = s.Collector.RenameInCLI(ctx, id, name)
	if s.Auditor != nil {
		rec := audit.Record{Event: "result", RPC: rpc, AdminSub: "deferred-rename", ParamsHash: ph, Result: "ok"}
		if err != nil {
			rec.Result, rec.Err = "error", trimErr(err.Error())
		}
		_ = s.Auditor.Write(rec)
	}
	return err
}

// settleRename marks a waiting rename done: it is no longer typed, and stays
// as an alias over the CLI name `over`. Nothing changes when the operator has
// chosen another name (or cleared it) in the meantime.
func (s *Service) settleRename(id, alias, over string) {
	namesMu.Lock()
	defer namesMu.Unlock()
	names := s.loadNames()
	a, ok := names[id]
	if !ok || a.Settled || a.Alias != alias {
		return
	}
	names[id] = nameAlias{Alias: alias, Over: over, Settled: true, Job: a.Job}
	if s.saveNames(names) == nil {
		s.Collector.invalidate()
	}
}
