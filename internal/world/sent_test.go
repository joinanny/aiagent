package world

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The transcript lines below are shaped like the ones Claude Code 2.1.3xx
// writes (checked against real transcripts, 2026-12-09):
//
//	enqueue  {"type":"queue-operation","operation":"enqueue","timestamp":…,"sessionId":…,"content":"<text>"}
//	absorbed {"type":"queue-operation","operation":"remove",…,"content":"<text>","reason":"absorbed_mid_turn","commandUuid":…,"deliveryId":…}
//	         then {"type":"attachment","attachment":{"type":"queued_command","prompt":"<text>","commandMode":"prompt",…},"timestamp":<enqueue time>}
//	dequeue  {"type":"queue-operation","operation":"dequeue",…} (no content)
//	         then {"type":"user","message":{"role":"user","content":"<text>"},…}
func enqueueLine(ts, text string) string {
	return `{"type":"queue-operation","operation":"enqueue","timestamp":"` + ts + `","sessionId":"` + outboxSession + `","content":"` + text + `"}`
}

func absorbedLines(ts, text string) []string {
	return []string{
		`{"type":"queue-operation","operation":"remove","timestamp":"` + ts + `","sessionId":"` + outboxSession + `","content":"` + text + `","reason":"absorbed_mid_turn","commandUuid":"3e5336ae-3632-4aab-a8ed-df05bffa57f3","deliveryId":"5f80a847-4e6a-454c-a8dd-82c3c638ba97"}`,
		`{"parentUuid":"14030ca7","isSidechain":false,"attachment":{"type":"queued_command","prompt":"` + text + `","source_uuid":"3e5336ae-3632-4aab-a8ed-df05bffa57f3","commandMode":"prompt","origin":{"kind":"human"},"timestamp":"` + ts + `","humanTurn":true},"type":"attachment","uuid":"22452278","timestamp":"` + ts + `","sessionId":"` + outboxSession + `"}`,
	}
}

func dequeuedLines(ts, text string) []string {
	return []string{
		`{"type":"queue-operation","operation":"dequeue","timestamp":"` + ts + `","sessionId":"` + outboxSession + `"}`,
		`{"parentUuid":"f8efb06e","isSidechain":false,"promptId":"21d9ef2d","type":"user","message":{"role":"user","content":"` + text + `"},"uuid":"4875638f","timestamp":"` + ts + `","sessionId":"` + outboxSession + `"}`,
	}
}

func appendLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		if _, err := f.WriteString(l + "\n"); err != nil {
			t.Fatal(err)
		}
	}
}

// sentEnv is the outbox session with a transcript that has one old turn.
func sentEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := outboxEnv(t)
	tok, _ := e.store.Enable("test")
	writeFile(t, outboxTranscript(e), `{"type":"assistant","timestamp":"2026-11-04T10:00:00Z","message":{"role":"assistant","content":"พร้อม"}}`+"\n")
	return e, tok
}

func sendMsg(t *testing.T, e *env, tok, text string) map[string]any {
	t.Helper()
	e.svc.mu.Lock()
	e.svc.lastWrite, e.svc.userWrites = time.Time{}, nil
	e.svc.mu.Unlock()
	code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/message", tok, `{"message":"`+text+`","resend":true}`)
	if code != 200 {
		t.Fatalf("send %q: %d %v", text, code, m)
	}
	d, _ := m["details"].(map[string]any)
	return d
}

func sentStatus(t *testing.T, e *env, tok, id string) map[string]any {
	t.Helper()
	code, m, _ := e.do(t, "GET", apiPrefix+"/sessions/"+outboxSession+"/sent", tok, "")
	if code != 200 {
		t.Fatalf("list: %d %v", code, m)
	}
	for _, x := range m["details"].(map[string]any)["messages"].([]any) {
		if mm := x.(map[string]any); mm["id"] == id {
			return mm
		}
	}
	t.Fatalf("message %s not listed: %v", id, m)
	return nil
}

func refresh(e *env) { e.svc.RefreshSent(context.Background(), e.now) }

