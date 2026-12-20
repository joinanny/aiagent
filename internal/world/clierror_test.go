package world

import (
	"context"
	"strings"
	"testing"
	"time"
)

var clierrNow = time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

// Strings are the ones the CLIs print: agy from the owner's screenshot
// (agy 1.5.27, 2026-12-10), claude and codex from their own binaries/docs.
func TestClassifyCLIError(t *testing.T) {
	defer func(l *time.Location) { cliLoc = l }(cliLoc)
	cliLoc = time.UTC
	agyQuota := "⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 64h30m50s.  Error ID: f5beadc1-0a2b-4c3d-8e4f-5a6b7c8d9e0f-1"
	reset64 := clierrNow.Add(64*time.Hour + 30*time.Minute + 50*time.Second)
	cases := []struct {
		name, cli, pane string
		kind            string
		resets          *time.Time
		errID           string
	}{
		{"agy quota with reset and id", "agy", agyQuota, "quota", &reset64, "f5beadc1-0a2b-4c3d-8e4f-5a6b7c8d9e0f-1"},
		{"agy quota wrapped over two lines", "agy",
			"⚠ Individual quota reached. Please upgrade your subscription to increase your\nlimits. Resets in 64h30m50s.  Error ID: f5beadc1-0a2b-4c3d-8e4f-5a6b7c8d9e0f-1", "quota", &reset64, "f5beadc1-0a2b-4c3d-8e4f-5a6b7c8d9e0f-1"},
		{"agy id wrapped inside the uuid", "agy",
			"⚠ Individual quota reached. Resets in 64h30m50s. Error ID: f5beadc1-0a2b-4c3d-\n8e4f-5a6b7c8d9e0f-1", "quota", &reset64, "f5beadc1-0a2b-4c3d-8e4f-5a6b7c8d9e0f-1"},
		{"agy quota with colour codes", "agy", "\x1b[31m⚠ Individual quota reached.\x1b[0m Please upgrade. \x1b[1mResets in 2h5m.\x1b[0m", "quota", tptr(clierrNow.Add(2*time.Hour + 5*time.Minute)), ""},
		{"agy login", "agy", "You are not signed in. Run agy to sign in.", "login", nil, ""},
		{"agy login menu", "agy", "Select login method\n  1. Google account\n  2. API key", "login", nil, ""},
		{"agy rate", "agy", "⚠ Rate limit exceeded (429 Too Many Requests). Try again shortly.", "rate", nil, ""},
		{"agy overloaded", "agy", "⚠ The model is overloaded. Please try again.", "rate", nil, ""},
		{"agy network", "agy", "⚠ Unable to connect to the server. Check your network connection.", "network", nil, ""},
		{"agy offline", "agy", "⚠ You appear to be offline.", "network", nil, ""},
		{"agy model", "agy", "⚠ Model gemini-9-ultra is not available for your account.", "model", nil, ""},
		{"claude not logged in", "claude", "Not logged in · Please run /login", "login", nil, ""},
		{"claude usage limit with time", "claude", "Claude usage limit reached. Your limit will reset at 3pm (Asia/Bangkok).", "quota", tptr(time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)), ""},
		{"claude usage limit epoch", "claude", "Claude AI usage limit reached|1796905200", "quota", tptr(time.Unix(1796905200, 0).UTC()), ""},
		{"claude credit", "claude", "Credit balance is too low", "quota", nil, ""},
		{"claude api error", "claude", "API Error: 500 {\"type\":\"error\"}", "error", nil, ""},
		{"claude overloaded", "claude", "API Error: 529 Overloaded", "rate", nil, ""},
		{"claude model", "claude", "There's an issue with the selected model (claude-x). It may not exist or you may not have access to it.", "model", nil, ""},
		{"codex usage limit date", "codex", "■ You've hit your usage limit. Upgrade to Pro, or try again at Dec 12th, 2026 3:04 PM.", "quota", tptr(time.Date(2026, 12, 12, 15, 4, 0, 0, time.UTC)), ""},
		{"codex usage limit relative", "codex", "You've hit your usage limit. Try again in 2 days 3 hours 4 minutes.", "quota", tptr(clierrNow.Add(51*time.Hour + 4*time.Minute)), ""},
		{"codex 401", "codex", "unexpected status 401 Unauthorized: Missing bearer or basic authentication in header", "login", nil, ""},
		{"codex model", "codex", "{\"error\":{\"code\":\"model_not_in_accessible_catalog\"}}", "model", nil, ""},
		{"codex stream", "codex", "stream disconnected before completion: error sending request for url", "network", nil, ""},
		{"nothing wrong", "agy", "● Done. I changed 3 files.\n> ", "", nil, ""},
		{"empty", "agy", "", "", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := classifyCLIErrorAt(c.cli, c.pane, clierrNow)
			if c.kind == "" {
				if got != nil {
					t.Fatalf("want nil, got %+v", got)
				}
				return
			}
			if got == nil || got.Kind != c.kind {
				t.Fatalf("kind: got %+v want %s", got, c.kind)
			}
			if got.ErrorID != c.errID {
				t.Errorf("errorId %q want %q", got.ErrorID, c.errID)
			}
			if (got.ResetsAt == nil) != (c.resets == nil) || c.resets != nil && !got.ResetsAt.Equal(*c.resets) {
				t.Errorf("resetsAt %v want %v", got.ResetsAt, c.resets)
			}
			if got.Message == "" {
				t.Error("no message")
			}
		})
	}
}

