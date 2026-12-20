//go:build browser

// An ended session's composer in a real browser (owner, 2026-12-03, "Example
// Project"): a done background job takes work, and a pinned finished session
// offers one Resume button that, once pressed, leaves a composer that sends.
//
//	go test -tags browser -run TestEndedSessionComposerInBrowser ./internal/world/ -count=1
package world

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestEndedSessionComposerInBrowser(t *testing.T) {
	e := doneJobEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	// a second finished session the daemon no longer lists, pinned by the admin
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", wakeSession+".jsonl"),
		`{"type":"user","cwd":"/root","timestamp":"2026-11-04T03:00:00Z","message":{"role":"user","content":"x"}}`+"\n")
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+doneJob+`","`+wakeSession+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.runner.onWake = func(f *fakeRunner) {
		f.agentsJSON = `[{"id":"bbbb2222","sessionId":"` + doneJob + `","name":"exampleApp PM","kind":"background","state":"done"},` +
			`{"id":"cccc3333","sessionId":"` + wakeSession + `","name":"Pinned","kind":"background","state":"idle"}]`
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()

	p := startChrome(t)
	p.signIn(t, base, admin)

	// the done job: the composer takes work, and says Send resumes it first
	p.waitFor(t, "the done job in the snapshot", "st.snap.sessions.some(x => x.sessionId === '"+doneJob+"')")
	p.eval(t, "select('session', '"+doneJob+"'), true", nil)
	p.waitFor(t, "a composer for the done job", "!document.getElementById('askTarget').hidden && document.getElementById('askText').placeholder.indexOf('resumes this session first') >= 0")
	var blocked bool
	p.eval(t, "document.getElementById('askGo').disabled || document.getElementById('askText').disabled", &blocked)
	if blocked {
		t.Fatal("the composer of a done job is disabled")
	}

	// the pinned finished session: one Resume button, no dead end
	p.eval(t, "select('session', '"+wakeSession+"'), true", nil)
	p.waitFor(t, "the Resume button", "Array.from(document.querySelectorAll('#askTarget button')).some(b => b.textContent === 'Resume to send work')")
	var text string
	p.eval(t, "document.getElementById('askText').placeholder", &text)
	for _, w := range []string{"tmux", "agcmd"} {
		if strings.Contains(text, w) {
			t.Fatalf("the composer names the plumbing: %q", text)
		}
	}
	p.eval(t, "Array.from(document.querySelectorAll('#askTarget button')).find(b => b.textContent === 'Resume to send work').click(), true", nil)
	p.waitFor(t, "the resumed session to take work", "(() => { const s = composerSession(); return !!s && s.sessionId === '"+wakeSession+"' && !document.getElementById('askGo').disabled })()")
	if runs := wakeRuns(e); len(runs) != 1 {
		t.Fatalf("resume runs = %q, want one", runs)
	}
}
