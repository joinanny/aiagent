//go:build browser

// A CLI error that only the terminal showed, in a real browser (before and
// after it is recorded). CLIERR_SHOTS=<dir> saves the pictures.
//
//	CLIERR_SHOTS=/tmp/shots go test -tags browser -run TestCLIErrorInBrowser ./internal/world/ -count=1
package world

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestCLIErrorInBrowser(t *testing.T) {
	screen, n := quotaPane, 0
	e, admin, _ := cliErrEnv(t, &screen, &n)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()
	p := startChrome(t)
	dir := os.Getenv("CLIERR_SHOTS")

	for _, size := range []struct {
		name string
		w, h int
	}{{"1440", 1440, 900}, {"390", 390, 844}} {
		for _, stage := range []string{"before", "after"} {
			if stage == "after" && size.name == "1440" {
				// the server finds the error once; the phone size reuses it
				e.svc.checkCLIErrors(t.Context(), e.now.Add(5*time.Second))
				// this fake session is Claude Code; the picture is of Antigravity
				b, _ := os.ReadFile(e.svc.cliErrPath())
				fixed := strings.ReplaceAll(string(b), `"cli":"claude"`, `"cli":"agy"`)
				// the fake clock is November; the browser's is today
				fixed = regexp.MustCompile(`"resetsAt":"[^"]+"`).ReplaceAllString(fixed, `"resetsAt":"`+time.Now().Add(64*time.Hour+30*time.Minute).UTC().Format(time.RFC3339)+`"`)
				_ = os.WriteFile(e.svc.cliErrPath(), []byte(fixed), 0o600)
			}
			p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": size.w, "height": size.h, "deviceScaleFactor": 1, "mobile": size.w < 700})
			p.signIn(t, base, admin)
			p.call(t, "Page.navigate", map[string]any{"url": base + "/aiagent/?lang=en"})
			p.waitFor(t, "the page", "document.readyState === 'complete' && typeof st !== 'undefined' && st.me && st.snap")
			p.eval(t, fmt.Sprintf(`(() => {
  stopEvents(); window.poll = () => {}
  const s = st.snap.sessions.find(x => x.sessionId === '%s')
  s.live = true; s.status = 'idle'; s.runtimeType = 'agyCli'; s.displayName = 'Antigravity'; s.messageVia = 'agcmd'; s.model = 'gemini-3-pro'
  s.repoId = 'demo-host'; if (s.lastError) s.lastError.cli = 'agy'
  st.snap.warnings = []; renderBanner()
  st.tab = 'chat'; select('session', '%s'); st.inspKey = ''; renderInspector()
  return true
})()`, outboxSession, outboxSession), nil)
			p.waitFor(t, "the chat", "document.querySelector('.chatLog')")
			time.Sleep(900 * time.Millisecond)
			if stage == "after" {
				p.eval(t, `(() => { const m = st.sent; return true })()`, nil)
				p.waitFor(t, "the banner", "document.querySelector('.msg.cliErr')")
			}
			shot(t, p, dir, size.name+"-"+stage+".png")
		}
	}
}
