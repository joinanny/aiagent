package world

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Owner, 2026-12-09: a model raised above the session's default goes back
// when the task is really finished, so the top model is paid for only while
// the hard work lasts. No timer does it (an earlier automatic downgrade hit
// sessions left overnight): only clearing the context, or handing the work in
// with a review. It is only ever lowered.

const revertSession = "dddd4444-0000-4000-8000-000000000000"

// revertEnv is a live, idle Claude Code session aiagent can type into, whose
// last reply came from model at the given time.
func revertEnv(t *testing.T, model string, lastReply time.Time) *env {
	t.Helper()
	e := newEnv(t)
	e.store.Enable("test")
	fakeProcPPID(t, e.proc, "5001", "51", "1")
	registerRevertSession(t, e, revertSession, "idle")
	writeRevertTranscript(t, e, revertSession, model, lastReply)
	return e
}

func registerRevertSession(t *testing.T, e *env, id, status string) {
	t.Helper()
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
		`{"pid":5001,"sessionId":"`+id+`","cwd":"/root","procStart":"51","kind":"bg","status":"`+status+`"}`)
	e.col.invalidate()
}

func writeRevertTranscript(t *testing.T, e *env, id, model string, at time.Time) {
	t.Helper()
	ts := at.UTC().Format(time.RFC3339)
	body := `{"type":"user","cwd":"/root","timestamp":"` + ts + `","message":{"role":"user","content":"งานยาก"}}` + "\n"
	if model != "" {
		body += `{"type":"assistant","cwd":"/root","timestamp":"` + ts + `","message":{"id":"m1","model":"` + model + `","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"เสร็จแล้ว"}]}}` + "\n"
	}
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", id+".jsonl"), body)
	e.col.invalidate()
}

func tickReverts(e *env) {
	e.col.invalidate()
	e.svc.applyModelReverts(context.Background())
}

func revertShown(e *env, id string) *ModelRevert {
	e.col.invalidate()
	for _, s := range e.col.Snapshot(context.Background()).Sessions {
		if s.SessionID == id {
			return s.ModelRevert
		}
	}
	return nil
}

// handIn files a review for the session, as `aiagent review` does.
func handIn(t *testing.T, e *env, id string) {
	t.Helper()
	if _, err := FileReview(e.home, "งานเสร็จ", "", id, "claudeCode", "/root", nil, []byte("<p>done</p>"), e.now); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(time.Second) // review ids are per second
}

func typedModel(e *env) []string {
	var out []string
	for _, s := range typedTexts(e) {
		if strings.HasPrefix(s, "/model") {
			out = append(out, s)
		}
	}
	return out
}

const backToDefault = "/model claude-sonnet-5-5"

func TestNoAmountOfRestLowersAModel(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Hour))
	tickReverts(e)
	e.now = e.now.Add(72 * time.Hour)
	tickReverts(e)
	if got := typedModel(e); len(got) != 0 {
		t.Fatalf("a session left alone for days was lowered: %v", got)
	}
	if revertShown(e, revertSession) != nil {
		t.Fatal("a notice is shown though nothing was reverted")
	}
}

func TestHandingWorkInReturnsTheModelToItsDefault(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Minute))
	tickReverts(e)

	// The review is filed from inside the turn: the session is still working.
	registerRevertSession(t, e, revertSession, "busy")
	handIn(t, e, revertSession)
	tickReverts(e)
	if got := typedModel(e); len(got) != 0 {
		t.Fatalf("typed into a working session: %v", got)
	}

	registerRevertSession(t, e, revertSession, "idle")
	tickReverts(e)
	tickReverts(e)
	if n := timesTyped(e, backToDefault); n != 1 {
		t.Fatalf("once the turn ends the model goes back exactly once; typed %d times (%v)", n, typedTexts(e))
	}
	got := revertShown(e, revertSession)
	if got == nil || got.From != "claude-opus-5-5" || got.To != "claude-sonnet-5-5" || got.Applied != revertNow || !got.At.Equal(e.now) {
		t.Fatalf("the session's notice = %+v", got)
	}
	log, _ := os.ReadFile(e.auditFP)
	if c := strings.Count(string(log), "aiagent.modelRevert"); c != 2 {
		t.Fatalf("a return is audited as intent + result; found %d records:\n%s", c, log)
	}

	// Raised again for the next hard task and handed in again: back again.
	writeRevertTranscript(t, e, revertSession, "claude-opus-5-5", e.now.Add(10*time.Minute))
	e.now = e.now.Add(11 * time.Minute)
	handIn(t, e, revertSession)
	tickReverts(e)
	if n := timesTyped(e, backToDefault); n != 2 {
		t.Fatalf("a model raised again must go back at the next hand-in; typed %d times", n)
	}
}

