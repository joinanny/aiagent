package world

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A Claude Code pane in the middle of a turn still draws its input box, empty,
// with "esc to interrupt" above it: the agent is busy, not idle.
const busyEmpty = "✻ Working… (42s · esc to interrupt)\n" + rule + "\n❯ \n" + rule + "\n  ? for shortcuts\n"

// workTurns appends n assistant progress notes, one a second from start, the
// way a busy agent fills its transcript.
func workTurns(t *testing.T, e *env, start time.Time, n int) {
	t.Helper()
	var lines []string
	for i := 0; i < n; i++ {
		ts := start.Add(time.Duration(i) * time.Second).UTC().Format(time.RFC3339)
		lines = append(lines, fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"role":"assistant","content":"progress %d"}}`, ts, i))
	}
	appendLines(t, outboxTranscript(e), lines...)
}

// Owner incident (b), 2026-12-12: a message typed into a session that is in
// the middle of a turn. The pane shows an empty input box, so the watchdog
// took it for an idle prompt with nothing in it and typed the text a second
// time into the busy agent. A busy pane is unknown, never retyped.
func TestBusyPaneIsUnknownNeverRetyped(t *testing.T) {
	const text = "ช่วยดูไฟล์ config ให้หน่อย"
	e, _ := sentEnv(t)
	id := "m20261104-102000-0123456789ab"
	typedSent(e, id, outboxSession, text, e.now)
	screenIs(e, busyEmpty)
	e.svc.RefreshSent(context.Background(), e.now.Add(91*time.Second))
	r := recordOf(t, e, id)
	if r.Status != SentUnknown {
		t.Fatalf("busy pane: status = %q (%s), want unknown", r.Status, r.Error)
	}
	if n := timesTyped(e, text); n != 0 || r.Retries != 0 {
		t.Fatalf("typed %d times, retries %d, want 0", n, r.Retries)
	}
}

// Incident (a): settled unknown while the agent was busy; later the agent
// took it and went on working. 60 turns on, the text is outside the last 40
// turns, and the recheck never saw it.
func TestUnknownMessageIsFoundEvenAfterManyLaterTurns(t *testing.T) {
	const text = "ตรวจ build ให้หน่อย"
	e, _ := sentEnv(t)
	id := "m20261104-102000-0123456789ab"
	typedSent(e, id, outboxSession, text, e.now)
	screenIs(e, busyEmpty)
	e.svc.RefreshSent(context.Background(), e.now.Add(91*time.Second))
	if got := recordOf(t, e, id).Status; got != SentUnknown {
		t.Fatalf("setup: %q, want unknown", got)
	}
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:25:00Z", text)...)
	workTurns(t, e, e.now.Add(6*time.Minute), 60)
	screenIs(e, promptEmpty)
	e.svc.RefreshSent(context.Background(), e.now.Add(20*time.Minute))
	if got := recordOf(t, e, id).Status; got != SentStarted {
		t.Fatalf("unknown after the agent took it = %q, want started", got)
	}
	if n := timesTyped(e, text); n != 0 {
		t.Fatalf("typed %d times, want 0", n)
	}
}

// Same for a record that is still sending when the turns pile up.
func TestSendingMessageIsFoundEvenAfterManyLaterTurns(t *testing.T) {
	const text = "ตรวจ build ให้หน่อย"
	e, _ := sentEnv(t)
	id := "m20261104-102000-0123456789ab"
	typedSent(e, id, outboxSession, text, e.now)
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:20:03Z", text)...)
	workTurns(t, e, e.now.Add(10*time.Second), 80)
	screenIs(e, busyEmpty)
	e.svc.RefreshSent(context.Background(), e.now.Add(100*time.Second))
	if got := recordOf(t, e, id).Status; got != SentStarted {
		t.Fatalf("status = %q, want started", got)
	}
}

// The CLI wrote the text into its queue (a busy agent holds it until the turn
// ends); an unknown entry must become delivered, as a sending one does.
func TestUnknownMessageHeldInTheCLIQueueIsDelivered(t *testing.T) {
	const text = "ข้อความที่รอคิว"
	e, _ := sentEnv(t)
	id := "m20261104-102000-0123456789ab"
	typedSent(e, id, outboxSession, text, e.now)
	screenIs(e, dialogOver)
	e.svc.RefreshSent(context.Background(), e.now.Add(91*time.Second))
	if got := recordOf(t, e, id).Status; got != SentUnknown {
		t.Fatalf("setup: %q, want unknown", got)
	}
	appendLines(t, outboxTranscript(e), `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-11-04T10:21:00Z","content":"`+text+`"}`)
	e.svc.RefreshSent(context.Background(), e.now.Add(3*time.Minute))
	if got := recordOf(t, e, id).Status; got != SentDelivered {
		t.Fatalf("status = %q, want delivered", got)
	}
}

// An unknown entry is looked at on the next tick while young, then once a
// minute, and not at all past sentKeep (24 h).
func TestUnknownRecheckCadenceAndBound(t *testing.T) {
	const text = "ข้อความที่มาทีหลัง"
	e, _ := sentEnv(t)
	id := "m20261104-102000-0123456789ab"
	typedSent(e, id, outboxSession, text, e.now)
	screenIs(e, "")
	e.svc.RefreshSent(context.Background(), e.now.Add(91*time.Second))
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:21:40Z", text)...)
	// 3 s later (one tick), not a minute later
	e.svc.RefreshSent(context.Background(), e.now.Add(94*time.Second))
	if got := recordOf(t, e, id).Status; got != SentStarted {
		t.Fatalf("young unknown, next tick: %q, want started", got)
	}

	old := "m20261104-102100-0123456789ac"
	typedSent(e, old, outboxSession, text+" เก่า", e.now)
	e.svc.RefreshSent(context.Background(), e.now.Add(2*time.Hour))
	if got := recordOf(t, e, old).Status; got != SentUnknown {
		t.Fatalf("setup: %q", got)
	}
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-05T11:00:00Z", text+" เก่า")...)
	e.svc.RefreshSent(context.Background(), e.now.Add(sentKeep+time.Hour))
	for _, r := range e.svc.loadSent() {
		if r.ID == old && r.Status != SentUnknown {
			t.Fatalf("past sentKeep it was still rechecked: %q", r.Status)
		}
	}
}
