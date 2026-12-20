package world

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The screens below are the shape Claude Code draws (capture-pane -e -p): a
// box between two rules with a prompt, or a question over it.
const (
	rule        = "────────────────────────────────────────────────────────────────"
	promptEmpty = "● Waiting for 2 background agents to finish\n" + rule + "\n❯ \n" + rule + "\n  ? for shortcuts\n"
	dialogOver  = "Do you trust the files in this folder?\n❯ 1. Yes, proceed\n  2. No, exit\n\n Enter to confirm · Esc to cancel\n"
)

func promptHolding(text string) string {
	return "● working\n" + rule + "\n❯ " + text + "\n" + rule + "\n  ? for shortcuts\n"
}

// imageTurn is a user line the way Claude Code writes a message that carries a
// picture: the typed text is one block, and the CLI adds blocks of its own
// ("[Image: source: …]") to the same turn.
func imageTurn(t *testing.T, ts, text string, extra ...string) string {
	t.Helper()
	blocks := []map[string]string{{"type": "text", "text": text}}
	for _, x := range extra {
		blocks = append(blocks, map[string]string{"type": "text", "text": x})
	}
	b, err := json.Marshal(map[string]any{"type": "user", "timestamp": ts, "message": map[string]any{"role": "user", "content": blocks}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func screenIs(e *env, screen string) {
	e.svc.cliPane = func(context.Context, string) (string, bool) {
		if screen == "" {
			return "", false
		}
		return screen, true
	}
}

func recordOf(t *testing.T, e *env, id string) sentRecord {
	t.Helper()
	for _, r := range e.svc.loadSent() {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no record %s", id)
	return sentRecord{}
}

// The incident (owner, 2026-12-11): a message with pictures was typed, the
// agent took it, and the chat still said "Sending" for hours, because the CLI
// writes its own "[Image: source: …]" blocks into the same turn and the turn
// no longer equalled the text that was sent.
func TestMessageWithPicturesStartsWhenTheTurnCarriesImageBlocks(t *testing.T) {
	e, tok := sentEnv(t)
	text := "ดูรูปนี้หน่อย\n\nรูปแนบ 1: /home/dev/.local/state/aiagent/uploads/a1.png\nรูปแนบ 2: /home/dev/.local/state/aiagent/uploads/a2.png"
	id := "m20261104-102000-0123456789ab"
	typedSent(e, id, outboxSession, text, e.now)
	appendLines(t, outboxTranscript(e), imageTurn(t, "2026-11-04T10:20:02Z", text,
		"[Image: source: /home/dev/.local/state/aiagent/uploads/a1.png]", "[Image: source: /home/dev/.local/state/aiagent/uploads/a2.png]"))
	e.svc.RefreshSent(context.Background(), e.now.Add(5*time.Second))
	if got := sentStatus(t, e, tok, id)["status"]; got != SentStarted {
		t.Fatalf("status after the agent took it = %v, want started", got)
	}
}

// Table over what the watchdog does with a typed message nothing shows.
func TestStuckSendingMessageAlwaysResolves(t *testing.T) {
	const text = "รันเทสแล้วบอกผล"
	cases := []struct {
		name     string
		screen   string
		after    time.Duration // when the service looks, after it was typed
		wantSt   string
		wantTyp  int // times the text was typed by the service
		wantWhy  string
		retries  int
		preLines func(t *testing.T, e *env) // transcript before the look
	}{
		{name: "inside the timeout it is still sending", screen: promptEmpty, after: 89 * time.Second, wantSt: SentSending},
		{name: "visible in the transcript: started, never typed again", screen: promptEmpty, after: 91 * time.Second, wantSt: SentStarted,
			preLines: func(t *testing.T, e *env) {
				appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:20:03Z", text)...)
			}},
		{name: "idle prompt, box empty, just typed: one retry", screen: promptEmpty, after: 91 * time.Second, wantSt: SentSending, wantTyp: 1, retries: 1},
		{name: "idle prompt but typed hours ago (the incident): failed, nothing typed", screen: promptEmpty, after: 3 * time.Hour, wantSt: SentFailed, wantWhy: "ยืนยัน"},
		{name: "text still in the box: failed, never typed over it", screen: promptHolding(text), after: 91 * time.Second, wantSt: SentFailed, wantWhy: "ช่องพิมพ์"},
		{name: "question over the box: unknown, nothing typed", screen: dialogOver, after: 91 * time.Second, wantSt: SentUnknown, wantWhy: "prompt"},
		{name: "pane cannot be read: unknown, nothing typed", screen: "", after: 91 * time.Second, wantSt: SentUnknown, wantWhy: "prompt"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, _ := sentEnv(t)
			id := "m20261104-102000-0123456789ab"
			typedSent(e, id, outboxSession, text, e.now)
			if c.preLines != nil {
				c.preLines(t, e)
			}
			screenIs(e, c.screen)
			e.svc.RefreshSent(context.Background(), e.now.Add(c.after))
			r := recordOf(t, e, id)
			if r.Status != c.wantSt {
				t.Fatalf("status = %q (%s), want %q", r.Status, r.Error, c.wantSt)
			}
			if n := timesTyped(e, text); n != c.wantTyp {
				t.Fatalf("typed %d times, want %d", n, c.wantTyp)
			}
			if c.wantWhy != "" && !strings.Contains(r.Error, c.wantWhy) {
				t.Fatalf("error %q lacks %q", r.Error, c.wantWhy)
			}
			if r.Retries != c.retries {
				t.Fatalf("retries = %d, want %d", r.Retries, c.retries)
			}
		})
	}
}

// One retry, then failed: a second silence never types a third time.
func TestStuckSendingRetriesOnceThenFails(t *testing.T) {
	const text = "ทำต่อ"
	e, tok := sentEnv(t)
	id := "m20261104-102000-0123456789ab"
	typedSent(e, id, outboxSession, text, e.now)
	screenIs(e, promptEmpty)
	t1 := e.now.Add(91 * time.Second)
	e.svc.RefreshSent(context.Background(), t1)
	e.svc.RefreshSent(context.Background(), t1.Add(60*time.Second))
	if r := recordOf(t, e, id); r.Status != SentSending || timesTyped(e, text) != 1 {
		t.Fatalf("after the retry: %s typed %d", r.Status, timesTyped(e, text))
	}
	e.svc.RefreshSent(context.Background(), t1.Add(91*time.Second))
	got := sentStatus(t, e, tok, id)
	if got["status"] != SentFailed || !strings.Contains(got["error"].(string), "ยืนยัน") || timesTyped(e, text) != 1 {
		t.Fatalf("second silence: %v typed %d", got, timesTyped(e, text))
	}
}

// A restart: the new process finds a message the old one left sending.
func TestRestartResolvesWhatTheOldProcessLeftSending(t *testing.T) {
	const text = "ตรวจ build ให้หน่อย"
	e, tok := sentEnv(t)
	idSeen, idLost := "m20261104-102000-0123456789ab", "m20261104-102100-0123456789ac"
	typedSent(e, idSeen, outboxSession, text, e.now)
	typedSent(e, idLost, outboxSession, "คนละข้อความ ที่หายไป", e.now.Add(time.Minute))
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:20:02Z", text)...)
	screenIs(e, promptEmpty)

	again := NewService(e.store, e.col, nil) // the process after the restart
	again.cliPane = e.svc.cliPane
	again.RefreshSent(context.Background(), e.now.Add(4*time.Hour))
	if got := sentStatus(t, e, tok, idSeen)["status"]; got != SentStarted {
		t.Fatalf("seen in the transcript = %v, want started", got)
	}
	if got := sentStatus(t, e, tok, idLost)["status"]; got != SentFailed {
		t.Fatalf("lost and hours old = %v, want failed", got)
	}
	if n := timesTyped(e, "คนละข้อความ ที่หายไป") + timesTyped(e, text); n != 0 {
		t.Fatalf("a restart typed %d messages into a pane", n)
	}
}

// Two entries with the same text and pictures, one turn in the transcript: the
// second is the same message seen twice, not a second one to type.
func TestShadowEntryOfADeliveredMessageIsStartedNotRetyped(t *testing.T) {
	text := "ดูรูปนี้\n\nรูปแนบ 1: /home/dev/.local/state/aiagent/uploads/b1.png"
	e, tok := sentEnv(t)
	first, shadow := "m20261104-102000-0123456789ab", "m20261104-102003-0123456789ac"
	typedSent(e, first, outboxSession, text, e.now)
	typedSent(e, shadow, outboxSession, text, e.now.Add(3*time.Second))
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:20:04Z", strings.ReplaceAll(text, "\n", "\\n"))...)
	screenIs(e, promptEmpty)
	e.svc.RefreshSent(context.Background(), e.now.Add(10*time.Second))
	if got := sentStatus(t, e, tok, first)["status"]; got != SentStarted {
		t.Fatalf("first = %v", got)
	}
	e.svc.RefreshSent(context.Background(), e.now.Add(95*time.Second))
	if got := sentStatus(t, e, tok, shadow)["status"]; got != SentStarted {
		t.Fatalf("shadow = %v, want started", got)
	}
	if n := timesTyped(e, text); n != 0 {
		t.Fatalf("typed %d times, want 0", n)
	}
}

// A message queued for a busy agent says why it waits.
func TestQueuedMessageSaysItWaitsForTheAgent(t *testing.T) {
	e, tok := sentEnv(t)
	e.runner.relayBusy = true
	id := sendMsg(t, e, tok, "ข้อความที่รอ")["messageId"].(string)
	refresh(e)
	got := sentStatus(t, e, tok, id)
	if got["status"] != SentQueued || got["error"] == nil || got["error"] == "" {
		t.Fatalf("queued = %v, want a reason it waits", got)
	}
}

// Send again of a failed message is a new entry; the old one stays failed and
// says it was sent again, so a duplicate is visible.
func TestResendKeepsTheFailedEntryAndLinksTheNewOne(t *testing.T) {
	e, tok := sentEnv(t)
	old := "m20261104-102000-0123456789ab"
	e.svc.recordSent(sentRecord{ID: old, SessionID: outboxSession, Text: "ส่งใหม่", SentAt: e.now, Status: SentFailed}, e.now)
	e.svc.mu.Lock()
	e.svc.lastWrite, e.svc.userWrites = time.Time{}, nil
	e.svc.mu.Unlock()
	code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/message", tok, `{"message":"ส่งใหม่","resend":true,"resendOf":"`+old+`"}`)
	if code != 200 {
		t.Fatalf("resend: %d %v", code, m)
	}
	newID := m["details"].(map[string]any)["messageId"].(string)
	got := sentStatus(t, e, tok, old)
	if got["status"] != SentFailed || got["resentAs"] != newID {
		t.Fatalf("old entry = %v, want failed and resentAs %s", got, newID)
	}
}

// The shadow must not wait for the watchdog: the first tick that sees the
// delivered twin starts it, so the chat never shows a second "Sending".
func TestShadowEntrySettlesOnTheTickItsTwinStarts(t *testing.T) {
	text := "ดูรูปนี้\n\nรูปแนบ 1: /home/dev/.local/state/aiagent/uploads/b1.png"
	e, tok := sentEnv(t)
	first, shadow := "m20261104-102000-0123456789ab", "m20261104-102003-0123456789ac"
	typedSent(e, first, outboxSession, text, e.now)
	typedSent(e, shadow, outboxSession, text, e.now.Add(3*time.Second))
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:20:04Z", strings.ReplaceAll(text, "\n", "\\n"))...)
	screenIs(e, promptEmpty)
	e.svc.RefreshSent(context.Background(), e.now.Add(10*time.Second))
	if got := sentStatus(t, e, tok, first)["status"]; got != SentStarted {
		t.Fatalf("first = %v", got)
	}
	if got := sentStatus(t, e, tok, shadow)["status"]; got != SentStarted {
		t.Fatalf("shadow after 10 s = %v, want started", got)
	}
	if n := timesTyped(e, text); n != 0 {
		t.Fatalf("typed %d times, want 0", n)
	}
}
