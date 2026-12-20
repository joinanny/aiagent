package world

import (
	"context"
	"path/filepath"
	"testing"
)

// A program that drives Claude Code through the Agent SDK (claude-mem's
// observers, for one) leaves a live registry entry with entrypoint "sdk-…"
// and, often, no transcript under its own cwd. It is not one of the owner's
// agents and nothing on the web can stop it, so it is not listed. A normal
// terminal session next to it still is.
func TestLiveAgentSDKSessionsAreNotListed(t *testing.T) {
	e := newEnv(t)
	fakeProc(t, e.proc, "7001", "71")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "7001.json"),
		`{"pid":7001,"sessionId":"sdk-observer","cwd":"/root/.claude-mem/observer-sessions/563","procStart":"71","kind":"interactive","entrypoint":"sdk-cli","status":"idle"}`)
	fakeProc(t, e.proc, "7002", "72")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "7002.json"),
		`{"pid":7002,"sessionId":"term-1","cwd":"/root","procStart":"72","kind":"interactive","entrypoint":"cli","status":"idle"}`)

	seen := map[string]bool{}
	for _, s := range e.svc.Collector.Snapshot(context.Background()).Sessions {
		seen[s.SessionID] = true
	}
	if seen["sdk-observer"] {
		t.Error("a live Agent SDK session (entrypoint sdk-cli) is listed as an agent")
	}
	if !seen["term-1"] {
		t.Error("the terminal session next to it is missing")
	}
}