// Every send answers with an id and where the message is; a message held
// for a busy agent says its place in the queue.
func TestSendAnswersAMessageIDAndStatus(t *testing.T) {
	e, tok := sentEnv(t)
	e.runner.afterType = func() {
		appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:20:01Z", "ทำต่อเลย")...)
	}
	d := sendMsg(t, e, tok, "ทำต่อเลย")
	if id, _ := d["messageId"].(string); !sentIDRE.MatchString(id) || d["status"] != SentStarted {
		t.Fatalf("an acked send: %v", d)
	}
	e.runner.afterType = nil

	e.runner.relayBusy = true
	a := sendMsg(t, e, tok, "ข้อความแรก")
	b := sendMsg(t, e, tok, "ข้อความสอง")
	if a["status"] != SentQueued || a["messageId"] != a["pendingId"] || a["position"] != float64(1) {
		t.Fatalf("first queued: %v", a)
	}
	if b["status"] != SentQueued || b["position"] != float64(2) {
		t.Fatalf("second queued: %v", b)
	}
	if got := sentStatus(t, e, tok, b["messageId"].(string)); got["position"] != float64(2) || got["text"] != "ข้อความสอง" || got["canEdit"] != true {
		t.Fatalf("listed: %v", got)
	}
}

// queued → sending → delivered → started, each step from what the outbox and
// the transcript show; started by either path Claude Code takes.
func TestQueuedMessageStatusFollowsTheTranscript(t *testing.T) {
	for name, started := range map[string][]string{
		"absorbed mid-turn":  absorbedLines("2026-11-04T10:20:30Z", "ดูรูปที่แนบ"),
		"dequeued next turn": dequeuedLines("2026-11-04T10:20:30Z", "ดูรูปที่แนบ"),
	} {
		t.Run(name, func(t *testing.T) {
			e, tok := sentEnv(t)
			e.runner.relayBusy = true
			id := sendMsg(t, e, tok, "ดูรูปที่แนบ")["messageId"].(string)
			refresh(e)
			if got := sentStatus(t, e, tok, id)["status"]; got != SentQueued {
				t.Fatalf("before the agent is free: %v", got)
			}

			e.runner.relayBusy = false
			if n := e.svc.FlushOutbox(context.Background(), e.now); n != 1 {
				t.Fatalf("flush sent %d", n)
			}
			refresh(e)
			if got := sentStatus(t, e, tok, id)["status"]; got != SentSending {
				t.Fatalf("typed, nothing in the transcript yet: %v", got)
			}

			appendLines(t, outboxTranscript(e), enqueueLine("2026-11-04T10:20:05Z", "ดูรูปที่แนบ"))
			refresh(e)
			if got := sentStatus(t, e, tok, id)["status"]; got != SentDelivered {
				t.Fatalf("in Claude Code's queue: %v", got)
			}

			appendLines(t, outboxTranscript(e), started...)
			refresh(e)
			if got := sentStatus(t, e, tok, id)["status"]; got != SentStarted {
				t.Fatalf("picked up: %v", got)
			}
		})
	}
}

// A turn from before the message was typed is not its start, and one turn
// starts only one of two identical messages.
func TestOneTurnStartsOneMessage(t *testing.T) {
	e, tok := sentEnv(t)
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:00:05Z", "ทำต่อ")...)
	a := sendMsg(t, e, tok, "ทำต่อ")["messageId"].(string)
	b := sendMsg(t, e, tok, "ทำต่อ")["messageId"].(string)
	refresh(e)
	if sentStatus(t, e, tok, a)["status"] != SentSending || sentStatus(t, e, tok, b)["status"] != SentSending {
		t.Fatal("an old turn was taken as the start")
	}
	appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:21:00Z", "ทำต่อ")...)
	refresh(e)
	if sentStatus(t, e, tok, a)["status"] != SentStarted {
		t.Fatal("the earlier message did not take the turn")
	}
	if got := sentStatus(t, e, tok, b)["status"]; got != SentSending {
		t.Fatalf("one turn started both: %v", got)
	}
}

