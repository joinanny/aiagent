package world

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// webHdr is what the web page sends with every request (web/app.js authHeaders).
var webHdr = map[string]string{ClientHeader: "web"}

// commandsTo returns the ledger's records for one session after every
// pending write.
func commandsTo(e *env, sid string) []commandRecord {
	e.svc.commands().wait()
	var out []commandRecord
	for _, r := range e.svc.commands().read() {
		if r.SID == sid {
			out = append(out, r)
		}
	}
	return out
}

func wantOneWebCommand(t *testing.T, e *env, sid string) {
	t.Helper()
	recs := commandsTo(e, sid)
	if len(recs) != 1 || recs[0].Ch != chWeb {
		all := e.svc.commands().read()
		t.Fatalf("commands to %s = %+v, want one web command (ledger %+v)", sid, recs, all)
	}
}

// Owner, 2026-12-06: the Dashboard showed Web 0 after a morning of work on
// the web. Only POST /sessions/:id/message and the workspace chat were
// counted; "Send to the agent" on a review, an answer to a question, a
// tracked job and a new session's first prompt were not. Each is one command
// a person sent, counted once under the channel it came from.

func TestReviewSentToTheAgentIsCountedAsACommand(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, workingJob, "claudeCode")
	if code, raw := e.doAs(t, "POST", apiPrefix+"/reviews/"+r.ID+"/decision", tok, oneItem, webHdr); code != 200 {
		t.Fatalf("send = %d %s", code, raw)
	}
	wantOneWebCommand(t, e, workingJob)
}

func TestReviewDecidedWithoutSendingIsNotACommand(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, workingJob, "claudeCode")
	if code, raw := e.doAs(t, "POST", apiPrefix+"/reviews/"+r.ID+"/decision", tok, `{"items":[{"title":"ข้อ 1","verdict":"revise","note":"ปุ่มเล็กไป"}],"note":"","send":false}`, webHdr); code != 200 {
		t.Fatalf("decide = %d %s", code, raw)
	}
	if recs := commandsTo(e, workingJob); len(recs) != 0 {
		t.Fatalf("a decision that typed nothing was counted: %+v", recs)
	}
}

func TestAnswerToAQuestionIsCountedAsACommand(t *testing.T) {
	e := bgEnv(t, "blocked", askUse("toolu_1", askSizeInput))
	e.col.Runner = dialogRunner{e.runner}
	tok, _ := e.store.Enable("test")
	e.runner.dialogScreen = sgrRE.ReplaceAllString(fixture(t, "single"), "")
	nextWrite(e)
	if code, raw := e.doAs(t, "POST", apiPrefix+"/sessions/"+bgID+"/answer", tok, `{"option":2}`, webHdr); code != 200 {
		t.Fatalf("answer = %d %s", code, raw)
	}
	wantOneWebCommand(t, e, bgID)
}

func TestAnswerToAJobDecisionIsCountedAsACommand(t *testing.T) {
	e := newEnv(t)
	tok, _ := e.store.Enable("test")
	e.runner.sessions = "api\t1\n"
	e.runner.panes = "api\tagent\t1\tclaude\n"
	writeFile(t, filepath.Join(e.runs, "ENG-20261104-002.json"), `{"id":"ENG-20261104-002","task":"t","workspace":"api","session":"api","status":"WAITING_DECISION","created_at":"2026-11-04T01:00:00Z","updated_at":"2026-11-04T01:00:00Z","decision":{"question":"merge?","options":["yes","no"]}}`)
	if code, raw := e.doAs(t, "POST", apiPrefix+"/runs/ENG-20261104-002/answer", tok, `{"answer":"yes"}`, webHdr); code != 200 {
		t.Fatalf("answer = %d %s", code, raw)
	}
	e.svc.commands().wait()
	recs := e.svc.commands().read()
	if len(recs) != 1 || recs[0].Ch != chWeb || recs[0].SID == "" {
		t.Fatalf("ledger = %+v, want one web command", recs)
	}
}

