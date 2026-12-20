// internal/world/jobdone.go
//
// Ending a job without the web or the app (owner, 2026-12-10). The agent
// writes HANDOFF.md, files its review, then runs `aiagent job-done`. That
// leaves a marker in the room's spool (roomspool.go); the room's own service
// notes the session as done, and when the session is at rest it types /clear
// into it. The model then goes back to the default by the existing return
// (modelrevert.go: a cleared context is a finished point), audited and shown
// as the modelRevert notice.
//
// Rules: nothing is typed into a session that is working, has a question on
// its screen, has a message waiting in the outbox, or is not in a pane this
// service types into; a marker is honoured once, and not when older than
// jobDoneMaxAge. No hook calls this: a Stop hook fires on every turn, which
// would clear a session in the middle of a job.
//
// Per CLI: only Claude Code in a pane of ours can be cleared. Codex and
// Antigravity have no command aiagent can type that clears them, and a
// terminal is never typed into, so for them the job end only returns the
// model for their next start (Applied "nextStart"); the context stays until
// they start a new session.
package world

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/hotkhwan/aiagent/internal/audit"
)

const (
	jobDoneMaxAge = 10 * time.Minute
	jobDoneRetry  = 2 * time.Minute
)

type jobDoneRequest struct {
	SessionID string `json:"sessionId"`
}

// SpoolJobDone leaves a job-done marker for the room's instance.
func SpoolJobDone(home, sessionID string) (string, error) {
	if sessionID == "" || !spoolSessionRE.MatchString(sessionID) {
		return "", errors.New("job-done needs this session's id (--session, or CLAUDE_CODE_SESSION_ID)")
	}
	b, _ := json.Marshal(jobDoneRequest{SessionID: sessionID})
	return spoolPut(home, "jobdone", b)
}

// noteJobDone records that the session's agent said its job is done. A second
// marker for the same session is the same idle moment.
func (s *Service) noteJobDone(sessionID string, at time.Time) {
	if s.Collector == nil || sessionID == "" {
		return
	}
	_, _ = s.Collector.updateModelReverts(func(st *revertState) {
		if st.JobDone == nil {
			st.JobDone = map[string]time.Time{}
		}
		if old, ok := st.JobDone[sessionID]; !ok || at.After(old) {
			st.JobDone[sessionID] = at
		}
	})
}

func (s *Service) spoolJobDone(sp, in *os.Root, name string, e spoolEntry, now time.Time) {
	id := e.id
	b, _, err := readOwnFile(in, name, 1<<10)
	if errors.Is(err, errSpoolUnsafe) {
		_ = spoolAnswer(sp, in, name, SpoolReply{ID: id, Error: "the request is not a plain file of this room"})
		_ = in.Remove(name)
		return
	}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			_ = spoolAnswer(sp, in, name, SpoolReply{ID: id, Error: "the request is unreadable"})
		}
		return
	}
	if s.spoolAudit("intent", "aiagent.spoolJobDone", id, nil) != nil {
		return
	}
	var req jobDoneRequest
	switch {
	case json.Unmarshal(b, &req) != nil || req.SessionID == "" || !spoolSessionRE.MatchString(req.SessionID):
		err = errors.New("the request names no session")
	case now.Sub(e.fi.ModTime()) > jobDoneMaxAge:
		err = errors.New("the marker is older than 10 minutes and was ignored")
	default:
		s.noteJobDone(req.SessionID, e.fi.ModTime())
	}
	_ = s.spoolAudit("result", "aiagent.spoolJobDone", id, err)
	reply := SpoolReply{ID: id}
	if err != nil {
		reply.Error = err.Error()
	}
	_ = spoolAnswer(sp, in, name, reply)
}

// applyJobDones deals with the sessions that are done, at rest, from the
// model-return loop (its lock is held).
func (s *Service) applyJobDones(ctx context.Context, sessions []Session, now time.Time) {
	c := s.Collector
	st := c.loadModelReverts()
	if len(st.JobDone) == 0 {
		return
	}
	m := &s.reverts
	for id, at := range st.JobDone {
		if now.Sub(at) > jobDoneMaxAge {
			s.auditJobDone(id, "expired", nil)
			s.dropJobDone(id)
			continue
		}
		var ss *Session
		for i := range sessions {
			if sessions[i].SessionID == id && sessions[i].Live && sessions[i].Room == "" {
				ss = &sessions[i]
			}
		}
		if ss == nil || !rested(ss) || now.Before(m.retry["jd:"+id]) || len(s.PendingFor(id)) > 0 {
			continue
		}
		if ss.RuntimeType == "claudeCode" && typesInto(ss.MessageVia) {
			if err := s.auditJobDone(id, "clear", func() error {
				_, err := c.SendToSession(ctx, id, "/clear")
				return err
			}); err != nil {
				m.retry["jd:"+id] = now.Add(jobDoneRetry)
				continue
			}
		} else {
			// cannot be cleared from here: only its model goes back, at the next start
			s.revertModelAfterHandIn(id)
			_ = s.auditJobDone(id, "nextStart", nil)
		}
		s.dropJobDone(id)
		c.invalidate()
	}
}

func (s *Service) dropJobDone(id string) {
	_, _ = s.Collector.updateModelReverts(func(st *revertState) { delete(st.JobDone, id) })
}

// auditJobDone writes the intent, runs do (if any), then the result. No
// intent, no typing.
func (s *Service) auditJobDone(id, how string, do func() error) error {
	const rpc = "aiagent.jobDone"
	ph := paramsHash(id, how)
	if s.Auditor != nil {
		if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: "job-done", ParamsHash: ph}); err != nil {
			return err
		}
	}
	var err error
	if do != nil {
		err = do()
	}
	if s.Auditor != nil {
		rec := audit.Record{Event: "result", RPC: rpc, AdminSub: "job-done", ParamsHash: ph, Result: "ok"}
		if err != nil {
			rec.Result, rec.Err = "error", trimErr(err.Error())
		}
		_ = s.Auditor.Write(rec)
	}
	if err != nil {
		return fmt.Errorf("job done %s: %w", how, err)
	}
	return nil
}