// A review that was already there when the service first looked is old news.
func TestAReviewFromBeforeTheServiceLookedLowersNothing(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Minute))
	handIn(t, e, revertSession)
	tickReverts(e)
	tickReverts(e)
	if got := typedModel(e); len(got) != 0 {
		t.Fatalf("an old review lowered the model: %v", got)
	}
}

func TestAHandInNeverRaisesNorTouchesAnUnrankedModel(t *testing.T) {
	for name, model := range map[string]string{
		"on the small model":       "claude-haiku-5-5",
		"on the default":           "claude-sonnet-5-5",
		"on a model no tier names": "claude-fable-5-2",
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e = revertEnv(t, model, e.now.Add(-time.Minute))
			tickReverts(e)
			handIn(t, e, revertSession)
			tickReverts(e)
			if got := typedModel(e); len(got) != 0 {
				t.Fatalf("the model was changed: %v", got)
			}
			if revertShown(e, revertSession) != nil {
				t.Fatal("a notice is shown though nothing was reverted")
			}
		})
	}
	t.Run("a message is waiting for it", func(t *testing.T) {
		e := newEnv(t)
		e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Minute))
		tickReverts(e)
		handIn(t, e, revertSession)
		if _, err := e.svc.Enqueue(revertSession, "ทำต่อ", e.now); err != nil {
			t.Fatal(err)
		}
		e.svc.applyModelReverts(context.Background())
		if got := typedModel(e); len(got) != 0 {
			t.Fatalf("lowered under a message that is about to be delivered: %v", got)
		}
	})
}

// Clearing the context ends the task for good. The cleared session has no
// reply yet, so the raised model is known from the process it runs in.
func TestClearingTheContextRevertsAtOnce(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Minute))
	tickReverts(e)

	const cleared = "eeee5555-0000-4000-8000-000000000000"
	registerRevertSession(t, e, cleared, "idle")
	tickReverts(e)
	tickReverts(e)
	if n := timesTyped(e, backToDefault); n != 1 {
		t.Fatalf("after /clear the model goes back at once, exactly once; typed %d times (%v)", n, typedTexts(e))
	}
	if got := revertShown(e, cleared); got == nil || got.From != "claude-opus-5-5" || got.Applied != revertNow {
		t.Fatalf("the cleared session's notice = %+v", got)
	}
}

// Handed in, lowered, then cleared before another reply: the process already
// runs the default, so the clear types nothing more.
func TestAClearAfterAReturnDoesNotTypeAgain(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Minute))
	tickReverts(e)
	handIn(t, e, revertSession)
	tickReverts(e)
	tickReverts(e)
	registerRevertSession(t, e, "eeee5555-0000-4000-8000-000000000000", "idle")
	tickReverts(e)
	if n := timesTyped(e, backToDefault); n != 1 {
		t.Fatalf("typed %d times, want once", n)
	}
}

// A session in a terminal or VS Code is never typed into. The notice says the
// default applies from its next start.
func TestASessionThatCannotBeTypedIntoIsOnlyTold(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Hour))
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
		`{"pid":5001,"sessionId":"`+revertSession+`","cwd":"/root","procStart":"51","kind":"interactive","status":"idle"}`)
	tickReverts(e)
	handIn(t, e, revertSession)
	tickReverts(e)
	handIn(t, e, revertSession)
	tickReverts(e)
	if got := typedModel(e); len(got) != 0 {
		t.Fatalf("typed %v into a terminal session", got)
	}
	got := revertShown(e, revertSession)
	if got == nil || got.Applied != revertNextStart || got.From != "claude-opus-5-5" || got.To != "claude-sonnet-5-5" {
		t.Fatalf("the notice = %+v, want one that says next start", got)
	}
	log, _ := os.ReadFile(e.auditFP)
	if c := strings.Count(string(log), "aiagent.modelRevert"); c != 2 {
		t.Fatalf("told once, audited once (intent + result); found %d records", c)
	}
}

