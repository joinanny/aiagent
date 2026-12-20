package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// /clear starts a new empty session and keeps the old one resumable
// (measured on Claude Code 2.1.334): HANDOFF.md must say which one.
func TestRecordResumeWritesTheOldSessionIDOnce(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "HANDOFF.md")
	if err := os.WriteFile(p, []byte("# Handoff\n\ngoal: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const sid = "cfbc10a5-0965-42e5-9e74-1a5ed2c96500"
	now := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	if err := recordResume(p, sid, "claudeCode", now); err != nil {
		t.Fatal(err)
	}
	if err := recordResume(p, sid, "claudeCode", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	s := string(b)
	for _, want := range []string{"goal: x", "claude --resume " + sid, sid} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q:\n%s", want, s)
		}
	}
	if strings.Count(s, "aiagent:resume") != 2 { // begin + end markers, once
		t.Fatalf("block repeated:\n%s", s)
	}
	if err := recordResume(p, "../etc/passwd", "claudeCode", now); err == nil {
		t.Fatal("a session id that is not an id was written")
	}
}

func TestHandoffPathPrefersTheWorkFolderThenRoomWork(t *testing.T) {
	cwd, home := t.TempDir(), t.TempDir()
	if got := handoffPath(cwd, home); got != "" {
		t.Fatalf("no file: %q", got)
	}
	_ = os.MkdirAll(filepath.Join(home, "work"), 0o755)
	_ = os.WriteFile(filepath.Join(home, "work", "HANDOFF.md"), []byte("x"), 0o600)
	if got := handoffPath(cwd, home); got != filepath.Join(home, "work", "HANDOFF.md") {
		t.Fatalf("fallback: %q", got)
	}
	_ = os.WriteFile(filepath.Join(cwd, "HANDOFF.md"), []byte("x"), 0o600)
	if got := handoffPath(cwd, home); got != filepath.Join(cwd, "HANDOFF.md") {
		t.Fatalf("cwd first: %q", got)
	}
}
