//go:build browser

// The toast after a send (owner, 2026-12-14): it was drawn at the top centre
// over the tab bar, so the owner could not press another tab right after
// sending. It now sits below the top bar, never over the composer, and the
// non-error toasts let clicks fall through.
//
//	go test -tags browser -run TestToastBelowTopBarInBrowser ./internal/world/ -count=1
//
// TOAST_SHOTS=<dir> also saves a screenshot at each width.
package world

import (
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

type toastLayout struct {
	Shown     bool     `json:"shown"`
	Top       float64  `json:"top"`
	Bottom    float64  `json:"bottom"`
	BarBottom float64  `json:"barBottom"`
	Overlaps  []string `json:"overlaps"`
	Pointer   string   `json:"pointer"`
	TabHit    string   `json:"tabHit"`
	InView    bool     `json:"inView"`
}

const readToastJS = `JSON.stringify((() => {
  const t = document.getElementById('topToast')
  const r = t.getBoundingClientRect()
  const hit = (e) => { const b = e.getBoundingClientRect(); return !(b.width === 0 || b.height === 0) && r.left < b.right && r.right > b.left && r.top < b.bottom && r.bottom > b.top }
  const over = []
  document.querySelectorAll('header.top button:not([hidden]), header.top nav, header.top select, header.top .conn, #askText, #askGo, #askClip').forEach(e => {
    if (e.offsetParent !== null && hit(e)) over.push(e.id || e.className || e.tagName)
  })
  // a tab centre under the toast's box: who gets the click?
  const tab = document.getElementById('viewList')
  const tr = tab.getBoundingClientRect()
  const top = document.elementFromPoint(tr.left + tr.width / 2, tr.top + tr.height / 2)
  return {
    shown: t.matches(':popover-open'), top: r.top, bottom: r.bottom,
    barBottom: document.querySelector('header.top').getBoundingClientRect().bottom,
    overlaps: over, pointer: getComputedStyle(t).pointerEvents,
    tabHit: top ? (top.closest('#topToast') ? 'toast' : (top.closest('#viewList') ? 'tab' : top.tagName)) : 'none',
    inView: r.left >= 0 && r.right <= innerWidth && r.bottom <= innerHeight
  }
})())`

func TestToastBelowTopBarInBrowser(t *testing.T) {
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
	shots := os.Getenv("TOAST_SHOTS")

	for _, size := range []struct {
		name string
		w, h int
	}{{"w360", 360, 740}, {"w768", 768, 1024}, {"w1280", 1280, 800}} {
		t.Run(size.name, func(t *testing.T) {
			p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": size.w, "height": size.h, "deviceScaleFactor": 1, "mobile": size.w < 700})
			p.signIn(t, base, admin)
			p.call(t, "Page.navigate", map[string]any{"url": base + "/aiagent/?lang=th"})
			p.waitFor(t, "the Thai page", "document.readyState === 'complete' && typeof st !== 'undefined' && st.me && st.snap")
			p.waitFor(t, "the done job in the snapshot", "st.snap.sessions.some(x => x.sessionId === '"+doneJob+"')")
			p.eval(t, `(() => {
  stopEvents(); window.poll = () => {}
  const s = st.snap.sessions.find(x => x.sessionId === '`+doneJob+`')
  s.live = true; s.status = 'running'; s.messageVia = 'tmux'; s.displayName = 'admin aiagent'
  st.snap.warnings = []; renderBanner()
  st.tab = 'chat'; select('session', '`+doneJob+`'); st.inspKey = ''; renderInspector()
  return true
})()`, nil)
			p.waitFor(t, "the session pane", "(document.querySelector('.insp.inSheet') || document.getElementById('insp')).querySelector('.chatFrame')")
			time.Sleep(300 * time.Millisecond)

			for _, c := range []struct {
				name string
				js   string
				bad  bool
			}{
				{"sent", `toast('ส่ง agent แล้ว: admin aiagent')`, false},
				{"ci", `toast('🚀 CI ผ่าน: aiagent · hot', false)`, false},
				{"error", `toast('ส่งไม่สำเร็จ: ' + 'x'.repeat(120), true)`, true},
			} {
				p.eval(t, c.js+`, true`, nil)
				var raw string
				p.eval(t, readToastJS, &raw)
				var got toastLayout
				if err := json.Unmarshal([]byte(raw), &got); err != nil {
					t.Fatal(err)
				}
				t.Logf("%s/%s: %+v", size.name, c.name, got)
				if !got.Shown {
					t.Fatalf("%s: the toast is not shown", c.name)
				}
				if got.Top < got.BarBottom {
					t.Errorf("%s: toast top %.0f is inside the top bar (bottom %.0f)", c.name, got.Top, got.BarBottom)
				}
				if len(got.Overlaps) > 0 {
					t.Errorf("%s: toast covers %v", c.name, got.Overlaps)
				}
				if !got.InView {
					t.Errorf("%s: toast is outside the viewport", c.name)
				}
				if !c.bad && got.Pointer != "none" {
					t.Errorf("%s: pointer-events is %q, want none", c.name, got.Pointer)
				}
				// on a phone the session is a modal sheet over the bar, so the tab may be the dialog; it must never be the toast
				if got.TabHit == "toast" {
					t.Errorf("%s: a click on the List tab lands on the toast", c.name)
				}
				if c.name == "sent" {
					shot(t, p, shots, "toast-"+size.name+".png")
				}
			}
		})
	}
}
