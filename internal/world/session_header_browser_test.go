//go:build browser

// The session pane's header in a real browser (owner, 2026-12-09, "admin
// aiagent" on a ~2000px desktop): a quota bar, a back row, the session row and
// the mode hint stacked ~250px above the conversation. They are one row now,
// two at most on a tablet, and the quota bar is only there when the quota is
// running out.
//
//	go test -tags browser -run TestSessionHeaderInBrowser ./internal/world/ -count=1
//
// HEADER_SHOTS=<dir> also saves a screenshot at each size.
package world

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

type headerLayout struct {
	Head       float64 `json:"head"`
	Above      float64 `json:"above"`
	Banner     float64 `json:"banner"`
	BannerShow bool    `json:"bannerShow"`
	BannerW    float64 `json:"bannerW"`
	ViewW      float64 `json:"viewW"`
	ModeTitle  string  `json:"modeTitle"`
	ModeNote   int     `json:"modeNote"`
}

const readHeaderJS = `JSON.stringify((() => {
  const pane = document.querySelector('.insp.inSheet') || document.getElementById('insp')
  const head = pane.querySelector('.sessTop').getBoundingClientRect()
  const chat = pane.querySelector('.chatFrame').getBoundingClientRect()
  const b = document.getElementById('banner')
  const br = b.getBoundingClientRect()
  const mode = Array.from(pane.querySelectorAll('.sessTop button')).find(x => /Shift\+Tab/.test(x.textContent))
  return {
    head: head.height, above: chat.top - document.querySelector('.top').getBoundingClientRect().bottom,
    banner: b.hidden ? 0 : br.height, bannerShow: !b.hidden, bannerW: b.hidden ? 0 : br.width, viewW: innerWidth,
    modeTitle: mode ? mode.title : '', modeNote: pane.querySelectorAll('.sessTop .modelRow small.note').length
  }
})())`

func TestSessionHeaderInBrowser(t *testing.T) {
	e := doneJobEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()

	p := startChrome(t)
	shots := os.Getenv("HEADER_SHOTS")

	for _, size := range []struct {
		name    string
		w, h    int
		maxHead float64
	}{{"desktop-2000", 2000, 1100, 72}, {"tablet-1024", 1024, 768, 130}, {"phone-390", 390, 844, 0}} {
		t.Run(size.name, func(t *testing.T) {
			p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": size.w, "height": size.h, "deviceScaleFactor": 1, "mobile": size.w < 700})
			p.signIn(t, base, admin)
			// the owner reads Thai: the token stays in localStorage over the reload
			p.call(t, "Page.navigate", map[string]any{"url": base + "/aiagent/?lang=th"})
			p.waitFor(t, "the Thai page", "document.readyState === 'complete' && typeof st !== 'undefined' && st.me && st.snap")
			p.waitFor(t, "the done job in the snapshot", "st.snap.sessions.some(x => x.sessionId === '"+doneJob+"')")
			// The owner's session: live, Claude Code, an admin with a model, typed
			// into through tmux, and Claude at 69% of its 5-hour window.
			setup := func(used, remaining int, mode string) {
				p.eval(t, fmt.Sprintf(`(() => {
  stopEvents(); window.poll = () => {}
  const s = st.snap.sessions.find(x => x.sessionId === '%s')
  s.live = true; s.status = 'running'; s.activityType = 'reading'; s.messageVia = 'tmux'
  s.pinnable = true; s.role = 'admin'; s.model = 'claude-opus-5-5'; s.displayName = 'admin aiagent'; s.repoId = 'Projects'
  s.doing = { detail: 'reading web/app.js', at: new Date().toISOString() }
  st.snap.quotas = [{ providerId: 'anthropic', confidence: 'actual', mode: '%s', usedPercent: %d, remainingPercent: %d, windowMinutes: 300, resetsAt: new Date(Date.now() + 3600000).toISOString() }]
  // this fake service warns that agcmd is missing; that bar is not under test
  st.snap.warnings = []
  renderBanner()
  if (innerWidth > 700) document.body.classList.add('typing')
  st.tab = 'chat'; select('session', '%s'); st.inspKey = ''; renderInspector()
  return true
})()`, doneJob, mode, used, remaining, doneJob), nil)
				p.waitFor(t, "the session pane", "(document.querySelector('.insp.inSheet') || document.getElementById('insp')).querySelector('.chatFrame')")
				time.Sleep(400 * time.Millisecond)
			}
			var got headerLayout
			read := func() {
				var raw string
				p.eval(t, readHeaderJS, &raw)
				if err := json.Unmarshal([]byte(raw), &got); err != nil {
					t.Fatal(err)
				}
				t.Logf("%s: header %.0fpx, banner %.0fpx (shown %v), top bar to conversation %.0fpx", size.name, got.Head, got.Banner, got.BannerShow, got.Above)
			}

			// 69% used: eco, below the warning band, so no quota bar
			setup(69, 31, "eco")
			shot(t, p, shots, size.name+"-eco.png")
			read()
			if got.BannerShow {
				t.Errorf("a 69%% (eco) quota still shows the quota bar")
			}
			if size.maxHead > 0 && got.Head > size.maxHead {
				t.Errorf("the session header is %.0fpx tall at %dpx wide, want at most %.0f", got.Head, size.w, size.maxHead)
			}
			if size.w > 700 {
				if got.ModeNote != 0 {
					t.Errorf("the mode hint is still a line of its own")
				}
				if got.ModeTitle == "" || !strings.Contains(got.ModeTitle, "Claude Code") {
					t.Errorf("the mode button's title must carry the hint, got %q", got.ModeTitle)
				}
			}

			// 80% used: critical, a slim pill rather than a full-width bar
			setup(80, 20, "critical")
			shot(t, p, shots, size.name+"-critical.png")
			read()
			if !got.BannerShow {
				t.Errorf("a critical quota must show")
			}
			if got.Banner > 34 || (size.w > 700 && got.BannerW > float64(size.w)/2) {
				t.Errorf("the critical quota is a %.0fx%.0f bar, want a slim pill", got.BannerW, got.Banner)
			}
		})
	}
}
