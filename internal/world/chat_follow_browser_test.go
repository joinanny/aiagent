//go:build browser

package world

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// The chat stays on the newest message while the reader is there, whatever
// changes its size (the full window while typing, a resize, a late picture),
// and a reader who scrolled up keeps their place and has one press back.
//
//	SHOTS=/tmp/shots go test -tags browser -run TestChatFollowsInBrowser ./internal/world/ -count=1
func TestChatFollowsInBrowser(t *testing.T) {
	for name, size := range map[string][2]int{"desktop": {1280, 800}, "tablet": {820, 1100}, "phone": {390, 844}} {
		t.Run(name, func(t *testing.T) {
			e := workingJobEnv(t)
			path := filepath.Join(e.home, ".claude", "projects", "-root", workingJob+".jsonl")
			n := 0
			write := func(count int) {
				var b strings.Builder
				for i := 0; i < count; i++ {
					n++
					fmt.Fprintf(&b, `{"type":"assistant","uuid":"u%d","timestamp":"%s","message":{"role":"assistant","content":[{"type":"text","text":"message %d. %s"}]}}`+"\n",
						n, e.now.Add(time.Duration(n)*time.Second).UTC().Format(time.RFC3339), n, strings.Repeat("some words of an answer ", 12))
				}
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if _, err := f.WriteString(b.String()); err != nil {
					t.Fatal(err)
				}
			}
			write(40)
			admin, _ := e.store.Enable("t")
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
			shot := func(what string) {
				if dir := os.Getenv("SHOTS"); dir != "" {
					var out struct{ Data string }
					_ = json.Unmarshal(p.call(t, "Page.captureScreenshot", map[string]any{"format": "png"}), &out)
					b, _ := base64.StdEncoding.DecodeString(out.Data)
					_ = os.WriteFile(filepath.Join(dir, "chat-"+what+"-"+name+".png"), b, 0o644)
				}
			}
			const (
				log    = "document.querySelector('.chatLog')"
				bottom = "(l => l && l.scrollHeight - l.scrollTop - l.clientHeight < 4)(" + log + ")"
				last   = "(l => { const r = l.lastElementChild.getBoundingClientRect(), b = document.querySelector('.bar').getBoundingClientRect(); return r.bottom > 0 && r.bottom <= Math.min(innerHeight, b.top || innerHeight) + 4 })(" + log + ")"
				button = "document.querySelector('.toLatest')"
			)
			has := func(k int) string { return fmt.Sprintf("%s.innerText.includes('message %d.')", log, k) }
			width(size[0], size[1])
			p.signIn(t, "http://"+ln.Addr().String(), admin)
			p.waitFor(t, "the session", "(st.snap && allSessions().length > 0)")
			p.eval(t, "st.tab = 'chat', select('session', '"+workingJob+"'), true", nil)
			p.waitFor(t, "the chat at its foot", has(n)+" && "+bottom)

			// the full window while typing, then back, then another size
			p.eval(t, "setTyping(true), true", nil)
			p.waitFor(t, "the foot in the full window", bottom)
			shot("full")
			width(size[0], size[1]-300)
			p.waitFor(t, "the foot after the keyboard opened", bottom)
			write(3)
			p.waitFor(t, "the new message", "(updateChat(), "+has(n)+")")
			p.waitFor(t, "the new message in sight", has(n)+" && "+bottom+" && "+last)
			width(size[0], size[1])
			p.waitFor(t, "the foot after the keyboard closed", bottom)

			// a picture that loads late
			p.eval(t, "(l => { const i = document.createElement('img'); l.lastElementChild.append(i); i.style.display = 'block'; i.height = 300; i.src = 'data:image/gif;base64,R0lGODlhAQABAAAAACH5BAEKAAEALAAAAAABAAEAAAICTAEAOw=='; return true })("+log+")", nil)
			p.waitFor(t, "the foot after a late picture", bottom)

			// the reader scrolls up: nothing pulls them, one press goes back
			p.eval(t, log+".scrollTop -= 600, true", nil)
			p.waitFor(t, "the way back", button+" && !"+button+".hidden && "+button+".offsetParent !== null")
			shot("scrolled")
			var before, after float64
			p.eval(t, log+".scrollTop", &before)
			write(2)
			p.waitFor(t, "the newer message", "(updateChat(), "+has(n)+")")
			p.eval(t, "(l => { const m = [...l.children].find(x => x.getBoundingClientRect().bottom > l.getBoundingClientRect().top + 5); return m ? Number(m.innerText.match(/message (\\d+)\\./)[1]) : 0 })("+log+")", &after)
			if before <= 0 || after < 5 {
				t.Fatalf("the reader was moved: top was %v, first message in sight is now %v", before, after)
			}
			p.waitFor(t, "still the way back", "!"+button+".hidden")
			// the whole chat drawn again does not throw them to the top
			p.eval(t, "(st.chatSig = '', "+log+".append(document.createElement('hr')), updateChat(), true)", nil)
			p.waitFor(t, "a place that is not the top", log+".scrollTop > 200")
			p.eval(t, button+".click(), true", nil)
			p.waitFor(t, "the newest message", bottom+" && "+last+" && "+button+".hidden")
			if s := p.consoleText(); strings.Contains(s, "Uncaught") {
				t.Errorf("console: %s", s)
			}
		})
	}
}
