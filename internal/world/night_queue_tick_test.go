package world

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const nightTitle, nightBug = "login loops", "open /login\ntwice"

// nightEnv has one idle Claude Code session of the service's own, a normal
// Claude budget, the queue on for that session and one approved task.
func nightEnv(t *testing.T) *env {
	t.Helper()
	e := outboxEnv(t)
	writeClaudeUsage(t, e, 10) // half the week left: normal
	if _, err := e.svc.night.settings(true, outboxSession); err != nil {
		t.Fatal(err)
	}
	approveNight(t, e, nightTitle, nightBug)
	return e
}

func approveNight(t *testing.T, e *env, title, bug string) string {
	t.Helper()
	task, err := e.svc.night.add(title, bug, e.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.night.move(task.ID, nightApproved, []string{nightPending}, nil); err != nil {
		t.Fatal(err)
	}
	return task.ID
}

func tickNight(e *env) {
	e.col.invalidate()
	e.svc.applyNightQueue(context.Background())
}

func nightMessages(e *env) []string {
	var out []string
	for _, s := range typedTexts(e) {
		if strings.Contains(s, "[aiagent night-queue ") {
			out = append(out, s)
		}
	}
	return out
}

func firstNight(t *testing.T, e *env) NightTask {
	t.Helper()
	return nightTasks(t, e)[0]
}

func TestNightQueueTypesTheApprovedTaskOnce(t *testing.T) {
	e := nightEnv(t)
	approveNight(t, e, "second", "b")
	tickNight(e)
	tickNight(e)
	got := nightMessages(e)
	if len(got) != 1 {
		t.Fatalf("typed %d times: %q", len(got), got)
	}
	if !strings.HasPrefix(got[0], "[aiagent night-queue nq-0001]\nข้อความนี้มาจากระบบ ไม่ใช่คำตอบของคำถาม") {
		t.Errorf("first lines:\n%s", got[0])
	}
	for _, want := range []string{"หัวข้อ: login loops", "> open /login\n> twice", "เทสต์ที่ล้ม", "ห้าม push, merge, deploy", "aiagent review", "aiagent job-done"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("message is missing %q:\n%s", want, got[0])
		}
	}
	task := firstNight(t, e)
	if task.Status != "running" || task.SessionID != outboxSession || task.MessageID == "" || task.StartedAt == nil || !task.StartedAt.Equal(e.now) || task.Waiting != "" {
		t.Fatalf("task = %+v", task)
	}
	if second := nightTasks(t, e)[1]; second.Status != "approved" {
		t.Fatalf("second = %+v", second)
	}
	audit := auditText(t, e)
	if strings.Count(audit, "aiagent.nightQueueSend") != 2 {
		t.Errorf("want intent + result:\n%s", audit)
	}
	if strings.Contains(audit, "login") || strings.Contains(audit, "twice") {
		t.Errorf("audit carries the task text:\n%s", audit)
	}
}

func TestNightQueueIsMarkedRunningOnDiskBeforeTyping(t *testing.T) {
	e := nightEnv(t)
	var seen []string
	e.runner.afterType = func() {
		q, _ := e.svc.night.read()
		seen = append(seen, q.Tasks[0].Status+" "+q.Tasks[0].SessionID)
	}
	tickNight(e)
	if len(seen) == 0 || seen[0] != "running "+outboxSession {
		t.Fatalf("on disk while typing: %q", seen)
	}
}

func TestNightQueueSendsNothingWhenOff(t *testing.T) {
	for name, off := range map[string]func(*env){
		"queue":   func(e *env) { _, _ = e.svc.night.settings(false, outboxSession) },
		"service": func(e *env) { _ = e.store.Disable("t") },
		"a room":  func(e *env) { e.col.IsUserRoom = true },
	} {
		t.Run(name, func(t *testing.T) {
			e := nightEnv(t)
			off(e)
			tickNight(e)
			if got := nightMessages(e); len(got) != 0 || firstNight(t, e).Status != "approved" {
				t.Fatalf("typed %q", got)
			}
		})
	}
}

