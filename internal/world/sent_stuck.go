// internal/world/sent_stuck.go
//
// A typed message must never stay "sending" for ever (owner, 2026-12-11: one
// sat there for three hours while the messages before and after it started in
// a second or two).
//
// Typed means the keys went into the pane; the transcript is the only proof
// it arrived. After sentSendingTimeout with no proof, the service looks once
// more at what it can see and settles the record:
//
//	the transcript shows it            started (advanceTyped, before this)
//	the same text started a moment ago an identical entry made twice is the
//	                                   same message: started, never typed again
//	the pane is not at a prompt, is    unknown: it may have arrived; the sender
//	cannot be read, or is mid-turn     decides (Send again keeps the old entry).
//	                                   Never typed again: a busy agent may
//	                                   already hold it. Unknown entries are
//	                                   matched against the transcript again
//	                                   (advanceTyped) until sentKeep (24 h).
//	the text is still in the box       failed: it was never submitted
//	at a prompt, box empty, typed      typed again once (the one case that is
//	minutes ago, never retried         safe: nothing shows it went in)
//	anything else                      failed, "could not confirm"
//
// Only Claude Code and Antigravity are settled this way, because they write
// the queue evidence the earlier steps rely on; Codex keeps its 30 minute rule.
package world

import (
	"context"
	"log"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// sentSendingTimeout is how long a typed message may show nothing before it
	// is settled; AIAGENT_SENT_SENDING_TIMEOUT (seconds) or
	// Service.SentSendingTimeout change it.
	sentSendingTimeout = 90 * time.Second
	// sentRetryWithin: older than this since it was sent, a message is not
	// typed again on its own; it reads as a non sequitur and the sender decides.
	sentRetryWithin = 10 * time.Minute
	// sentShadowWithin: two identical entries sent this close are one message.
	sentShadowWithin = 2 * time.Minute
	// sentShadowMinRunes: a shorter text ("ok") may well have been sent twice.
	sentShadowMinRunes = 12
)

// unknownBusyWhy is what an unknown entry says; it is looked at again on the
// next ticks and moves on by itself when the transcript shows the text.
const unknownBusyWhy = "ยืนยันไม่ได้ว่าข้อความถึง agent: ตอนนี้ agent ไม่ได้อยู่ที่ prompt หรืออ่านหน้าจอไม่ได้ ข้อความอาจถึงแล้ว ดูใน session ก่อนส่งอีกครั้ง"

func (s *Service) sendingTimeout() time.Duration {
	if s.SentSendingTimeout > 0 {
		return s.SentSendingTimeout
	}
	if n, err := strconv.Atoi(os.Getenv("AIAGENT_SENT_SENDING_TIMEOUT")); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return sentSendingTimeout
}

// paneView is what a session's screen says about typing into it.
type paneView struct {
	readable bool
	atPrompt bool   // an input box is drawn and no question covers it
	box      string // what the box holds, white space removed
	busy     bool   // a turn is running ("esc to interrupt"): the box is drawn but the agent is not idle
}

func viewScreen(screen string, ok bool) paneView {
	if !ok || screen == "" {
		return paneView{}
	}
	box, known := inputBox(screen)
	if !known || paneOnDialog(screen, false) {
		return paneView{readable: true}
	}
	return paneView{readable: true, atPrompt: true, box: box, busy: strings.Contains(sgrRE.ReplaceAllString(screen, ""), "esc to interrupt")}
}

// stuckTyped settles a record that is still sending past the timeout. all is
// every record (to find an identical one that started). It reports whether the
// record changed and whether the service should type the text again (the
// record is already marked for it, before the keys are pressed).
func stuckTyped(r *sentRecord, v transcriptView, all []sentRecord, peek func() paneView, timeout time.Duration, now time.Time) (changed, retry bool) {
	if r.Status != SentSending || r.TypedAt == nil {
		return false, false
	}
	if v.resolved && !logsQueue(v.runtime) {
		return false, false // Codex: advanceTyped's own rule
	}
	set := func(st, why string) (bool, bool) {
		r.Status, r.Error, r.StatusAt = st, why, now
		return true, false
	}
	// the twin of a delivered message needs no waiting
	if shadowOfStarted(*r, all) {
		return set(SentStarted, "")
	}
	if now.Sub(*r.TypedAt) < timeout {
		return false, false
	}
	pv := peek()
	switch {
	case !pv.atPrompt:
		return set(SentUnknown, unknownBusyWhy)
	case holdsMessage(pv.box, r.Text):
		return set(SentFailed, "ข้อความค้างอยู่ในช่องพิมพ์ของ agent ยังไม่ได้ส่ง กดส่งอีกครั้ง (ระบบจะล้างช่องพิมพ์ให้ก่อน)")
	case pv.busy:
		// mid-turn Claude Code draws an empty box too; the text may be queued or
		// already read. Typing it again would send it twice, so it stays unknown
		// and the next ticks look for it in the transcript.
		return set(SentUnknown, unknownBusyWhy)
	case pv.box == "" && r.Retries == 0 && now.Sub(r.SentAt) < sentRetryWithin:
		r.Retries++
		t := now
		r.TypedAt, r.StatusAt, r.Error = &t, now, ""
		return true, true
	}
	return set(SentFailed, "ยืนยันไม่ได้ว่าข้อความถึง agent: ไม่พบในบทสนทนา ข้อความอาจไม่ถึง กดส่งอีกครั้งได้ (รายการเดิมยังอยู่ให้ดูว่าซ้ำหรือไม่)")
}

// shadowOfStarted: another entry of the same session with the same text, sent
// within sentShadowWithin, has started. The text is in the transcript once, so
// this one is the same message recorded twice; typing it again would send it
// twice.
func shadowOfStarted(r sentRecord, all []sentRecord) bool {
	key := deliveryKey(r.Text)
	if utf8.RuneCountInString(key) < sentShadowMinRunes {
		return false
	}
	for _, o := range all {
		if o.ID == r.ID || o.SessionID != r.SessionID || o.Status != SentStarted {
			continue
		}
		d := o.SentAt.Sub(r.SentAt)
		if d < 0 {
			d = -d
		}
		if d <= sentShadowWithin && deliveryKey(o.Text) == key {
			return true
		}
	}
	return false
}

// retypeStuck types the text of records stuckTyped marked for a second try,
// outside sentMu: typing takes seconds. A refusal ends the record as failed.
func (s *Service) retypeStuck(ctx context.Context, ids []string, now time.Time) {
	for _, id := range ids {
		rec, ok := s.updateSent(id, func(*sentRecord) bool { return false })
		if !ok {
			continue
		}
		if _, err := s.Collector.SendToSession(ctx, rec.SessionID, rec.Text); err != nil {
			log.Printf("sent: typing %s again failed: %s", id, trimErr(err.Error()))
			s.updateSent(id, func(r *sentRecord) bool {
				if r.final() {
					return false
				}
				r.Status, r.Error, r.StatusAt = SentFailed, "ส่งอีกครั้งไม่สำเร็จ ดูใน session แล้วส่งใหม่", now
				return true
			})
		}
	}
}
