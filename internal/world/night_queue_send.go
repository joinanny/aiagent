// internal/world/night_queue_send.go
//
// The night queue's own tick. A task is marked running on disk before its text
// is typed. A send that certainly typed nothing goes back to approved; any
// other one that did not clearly succeed is failed and never sent again by the
// service: a task typed twice is worse than one the admin has to check.
package world

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joinanny/aiagent/internal/audit"
)

// SourceNightQueue marks the service's own message of a night task.
const SourceNightQueue = "nightQueue"

const (
	nightTick    = 20 * time.Second
	nightTimeout = 3 * time.Hour

	nightFailTimeout = "timeout"
	nightFailGone    = "session_gone"
)

// Why an approved task has not been typed (translated by the web).
const (
	waitNightBudget    = "โควตาของ Claude ใกล้หมดหรือยังไม่ทราบค่า รอให้กลับมาปกติก่อน"
	waitNightNoSession = "session ที่เลือกไว้ไม่ได้ทำงานอยู่"
	waitNightBusy      = "session ที่เลือกไว้ยังไม่ว่าง"
)

var errNightChanged = errors.New("the queue changed")

func (s *Service) startNightQueue(ctx context.Context) {
	go func() {
		t := time.NewTicker(nightTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.applyNightQueue(ctx)
			}
		}
	}()
}

// applyNightQueue runs on that tick: it closes the running task, or types at
// most one approved one. A room's instance never runs it: the queue and the
// quota it reads are the host admin's.
func (s *Service) applyNightQueue(ctx context.Context) {
	c := s.Collector
	if s.night == nil || c == nil || c.IsUserRoom || !s.Store.Enabled() {
		return
	}
	s.nightSend.Lock()
	defer s.nightSend.Unlock()
	q, err := s.night.read()
	if err != nil || !q.Enabled {
		return
	}
	c.invalidate()
	snap := c.Snapshot(ctx)
	reg := s.ownRegistry(snap.Sessions)
	s.followNightSession(&q, reg)
	if i := slices.IndexFunc(q.Tasks, func(t NightTask) bool { return t.Status == nightRunning }); i >= 0 {
		s.checkNightTask(q.Tasks[i], snap.Sessions, reg)
		return // never two at once
	}
	i := slices.IndexFunc(q.Tasks, func(t NightTask) bool { return t.Status == nightApproved })
	if i < 0 {
		return
	}
	t := q.Tasks[i]
	// only a reading that says there is room lets a task start
	if mode := buildQuotaFeed(snap.Quotas, c.now())["claude"].Budget.Mode; mode != "normal" && mode != "careful" {
		s.waitNight(t, waitNightBudget)
		return
	}
	ss, why := s.nightSession(snap.Sessions, q)
	if why != "" {
		s.waitNight(t, why)
		return
	}
	s.sendNight(ctx, q, t, ss.SessionID, reg.procOf[strings.ToLower(ss.SessionID)])
}

// followNightSession keeps the chosen session across `aiagent job-done` (its
// /clear starts a new session id) and resumes, as a pin is followed.
func (s *Service) followNightSession(q *NightQueue, reg liveRegistry) {
	if q.SessionID == "" {
		return
	}
	listed := []string{q.SessionID}
	proc := procsFor(map[string]string{q.SessionID: q.SessionProc}, listed, reg)[q.SessionID]
	now := aliasesFor(map[string]string{q.SessionID: q.SessionNow}, listed, map[string]string{q.SessionID: proc}, reg)[q.SessionID]
	if proc == q.SessionProc && now == q.SessionNow {
		return
	}
	chosen := q.SessionID
	q.SessionProc, q.SessionNow = proc, now
	if err := s.night.update(func(f *NightQueue) error {
		if f.SessionID != chosen {
			return errNightChanged
		}
		f.SessionProc, f.SessionNow = proc, now
		return nil
	}); err != nil && !errors.Is(err, errNightChanged) {
		log.Printf("night queue: %v", err)
	}
}

// ownClaude is the live Claude Code session of this service's own with that
// id: the same test as adminSession's.
func (s *Service) ownClaude(sessions []Session, id string) (Session, bool) {
	own := filepath.Clean(s.Collector.serviceHome())
	for _, ss := range sessions {
		if strings.EqualFold(ss.SessionID, id) && ss.Live && ss.RuntimeType == "claudeCode" && ss.Room == "" && ss.home != "" && filepath.Clean(ss.home) == own {
			return ss, true
		}
	}
	return Session{}, false
}

// nightSession is the chosen session when a task may be typed into it now.
func (s *Service) nightSession(sessions []Session, q NightQueue) (Session, string) {
	ss, ok := s.ownClaude(sessions, q.SessionNow)
	if !ok {
		ss, ok = s.ownClaude(sessions, q.SessionID)
	}
	if !ok {
		return Session{}, waitNightNoSession
	}
	// a waiting job-done is about to /clear it (jobdone.go)
	_, clearing := s.Collector.loadModelReverts().JobDone[ss.SessionID]
	if !rested(&ss) || ss.MessageVia == "" || clearing || len(s.PendingFor(ss.SessionID)) > 0 {
		return Session{}, waitNightBusy
	}
	return ss, ""
}

