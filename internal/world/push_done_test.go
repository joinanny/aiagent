package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A finished turn is news too: an agent that was working and is now idle
// tells the person it is done. Each finished turn is its own item (keyed by
// when it ended), so the next one notifies again.
func TestPushItemsIncludeAFinishedTurn(t *testing.T) {
	at := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	idle := Session{SessionID: "aaaa1111", DisplayName: "exampleapp", Live: true, Status: StatusIdle, LastEventAt: &at}
	items := pushItems(Snapshot{Sessions: []Session{idle}}, nil)
	if len(items) != 1 || items[0].Kind != "done" || items[0].Ref != "aaaa1111" || items[0].Name != "exampleapp" {
		t.Fatalf("items = %+v", items)
	}
	first := items[0].Key

	later := at.Add(5 * time.Minute)
	idle.LastEventAt = &later
	if next := pushItems(Snapshot{Sessions: []Session{idle}}, nil); next[0].Key == first {
		t.Fatal("a later finished turn must be a new item")
	}

	for name, s := range map[string]Session{
		"still working":       {SessionID: "b1", Live: true, Status: StatusRunning, LastEventAt: &at},
		"not live":            {SessionID: "b2", Live: false, Status: StatusIdle, LastEventAt: &at},
		"never did a turn":    {SessionID: "b3", Live: true, Status: StatusIdle},
		"asking instead":      {SessionID: "b4", Live: true, Status: StatusIdle, LastEventAt: &at, Prompt: &Prompt{Question: "?"}},
		"blocked instead":     {SessionID: "b5", Live: true, Status: StatusIdle, LastEventAt: &at, AgentState: "blocked"},
		"admin's, for a user": {SessionID: "b6", Live: true, Status: StatusIdle, LastEventAt: &at, Protected: true, MessageBlocked: "admin only"},
	} {
		for _, it := range pushItems(Snapshot{Sessions: []Session{s}}, nil) {
			if it.Kind == "done" {
				t.Errorf("%s: no done item expected, got %+v", name, it)
			}
		}
	}
	// a finished background job ("completed") counts as done too
	done := Session{SessionID: "cccc3333", Live: true, Status: StatusCompleted, LastEventAt: &at}
	if items := pushItems(Snapshot{Sessions: []Session{done}}, nil); len(items) != 1 || items[0].Kind != "done" {
		t.Fatalf("completed = %+v", items)
	}
}

// A turn that no person started (a background task's notification or a
// sub-agent's hand-back woke the agent) tells nobody it is done. If that turn
// ends asking something, or blocked, a person must act, so that still pushes.
func TestPushItemsSkipATurnNoPersonStarted(t *testing.T) {
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		s        Session
		wantKind string // "" = no item
	}{
		{"a person's turn finished", Session{SessionID: "h1", Live: true, Status: StatusIdle, LastEventAt: &at}, "done"},
		{"a notification's turn finished", Session{SessionID: "n1", Live: true, Status: StatusIdle, LastEventAt: &at, SystemTurn: true}, ""},
		{"a notification's background job completed", Session{SessionID: "n2", Live: true, Status: StatusCompleted, LastEventAt: &at, SystemTurn: true}, ""},
		{"a notification's turn asks", Session{SessionID: "n3", Live: true, Status: StatusIdle, LastEventAt: &at, SystemTurn: true, Prompt: &Prompt{Question: "Allow?"}}, "answer"},
		{"a notification's turn is blocked", Session{SessionID: "n4", Live: true, Status: StatusIdle, LastEventAt: &at, SystemTurn: true, AgentState: "blocked"}, "waiting"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items := pushItems(Snapshot{Sessions: []Session{tt.s}}, nil)
			got := ""
			if len(items) > 0 {
				got = items[0].Kind
			}
			if len(items) > 1 || got != tt.wantKind {
				t.Fatalf("items = %+v, want kind %q", items, tt.wantKind)
			}
		})
	}
}

// Who started the transcript's latest turn: a person's prompt, or a line
// Claude Code wrote itself (lines copied in the shape Claude Code writes them).
func TestClaudeTailKnowsATurnNoPersonStarted(t *testing.T) {
	const (
		human    = `{"type":"user","promptSource":"typed","origin":{"kind":"human"},"timestamp":"2026-12-05T02:00:00Z","message":{"role":"user","content":"fix the bug"}}`
		reply    = `{"type":"assistant","timestamp":"2026-12-05T02:01:00Z","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`
		notify   = `{"type":"user","promptSource":"system","origin":{"kind":"task-notification","producer":"session-task"},"timestamp":"2026-12-05T02:02:00Z","message":{"role":"user","content":"<task-notification>\n<task-id>bw7rpcugk</task-id>\n<status>completed</status>\n</task-notification>"}}`
		handback = `{"type":"user","isMeta":true,"promptSource":"system","origin":{"kind":"peer"},"timestamp":"2026-12-05T02:02:00Z","message":{"role":"user","content":"Another Claude session sent a message:\n<agent-message from=\"aa6bec19220fab90d\">\n[Subagent hand-back] The text below is"}}`
		oldNote  = `{"type":"user","timestamp":"2026-12-05T02:02:00Z","message":{"role":"user","content":[{"type":"text","text":"<task-notification>\n<task-id>b1</task-id>\n</task-notification>"}]}}`
		toolUse  = `{"type":"assistant","timestamp":"2026-12-05T02:03:00Z","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`
		toolRes  = `{"type":"user","timestamp":"2026-12-05T02:03:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`
		image    = `{"type":"user","isMeta":true,"timestamp":"2026-12-05T02:05:00Z","message":{"role":"user","content":"[Image: original 2048x1423]"}}`
		human2   = `{"type":"user","promptSource":"typed","origin":{"kind":"human"},"timestamp":"2026-12-05T02:05:00Z","message":{"role":"user","content":"one more thing"}}`
	)
	tests := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"a person's turn", []string{human, reply}, false},
		{"a task notification's turn", []string{human, reply, notify, reply}, true},
		{"a sub-agent hand-back's turn", []string{human, reply, handback, reply}, true},
		{"a notification from an older Claude Code", []string{human, reply, oldNote, reply}, true},
		{"tool results inside a notification's turn", []string{human, reply, notify, toolUse, toolRes, reply}, true},
		{"a person's prompt after a notification's turn", []string{human, reply, notify, reply, human2, reply}, false},
		{"a person's prompt with an image after a notification's turn", []string{notify, reply, human2, image, reply}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "s.jsonl")
			body := strings.Join(tt.lines, "\n") + "\n"
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			st := &transcriptState{size: int64(len(body))}
			refreshClaudeTail(p, st)
			if st.systemTurn != tt.want {
				t.Fatalf("systemTurn = %v, want %v", st.systemTurn, tt.want)
			}
		})
	}
}
