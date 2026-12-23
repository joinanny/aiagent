package world

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const workingJob = "cccc3333-0000-0000-0000-000000000000"

// workingJobEnv is a background job the daemon is running right now.
func workingJobEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.now = time.Now()
	e.runner.agentsJSON = `[{"id":"cccc3333","sessionId":"` + workingJob + `","name":"example","kind":"background","state":"working","cwd":"/root"}]`
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", workingJob+".jsonl"),
		`{"type":"user","timestamp":"2026-11-04T03:00:00Z","message":{"content":"go"}}`+"\n")
	return e
}

// The review answer to a running job failed with "trust this folder" for ever:
// an earlier try had left a `claude --resume` relay sitting on the trust
// dialog, and every send reused that pane. A pane on the trust dialog never
// loaded the conversation, so it is replaced; a running job is attached to.
func TestSendReplacesARelayStuckOnTheTrustDialog(t *testing.T) {
	e := workingJobEnv(t)
	e.runner.relayUp = true
	e.runner.trustPrompt = true
	e.runner.paneStart = "new-session -d -s aiagent-cccc3333 -x 220 -y 50 -c /root claude --resume " + workingJob
	if _, err := e.col.SendToSession(context.Background(), workingJob, "ตรวจแล้ว ผ่าน"); err != nil {
		t.Fatalf("send past a relay stuck on the trust dialog: %v", err)
	}
	starts := relayStarts(e)
	if len(starts) != 1 || !strings.Contains(starts[0], "claude attach cccc3333") {
		t.Fatalf("relay starts = %q, want one claude attach cccc3333", starts)
	}
	if timesTyped(e, "ตรวจแล้ว ผ่าน") != 1 {
		t.Fatal("the answer was not typed")
	}
}

// The trust error names the folder, so the owner knows where to say Yes.
func TestTrustErrorNamesTheFolder(t *testing.T) {
	e := doneJobEnv(t)
	e.runner.trustPrompt = true
	_, err := e.col.SendToSession(context.Background(), doneJob, "ตรวจแล้ว ผ่าน")
	if err == nil || !strings.Contains(err.Error(), "trust") || !strings.Contains(err.Error(), "/root") {
		t.Fatalf("err = %v, want the trust problem and the folder /root", err)
	}
}

func reviewFor(t *testing.T, e *env, sid, runtime string) *Review {
	t.Helper()
	r, err := FileReview(e.home, "EXAMPLE build 7", "", sid, runtime, "/root/repo", nil, []byte("<h2>ข้อ 1</h2>"), e.now)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const oneItem = `{"items":[{"title":"ข้อ 1","verdict":"revise","note":"ปุ่มเล็กไป"}],"note":"","send":true}`

// The send button types the composed answer into the review's own session
// and records on the review that, how and when it was sent.
func TestReviewSendReachesTheSessionAndIsRecorded(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, workingJob, "claudeCode")
	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code != 200 {
		t.Fatalf("send: %d %v", code, m)
	}
	d := m["details"].(map[string]any)
	if via, _ := d["via"].(string); !strings.Contains(via, "relay") {
		t.Fatalf("via = %v", d["via"])
	}
	if timesTyped(e, d["reply"].(string)) != 1 {
		t.Fatal("the composed answer was not typed into the session")
	}
	got := e.col.Reviews()[0]
	if got.Status != "revise" || got.SentAt == nil || !strings.Contains(got.SentVia, "relay") || got.Delivery == "" {
		t.Fatalf("review not recorded as sent: %+v", got)
	}
}

// A session that is no longer running is brought back as a background job in
// its folder and given the answer through an attach, the way the web resumes a
// stopped session. It is never an interactive CLI of the relay's own.
func TestReviewSendResumesAStoppedSession(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now()
	tok, _ := e.store.Enable("test")
	const sid = "dddd4444-0000-0000-0000-000000000000"
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", sid+".jsonl"),
		`{"type":"user","cwd":"/root","timestamp":"2026-01-01T03:00:00Z","message":{"content":"go"}}`+"\n")
	r := reviewFor(t, e, sid, "claudeCode")
	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code != 200 {
		t.Fatalf("send to a stopped session: %d %v", code, m)
	}
	wake := "claude --bg --resume " + sid
	if runs := claudeRuns(e); len(runs) != 1 || "claude "+runs[0] != wake || e.runner.runDirs[wake] != "/root" {
		t.Fatalf("claude runs = %q in %q, want [%q] in /root", runs, e.runner.runDirs[wake], wake)
	}
	starts := relayStarts(e)
	if len(starts) != 1 || !strings.HasSuffix(starts[0], " claude attach dddd4444") {
		t.Fatalf("relay starts = %q, want one claude attach dddd4444", starts)
	}
	if got := e.col.Reviews()[0]; got.SentAt == nil || !strings.Contains(got.SentVia, "resume") {
		t.Fatalf("review not recorded as sent by resume: %+v", got)
	}
}

