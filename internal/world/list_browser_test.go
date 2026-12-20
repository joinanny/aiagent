//go:build browser

package world

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// The List and the village in a real browser, fed by the redacted transcripts
// in testdata/subagent-fold: the main agent's card counts its sub-agent, the
// panel lists it with its detail, and neither the sub-agent nor the
// claude-mem observer is a card or an actor of its own.
//
//	go test -tags browser -run TestListFoldsSubAgentsInBrowser ./internal/world/ -count=1
func TestListFoldsSubAgentsInBrowser(t *testing.T) {
	e := newEnv(t)
	// pinned to the fixtures (last line 2026-12-06 02:10), not the wall clock:
	// the age filter is relative to e.now, so a real clock ages them out
	e.now = time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC)
	copyFoldFixtures(t, e.home, e.now.Add(-10*time.Minute))
	fakeProc(t, e.proc, "8001", "81")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "8001.json"),
		`{"pid":8001,"sessionId":"`+foldParent+`","name":"lead","cwd":"/home/dev/proj","procStart":"81","kind":"interactive","entrypoint":"cli","status":"idle"}`)
	admin, _ := e.store.Enable("test")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()

	p := startChrome(t)
	p.signIn(t, base, admin)
	p.waitFor(t, "the snapshot", "typeof st !== 'undefined' && st.snap && st.snap.sessions.length > 0")

	var actors []string
	p.eval(t, `actorsFor().map(a => a.kind + ':' + a.name)`, &actors)
	for _, a := range actors {
		if strings.HasPrefix(a, "sub:") {
			t.Errorf("village actor for a sub-agent: %q", a)
		}
	}

	p.eval(t, "document.getElementById('viewList').click(), true", nil)
	p.waitFor(t, "the list", "document.querySelectorAll('#list .sCard').length > 0")
	var cards []string
	p.eval(t, `Array.from(document.querySelectorAll('#list .sCard')).map(c => c.dataset.sid + ' ' + c.textContent)`, &cards)
	parent := ""
	for _, c := range cards {
		if strings.Contains(c, foldObserver) || strings.Contains(c, foldAgent) {
			t.Errorf("a card for a sub-agent or an observer: %q", c)
		}
		if strings.HasPrefix(c, foldParent) {
			parent = c
		}
	}
	if !strings.Contains(parent, "1 sub-agents") {
		t.Errorf("the main agent's card = %q, want 1 sub-agents on it (all cards %q)", parent, cards)
	}

	// the main agent's panel opens its sub-agents, each with its detail
	p.eval(t, `select('session', '`+foldParent+`'), true`, nil)
	p.waitFor(t, "the sub-agent toggle", "!!document.querySelector('#insp .subToggle')")
	p.eval(t, "document.querySelector('#insp .subToggle').click(), true", nil)
	p.waitFor(t, "the sub-agent cards", "!!document.querySelector('#insp .subCard')")
	var sub string
	p.eval(t, `document.querySelector('#insp .subCard').textContent`, &sub)
	for _, w := range []string{"Audit user strings", "Done", "Explore", "tokens"} {
		if !strings.Contains(sub, w) {
			t.Errorf("sub-agent card = %q, want %q", sub, w)
		}
	}
	p.shot(t, "list-subagents-1440.png", 1440)
	p.shot(t, "list-subagents-390.png", 390)
	if c := p.consoleText(); strings.Contains(c, "exceptionDetails") {
		t.Errorf("the page logged errors:\n%s", c)
	}
}