// A queued message the session refused is failed, with the reason.
func TestRefusedQueuedMessageIsFailed(t *testing.T) {
	e, tok := sentEnv(t)
	e.runner.relayBusy = true
	id := sendMsg(t, e, tok, "งานนี้")["messageId"].(string)
	e.svc.settlePending(id, &APIError{500, "AIAGENT_RELAY_FAILED", "CLI ของ agent ไม่ยอมให้ต่อ"})
	refresh(e)
	got := sentStatus(t, e, tok, id)
	if got["status"] != SentFailed || !strings.Contains(got["error"].(string), "ไม่ยอม") || got["canCancel"] != true {
		t.Fatalf("refused: %v", got)
	}
}

// Only the sender or the admin edits or cancels, only while it is queued,
// and the edited text is what gets typed.
func TestEditAndCancelAQueuedMessage(t *testing.T) {
	e, admin := sentEnv(t)
	e.svc.AllowSharedUsers = true
	_, anna, _ := e.store.AddUser("anna", "")
	_, ben, _ := e.store.AddUser("ben", "")
	e.runner.relayBusy = true
	id := sendMsg(t, e, anna, "ร่างแรก")["messageId"].(string)
	other := sendMsg(t, e, anna, "อีกอัน")["messageId"].(string)
	path := apiPrefix + "/sessions/" + outboxSession + "/sent/"

	post := func(tok, p, body string) (int, map[string]any) {
		e.svc.mu.Lock()
		e.svc.lastWrite, e.svc.userWrites = time.Time{}, nil
		e.svc.mu.Unlock()
		code, m, _ := e.do(t, "POST", p, tok, body)
		return code, m
	}
	if code, m := post(ben, path+id+"/edit", `{"message":"ของ ben"}`); code != 403 || m["code"] != "AIAGENT_NOT_SENDER" {
		t.Fatalf("another user edited: %d %v", code, m)
	}
	if got := sentStatus(t, e, ben, id); got["mine"] != false || got["canEdit"] != false {
		t.Fatalf("ben's view: %v", got)
	}
	if code, m := post(anna, path+id+"/edit", `{"message":"ร่างที่แก้"}`); code != 200 {
		t.Fatalf("sender edit: %d %v", code, m)
	}
	if code, m := post(admin, path+other+"/cancel", `{}`); code != 200 || m["details"].(map[string]any)["message"].(map[string]any)["status"] != SentCancelled {
		t.Fatalf("admin cancel: %d %v", code, m)
	}
	if code, _ := post(anna, path+"q20261104-102000-000000000000/cancel", `{}`); code != 404 {
		t.Fatalf("unknown id: %d", code)
	}

	e.runner.relayBusy = false
	e.svc.FlushOutbox(context.Background(), e.now)
	if timesTyped(e, "ร่างที่แก้") != 1 || timesTyped(e, "ร่างแรก") != 0 || timesTyped(e, "อีกอัน") != 0 {
		t.Fatalf("typed %q", typedTexts(e))
	}
	if code, m := post(anna, path+id+"/edit", `{"message":"สายไป"}`); code != 409 || m["code"] != "AIAGENT_NOT_QUEUED" {
		t.Fatalf("edit after typing: %d %v", code, m)
	}
	b, _ := os.ReadFile(e.auditFP)
	if !strings.Contains(string(b), "aiagent.sentEdit") || !strings.Contains(string(b), "aiagent.sentCancel") {
		t.Fatal("edit and cancel are not audited")
	}
}

// The snapshot carries each status without the text, and a user's snapshot
// marks which ones are theirs.
func TestSnapshotCarriesSentStatusesWithoutText(t *testing.T) {
	e, tok := sentEnv(t)
	e.runner.relayBusy = true
	id := sendMsg(t, e, tok, "ข้อความลับ")["messageId"].(string)
	code, _, raw := e.do(t, "GET", apiPrefix+"/snapshot", tok, "")
	if code != 200 || !strings.Contains(raw, `"sent":[{"id":"`+id+`","sessionId":"`+outboxSession+`","status":"queued","position":1`) {
		t.Fatalf("snapshot: %s", raw)
	}
	if strings.Count(raw, "ข้อความลับ") != 1 { // once, in pending; never in sent
		t.Fatalf("text in the sent list: %s", raw)
	}
}