// A busy agent gets the answer from the outbox when it is free; the review is
// answered and says so.
func TestReviewSendToABusySessionIsQueued(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	e.runner.relayBusy = true
	r := reviewFor(t, e, workingJob, "claudeCode")
	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code != 200 {
		t.Fatalf("send to a busy session: %d %v", code, m)
	}
	if q, _ := m["details"].(map[string]any)["queued"].(bool); !q {
		t.Fatalf("not queued: %v", m)
	}
	if len(e.svc.PendingFor(workingJob)) != 1 {
		t.Fatal("the answer is not in the outbox")
	}
	if got := e.col.Reviews()[0]; got.SentVia != "queued" || got.Status != "revise" {
		t.Fatalf("review = %+v", got)
	}
}

// Nothing to send to: the review stays open, so it can still be copied, and
// the error says what to do.
func TestReviewSendWithNoReachableSessionStaysOpen(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now()
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, "eeee5555-0000-0000-0000-000000000000", "codexCli")
	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code == 200 || !strings.Contains(m["message"].(string), "คัดลอก") {
		t.Fatalf("send with nothing to reach: %d %v", code, m)
	}
	if got := e.col.Reviews()[0]; got.Status != "open" || got.SentAt != nil {
		t.Fatalf("a failed send answered the review: %+v", got)
	}
}

// A background job the daemon keeps as done (no process, `claude attach`
// wakes it) is the review's own session. Owner, 2026-12-08: "ส่งให้ agent"
// on a review answered "session นี้เปิดอยู่ใน Claude Code อีกที่" although
// nothing had it open: the send took it for a stopped session and ran
// `claude --bg --resume` on a session the daemon still lists, which only
// starts a copy under a new id. It is reached by attach, like any other send.
func TestReviewSendToADoneJobAttachesInsteadOfResumingACopy(t *testing.T) {
	e := doneJobEnv(t)
	e.runner.trustOnAttach = false
	e.runner.bgResumeOut = "backgrounded · 9f9f9f9f (idle — send a prompt to start)\n"
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, doneJob, "claudeCode")
	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code != 200 {
		t.Fatalf("send to a done job: %d %v", code, m)
	}
	for _, run := range claudeRuns(e) {
		if strings.Contains(run, "--resume") {
			t.Fatalf("claude runs = %q, want no --resume for a job the daemon lists", claudeRuns(e))
		}
	}
	starts := relayStarts(e)
	if len(starts) != 1 || !strings.HasSuffix(starts[0], " claude attach bbbb2222") {
		t.Fatalf("relay starts = %q, want one claude attach bbbb2222", starts)
	}
	if got := e.col.Reviews()[0]; got.SentAt == nil || got.Status != "revise" {
		t.Fatalf("review not recorded as sent: %+v", got)
	}
}

// A page filed over ssh from another machine names a session this one does
// not have, or none: the admin picks a running session here to take the answer
// (owner, 2026-12-23: every such answer was copied and pasted by hand).
func TestReviewSendToASessionTheAdminPicks(t *testing.T) {
	for name, own := range map[string]string{"no session": "", "a session of another machine": "eeee5555-0000-0000-0000-000000000000"} {
		t.Run(name, func(t *testing.T) {
			e := workingJobEnv(t)
			tok, _ := e.store.Enable("test")
			r := reviewFor(t, e, own, "")
			send := func(to string) (int, map[string]any) {
				nextWrite(e)
				code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, strings.Replace(oneItem, `"send":true`, `"send":true,"sendTo":"`+to+`"`, 1))
				return code, m
			}
			for _, bad := range []string{"ffff6666-0000-0000-0000-000000000000", "../x", "c"} {
				if code, m := send(bad); code == 200 || e.col.Reviews()[0].Status != "open" {
					t.Fatalf("sent to %q: %d %v", bad, code, m)
				}
			}
			if code, m := send(workingJob); code != 200 {
				t.Fatalf("send: %d %v", code, m)
			}
			got := e.col.Reviews()[0]
			if got.Status != "revise" || got.SentAt == nil || got.SentTo != workingJob || got.SessionID != own {
				t.Fatalf("review = %+v", got)
			}
			// typed once; the session did not file the page, so the text says so
			n := 0
			for _, text := range typedTexts(e) {
				if strings.Contains(text, "ปุ่มเล็กไป") && strings.Contains(text, otherSessionLine) {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("typed %d times: %q", n, typedTexts(e))
			}
		})
	}
}
