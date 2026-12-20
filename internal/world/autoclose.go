// internal/world/autoclose.go
//
// Taking finished sessions off aiagent's lists (owner, 2026-12-06: helper
// sessions stayed in the system, and a stopped session aiagent did not open
// could not be removed anywhere).
//
// A removed session is written to session-dismissed.json and left out of
// every snapshot while it is not running; its transcript stays on disk, and
// it is back (the record dropped) as soon as it runs again. The admin removes
// one with POST /sessions/:id/remove; a child session (one with a parent) is
// closed by itself: off the lists once its process is gone, and stopped first
// when it has rested (idle or done, no question waiting) for closeChildAfter.
// A child at work or waiting on a person is never touched. Each close is
// audited as aiagent.autoClose.
package world

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/hotkhwan/aiagent/internal/audit"
)

const (
	dismissedFile   = "session-dismissed.json"
	closeChildAfter = 30 * time.Minute
	closeTick       = time.Minute
	// a stop that failed is not tried again for this long (no audit line a minute)
	closeRetryAfter = time.Hour
	// a record older than this is dropped: the session has left the day's
	// history by then anyway
	dismissedKeep = 7 * 24 * time.Hour

	closeRemove = "remove"
	closeStop   = "stop"
)

var dismissMu sync.Mutex

func (c *Collector) dismissedPath() string { return filepath.Join(c.stateDir(), dismissedFile) }

func (c *Collector) dismissals() map[string]string {
	m := map[string]string{}
	if c.stateDir() == "" {
		return m
	}
	if b, err := os.ReadFile(c.dismissedPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// setDismissed records (on) or forgets (off) that the session was removed.
func (c *Collector) setDismissed(ids []string, on bool) error {
	dismissMu.Lock()
	defer dismissMu.Unlock()
	m := c.dismissals()
	now := c.now()
	for id, at := range m {
		if t, err := time.Parse(time.RFC3339, at); err != nil || now.Sub(t) > dismissedKeep {
			delete(m, id)
		}
	}
	for _, id := range ids {
		if on {
			m[id] = now.UTC().Format(time.RFC3339)
		} else {
			delete(m, id)
		}
	}
	b, _ := json.Marshal(m)
	if err := os.MkdirAll(c.stateDir(), 0o700); err != nil {
		return err
	}
	tmp := c.dismissedPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.dismissedPath())
}

// dropDismissed leaves removed sessions out of a snapshot; one that runs
// again is kept and its record dropped.
func (c *Collector) dropDismissed(sessions []Session) []Session {
	gone := c.dismissals()
	if len(gone) == 0 {
		return sessions
	}
	var back []string
	kept := sessions[:0]
	for _, ss := range sessions {
		if _, ok := gone[ss.SessionID]; ok {
			if !ss.Live {
				continue
			}
			back = append(back, ss.SessionID)
		}
		kept = append(kept, ss)
	}
	if len(back) > 0 {
		if err := c.setDismissed(back, false); err != nil {
			log.Printf("sessions: %v", err)
		}
	}
	return kept
}

// removeStopped takes a stopped session that aiagent did not open off the
// lists (RemoveEnded handles the ones it did).
func (c *Collector) removeStopped(ctx context.Context, id string) error {
	c.invalidate()
	for _, ss := range c.Snapshot(ctx).Sessions {
		if ss.SessionID != id {
			continue
		}
		if ss.Live {
			return ErrConflict(sessionLabel(&ss) + " ยังทำงานอยู่ ใช้ปุ่มหยุดแทน")
		}
		if err := c.setDismissed([]string{id}, true); err != nil {
			return err
		}
		c.invalidate()
		return nil
	}
	return ErrNotFound("ไม่พบ session นี้")
}

// closeAction says what auto-close does with a child session now: take it
// off the lists (its process is gone), stop it (at rest long enough), or
// nothing ("").
func closeAction(ss Session, now time.Time) string {
	if !ss.Live {
		return closeRemove
	}
	if ss.Status != StatusIdle && ss.Status != StatusCompleted {
		return "" // at work, or waiting on a person
	}
	if ss.Prompt != nil || ss.AgentState == "blocked" || ss.LastEventAt == nil {
		return ""
	}
	if now.Sub(*ss.LastEventAt) < closeChildAfter {
		return ""
	}
	return closeStop
}

// stopChild stops a resting child: through its own stop when it has one
// (Collector.Stop), otherwise by closing the tmux session it runs in, and
// only when that tmux session holds this one agent and nothing else (an
// admin session's helper opened with tmux new-session).
func (s *Service) stopChild(ctx context.Context, id string, sessions []Session) (string, error) {
	how, err := s.Collector.Stop(ctx, id)
	if err == nil {
		return how, nil
	}
	var ss *Session
	for i := range sessions {
		if sessions[i].SessionID == id {
			ss = &sessions[i]
		}
	}
	if ss == nil || !ss.Live || ss.Pid <= 1 {
		return "", err
	}
	c := s.Collector
	pt := c.readProcTable(ctx)
	panes := c.tmuxPanes(ctx)
	name := ""
	for _, p := range panes {
		if p.pid > 1 && pt.descendsFrom(ss.Pid, p.pid) {
			name = p.session
		}
	}
	if name == "" {
		return c.stopOrphan(ctx, ss, pt, panes, err)
	}
	n := 0
	for _, p := range panes {
		if p.session != name {
			continue
		}
		n++
		for _, o := range sessions {
			if o.SessionID != id && o.Live && o.Pid > 1 && pt.descendsFrom(o.Pid, p.pid) {
				return "", ErrConflict("tmux " + name + " มี agent อื่นอยู่ด้วย ไม่ปิด")
			}
		}
	}
	if n != 1 {
		return "", ErrConflict("tmux " + name + " มีหลายหน้าต่าง ไม่ปิด")
	}
	if out, kerr := c.tmux(ctx, "kill-session", "-t", "="+name); kerr != nil {
		return "", &APIError{statusShown, "AIAGENT_STOP_FAILED", "ปิด tmux ไม่สำเร็จ: " + trimErr(out)}
	}
	c.invalidate()
	return "tmux kill-session " + name, nil
}

// stopOrphan stops a child left running after its tmux session was closed:
// its parent is the tmux server and no pane holds it, so nobody can type to
// it. SIGTERM goes to its own pid, and only while that pid is still the
// process the session was seen with (same start time). Anything else is left
// as it is, with why (orig).
func (c *Collector) stopOrphan(ctx context.Context, ss *Session, pt procTable, panes []parentPane, orig error) (string, error) {
	pp, ok := pt[pt.parent(ss.Pid)]
	if !ok || len(pp.argv) == 0 || filepath.Base(pp.argv[0]) != "tmux" {
		return "", orig
	}
	for _, p := range panes {
		if p.pid == ss.Pid {
			return "", orig
		}
	}
	if ss.procStart != "" {
		if st, ok := pt.startTime(ss.Pid); !ok || st != ss.procStart {
			return "", orig
		}
	}
	pid := strconv.Itoa(ss.Pid)
	if out, err := c.Runner.Run(ctx, "kill", "-TERM", pid); err != nil {
		return "", &APIError{statusShown, "AIAGENT_STOP_FAILED", "หยุดไม่สำเร็จ: " + trimErr(string(out))}
	}
	c.invalidate()
	return "kill -TERM " + pid, nil
}

// StartAutoClose closes finished child sessions once a minute.
func (s *Service) StartAutoClose(ctx context.Context) {
	go func() {
		t := time.NewTicker(closeTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.AutoCloseTick(ctx)
			}
		}
	}()
}