// No push is sent when a message starts: the sender is watching the reply
// (owner, 2026-12-09). Only answer, waiting, review and done are pushed.
func TestNoPushWhenAMessageStarts(t *testing.T) {
	now := time.Now()
	snap := Snapshot{
		Sessions: []Session{{SessionID: outboxSession, DisplayName: "dev"}},
		Sent: []SentStatus{
			{ID: "q1", SessionID: outboxSession, Status: SentStarted, StatusAt: now, Mine: true, Away: true},
		},
	}
	for _, it := range pushItems(snap, nil) {
		if it.Kind == "started" {
			t.Fatalf("started push sent: %+v", it)
		}
	}
}

// A status change is announced as a "sent" event naming the session only.
func TestEventsAnnounceASentStatusChange(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	fastEvents(e)
	liveTranscript(t, e, "4646", "1001", "s-ev-0001")
	base := serveEnv(t, e.app)
	sc, code := openEvents(t, base, admin, nil)
	if code != 200 {
		t.Fatalf("open = %d", code)
	}
	sc.wait(t, "hello", "", 5*time.Second)

	e.svc.recordSent(sentRecord{ID: "m20261104-102000-0123456789ab", SessionID: "s-ev-0001", Text: "SECRET-TEXT", SentAt: e.now, Status: SentQueued}, e.now)
	sc.wait(t, "sent", "s-ev-0001", 5*time.Second)
	e.svc.updateSent("m20261104-102000-0123456789ab", func(r *sentRecord) bool { r.Status = SentDelivered; return true })
	sc.wait(t, "sent", "s-ev-0001", 5*time.Second)
	if strings.Contains(sc.text(), "SECRET") {
		t.Fatalf("an event carried content: %s", sc.text())
	}
}

// An edit is typed later, so a user's new text passes the same check as a
// send: no CLI command through the back door.
func TestEditOfAQueuedMessageIsCheckedLikeASend(t *testing.T) {
	e, _ := sentEnv(t)
	e.svc.AllowSharedUsers = true
	_, anna, _ := e.store.AddUser("anna", "")
	e.runner.relayBusy = true
	id := sendMsg(t, e, anna, "ร่างแรก")["messageId"].(string)
	code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/sent/"+id+"/edit", anna, `{"message":"!rm -rf ~"}`)
	if code != 403 || m["code"] != "AIAGENT_COMMAND_BLOCKED" {
		t.Fatalf("a shell command as an edit: %d %v", code, m)
	}
	if got := e.svc.PendingFor(outboxSession); len(got) != 1 || got[0].Message != "ร่างแรก" {
		t.Fatalf("the queued text changed: %v", got)
	}
}