func tptr(t time.Time) *time.Time { return &t }

// Only what came after the user's message counts: an error the agent wrote
// earlier, or one the user quoted, is not this turn's error.
func TestPaneAfterMessageIgnoresEarlierText(t *testing.T) {
	screen := "● The CLI said: Individual quota reached. Resets in 1h.\n> สวัสดีเพื่อน access ssh ไปที่ demo-host\n\n● ok done\n> "
	if got := classifyCLIErrorAt("agy", paneAfterMessage(screen, "สวัสดีเพื่อน access ssh ไปที่ demo-host"), clierrNow); got != nil {
		t.Fatalf("matched text from before the message: %+v", got)
	}
	screen = "● old answer, quota reached somewhere\n> สวัสดีเพื่อน access ssh ไปที่ demo-host\n⚠ Individual quota reached. Resets in 1h.\n> "
	got := classifyCLIErrorAt("agy", paneAfterMessage(screen, "สวัสดีเพื่อน access ssh ไปที่ demo-host"), clierrNow)
	if got == nil || got.Kind != "quota" {
		t.Fatalf("missed the error after the message: %+v", got)
	}
}

// Only the last 25 non-empty lines are read.
func TestOnlyTheLastLinesAreRead(t *testing.T) {
	old := "⚠ Individual quota reached.\n" + strings.Repeat("work line\n", 30)
	if got := classifyCLIErrorAt("agy", old, clierrNow); got != nil {
		t.Fatalf("read past 25 lines: %+v", got)
	}
}

// The text kept for the web carries no secret and no link query.
func TestCLIErrorMessageIsClean(t *testing.T) {
	got := classifyCLIErrorAt("agy", "⚠ Individual quota reached. Upgrade at https://example.com/plans?token=abc123secret&u=1 now. api_key=sk-abcdefghijklmnopqrstuvwxyz0123", clierrNow)
	if got == nil {
		t.Fatal("no match")
	}
	for _, s := range []string{got.Message, got.Detail} {
		if strings.Contains(s, "abc123secret") || strings.Contains(s, "sk-abcdef") || strings.Contains(s, "?token") {
			t.Fatalf("leaked: %q", s)
		}
	}
	if !strings.Contains(got.Detail, "https://example.com/plans") {
		t.Fatalf("link base dropped: %q", got.Detail)
	}
}

// --- the state: a delivered message the CLI refused on its terminal ---

const quotaPane = "> hello there\n⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 64h30m50s.  Error ID: f5beadc1-0a2b-4c3d-8e4f-5a6b7c8d9e0f-1\n> "

// cliErrEnv: a started message in the outbox session, whose pane (the fake
// source) shows screen, and a clock that has moved past the settle time.
func cliErrEnv(t *testing.T, screen *string, captures *int) (*env, string, string) {
	t.Helper()
	e, tok := sentEnv(t)
	e.runner.afterType = func() {
		appendLines(t, outboxTranscript(e), dequeuedLines("2026-11-04T10:20:01Z", "hello there")...)
	}
	id := sendMsg(t, e, tok, "hello there")["messageId"].(string)
	e.runner.afterType = nil
	e.svc.cliPane = func(ctx context.Context, sid string) (string, bool) {
		*captures++
		return *screen, true
	}
	return e, tok, id
}

