//go:build browser

package world

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// A page with no session of this machine: the admin picks a running one in
// the dialog and the answer reaches it.
//
//	SHOTS=/tmp/shots go test -tags browser -run TestReviewTakerInBrowser ./internal/world/ -count=1
func TestReviewTakerInBrowser(t *testing.T) {
	e := workingJobEnv(t)
	admin, _ := e.store.Enable("t")
	r, err := FileReview(e.home, "Filed from another machine", "", "", "", "/root/repo", nil, []byte("<main><p>The work.</p></main>"), e.now)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	p := startChrome(t)
	p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": 390, "height": 844, "deviceScaleFactor": 1, "mobile": true})
	p.signIn(t, "http://"+ln.Addr().String(), admin)
	p.eval(t, "setView('review'), true", nil)
	p.waitFor(t, "the review", "(st.reviews || []).length === 1")
	p.eval(t, "openReview('"+r.ID+"'), true", nil)
	const send = `[...document.querySelectorAll('#reviewSide button.pri')].find(b => b.textContent.trim() === 'Send to the agent' && b.offsetParent)`
	p.waitFor(t, "a send button that waits for a session", "$('reviewSide').querySelector('.revTaker select') && ("+send+")?.disabled === true")
	p.eval(t, "$('reviewSide').querySelector('.revTaker').scrollIntoView({ block: 'center' }), true", nil)
	if dir := os.Getenv("SHOTS"); dir != "" {
		var out struct{ Data string }
		_ = json.Unmarshal(p.call(t, "Page.captureScreenshot", map[string]any{"format": "png"}), &out)
		b, _ := base64.StdEncoding.DecodeString(out.Data)
		_ = os.WriteFile(filepath.Join(dir, "review-taker-phone.png"), b, 0o644)
	}
	p.eval(t, "(() => { const s = $('reviewSide').querySelector('.revTaker select'); s.value = '"+workingJob+"'; s.dispatchEvent(new Event('change')); return true })()", nil)
	p.waitFor(t, "the send button", "("+send+")?.disabled === false")
	nextWrite(e)
	p.eval(t, "("+send+").click(), true", nil)
	p.waitFor(t, "the answer", "(st.reviews || []).some(x => x.status === 'approved' && x.sentTo === '"+workingJob+"')")
	if s := p.consoleText(); strings.Contains(s, "Uncaught") {
		t.Errorf("console: %s", s)
	}
}