// AutoCloseTick closes every finished child session once.
func (s *Service) AutoCloseTick(ctx context.Context) {
	s.Collector.invalidate()
	snap := s.Collector.Snapshot(ctx)
	parents := s.Collector.SessionParents()
	now := s.Collector.now()
	stop := s.closeStopFn
	if stop == nil {
		stop = func(ctx context.Context, id string) (string, error) { return s.stopChild(ctx, id, snap.Sessions) }
	}
	var gone []string
	for _, ss := range snap.Sessions {
		if _, child := topOf(snap.Sessions, parents, ss.SessionID); !child {
			continue
		}
		act := closeAction(ss, now)
		if act == "" {
			continue
		}
		s.closeMu.Lock()
		failed, tried := s.closeFailed[ss.SessionID]
		s.closeMu.Unlock()
		if tried && now.Sub(failed) < closeRetryAfter {
			continue
		}
		ph := paramsHash(ss.SessionID, act)
		if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: "aiagent.autoClose", AdminSub: "aiagent", ParamsHash: ph}); err != nil {
			log.Printf("auto-close: no audit, nothing closed: %v", err)
			return
		}
		var err error
		if act == closeStop {
			_, err = stop(ctx, ss.SessionID)
		} else {
			gone = append(gone, ss.SessionID)
			err = s.Collector.setDismissed([]string{ss.SessionID}, true)
		}
		rec := audit.Record{Event: "result", RPC: "aiagent.autoClose", AdminSub: "aiagent", ParamsHash: ph, Result: "ok"}
		if err != nil {
			rec.Result, rec.Err = "error", err.Error()
			log.Printf("auto-close: %s %s: %v", act, shortID(ss.SessionID), err)
			s.closeMu.Lock()
			if s.closeFailed == nil {
				s.closeFailed = map[string]time.Time{}
			}
			s.closeFailed[ss.SessionID] = now
			s.closeMu.Unlock()
		}
		_ = s.Auditor.Write(rec)
	}
	if len(gone) > 0 {
		s.Collector.invalidate()
	}
}