func TestNightQueueWaitsForTheBudget(t *testing.T) {
	for name, set := range map[string]func(*env){
		"tight":   func(e *env) { writeClaudeUsage(t, e, 90) },
		"stop":    func(e *env) { writeClaudeUsage(t, e, 96) },
		"stale":   func(e *env) { e.now = e.now.Add(48 * time.Hour); e.col.invalidate() },
		"no file": func(e *env) { writeFile(t, UsagePath(e.home), `{}`); e.col.invalidate() },
	} {
		t.Run(name, func(t *testing.T) {
			e := nightEnv(t)
			set(e)
			tickNight(e)
			task := firstNight(t, e)
			if len(nightMessages(e)) != 0 || task.Status != "approved" || task.Waiting != waitNightBudget {
				t.Fatalf("task = %+v, typed %q", task, nightMessages(e))
			}
		})
	}
}

func TestNightQueueWaitsForARestingSession(t *testing.T) {
	sessionFile := func(e *env, status string) {
		writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
			`{"pid":5001,"sessionId":"`+outboxSession+`","cwd":"/root","procStart":"51","kind":"bg","status":"`+status+`"}`)
	}
	for name, c := range map[string]struct {
		set func(*env)
		why string
	}{
		"busy":            {func(e *env) { sessionFile(e, "busy") }, waitNightBusy},
		"shows a prompt":  {func(e *env) { sessionFile(e, "waiting") }, waitNightBusy},
		"message waits":   {func(e *env) { _, _ = e.svc.Enqueue(outboxSession, "ทำต่อ", e.now) }, waitNightBusy},
		"job done waits":  {func(e *env) { e.svc.noteJobDone(outboxSession, e.now) }, waitNightBusy},
		"no such session": {func(e *env) { _, _ = e.svc.night.settings(true, revertSession) }, waitNightNoSession},
	} {
		t.Run(name, func(t *testing.T) {
			e := nightEnv(t)
			c.set(e)
			tickNight(e)
			task := firstNight(t, e)
			if len(nightMessages(e)) != 0 || task.Status != "approved" || task.Waiting != c.why {
				t.Fatalf("task = %+v, typed %q", task, nightMessages(e))
			}
		})
	}
}

// A send that certainly typed nothing is tried again; it never goes to the
// outbox, which would type it later by itself.
func TestNightQueueTypedNothingGoesBackToApproved(t *testing.T) {
	e := nightEnv(t)
	e.runner.relayBusy = true
	tickNight(e)
	task := firstNight(t, e)
	if task.Status != "approved" || task.Waiting != waitNightBusy || task.StartedAt != nil || len(nightMessages(e)) != 0 || len(e.svc.PendingFor("")) != 0 {
		t.Fatalf("task = %+v, typed %q, outbox %+v", task, nightMessages(e), e.svc.PendingFor(""))
	}
	e.runner.relayBusy = false
	tickNight(e)
	if got := firstNight(t, e); got.Status != "running" || got.Waiting != "" || len(nightMessages(e)) != 1 {
		t.Fatalf("task = %+v", got)
	}
}

func TestNightQueueUncertainSendIsNeverResent(t *testing.T) {
	e := nightEnv(t)
	e.runner.crashOnEnter = true
	func() {
		defer func() { _ = recover() }()
		tickNight(e) // the service dies mid-send
	}()
	e.runner.crashOnEnter = false
	typed := len(nightMessages(e))
	tickNight(e)
	tickNight(e)
	task := firstNight(t, e)
	if task.Status != "failed" || task.Reason != "send_uncertain" || task.EndedAt == nil || len(nightMessages(e)) != typed {
		t.Fatalf("task = %+v, typed %d then %d", task, typed, len(nightMessages(e)))
	}
}