// codexSentEnv is a live Codex session (cx-1) whose rollout has one old
// turn. Codex writes no queue line, so a typed message shows nothing until
// the agent takes it as a user turn.
func codexSentEnv(t *testing.T) (*env, string, string) {
	t.Helper()
	e := newEnv(t)
	tok, _ := e.store.Enable("test")
	roll := filepath.Join(e.home, ".codex", "sessions", "2026", "11", "04", "rollout-x.jsonl")
	writeFile(t, roll, strings.Join([]string{
		`{"timestamp":"2026-11-04T03:00:00Z","type":"session_meta","payload":{"id":"cx-1","cwd":"/home/dev/api","timestamp":"2026-11-04T03:00:00Z"}}`,
		codexTurn("2026-11-04T03:01:00Z", "assistant", "พร้อม"),
	}, "\n")+"\n")
	if err := os.MkdirAll(filepath.Join(e.proc, "777", "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(roll, filepath.Join(e.proc, "777", "fd", "9")); err != nil {
		t.Fatal(err)
	}
	return e, tok, roll
}

func codexTurn(ts, role, text string) string {
	kind := "input_text"
	if role == "assistant" {
		kind = "output_text"
	}
	return `{"timestamp":"` + ts + `","type":"response_item","payload":{"type":"message","role":"` + role + `","content":[{"type":"` + kind + `","text":"` + text + `"}]}}`
}

// typedSent records a message typed into sid at at, still sending.
func typedSent(e *env, id, sid, text string, at time.Time) {
	typed := at
	e.svc.recordSent(sentRecord{ID: id, SessionID: sid, Text: text, SentAt: at, Status: SentSending, TypedAt: &typed}, at)
}

func sentByID(t *testing.T, e *env, tok, sid, id string) map[string]any {
	t.Helper()
	code, m, _ := e.do(t, "GET", apiPrefix+"/sessions/"+sid+"/sent", tok, "")
	if code != 200 {
		t.Fatalf("list: %d %v", code, m)
	}
	for _, x := range m["details"].(map[string]any)["messages"].([]any) {
		if mm := x.(map[string]any); mm["id"] == id {
			return mm
		}
	}
	t.Fatalf("message %s not listed: %v", id, m)
	return nil
}

// A message typed into Codex, which logs no queue line, is "unknown" (it may
// well have arrived) after 30 minutes with no turn showing it, never failed;
// a later turn still moves it to started.
func TestCodexMessageWithNoEvidenceBecomesUnknownThenStarted(t *testing.T) {
	e, tok, roll := codexSentEnv(t)
	typedAt := e.now
	id := "m20261104-102000-0123456789ab"
	typedSent(e, id, "cx-1", "รันเทสให้หน่อย", typedAt)

	e.svc.RefreshSent(context.Background(), typedAt.Add(29*time.Minute))
	if got := sentByID(t, e, tok, "cx-1", id)["status"]; got != SentSending {
		t.Fatalf("at 29 min: %v", got)
	}

	e.svc.RefreshSent(context.Background(), typedAt.Add(30*time.Minute))
	got := sentByID(t, e, tok, "cx-1", id)
	if got["status"] != SentUnknown || got["canCancel"] != true || got["canEdit"] != false {
		t.Fatalf("at 30 min: %v", got)
	}

	appendLines(t, roll, codexTurn(typedAt.Add(40*time.Minute).UTC().Format(time.RFC3339), "user", "รันเทสให้หน่อย"))
	e.svc.RefreshSent(context.Background(), typedAt.Add(41*time.Minute))
	if got := sentByID(t, e, tok, "cx-1", id)["status"]; got != SentStarted {
		t.Fatalf("after the agent took it: %v", got)
	}
}

// Clearing an unknown message ends it as cancelled.
func TestUnknownMessageCanBeCleared(t *testing.T) {
	e, tok, _ := codexSentEnv(t)
	id := "m20261104-102000-0123456789ac"
	typedSent(e, id, "cx-1", "ข้อความหาย", e.now)
	e.svc.RefreshSent(context.Background(), e.now.Add(31*time.Minute))
	e.svc.mu.Lock()
	e.svc.lastWrite, e.svc.userWrites = time.Time{}, nil
	e.svc.mu.Unlock()
	code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/cx-1/sent/"+id+"/cancel", tok, `{}`)
	if code != 200 || m["details"].(map[string]any)["message"].(map[string]any)["status"] != SentCancelled {
		t.Fatalf("clear unknown: %d %v", code, m)
	}
}

// Claude Code logs its queue, so a message with no evidence is settled by the
// watchdog (sent_stuck.go) instead of staying sending for ever (owner,
// 2026-12-11). This used to assert "sending" after two hours.
func TestClaudeMessageWithNoEvidenceIsSettledNotSendingForever(t *testing.T) {
	e, tok := sentEnv(t)
	id := "m20261104-102000-0123456789ad"
	typedSent(e, id, outboxSession, "ยังไม่เห็น", e.now)
	e.svc.RefreshSent(context.Background(), e.now.Add(2*time.Hour))
	if got := sentStatus(t, e, tok, id)["status"]; got != SentUnknown {
		t.Fatalf("claude after 2 h: %v, want unknown (the pane cannot be read here)", got)
	}
}