func TestJobThatOpensASessionIsCountedAsACommand(t *testing.T) {
	e := newEnv(t)
	e.col.Runner = hybridRunner{e.runner}
	admin, _ := e.store.Enable("test")
	dir := filepath.Join(t.TempDir(), "example-assistant")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.col.Workspaces = []workspaceEntry{{name: "example-assistant", session: "core", dir: dir, provider: "claude"}}
	e.svc.lastWrite = time.Time{}
	code, raw := e.doAs(t, "POST", apiPrefix+"/missions", admin, `{"provider":"claude","task":"เริ่มงาน"}`, webHdr)
	if code != 200 {
		t.Fatalf("mission = %d %s", code, raw)
	}
	e.svc.commands().wait()
	recs := e.svc.commands().read()
	if len(recs) != 1 || recs[0].Ch != chWeb || recs[0].SID == "" {
		t.Fatalf("ledger = %+v, want one web command", recs)
	}
}

func TestNewSessionWithAFirstPromptIsCountedAsACommand(t *testing.T) {
	e := newEnv(t)
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")
	e.col.Runner = hybridRunner{e.runner}
	repo := initTestGitRepo(t)
	e.col.Workspaces = []workspaceEntry{{name: "aiagent", session: "aiagent", dir: repo, provider: "claude"}}
	admin, _ := e.store.Enable("test")

	e.svc.lastWrite = time.Time{}
	if code, raw := e.doAs(t, "POST", apiPrefix+"/sessions", admin, `{"workspace":"aiagent","provider":"codex","name":"no-prompt","worktree":false}`, webHdr); code != 200 {
		t.Fatalf("create = %d %s", code, raw)
	}
	e.svc.commands().wait()
	if recs := e.svc.commands().read(); len(recs) != 0 {
		t.Fatalf("a session opened without a prompt was counted: %+v", recs)
	}

	e.svc.lastWrite = time.Time{}
	if code, raw := e.doAs(t, "POST", apiPrefix+"/sessions", admin, `{"workspace":"aiagent","provider":"codex","name":"with-prompt","prompt":"แก้โค้ดให้ที","worktree":false}`, webHdr); code != 200 {
		t.Fatalf("create = %d %s", code, raw)
	}
	e.svc.commands().wait()
	recs := e.svc.commands().read()
	if len(recs) != 1 || recs[0].Ch != chWeb || recs[0].SID == "" {
		t.Fatalf("ledger = %+v, want one web command", recs)
	}
}

// The same draft sent twice (the page reuses its sendId) is typed once and
// counted once.
func TestRepeatedSendIDIsCountedOnce(t *testing.T) {
	e := countsEnv(t)
	tok, _ := e.store.Enable("test")
	body := `{"message":"ทำต่อ","sendId":"draft-0001"}`
	for i := 0; i < 2; i++ {
		e.svc.lastWrite = time.Time{}
		if code, raw := e.doAs(t, "POST", apiPrefix+"/sessions/"+outboxSession+"/message", tok, body, webHdr); code != 200 {
			t.Fatalf("send %d = %d %s", i, code, raw)
		}
	}
	wantOneWebCommand(t, e, outboxSession)
}

// A room answers every counted command with commandSid; the main service
// counts what the room names, and never a replayed answer.
func TestForwardedCommandIsReadFromTheRoomsAnswer(t *testing.T) {
	for _, c := range []struct {
		path, answer, want string
	}{
		{"/reviews/r-1/decision", `{"ok":true,"details":{"commandSid":"s-7"}}`, "s-7"},
		{"/sessions/abc-1/answer", `{"ok":true,"details":{"commandSid":"abc-1"}}`, "abc-1"},
		{"/missions", `{"ok":true,"details":{"commandSid":"s-8","sessionId":"s-8"}}`, "s-8"},
		{"/sessions", `{"ok":true,"details":{"sessionId":"s-9"}}`, ""}, // opened without a prompt
		{"/runs/ENG-1/answer", `{"ok":true,"details":{"commandSid":"ENG-1"}}`, "ENG-1"},
		{"/sessions/abc-1/message", `{"ok":true,"details":{"commandSid":"abc-1","replayed":true}}`, ""},
		{"/reviews/r-1/decision", `{"ok":true,"details":{"commandSid":"../x"}}`, ""},
	} {
		if got := forwardedSend(c.path, []byte(c.answer)); got != c.want {
			t.Errorf("forwardedSend(%q, %q) = %q, want %q", c.path, c.answer, got, c.want)
		}
	}
}
