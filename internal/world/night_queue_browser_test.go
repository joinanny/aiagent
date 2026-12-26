//go:build browser

// The night queue card as the admin uses it, at a desktop and a phone width.
//
//	SHOTS=/tmp/shots go test -tags browser -run TestNightQueueInBrowser ./internal/world/ -count=1
package world

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestNightQueueInBrowser(t *testing.T) {
	e := outboxEnv(t)
	// as cmd/aiagent does: only then are the service's own sessions marked pinnable
	e.svc.Duties = &RoomDuties{Path: filepath.Join(e.store.dir, "room-duties.conf")}
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	writeClaudeUsage(t, e, 10)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	p := startChrome(t)
	width := func(w, h int) {
		p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": 1, "mobile": w < 700})
	}
	shot := func(name string) {
		dir := os.Getenv("SHOTS")
		if dir == "" {
			return
		}
		var out struct{ Data string }
		_ = json.Unmarshal(p.call(t, "Page.captureScreenshot", map[string]any{"format": "png"}), &out)
		b, _ := base64.StdEncoding.DecodeString(out.Data)
		if err := os.WriteFile(filepath.Join(dir, name+".png"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	has := func(expr string) {
		t.Helper()
		p.waitFor(t, expr, expr)
	}
	click := func(label string) {
		t.Helper()
		expr := fmt.Sprintf(`[...document.querySelectorAll('#review .nightQueue button')].find(b => b.textContent === %q && b.offsetParent)`, label)
		has(expr)
		nextWrite(e)
		p.eval(t, "("+expr+").click(), true", nil)
	}

	width(1280, 900)
	p.signIn(t, "http://"+ln.Addr().String(), admin)
	p.eval(t, "setView('review'), true", nil)
	has("document.querySelector('#review .nightQueue')")

	// add a task by the form
	p.eval(t, `(() => { const put = (q, v) => { const e = document.querySelector('#review .nightQueue ' + q); e.value = v; e.dispatchEvent(new Event('input')) }; put('input[type=text]', 'Login loops after the session expires'); put('textarea', '1. open /login\n2. wait\n3. it redirects for ever'); return true })()`, nil)
	click("Add task")
	has("st.night.tasks.length === 1 && st.night.tasks[0].status === 'pending'")
	// choose the session and turn the queue on
	has("document.querySelector('#review .nightQueue select').options.length === 2")
	nextWrite(e)
	p.eval(t, `(() => { const s = document.querySelector('#review .nightQueue select'); s.selectedIndex = 1; s.dispatchEvent(new Event('change')); return true })()`, nil)
	has(fmt.Sprintf("st.night.sessionId === %q", outboxSession))
	nextWrite(e)
	p.eval(t, `document.querySelector('#review .nightQueue input[type=checkbox]').click(), true`, nil)
	has("st.night.enabled")
	shot("night-pending-desktop")
	click("Approve")
	has("st.night.tasks[0].status === 'approved'")
	writeClaudeUsage(t, e, 96)
	tickNight(e)
	p.eval(t, "reloadReviews()", nil)
	has("document.querySelector('#review .nightQueue').innerText.includes('quota is nearly used up')")
	shot("night-waiting-desktop")
	writeClaudeUsage(t, e, 10)
	tickNight(e)
	e.now = e.now.Add(time.Minute)
	handIn(t, e, outboxSession)
	tickNight(e)
	p.eval(t, "st.revAt = 0, reloadReviews()", nil)
	has("st.night.tasks[0].status === 'review'")
	click("Open the review page")
	has("$('reviewDlg').open")
	p.eval(t, "$('reviewDlg').close(), true", nil)

	width(390, 844)
	p.eval(t, "setView('review'), true", nil)
	has("document.querySelector('#review .nightQueue')?.offsetParent")
	p.eval(t, "document.querySelector('#review .nightQueue').scrollIntoView(), true", nil)
	var wide []string
	p.eval(t, `[...document.querySelectorAll('.nightQueue, .nightQueue *')].filter(e => e.offsetParent && e.getBoundingClientRect().right > innerWidth + 1).map(e => e.tagName + '.' + e.className)`, &wide)
	if len(wide) > 0 {
		t.Errorf("wider than the phone: %v", wide)
	}
	shot("night-review-phone")
	if log := p.consoleText(); log != "" {
		t.Log(log)
	}
}
