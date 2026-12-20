package world

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// dispatchTBase is a time in nanoseconds (2027), so every test line is in the
// nanosecond format the server counts. Lines before 1e12 are the old seconds
// format and are ignored.
const dispatchTBase = int64(1_800_000_000_000_000_000)

// dispatchLogLines reads the log file back as its raw lines.
func dispatchLogLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// nanoDispatchLine is one nanosecond-format log line for workspace ws.
func nanoDispatchLine(n int64, ws string) string {
	return fmt.Sprintf(`{"t":%d,"w":"%s"}`, dispatchTBase+n, ws) + "\n"
}

// A successful dispatch appends one line with the time in nanoseconds and the
// workspace name only, and the file is private.
func TestAppendDispatchLogWritesOneLinePrivately(t *testing.T) {
	path := filepath.Join(t.TempDir(), dispatchLogFile)
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	if err := AppendDispatchLog(path, "docs", now); err != nil {
		t.Fatal(err)
	}
	if err := AppendDispatchLog(path, "api", now); err != nil {
		t.Fatal(err)
	}
	lines := dispatchLogLines(t, path)
	want := fmt.Sprintf(`{"t":%d,"w":"docs"}`, now.UnixNano())
	if len(lines) != 2 || lines[0] != want {
		t.Fatalf("log = %q; want first line %s", lines, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("file mode = %o; want 600", mode)
	}
}

// Past one megabyte the log keeps only its last 500 lines before the append.
func TestAppendDispatchLogTruncatesToLast500Lines(t *testing.T) {
	path := filepath.Join(t.TempDir(), dispatchLogFile)
	pad := strings.Repeat("x", 400)
	var b strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&b, `{"t":%d,"w":"old-%d","pad":"%s"}`+"\n", i, i, pad)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AppendDispatchLog(path, "fresh", time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	lines := dispatchLogLines(t, path)
	if len(lines) != 501 {
		t.Fatalf("after truncation %d lines; want 500 kept + 1 new", len(lines))
	}
	if !strings.Contains(lines[0], `"old-2500"`) || !strings.Contains(lines[499], `"old-2999"`) {
		t.Fatalf("the kept lines are not the last 500: first %.60s last %.60s", lines[0], lines[499])
	}
	if want := fmt.Sprintf(`{"t":%d,"w":"fresh"}`, time.Unix(1, 0).UnixNano()); lines[500] != want {
		t.Fatalf("the new line is %q; want %s", lines[500], want)
	}
}

// dispatchEnv is a machine where the workspace "docs" runs one live Claude
// session, which is the one the dispatch log names.
func dispatchEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	t.Cleanup(func() { e.col.originCounter().wait() })
	fakeProc(t, e.proc, "900", "1")
	fakeProcPPID(t, e.proc, "4242", "777", "900")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "4242.json"), `{"pid":4242,"sessionId":"in-tmux","cwd":"/home/dev/docs","procStart":"777","status":"idle"}`)
	e.runner.sessions = "docs\t1\n"
	e.runner.panes = "docs\tagent\t1\tclaude\t900\n"
	return e
}

// The server counts each line once as pm for the session the workspace runs,
// keeps the offset across a restart, and skips a workspace with no session.
func TestServerCountsDispatchLogOnceAcrossRestarts(t *testing.T) {
	e := dispatchEnv(t)
	ctx := context.Background()
	path := DispatchLogPath(e.col.StateDir)
	writeFile(t, path, nanoDispatchLine(1, "docs")+nanoDispatchLine(2, "docs")+nanoDispatchLine(3, "nowhere"))

	e.col.countDispatchLog(ctx)
	if h, p := e.col.originCounter().Get("in-tmux"); h != 0 || p != 2 {
		t.Fatalf("after first read human %d pm %d; want human 0 pm 2", h, p)
	}
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 2 {
		t.Fatalf("a second read counted again: pm %d; want 2", p)
	}

	// restart: a new counter loads the saved offset from origin-counts.json,
	// once the background save has written it
	e.col.originCounter().wait()
	e.col.origins = newOriginCounts(e.col.StateDir)
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 2 {
		t.Fatalf("after a restart pm %d; want 2 (offset must persist)", p)
	}

	writeFile(t, path, nanoDispatchLine(1, "docs")+nanoDispatchLine(2, "docs")+nanoDispatchLine(3, "nowhere")+nanoDispatchLine(4, "docs"))
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 3 {
		t.Fatalf("a new line was not counted once: pm %d; want 3", p)
	}
}

