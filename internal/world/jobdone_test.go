package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Owner, 2026-12-10: ending a job must not need the web or app. The agent
// runs `aiagent job-done`; the room's service then types /clear (and the model
// goes back to the default) when the session is at rest.

const clearedSession = "eeee5555-0000-4000-8000-000000000000"

func jobDoneAudits(e *env) int {
	log, _ := os.ReadFile(e.auditFP)
	return strings.Count(string(log), "aiagent.jobDone")
}

func TestJobDoneTypesClearOnceWhenTheSessionRests(t *testing.T) {
	e := revertEnv(t, "claude-opus-5-5", newEnv(t).now.Add(-time.Minute))
	registerRevertSession(t, e, revertSession, "busy") // the turn that runs job-done
	e.svc.noteJobDone(revertSession, e.now)
	tickReverts(e)
	if got := typedTexts(e); len(got) != 0 {
		t.Fatalf("typed into a working session: %v", got)
	}
	registerRevertSession(t, e, revertSession, "idle")
	tickReverts(e)
	tickReverts(e)
	if n := timesTyped(e, "/clear"); n != 1 {
		t.Fatalf("/clear typed %d times (%v), want once", n, typedTexts(e))
	}
	if c := jobDoneAudits(e); c != 2 {
		t.Fatalf("intent + result expected, found %d audit records", c)
	}
	// the cleared session shows up in the same process: the model goes back
	registerRevertSession(t, e, clearedSession, "idle")
	tickReverts(e)
	tickReverts(e)
	if n := timesTyped(e, backToDefault); n != 1 {
		t.Fatalf("after the clear the model goes back once; typed %d (%v)", n, typedTexts(e))
	}
	if got := revertShown(e, clearedSession); got == nil || got.Applied != revertNow {
		t.Fatalf("modelRevert notice = %+v", got)
	}
}

func TestJobDoneNeverTypesWhileAnAnswerIsWaited(t *testing.T) {
	t.Run("a message is queued for it", func(t *testing.T) {
		e := revertEnv(t, "claude-sonnet-5-5", newEnv(t).now)
		e.svc.noteJobDone(revertSession, e.now)
		if _, err := e.svc.Enqueue(revertSession, "ทำต่อ", e.now); err != nil {
			t.Fatal(err)
		}
		e.svc.applyModelReverts(t.Context())
		if n := timesTyped(e, "/clear"); n != 0 {
			t.Fatal("cleared under a message about to be delivered")
		}
	})
	t.Run("not live", func(t *testing.T) {
		e := revertEnv(t, "claude-sonnet-5-5", newEnv(t).now)
		e.svc.noteJobDone("ffff6666-0000-4000-8000-000000000000", e.now)
		tickReverts(e)
		if n := timesTyped(e, "/clear"); n != 0 {
			t.Fatal("typed for a session that is not there")
		}
	})
}

func TestJobDoneOlderThanTenMinutesIsIgnoredAndAudited(t *testing.T) {
	e := revertEnv(t, "claude-sonnet-5-5", newEnv(t).now)
	e.svc.noteJobDone(revertSession, e.now.Add(-11*time.Minute))
	tickReverts(e)
	if n := timesTyped(e, "/clear"); n != 0 {
		t.Fatal("an old marker cleared the session")
	}
	if jobDoneAudits(e) == 0 {
		t.Fatal("an ignored marker is not audited")
	}
	// and it is gone: still nothing a minute later
	tickReverts(e)
	if timesTyped(e, "/clear") != 0 {
		t.Fatal("typed later")
	}
}

func TestJobDoneTwiceInOneIdleMomentClearsOnce(t *testing.T) {
	e := revertEnv(t, "claude-sonnet-5-5", newEnv(t).now)
	e.svc.noteJobDone(revertSession, e.now)
	e.svc.noteJobDone(revertSession, e.now)
	tickReverts(e)
	tickReverts(e)
	if n := timesTyped(e, "/clear"); n != 1 {
		t.Fatalf("typed %d times", n)
	}
}

// A terminal session is never typed into; Codex and Antigravity have no
// /clear that aiagent can type. The model is only told (next start).
func TestJobDoneInASessionThatCannotBeTypedIntoOnlyTellsTheModel(t *testing.T) {
	e := revertEnv(t, "claude-opus-5-5", newEnv(t).now.Add(-time.Hour))
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
		`{"pid":5001,"sessionId":"`+revertSession+`","cwd":"/root","procStart":"51","kind":"interactive","status":"idle"}`)
	e.col.invalidate()
	e.svc.noteJobDone(revertSession, e.now)
	tickReverts(e)
	tickReverts(e)
	if got := typedTexts(e); len(got) != 0 {
		t.Fatalf("typed into a terminal: %v", got)
	}
	if got := revertShown(e, revertSession); got == nil || got.Applied != revertNextStart {
		t.Fatalf("notice = %+v, want nextStart", got)
	}
	if jobDoneAudits(e) < 2 {
		t.Fatal("not audited")
	}
}

func TestJobDoneMarkerInTheSpoolIsCollected(t *testing.T) {
	e := revertEnv(t, "claude-sonnet-5-5", newEnv(t).now)
	home := e.svc.spoolHome()
	if err := os.MkdirAll(filepath.Join(home, "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := SpoolJobDone(home, revertSession)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.collectSpool(time.Now())
	rep, err := SpoolWait(t.Context(), home, id)
	if err != nil || rep.Error != "" {
		t.Fatalf("reply %+v %v", rep, err)
	}
	st := e.col.loadModelReverts()
	if len(st.JobDone) != 1 {
		t.Fatalf("pending = %v", st.JobDone)
	}
	// a marker file left for an hour is not honoured
	id2, _ := SpoolJobDone(home, revertSession)
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(home, "work", spoolDir, "in", id2+".jobdone"), old, old)
	_, _ = e.col.updateModelReverts(func(st *revertState) { st.JobDone = nil })
	e.svc.collectSpool(time.Now())
	if st := e.col.loadModelReverts(); len(st.JobDone) != 0 {
		t.Fatalf("an hour-old marker was queued: %v", st.JobDone)
	}
}

// The Stop hook fires every turn: nothing here may be wired to it.
func TestNoRoomHookIsOnStop(t *testing.T) {
	h := claudeHooks("/h")
	if _, ok := h["Stop"]; ok {
		t.Fatal("a Stop hook is wired; job end must not run every turn")
	}
}
