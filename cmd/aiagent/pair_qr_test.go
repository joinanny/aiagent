package main

import (
	"strings"
	"testing"
)

// On a terminal the code is drawn black on white by the code itself, so a dark
// theme cannot invert it; into a pipe there are no escape codes.
func TestRenderQRColourOnlyOnATerminal(t *testing.T) {
	plain := renderQR("aiagent://pair?c=pair_x&u=https://example.test", false)
	if strings.Contains(plain, "\x1b") {
		t.Errorf("a piped QR must have no escape codes")
	}
	colour := renderQR("aiagent://pair?c=pair_x&u=https://example.test", true)
	if !strings.Contains(colour, "\x1b[30;47m") || !strings.Contains(colour, "\x1b[0m") {
		t.Errorf("a terminal QR must set black on white and reset it")
	}
	for _, line := range strings.Split(strings.TrimRight(colour, "\n"), "\n") {
		if !strings.HasPrefix(line, "\x1b[30;47m") || !strings.HasSuffix(line, "\x1b[0m") {
			t.Fatalf("every line must be wrapped in the colour codes, got %q", line)
		}
	}
}