func TestNightQueueMovesToReviewWhenTheSessionHandsIn(t *testing.T) {
	e := nightEnv(t)
	e.now = e.now.Add(-time.Hour)
	handIn(t, e, outboxSession) // an earlier page of the same session
	e.now = e.now.Add(time.Hour)
	tickNight(e)
	e.now = e.now.Add(time.Minute)
	handIn(t, e, revertSession) // another session's
	tickNight(e)
	if got := firstNight(t, e); got.Status != "running" {
		t.Fatalf("task = %+v", got)
	}
	handIn(t, e, outboxSession)
	tickNight(e)
	task := firstNight(t, e)
	if task.Status != "review" || !reviewIDRE.MatchString(task.ReviewID) || task.EndedAt == nil {
		t.Fatalf("task = %+v", task)
	}
}

func TestNightQueueFailsALostOrSlowTask(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(*env)
		reason string
	}{
		"three hours":  {func(e *env) { e.now = e.now.Add(3*time.Hour + time.Second) }, "timeout"},
		"session gone": {func(e *env) { e.now = e.now.Add(time.Minute); removeFile(e, "5001.json") }, "session_gone"},
	} {
		t.Run(name, func(t *testing.T) {
			e := nightEnv(t)
			approveNight(t, e, "second", "b")
			tickNight(e)
			c.set(e)
			tickNight(e)
			task := firstNight(t, e)
			if task.Status != "failed" || task.Reason != c.reason || task.EndedAt == nil {
				t.Fatalf("task = %+v", task)
			}
			// that tick starts nothing else
			if len(nightMessages(e)) != 1 || nightTasks(t, e)[1].Status != "approved" {
				t.Fatalf("second = %+v", nightTasks(t, e)[1])
			}
		})
	}
}

// `aiagent job-done` clears the session: the same process goes on under a new
// id, which takes the next task, and whose conversation the choice follows.
func TestNightQueueFollowsTheSessionAcrossAClear(t *testing.T) {
	e := nightEnv(t)
	approveNight(t, e, "second", "b")
	tickNight(e)
	e.now = e.now.Add(time.Minute)
	handIn(t, e, outboxSession)
	tickNight(e)
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
		`{"pid":5001,"sessionId":"`+clearedSession+`","cwd":"/root","procStart":"51","kind":"bg","status":"idle"}`)
	writeClaudeUsage(t, e, 10)
	tickNight(e)
	second := nightTasks(t, e)[1]
	if second.Status != "running" || second.SessionID != clearedSession || len(nightMessages(e)) != 2 {
		t.Fatalf("second = %+v", second)
	}
}

func removeFile(e *env, session string) {
	_ = os.Remove(filepath.Join(e.home, ".claude", "sessions", session))
}

// noEnter types the text and then fails on the Enter: it may or may not have
// reached the agent.
type noEnter struct{ *fakeRunner }

func (r noEnter) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == "tmux" && args[0] == "send-keys" && args[len(args)-1] == "Enter" {
		return nil, errors.New("exit status 1")
	}
	return r.fakeRunner.Run(ctx, name, args...)
}

func TestNightQueueUnclearSendErrorFails(t *testing.T) {
	e := nightEnv(t)
	e.col.Runner = noEnter{e.runner}
	tickNight(e)
	task := firstNight(t, e)
	if task.Status != "failed" || task.Reason != "send_uncertain" || task.EndedAt == nil {
		t.Fatalf("task = %+v, typed %q", task, nightMessages(e))
	}
	e.col.Runner = e.runner
	typed := len(nightMessages(e))
	tickNight(e)
	if typed != 1 || len(nightMessages(e)) != 1 || len(e.svc.PendingFor("")) != 0 {
		t.Fatalf("sent again: %q", nightMessages(e))
	}
	if audit := auditText(t, e); strings.Contains(audit, "login") || !strings.Contains(audit, "send_uncertain") {
		t.Errorf("audit:\n%s", audit)
	}
}
