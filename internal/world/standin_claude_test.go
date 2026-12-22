package world

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A stand-in for the claude process: this test binary, linked under that name.
// A link to sleep does not do where sleep is one program with many names
// (uutils coreutils refuses a name it does not know).
func init() {
	if filepath.Base(os.Args[0]) == "claude" && os.Getenv("AIAGENT_TEST_CLAUDE") != "" {
		time.Sleep(20 * time.Second)
		os.Exit(0)
	}
}

// linkStandInClaude puts the stand-in at dir/claude; the command that runs it
// needs AIAGENT_TEST_CLAUDE=1.
func linkStandInClaude(t *testing.T, dir string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(dir, "claude")); err != nil {
		t.Fatal(err)
	}
}
