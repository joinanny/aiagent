//go:build browser

package relayclient

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestSSEMatchesChromeEventSource streams 60+ raw byte sequences (chunked, 15 ms apart) to Chrome's own EventSource
// and to web/relay/src/sse.mjs and compares (type, data, lastEventId): LF, CR and CRLF (also split across chunks),
// spaces after the colon, BOMs (one is stripped, a second stays), NUL, invalid UTF-8, UTF-8 split in chunks, empty
// ids, unterminated events. The only allowed differences are our four size caps, which are fatal here by design.
func TestSSEMatchesChromeEventSource(t *testing.T) {
	chrome := chromePath(t)
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	cmd := exec.Command("node", "web/relay/test/sse-diff.mjs")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "AIAGENT_CHROME="+chrome)
	done := make(chan struct{})
	var out []byte
	var err error
	go func() { out, err = cmd.CombinedOutput(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Minute):
		_ = cmd.Process.Kill()
		t.Fatal("the differential run timed out")
	}
	text := string(out)
	if err != nil || !strings.Contains(text, "OK: every case matches Chrome") {
		t.Fatalf("SSE parser differs from Chrome: %v\n%s", err, text)
	}
	t.Log(strings.SplitN(text, "\n", 2)[0])
}