func TestTerminalOnlyErrorBecomesAConversationEntryAndLastError(t *testing.T) {
	screen, n := quotaPane, 0
	e, tok, id := cliErrEnv(t, &screen, &n)
	e.svc.checkCLIErrors(context.Background(), e.now.Add(5*time.Second))

	got := sentStatus(t, e, tok, id)
	ce, _ := got["cliError"].(map[string]any)
	if got["status"] != SentFailed || ce["kind"] != "quota" || ce["errorId"] != "f5beadc1-0a2b-4c3d-8e4f-5a6b7c8d9e0f-1" || ce["resetsAt"] == nil {
		t.Fatalf("message not failed by the CLI: %v", got)
	}
	if !strings.Contains(got["error"].(string), "quota reached") {
		t.Fatalf("no reason: %v", got["error"])
	}

	code, m, _ := e.do(t, "GET", apiPrefix+"/sessions/"+outboxSession+"/messages", tok, "")
	if code != 200 {
		t.Fatalf("messages %d %v", code, m)
	}
	found := false
	for _, x := range m["details"].(map[string]any)["messages"].([]any) {
		if mm := x.(map[string]any); mm["type"] == "cli_error" {
			found = mm["kind"] == "quota" && mm["role"] == "assistant" && mm["resetsAt"] != nil
		}
	}
	if !found {
		t.Fatalf("no cli_error entry in the conversation: %v", m)
	}

	snap := e.svc.snapshotFor(context.Background(), Identity{Role: RoleAdmin})
	var le *CLIError
	for _, s := range snap.Sessions {
		if s.SessionID == outboxSession {
			le = s.LastError
		}
	}
	if le == nil || le.Kind != "quota" || le.ResetsAt == nil {
		t.Fatalf("session has no lastError: %+v", le)
	}

	// the next real answer clears it, the conversation entry stays
	appendLines(t, outboxTranscript(e), `{"type":"assistant","timestamp":"2099-01-01T00:00:00Z","message":{"role":"assistant","content":"back again"}}`)
	snap = e.svc.snapshotFor(context.Background(), Identity{Role: RoleAdmin})
	for _, s := range snap.Sessions {
		if s.SessionID == outboxSession && s.LastError != nil {
			t.Fatalf("lastError kept after a reply: %+v", s.LastError)
		}
	}
}

// Same error seen twice is one entry; a pane with no error is looked at a
// few times and then left alone; a working agent is not looked at at all.
func TestCLIErrorCheckIsBoundedAndDeduplicated(t *testing.T) {
	screen, n := "> hello there\n● thinking about it\n> ", 0
	e, _, _ := cliErrEnv(t, &screen, &n)
	for i := 0; i < 10; i++ {
		e.svc.checkCLIErrors(context.Background(), e.now.Add(time.Duration(5+i)*time.Second))
	}
	if n < 1 || n > cliErrMaxChecks {
		t.Fatalf("pane captured %d times, want 1..%d", n, cliErrMaxChecks)
	}
	if got := e.svc.cliErrorRecords(outboxSession); len(got) != 0 {
		t.Fatalf("recorded without an error: %v", got)
	}

	e.svc.recordCLIError(outboxSession, "m1", CLIError{Kind: "quota", ErrorID: "abc-1", Message: "x"}, e.now)
	e.svc.recordCLIError(outboxSession, "m2", CLIError{Kind: "quota", ErrorID: "abc-1", Message: "x"}, e.now.Add(time.Minute))
	if got := e.svc.cliErrorRecords(outboxSession); len(got) != 1 {
		t.Fatalf("duplicates kept: %d", len(got))
	}
}

func TestCLIErrorNotLookedForWhileAgentAnswered(t *testing.T) {
	screen, n := quotaPane, 0
	e, _, _ := cliErrEnv(t, &screen, &n)
	// the agent did answer: the pane text is then not a failure of this turn
	appendLines(t, outboxTranscript(e), `{"type":"assistant","timestamp":"2099-01-01T00:00:00Z","message":{"role":"assistant","content":"here you go"}}`)
	e.svc.checkCLIErrors(context.Background(), e.now.Add(5*time.Second))
	if n != 0 || len(e.svc.cliErrorRecords(outboxSession)) != 0 {
		t.Fatalf("read the pane although the agent answered (captures %d)", n)
	}
}
