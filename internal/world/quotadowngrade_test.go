package world

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Owner, 2026-12-16: an automatic model downgrade driven by plan quota is
// back, safely: only a resting session, never /clear, only down to the small
// tier, off unless the admin turns it on.

const toSmall = "/model claude-haiku-5-5"

// writeClaudeUsage saves a status-line reading taken now whose week is half
// over: sevenDay used% above 50 is ahead of pace.
func writeClaudeUsage(t *testing.T, e *env, sevenDay float64) {
	t.Helper()
	reset := e.now.Add(84 * time.Hour) // half of the week left
	b, _ := json.Marshal(ClaudeUsage{
		ObservedAt: e.now,
		SevenDay:   &UsageWindow{UsedPercent: sevenDay, ResetsAt: &reset},
	})
	writeFile(t, UsagePath(e.home), string(b))
	e.col.invalidate()
}

func tickDowngrade(e *env) {
	e.col.invalidate()
	e.svc.applyQuotaDowngrade(context.Background())
}

func downgradeEnv(t *testing.T, model string, usage float64, on bool, pct float64) *env {
	t.Helper()
	e := newEnv(t)
	e = revertEnv(t, model, e.now.Add(-time.Minute))
	writeClaudeUsage(t, e, usage)
	if on {
		if _, err := e.svc.SetQuotaDowngrade(true, pct); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func TestQuotaDowngradeLowersARestingSessionOnce(t *testing.T) {
	e := downgradeEnv(t, "claude-opus-5-5", 90, true, 0) // 90% at 50% pace: tight
	tickDowngrade(e)
	tickDowngrade(e)
	if n := timesTyped(e, toSmall); n != 1 {
		t.Fatalf("typed %d times (%v), want once", n, typedTexts(e))
	}
	got := revertShown(e, revertSession)
	if got == nil || got.From != "claude-opus-5-5" || got.To != "claude-haiku-5-5" || got.Applied != revertNow || got.Reason != "quota" {
		t.Fatalf("notice = %+v", got)
	}
	log, _ := os.ReadFile(e.auditFP)
	if c := strings.Count(string(log), "aiagent.quotaDowngrade"); c != 2 {
		t.Fatalf("want intent + result, found %d:\n%s", c, log)
	}
	// the mid model goes down as well
	e2 := downgradeEnv(t, "claude-sonnet-5-5", 96, true, 0) // stop
	tickDowngrade(e2)
	if n := timesTyped(e2, toSmall); n != 1 {
		t.Fatalf("sonnet not lowered: %v", typedTexts(e2))
	}
}

func TestQuotaDowngradeNeverTouchesAWorkingOrWaitingSession(t *testing.T) {
	t.Run("working", func(t *testing.T) {
		e := downgradeEnv(t, "claude-opus-5-5", 90, true, 0)
		registerRevertSession(t, e, revertSession, "busy")
		tickDowngrade(e)
		if got := typedTexts(e); len(got) != 0 {
			t.Fatalf("typed into a working session: %v", got)
		}
	})
	t.Run("message in the outbox", func(t *testing.T) {
		e := downgradeEnv(t, "claude-opus-5-5", 90, true, 0)
		if _, err := e.svc.Enqueue(revertSession, "ทำต่อ", e.now); err != nil {
			t.Fatal(err)
		}
		tickDowngrade(e)
		if got := typedModel(e); len(got) != 0 {
			t.Fatalf("lowered under a waiting message: %v", got)
		}
	})
	t.Run("lowered once it rests", func(t *testing.T) {
		e := downgradeEnv(t, "claude-opus-5-5", 90, true, 0)
		registerRevertSession(t, e, revertSession, "busy")
		tickDowngrade(e)
		registerRevertSession(t, e, revertSession, "idle")
		tickDowngrade(e)
		if n := timesTyped(e, toSmall); n != 1 {
			t.Fatalf("typed %d times once it rests, want 1", n)
		}
	})
}

func TestQuotaDowngradeLeavesTheRestAlone(t *testing.T) {
	for name, tt := range map[string]struct {
		model string
		usage float64
		on    bool
		pct   float64
	}{
		"already small":     {"claude-haiku-5-5", 96, true, 0},
		"unknown model":     {"claude-fable-5-2", 96, true, 0},
		"switch off":        {"claude-opus-5-5", 96, false, 0},
		"quota is fine":     {"claude-opus-5-5", 30, true, 0},
		"careful is no cue": {"claude-opus-5-5", 62, true, 0},
		"below own pct":     {"claude-opus-5-5", 62, true, 70},
	} {
		t.Run(name, func(t *testing.T) {
			e := downgradeEnv(t, tt.model, tt.usage, tt.on, tt.pct)
			tickDowngrade(e)
			if got := typedTexts(e); len(got) != 0 {
				t.Fatalf("typed %v", got)
			}
			if revertShown(e, revertSession) != nil {
				t.Fatal("a notice is shown")
			}
		})
	}
}

func TestQuotaDowngradeThresholdPctOrBudgetMode(t *testing.T) {
	// 62% at 50% pace is only careful; the admin's 60% line still fires
	e := downgradeEnv(t, "claude-opus-5-5", 62, true, 60)
	tickDowngrade(e)
	if n := timesTyped(e, toSmall); n != 1 {
		t.Fatalf("pct trigger: typed %v", typedTexts(e))
	}
	// a stale reading is no cue, whatever the number
	e = downgradeEnv(t, "claude-opus-5-5", 99, true, 60)
	e.now = e.now.Add(2 * time.Hour)
	tickDowngrade(e)
	if got := typedTexts(e); len(got) != 0 {
		t.Fatalf("stale reading lowered a model: %v", got)
	}
}

func TestQuotaDowngradeNeverClearsNorRaises(t *testing.T) {
	e := downgradeEnv(t, "claude-opus-5-5", 96, true, 0)
	tickDowngrade(e)
	for _, s := range typedTexts(e) {
		if strings.Contains(s, "/clear") {
			t.Fatalf("typed /clear: %q", s)
		}
	}
	// quota recovers: the small model stays, nothing raises it
	e.now = e.now.Add(time.Hour)
	writeRevertTranscript(t, e, revertSession, "claude-haiku-5-5", e.now)
	writeClaudeUsage(t, e, 5)
	tickDowngrade(e)
	if n := len(typedModel(e)); n != 1 {
		t.Fatalf("model commands typed: %v", typedModel(e))
	}
}

func TestQuotaDowngradeRespectsAManualRaiseForSixHours(t *testing.T) {
	e := downgradeEnv(t, "claude-opus-5-5", 96, true, 0)
	admin, _ := e.store.Enable("test")
	tickDowngrade(e)
	// a person raises it again from the web while the quota is still tight
	if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/"+revertSession+"/model", admin, `{"model":"claude-opus-5-5"}`); code != 200 {
		t.Fatalf("raise: %d %s", code, raw)
	}
	e.now = e.now.Add(5 * time.Hour)
	writeRevertTranscript(t, e, revertSession, "claude-opus-5-5", e.now)
	writeClaudeUsage(t, e, 96)
	tickDowngrade(e)
	if n := timesTyped(e, toSmall); n != 1 {
		t.Fatalf("lowered again inside six hours: %v", typedTexts(e))
	}
	e.now = e.now.Add(2 * time.Hour)
	writeRevertTranscript(t, e, revertSession, "claude-opus-5-5", e.now)
	writeClaudeUsage(t, e, 96)
	tickDowngrade(e)
	if n := timesTyped(e, toSmall); n != 2 {
		t.Fatalf("after six hours it may be lowered again: %v", typedTexts(e))
	}
}

func TestQuotaDowngradeSwitchEndpointIsAdminOnlyAndAudited(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	if code, _, raw := e.do(t, "POST", apiPrefix+"/policy/quota-downgrade", admin, `{"enabled":true,"thresholdPct":80}`); code != 200 {
		t.Fatalf("set: %d %s", code, raw)
	}
	p := e.svc.LoadPolicy()
	if !p.QuotaDowngrade || p.QuotaDowngradePct != 80 {
		t.Fatalf("policy = %+v", p)
	}
	e.next()
	if code, _, _ := e.do(t, "POST", apiPrefix+"/policy/quota-downgrade", admin, `{"enabled":true,"thresholdPct":150}`); code != 400 {
		t.Fatalf("bad pct = %d, want 400", code)
	}
	e.next()
	if code, _, _ := e.do(t, "POST", apiPrefix+"/policy/quota-downgrade", admin, `{}`); code != 400 {
		t.Fatalf("empty body = %d, want 400", code)
	}
	log, _ := os.ReadFile(e.auditFP)
	if !strings.Contains(string(log), "aiagent.quotaDowngradeSwitch") {
		t.Fatalf("switch not audited:\n%s", log)
	}
	if strings.Contains(string(log), admin) {
		t.Fatal("the audit log holds the token")
	}
}