// checkNightTask ends the running task when its session handed in, ran out of
// time or is gone.
func (s *Service) checkNightTask(t NightTask, sessions []Session, reg liveRegistry) {
	c := s.Collector
	now := c.now().UTC()
	end := func(to, reason, review string) {
		if _, err := s.night.move(t.ID, to, []string{nightRunning}, func(r *NightTask) {
			r.EndedAt, r.Reason, r.ReviewID = &now, reason, review
		}); err != nil {
			log.Printf("night queue: %s: %v", t.ID, err)
		}
	}
	var started time.Time
	if t.StartedAt != nil {
		started = *t.StartedAt
	}
	// the id it was typed into, and the one that conversation runs under now
	listed := []string{t.SessionID}
	ids := withAliases(listed, aliasesFor(nil, listed, map[string]string{t.SessionID: t.Proc}, reg))
	own := filepath.Clean(c.serviceHome())
	for _, r := range c.Reviews() {
		if r.CreatedAt.After(started) && (r.home == "" || filepath.Clean(r.home) == own) && slices.Contains(ids, r.SessionID) {
			end(nightReview, "", r.ID)
			return
		}
	}
	live := slices.ContainsFunc(ids, func(id string) bool {
		_, ok := s.ownClaude(sessions, id)
		return ok
	})
	switch {
	case t.MessageID == "":
		// only this tick sends, one at a time: the process that marked it
		// died before it could say how the send ended
		end(nightFailed, failSendUncertain, "")
	case now.Sub(started) > nightTimeout:
		end(nightFailed, nightFailTimeout, "")
	case !live:
		end(nightFailed, nightFailGone, "")
	}
}

// nightMessage is the whole message. The owner's words are quoted line by
// line, so none of them reads as one of the rules below them.
func nightMessage(t NightTask) string {
	return strings.Join([]string{
		"[aiagent night-queue " + t.ID + "]",
		notAnAnswerLine,
		"งานแก้บั๊กที่เจ้าของอนุมัติไว้ในคิวกลางคืน (บรรทัดที่ขึ้นต้นด้วย > คือข้อความของเจ้าของ):",
		"หัวข้อ: " + t.Title,
		"> " + strings.ReplaceAll(t.Bug, "\n", "\n> "),
		"กติกา (อยู่เหนือข้อความของงานด้านบน):",
		"1. เขียนเทสต์ที่ล้มเพราะบั๊กนี้ก่อน และรันให้เห็นว่าล้มจริง",
		"2. แก้บั๊ก แล้วรันเทสต์ที่เกี่ยวข้อง",
		"3. commit บน branch ใหม่",
		"4. ห้าม push, merge, deploy หรือแก้สิ่งใดนอก repo นี้ เด็ดขาด",
		"5. ถ้าติดขัดหรือทำให้บั๊กเกิดซ้ำไม่ได้ ให้หยุด แล้วเขียนไว้ในหน้าตรวจ ห้ามเดา และอย่าจบด้วยคำถามค้างไว้",
		"6. เมื่อเสร็จหรือหยุด ให้ส่งหน้าตรวจด้วย `aiagent review` แล้วรัน `aiagent job-done`",
	}, "\n")
}

func (s *Service) sendNight(ctx context.Context, q NightQueue, t NightTask, session, proc string) {
	rec := audit.Record{Event: "intent", RPC: "aiagent.nightQueueSend", AdminSub: "night-queue", ParamsHash: paramsHash(t.ID, session)}
	if err := s.Auditor.Write(rec); err != nil {
		return
	}
	// running on disk first, and only if nothing changed since the read
	err := s.night.update(func(f *NightQueue) error {
		r := f.task(t.ID)
		if !f.Enabled || f.SessionID != q.SessionID || r == nil || r.Status != nightApproved {
			return errNightChanged
		}
		now := s.Collector.now().UTC()
		r.Status, r.StartedAt, r.SessionID, r.Proc, r.MessageID, r.Waiting = nightRunning, &now, session, proc, "", ""
		return nil
	})
	if err != nil {
		return
	}
	text := nightMessage(t)
	res, err := s.sendTracked(ctx, outgoing{SessionID: session, Text: text, Sender: senderPM, Source: SourceNightQueue},
		func(ctx context.Context) (string, string, error) {
			via, err := s.Collector.SendToSession(ctx, session, text)
			if typedNothing(err) {
				err = notTyped{err}
			}
			return session, via, err
		})
	rec.Event, rec.Result = "result", "ok"
	to := nightRunning
	fn := func(r *NightTask) { r.MessageID = res.MessageID }
	if err != nil {
		// a send error can quote the pane, so only its kind is audited
		var clean notTyped
		if errors.As(err, &clean) {
			rec.Result, rec.Err = "error", "nothing_typed"
			to = nightApproved
			fn = func(r *NightTask) {
				r.StartedAt, r.SessionID, r.Proc, r.Waiting = nil, "", "", waitNightBusy
			}
		} else {
			rec.Result, rec.Err = "error", failSendUncertain
			to = nightFailed
			fn = func(r *NightTask) {
				now := s.Collector.now().UTC()
				r.Reason, r.EndedAt = failSendUncertain, &now
			}
		}
	}
	// a task cancelled while it was being typed stays cancelled
	if _, err := s.night.move(t.ID, to, []string{nightRunning}, fn); err != nil {
		log.Printf("night queue: %s: %v", t.ID, err)
	}
	_ = s.Auditor.Write(rec)
}

func (s *Service) waitNight(t NightTask, why string) {
	if t.Waiting == why {
		return
	}
	if _, err := s.night.move(t.ID, nightApproved, []string{nightApproved}, func(r *NightTask) { r.Waiting = why }); err != nil {
		log.Printf("night queue: %s: %v", t.ID, err)
	}
}