// A corrupt line is skipped, and an unterminated last line is left for later
// instead of being counted or lost.
func TestServerDispatchLogToleratesCorruptAndTruncatedLines(t *testing.T) {
	e := dispatchEnv(t)
	path := DispatchLogPath(e.col.StateDir)
	writeFile(t, path, "garbage\n"+nanoDispatchLine(1, "docs")+`{"t":2,"w":"do`)

	e.col.countDispatchLog(context.Background())
	if _, p := e.col.originCounter().Get("in-tmux"); p != 1 {
		t.Fatalf("pm %d; want 1 (corrupt line skipped, truncated tail not counted)", p)
	}
}

// When the file is shorter than the saved offset (it was truncated), the
// server reads it again from the start, and the lines it already counted are
// not counted again.
func TestServerDispatchLogRestartsWhenFileIsShorter(t *testing.T) {
	e := dispatchEnv(t)
	ctx := context.Background()
	path := DispatchLogPath(e.col.StateDir)
	writeFile(t, path, nanoDispatchLine(1, "docs")+nanoDispatchLine(2, "docs"))
	e.col.countDispatchLog(ctx)

	writeFile(t, path, nanoDispatchLine(9, "docs"))
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 3 {
		t.Fatalf("pm %d after a shorter file; want 3 (2 + 1 from the restarted read)", p)
	}
}

// Truncating the log to its last 500 lines after 600 were counted must not
// count the kept lines again. Only a line newer than the mark is counted.
func TestTruncatedDispatchLogDoesNotRaisePMAgain(t *testing.T) {
	e := dispatchEnv(t)
	ctx := context.Background()
	path := DispatchLogPath(e.col.StateDir)
	var all strings.Builder
	for i := range 600 {
		all.WriteString(nanoDispatchLine(int64(i), "docs"))
	}
	writeFile(t, path, all.String())
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 600 {
		t.Fatalf("after 600 lines pm %d; want 600", p)
	}

	kept := strings.Join(strings.SplitAfter(all.String(), "\n")[100:600], "")
	writeFile(t, path, kept)
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 600 {
		t.Fatalf("after truncating to 500 lines pm %d; want still 600", p)
	}

	writeFile(t, path, kept+nanoDispatchLine(1000, "docs"))
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 601 {
		t.Fatalf("a genuinely new line after the truncation: pm %d; want 601", p)
	}
}

// A line whose time is not after the mark is never counted, even when the
// offset is reset to 0. The mark also moves past a line for an unmapped
// workspace, so a later line older than it is skipped.
func TestDispatchLineAtOrBelowTheMarkIsNotCountedTwice(t *testing.T) {
	e := dispatchEnv(t)
	ctx := context.Background()
	path := DispatchLogPath(e.col.StateDir)
	writeFile(t, path, nanoDispatchLine(5, "docs"))
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 1 {
		t.Fatalf("first read pm %d; want 1", p)
	}

	// the offset is lost (reset to 0) but the mark is kept: same line again
	oc := e.col.originCounter()
	_, mark := oc.dispatchMark()
	oc.setDispatchMark(0, mark)
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 1 {
		t.Fatalf("the line at the mark was counted again: pm %d; want 1", p)
	}

	// an unmapped line moves the mark past t=20; a docs line at t=10 is older
	writeFile(t, path, nanoDispatchLine(5, "docs")+nanoDispatchLine(20, "nowhere")+nanoDispatchLine(10, "docs"))
	e.col.countDispatchLog(ctx)
	if _, p := e.col.originCounter().Get("in-tmux"); p != 1 {
		t.Fatalf("a line older than an unmapped one was counted: pm %d; want 1", p)
	}
	if _, mark := oc.dispatchMark(); mark != dispatchTBase+20 {
		t.Fatalf("mark = %d; want the newest counted line, dispatchTBase+20", mark)
	}
}

// Lines in the old seconds format are ignored and do not move the mark.
func TestSecondsFormatDispatchLinesAreIgnored(t *testing.T) {
	e := dispatchEnv(t)
	path := DispatchLogPath(e.col.StateDir)
	writeFile(t, path, `{"t":1790000000,"w":"docs"}`+"\n"+`{"t":1790000001,"w":"docs"}`+"\n")

	e.col.countDispatchLog(context.Background())
	if _, p := e.col.originCounter().Get("in-tmux"); p != 0 {
		t.Fatalf("seconds-format lines were counted: pm %d; want 0", p)
	}
	if _, mark := e.col.originCounter().dispatchMark(); mark != 0 {
		t.Fatalf("seconds-format lines moved the mark to %d; want 0", mark)
	}
}
