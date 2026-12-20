package world

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// realTmux is a Collector whose tmux is the real one, on a private server
// that the test removes, so nothing of the machine's own tmux is touched.
func realTmux(t *testing.T) *Collector {
	t.Helper()
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	dir := t.TempDir()
	// The socket name must be unique per run: t.TempDir's own base is always
	// "001", so two test processes at once shared one tmux server and one's
	// kill-server took the other's panes ("no server running"). The parent
	// directory's name carries os.MkdirTemp's random suffix.
	sock := "aiagent-test-" + filepath.Base(filepath.Dir(dir))
	wrap := filepath.Join(dir, "tmux")
	if err := os.WriteFile(wrap, []byte("#!/bin/sh\nexec "+bin+" -L "+sock+" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command(bin, "-L", sock, "kill-server").Run() })
	return &Collector{TmuxPath: wrap, Runner: ExecRunner{}}
}

// With a real tmux: the command runs as argv (the quote and the semicolon are
// data, not shell), what it printed before exiting at once is read back, its
// exit status is the pane's, and the pane is gone afterwards.
func TestRunInTmuxReadsBackACommandThatFailsAtOnce(t *testing.T) {
	c := realTmux(t)
	dir := t.TempDir()
	out, status, err := c.runInTmux(context.Background(), "aiagent-wake-test", dir,
		"sh", "-c", `echo "Error: EROFS: read-only file system" >&2; pwd; echo "$1"; exit 3`, "sh", "id'; touch x")
	if err != nil {
		t.Fatalf("runInTmux: %v", err)
	}
	if status != 3 {
		t.Fatalf("status = %d, want 3", status)
	}
	for _, want := range []string{"Error: EROFS: read-only file system", "id'; touch x"} {
		if !strings.Contains(out, want) {
			t.Fatalf("pane = %q, want %q in it", out, want)
		}
	}
	if real, _ := filepath.EvalSymlinks(dir); !strings.Contains(out, real) && !strings.Contains(out, dir) {
		t.Fatalf("not run in %s: %q", dir, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Fatal("an argument was run as shell")
	}
	if got := paneReason(out); !strings.Contains(got, "id'; touch x") {
		t.Fatalf("paneReason = %q, want the CLI's last line", got)
	}
	if _, err := c.tmux(context.Background(), "has-session", "-t", "=aiagent-wake-test"); err == nil {
		t.Fatal("the wake pane was left behind")
	}
}

// A command that does not end is stopped when the context ends.
func TestRunInTmuxStopsAtTheDeadline(t *testing.T) {
	c := realTmux(t)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, _, err := c.runInTmux(ctx, "aiagent-wake-hang", "", "sh", "-c", "echo waiting; sleep 60")
	if !errors.Is(err, errWakeTimeout) {
		t.Fatalf("err = %v, want the timeout", err)
	}
	if _, err := c.tmux(context.Background(), "has-session", "-t", "=aiagent-wake-hang"); err == nil {
		t.Fatal("the hung pane was left behind")
	}
}
