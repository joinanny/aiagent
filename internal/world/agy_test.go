package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAgyScreens(t *testing.T) {
	if agyBusy("Welcome\n>\n? for shortcuts   Gemini") || !agyBusy("Thinking...\nesc to interrupt") {
		t.Error("busy is wrong")
	}
	if !onDialog("Run this command?\n> 1. Yes\n  ↑/↓ Navigate · tab Amend\nesc to cancel    Gemini 4") {
		t.Error("a permission question was not seen")
	}
	if onDialog("answer mentions esc to cancel\nmore\nlines\n>\n────\n? for shortcuts") {
		t.Error("the idle prompt was taken for a question")
	}
}

func TestGoogleQuotaNeedsASignInAndAReading(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	if q := e.col.googleQuotas(now); len(q) != 0 {
		t.Fatalf("signed out: %v", q)
	}
	if err := os.MkdirAll(filepath.Dir(e.col.agyTokenPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(e.col.agyTokenPath(), []byte("x"), 0o600)
	if q := e.col.googleQuotas(now); len(q) != 1 || q[0].Confidence != "unknown" {
		t.Fatalf("no reading: %v", q)
	}
	_ = os.WriteFile(filepath.Join(e.col.serviceHome(), ".gemini", usageFile), []byte(`{"observedAt":"2026-01-01T23:00:00Z","fiveHour":{"usedPercent":12,"resetsAt":"2026-01-01T23:30:00Z"},"sevenDay":{"usedPercent":34,"resetsAt":"2026-01-05T00:00:00Z"}}`), 0o600)
	q := e.col.googleQuotas(now)
	if len(q) != 2 || q[0].Confidence != "stale" || q[1].Confidence != "actual" || *q[1].UsedPercent != 34 {
		t.Fatalf("%+v", q)
	}
}

func TestAgyTranscriptMessagesModelAndDelivery(t *testing.T) {
	e := newEnv(t)
	e.col.Sleep = func(time.Duration) {}

	realDir := filepath.Join(t.TempDir(), "real-aiagent")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(t.TempDir(), "aiagent-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}

	e.col.Workspaces = []workspaceEntry{{name: "agy", session: "agy", dir: linkDir, provider: "gemini"}}
	e.runner.sessions = "agy\t1760000000\n"
	e.runner.panes = "agy\tagent\t1\tagy\t4242\n"

	convID := "2838fefc-7fd5-4a1c-b1d9-c4f9936d4115"
	agyDir := filepath.Join(e.col.serviceHome(), ".gemini", "antigravity-cli")
	trPath := filepath.Join(agyDir, "brain", convID, ".system_generated", "logs", "transcript.jsonl")
	histPath := filepath.Join(agyDir, "history.jsonl")

	// Include a path-traversal entry after a valid one to ensure it is ignored,
	// and match the workspace through its symlink target (realDir vs linkDir).
	histLines := strings.Join([]string{
		agyJSON(t, map[string]any{"display": "first", "timestamp": time.Date(2026, 11, 29, 2, 7, 1, 0, time.UTC).UnixMilli(), "workspace": realDir, "conversationId": convID}),
		agyJSON(t, map[string]any{"display": "evil", "timestamp": time.Date(2026, 11, 29, 2, 8, 0, 0, time.UTC).UnixMilli(), "workspace": realDir, "conversationId": "../../etc/passwd"}),
	}, "\n") + "\n"
	writeFile(t, histPath, histLines)

	trLines := strings.Join([]string{
		agyJSON(t, map[string]any{
			"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
			"created_at": "2026-11-29T02:07:01Z",
			"content":    "<USER_REQUEST>\nสวัสดี Antigravity\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-11-29T09:07:01+07:00.\n</ADDITIONAL_METADATA>",
		}),
		agyJSON(t, map[string]any{
			"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-11-29T02:07:02Z", "model": "gemini-4-neon-high",
			"thinking": "internal thought", "tool_calls": []any{map[string]any{"name": "read_file"}},
		}),
		agyJSON(t, map[string]any{
			"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
			"created_at": "2026-11-29T02:07:03Z", "content": "raw tool output should never appear",
		}),
		agyJSON(t, map[string]any{
			"step_index": 3, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "status": "DONE",
			"created_at": "2026-11-29T02:07:04Z", "content": "<SYSTEM_MESSAGE>hidden</SYSTEM_MESSAGE>",
		}),
		agyJSON(t, map[string]any{
			"step_index": 4, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-11-29T02:07:05Z", "model": "gemini-4-neon-high",
			"content": "ตอบแล้วครับ token kaw_secret12345678901234567890",
		}),
	}, "\n") + "\n"
	writeFile(t, trPath, trLines)

	snap := e.col.Snapshot(context.Background())
	var agySess *Session
	for i := range snap.Sessions {
		if snap.Sessions[i].SessionID == "agy-agy" {
			agySess = &snap.Sessions[i]
		}
	}
	if agySess == nil {
		t.Fatalf("agy session missing from snapshot: %+v", snap.Sessions)
	}
	if agySess.Model != "gemini-4-neon-high" {
		t.Fatalf("Model = %q, want gemini-4-neon-high", agySess.Model)
	}
	if agySess.StartedAt == nil || agySess.LastEventAt == nil {
		t.Fatalf("timestamps missing: started=%v last=%v", agySess.StartedAt, agySess.LastEventAt)
	}

	msgs, err := e.col.Messages(context.Background(), "agy-agy", 20)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("got %d messages, want 2: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "user" || msgs[0].Text != "สวัสดี Antigravity" {
		t.Fatalf("msg[0] = %+v", msgs[0])
	}
	if msgs[1].Role != "assistant" || strings.Contains(msgs[1].Text, "kaw_secret") || !strings.Contains(msgs[1].Text, "ตอบแล้วครับ") {
		t.Fatalf("msg[1] = %+v (must include reply and redact secrets)", msgs[1])
	}

	// Delivery acked when user turn lands in transcript.jsonl
	sentAt := time.Date(2026, 11, 29, 2, 10, 0, 0, time.UTC)
	appendFile(t, trPath, agyJSON(t, map[string]any{
		"step_index": 5, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
		"created_at": "2026-11-29T02:10:01Z",
		"content":    "<USER_REQUEST>\nส่งจากเว็บครับ\n</USER_REQUEST>",
	})+"\n")
	if got := e.col.AwaitDelivery(context.Background(), "agy-agy", "ส่งจากเว็บครับ", sentAt); got != DeliveryAcked {
		t.Fatalf("AwaitDelivery(transcript) = %q, want %q", got, DeliveryAcked)
	}

	// Delivery held when agy is mid-turn and queued the prompt in history.jsonl
	heldAt := time.Date(2026, 11, 29, 2, 11, 0, 0, time.UTC)
	appendFile(t, histPath, agyJSON(t, map[string]any{
		"display": "ฝากข้อความตอนกำลังทำงาน", "timestamp": heldAt.Add(time.Second).UnixMilli(),
		"workspace": realDir, "conversationId": convID,
	})+"\n")
	if got := e.col.AwaitDelivery(context.Background(), "agy-agy", "ฝากข้อความตอนกำลังทำงาน", heldAt); got != DeliveryHeld {
		t.Fatalf("AwaitDelivery(history queue) = %q, want %q", got, DeliveryHeld)
	}
}

func agyJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
