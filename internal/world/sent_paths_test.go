package world

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// Owner, 2026-12-09: every way a message reaches an agent has the same
// delivery status as a chat message: a review answer, a delegation, a
// workspace message and the PM's own messages are all sent records of the
// session they reach, with the route they came by as their source.

func sentList(t *testing.T, e *env, tok, sid string) []map[string]any {
	t.Helper()
	code, m, _ := e.do(t, "GET", apiPrefix+"/sessions/"+sid+"/sent", tok, "")
	if code != 200 {
		t.Fatalf("list: %d %v", code, m)
	}
	var out []map[string]any
	for _, x := range m["details"].(map[string]any)["messages"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func onlySent(t *testing.T, e *env, tok, sid string) map[string]any {
	t.Helper()
	l := sentList(t, e, tok, sid)
	if len(l) != 1 {
		t.Fatalf("sent records for %s = %v, want one", sid, l)
	}
	return l[0]
}

// A chat message keeps saying it came from the chat.
func TestAChatMessageIsSourceMessage(t *testing.T) {
	e, tok := sentEnv(t)
	sendMsg(t, e, tok, "สวัสดี")
	if got := onlySent(t, e, tok, outboxSession); got["source"] != "message" {
		t.Fatalf("source = %v, want message", got["source"])
	}
}

func TestAReviewAnswerHasADeliveryStatus(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, workingJob, "claudeCode")
	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code != 200 {
		t.Fatalf("send: %d %v", code, m)
	}
	d := m["details"].(map[string]any)
	id, _ := d["messageId"].(string)
	if !sentIDRE.MatchString(id) || d["status"] != SentSending {
		t.Fatalf("reply = %v, want a messageId and status sending (nothing in the transcript)", d)
	}
	got := onlySent(t, e, tok, workingJob)
	if got["id"] != id || got["source"] != "review" || got["text"] != d["reply"] {
		t.Fatalf("record = %v", got)
	}
}

// A queued review answer can be cancelled like any queued message, and the
// review is then open again: nothing reached the agent.
func TestAQueuedReviewAnswerCanBeCancelledAndTheReviewReopens(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	e.runner.relayBusy = true
	r := reviewFor(t, e, workingJob, "claudeCode")
	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code != 200 {
		t.Fatalf("send: %d %v", code, m)
	}
	d := m["details"].(map[string]any)
	if d["status"] != SentQueued || d["position"] != float64(1) || d["queued"] != true {
		t.Fatalf("reply = %v, want queued at position 1", d)
	}
	id := d["messageId"].(string)
	if got := onlySent(t, e, tok, workingJob); got["canEdit"] != true || got["source"] != "review" {
		t.Fatalf("record = %v", got)
	}
	time.Sleep(writeSpacing)
	if code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+workingJob+"/sent/"+id+"/cancel", tok, `{}`); code != 200 {
		t.Fatalf("cancel: %d %v", code, m)
	}
	if len(e.svc.PendingFor(workingJob)) != 0 {
		t.Fatal("the cancelled answer is still in the outbox")
	}
	if got := e.col.Reviews()[0]; got.Status != "open" || got.SentAt != nil {
		t.Fatalf("review after cancel = %+v, want open again", got)
	}
}

func TestADelegationHasADeliveryStatus(t *testing.T) {
	e, tok := sentEnv(t)
	out, err := e.svc.agentSend(context.Background(), "bbbb2222-0000-0000-0000-000000000002", outboxSession, "งานจาก PM", originPM)
	if err != nil {
		t.Fatal(err)
	}
	if !sentIDRE.MatchString(out.MessageID) || out.Status != SentSending {
		t.Fatalf("outcome = %+v", out)
	}
	got := onlySent(t, e, tok, outboxSession)
	if got["source"] != "delegation" || got["mine"] != false || got["id"] != out.MessageID {
		t.Fatalf("record = %v", got)
	}

	e.runner.relayBusy = true
	q, err := e.svc.agentSend(context.Background(), "bbbb2222-0000-0000-0000-000000000002", outboxSession, "งานที่สอง", originPM)
	if err != nil || q.Status != SentQueued || q.Position != 1 || q.Via != "queued" {
		t.Fatalf("busy: %+v %v", q, err)
	}
	// the admin may take a queued delegation back
	for _, m := range sentList(t, e, tok, outboxSession) {
		if m["id"] == q.MessageID && m["canCancel"] != true {
			t.Fatalf("admin cannot cancel a queued delegation: %v", m)
		}
	}
}

func TestAWorkspaceMessageHasADeliveryStatus(t *testing.T) {
	e := newEnv(t)
	tok, _ := e.store.Enable("test")
	// the workspace docs runs session in-tmux in its pane (shell 900 → claude 4242)
	fakeProc(t, e.proc, "900", "1")
	fakeProcPPID(t, e.proc, "4242", "777", "900")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "4242.json"), `{"pid":4242,"sessionId":"in-tmux","cwd":"/home/dev/docs","procStart":"777","status":"idle"}`)
	e.runner.sessions = "docs\t1\n"
	e.runner.panes = "docs\tagent\t1\tclaude\t900\n"
	code, m, _ := e.do(t, "POST", apiPrefix+"/messages", tok, `{"workspace":"docs","message":"ทำต่อ"}`)
	if code != 200 {
		t.Fatalf("send: %d %v", code, m)
	}
	d := m["details"].(map[string]any)
	if id, _ := d["messageId"].(string); !sentIDRE.MatchString(id) || d["status"] != SentSending || d["sessionId"] != "in-tmux" {
		t.Fatalf("reply = %v", d)
	}
	if got := onlySent(t, e, tok, "in-tmux"); got["source"] != "workspace" {
		t.Fatalf("record = %v", got)
	}
}

// The PM session's own brief is a tracked message too, sent by no person.
func TestAMessageToThePMSessionHasADeliveryStatus(t *testing.T) {
	e, tok := sentEnv(t)
	if err := e.svc.deliverPM(context.Background(), outboxSession, "อ่าน brief"); err != nil {
		t.Fatal(err)
	}
	got := onlySent(t, e, tok, outboxSession)
	if got["source"] != "pm" || got["mine"] != false {
		t.Fatalf("record = %v", got)
	}
}

// A message to the built-in PM is taken at once (the PM starts thinking).
func TestAMessageToTheBuiltInPMSaysItStarted(t *testing.T) {
	e, tok := pmEnv(t, &fakePM{plan: twoStepPlan()})
	code, m, _ := e.do(t, "POST", "/aiagent/api/pm/messages", tok, `{"text":"วางแผน"}`)
	e.svc.bg.Wait()
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	d := m["details"].(map[string]any)
	if d["messageId"] == nil || d["status"] != SentStarted {
		t.Fatalf("reply = %v", d)
	}
}