// The running model of Codex and Antigravity cannot be changed by typing: no
// command of theirs takes a model id on one line. They are told, not typed into.
func TestOtherCLIsAreNotTypedInto(t *testing.T) {
	pol := defaultPolicy()
	seedModelDefaults(&pol.Defaults)
	pol.Tiers = ModelTiers{CodexTop: "gpt-6.1-sol", AgyTop: "gemini-4-neon"}
	pol.Tiers.clean()
	for _, tt := range []struct{ runtime, model, to, how string }{
		{"codexCli", "gpt-6.1-sol", "gpt-6.1-terra", revertNextStart},
		{"agyCli", "gemini-4-neon", "gemini-4-hydrogen-medium", revertNextStart},
		{"codexCli", "gpt-6.1-terra", "", ""},
		{"agyCli", "gemini-4-carbon-medium", "", ""},
	} {
		ss := &Session{SessionID: "x", RuntimeType: tt.runtime, Live: true, Status: StatusIdle, Model: tt.model, MessageVia: "managed"}
		if to, how := revertPlan(ss, tt.model, pol, false); to != tt.to || how != tt.how {
			t.Errorf("%s on %s: revertPlan = %q %q, want %q %q", tt.runtime, tt.model, to, how, tt.to, tt.how)
		}
	}
}

// A model a person sets from the web is a new decision: the old notice goes,
// and a hand-in from before it does not undo it.
func TestSettingTheModelFromTheWebDropsTheOldNotice(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Minute))
	admin, _ := e.store.Enable("test")
	tickReverts(e)
	handIn(t, e, revertSession)
	tickReverts(e)
	if revertShown(e, revertSession) == nil {
		t.Fatal("no notice after the return")
	}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/"+revertSession+"/model", admin, `{"model":"claude-opus-5-5"}`); code != 200 {
		t.Fatalf("raise from the web: %d %s", code, raw)
	}
	if revertShown(e, revertSession) != nil {
		t.Fatal("the old notice is still shown after the user raised the model again")
	}
	tickReverts(e)
	if n := timesTyped(e, backToDefault); n != 1 {
		t.Fatalf("lowered again with no new finished point; typed %d times", n)
	}
}

// A review names its session itself. One filed in another home (shared mode:
// another person's) must not lower this session's model.
func TestAReviewFromAnotherHomeLowersNothing(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Minute))
	other := filepath.Join(e.dir, "home", "other")
	e.col.Homes = append(e.col.Homes, other)
	tickReverts(e)
	if _, err := FileReview(other, "x", "", revertSession, "claudeCode", "/root", nil, []byte("<p>x</p>"), e.now); err != nil {
		t.Fatal(err)
	}
	tickReverts(e)
	if got := typedModel(e); len(got) != 0 {
		t.Fatalf("another home's review lowered the model: %v", got)
	}
}

// The by-hand mark a caller inside the service uses.
func TestRevertModelAfterHandInMarksTheSession(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-5", e.now.Add(-time.Minute))
	e.svc.revertModelAfterHandIn(revertSession)
	tickReverts(e)
	if n := timesTyped(e, backToDefault); n != 1 {
		t.Fatalf("typed %d times, want once", n)
	}
}

// Claude Code moves on: once its newest Sonnet is 5.6, the default
// "claude-sonnet-5-5" is no longer a model it offers. The return then failed
// and was tried again every two minutes for days; it goes to the family's
// newest instead.
func TestADefaultTheCLINoLongerListsGoesToTheFamilysNewest(t *testing.T) {
	e := newEnv(t)
	e = revertEnv(t, "claude-opus-5-6", e.now.Add(-time.Minute))
	cli := filepath.Join(t.TempDir(), "claude")
	writeFile(t, cli, "claude-opus-5-6\x00claude-sonnet-5-6\x00claude-haiku-5-5\x00")
	e.col.ClaudePath = cli
	tickReverts(e)
	handIn(t, e, revertSession)
	tickReverts(e)
	if got := typedModel(e); len(got) != 1 || got[0] != "/model claude-sonnet-5-6" {
		t.Fatalf("typed %v, want one /model claude-sonnet-5-6", got)
	}
}
