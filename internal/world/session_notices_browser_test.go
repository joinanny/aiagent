//go:build browser

// The session pane's notices in a real browser (owner, 2026-12-04, "Example
// Project"): four "Awaiting your review" rows and the agent's live event row
// stacked above the conversation and left three readable lines. They are now
// one control with a number in the pane header, and a list that opens from it.
//
//	go test -tags browser -run TestSessionNoticesInBrowser ./internal/world/ -count=1
//
// NOTICES_SHOTS=<dir> also saves a screenshot of the pane at each size.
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

type noticesLayout struct {
	Buttons   int      `json:"buttons"`
	Badge     string   `json:"badge"`
	Stacked   int      `json:"stacked"`
	HeadBot   float64  `json:"headBot"`
	ChatTop   float64  `json:"chatTop"`
	BtnRight  float64  `json:"btnRight"`
	PaneRight float64  `json:"paneRight"`
	PaneLeft  float64  `json:"paneLeft"`
	BadgeTop  float64  `json:"badgeTop"`
	BadgeRt   float64  `json:"badgeRight"`
	Items     []string `json:"items"`
	PopLeft   float64  `json:"popLeft"`
	PopRight  float64  `json:"popRight"`
	ViewW     float64  `json:"viewW"`
	PopFixed  bool     `json:"popFixed"`
}

const readNoticesJS = `JSON.stringify((() => {
  const pane = document.querySelector('.insp.inSheet') || document.getElementById('insp')
  const btn = pane.querySelectorAll('.noticesBtn')
  const badge = pane.querySelector('.noticesBtn .noticesBadge')
  const head = pane.querySelector('.sessTop').getBoundingClientRect()
  const chat = pane.querySelector('.chatFrame').getBoundingClientRect()
  const pop = pane.querySelector('.noticesPop:not([hidden])')
  const pr = pop ? pop.getBoundingClientRect() : { left: 0, right: 0 }
  return {
    buttons: btn.length,
    badge: badge ? badge.textContent : '',
    stacked: pane.querySelectorAll(':scope > .revAlert, :scope > .doing').length,
    headBot: head.bottom, chatTop: chat.top,
    btnRight: btn.length ? btn[0].getBoundingClientRect().right : 0,
    paneRight: pane.getBoundingClientRect().right, paneLeft: pane.getBoundingClientRect().left,
    badgeTop: badge ? badge.getBoundingClientRect().top - pane.getBoundingClientRect().top : 0,
    badgeRight: badge ? badge.getBoundingClientRect().right : 0,
    items: pop ? Array.from(pop.querySelectorAll('.noticeItem')).map(x => x.innerText.replace(/\s+/g, ' ').trim()) : [],
    popLeft: pr.left, popRight: pr.right, viewW: innerWidth, popFixed: !!pop && getComputedStyle(pop).position === 'fixed'
  }
})())`

func TestSessionNoticesInBrowser(t *testing.T) {
	e := doneJobEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	// a conversation long enough to need the room
	var conv strings.Builder
	for i := 0; i < 30; i++ {
		ts := fmt.Sprintf("2026-11-04T03:%02d:00Z", i)
		if i%2 == 0 {
			conv.WriteString(`{"type":"user","cwd":"/root","timestamp":"` + ts + `","message":{"role":"user","content":"Question ` + fmt.Sprint(i) + `: how is the edge node doing?"}}` + "\n")
		} else {
			conv.WriteString(`{"type":"assistant","timestamp":"` + ts + `","message":{"role":"assistant","content":[{"type":"text","text":"Answer ` + fmt.Sprint(i) + `: the edge node on example-aiagent-host is up and sending events."}]}}` + "\n")
		}
	}
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", doneJob+".jsonl"), conv.String())
	for i := 1; i <= 4; i++ {
		if _, err := FileReview(e.home, fmt.Sprintf("Review number %d", i), "", doneJob, "claudeCode", "/root", nil, []byte("<p>ok</p>"), time.Now().Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()

	p := startChrome(t)
	shots := os.Getenv("NOTICES_SHOTS")

	for _, size := range []struct {
		name string
		w, h int
	}{{"desktop-1920", 1920, 1080}, {"mobile-390", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": size.w, "height": size.h, "deviceScaleFactor": 1, "mobile": size.w < 700})
			p.signIn(t, base, admin)
			p.waitFor(t, "the four reviews", "(st.reviews || []).filter(r => r.status === 'open').length === 4")
			p.waitFor(t, "the done job in the snapshot", "st.snap.sessions.some(x => x.sessionId === '"+doneJob+"')")
			// No more fetches: the event below is the agent's live line, which
			// this fake service never produces, so it is put on the session here.
			p.eval(t, `(() => {
  stopEvents(); window.poll = () => {}
  const s = st.snap.sessions.find(x => x.sessionId === '`+doneJob+`')
  s.live = true; s.status = 'running'; s.activityType = 'coding'
  s.doing = { detail: 'node on example-aiagent-host now has 2 edge AIs that send their own events', at: new Date(Date.now() - 120000).toISOString() }
  st.tab = 'chat'; select('session', '`+doneJob+`'); st.inspKey = ''; renderInspector()
  return true
})()`, nil)
			pane := "(document.querySelector('.insp.inSheet') || document.getElementById('insp'))"
			p.waitFor(t, "the session pane", pane+".querySelector('.chatFrame')")
			time.Sleep(300 * time.Millisecond)
			shot(t, p, shots, size.name+"-closed.png")

			var got noticesLayout
			read := func() {
				var raw string
				p.eval(t, readNoticesJS, &raw)
				if err := json.Unmarshal([]byte(raw), &got); err != nil {
					t.Fatal(err)
				}
			}
			read()
			if got.Buttons != 1 || got.Badge != "5" {
				t.Fatalf("want one notices control with badge 5, got %d control(s), badge %q", got.Buttons, got.Badge)
			}
			if got.Stacked != 0 {
				t.Fatalf("%d review/event rows are still stacked above the conversation", got.Stacked)
			}
			if gap := got.ChatTop - got.HeadBot; gap > 40 {
				t.Fatalf("the conversation starts %.0fpx below the pane header; the notices still push it down", gap)
			}
			if got.BadgeTop < 0 || got.BadgeRt > got.PaneRight {
				t.Fatalf("the badge is cut off by the pane: top %.0f, right %.0f of %.0f", got.BadgeTop, got.BadgeRt, got.PaneRight)
			}
			if got.PaneRight-got.BtnRight > 80 {
				t.Fatalf("the control is not at the right of the header: %.0fpx from the pane edge", got.PaneRight-got.BtnRight)
			}

			// open: five items, the event among them, inside the screen
			p.eval(t, pane+".querySelector('.noticesBtn').click(), true", nil)
			p.waitFor(t, "the notices list", pane+".querySelector('.noticesPop:not([hidden])')")
			shot(t, p, shots, size.name+"-open.png")
			read()
			if len(got.Items) != 5 {
				t.Fatalf("the list shows %d items, want 5: %q", len(got.Items), got.Items)
			}
			// a phone's list is a sheet over the screen; elsewhere it hangs in
			// the pane, which clips whatever leaves it
			left, right := got.PaneLeft, got.PaneRight
			if got.PopFixed {
				left, right = 0, got.ViewW
			}
			if size.w < 700 != got.PopFixed {
				t.Fatalf("the list at %dpx wide: fixed sheet = %v", size.w, got.PopFixed)
			}
			if got.PopLeft < left || got.PopRight > right+1 {
				t.Fatalf("the list leaves the pane (it would be cut off): %.0f..%.0f, pane %.0f..%.0f", got.PopLeft, got.PopRight, got.PaneLeft, got.PaneRight)
			}
			var focused bool
			p.eval(t, pane+".querySelector('.noticesPop').contains(document.activeElement)", &focused)
			if !focused {
				t.Fatal("opening the list does not move focus into it")
			}

			// Esc closes and gives focus back to the control
			p.eval(t, "document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })), true", nil)
			p.waitFor(t, "Esc to close the list", "!"+pane+".querySelector('.noticesPop:not([hidden])') && document.activeElement.classList.contains('noticesBtn')")

			// an outside click closes it
			p.eval(t, pane+".querySelector('.noticesBtn').click(), true", nil)
			p.waitFor(t, "the list again", pane+".querySelector('.noticesPop:not([hidden])')")
			p.eval(t, pane+".querySelector('.chatFrame').dispatchEvent(new MouseEvent('pointerdown', { bubbles: true })), true", nil)
			p.waitFor(t, "an outside click to close the list", "!"+pane+".querySelector('.noticesPop:not([hidden])')")

			// a review item opens that review
			p.eval(t, pane+".querySelector('.noticesBtn').click(), true", nil)
			p.waitFor(t, "the list again", pane+".querySelector('.noticesPop:not([hidden])')")
			p.eval(t, "Array.from("+pane+".querySelectorAll('.noticeItem')).find(b => b.textContent.indexOf('Review number 3') >= 0).click(), true", nil)
			p.waitFor(t, "review 3 to open", "document.getElementById('reviewTitle').textContent.indexOf('Review number 3') >= 0")
			p.eval(t, "document.querySelectorAll('dialog[open]').forEach(d => d.close()), true", nil)

			// the event was seen: only the reviews are counted now
			p.eval(t, "st.inspKey = '', renderInspector(), true", nil)
			read()
			if got.Badge != "4" {
				t.Fatalf("after the list was opened the badge is %q, want 4 (the seen event no longer counts)", got.Badge)
			}
		})
	}

	// nothing to show: no control, no badge, no space
	p.eval(t, `(() => {
  st.reviews = []
  const s = st.snap.sessions.find(x => x.sessionId === '`+doneJob+`')
  s.doing = null
  st.inspKey = ''; renderInspector()
  return document.querySelectorAll('.noticesBtn, .noticesBadge').length
})()`, nil)
	var n int
	p.eval(t, "document.querySelectorAll('.noticesBtn, .noticesBadge, .notices').length", &n)
	if n != 0 {
		t.Fatalf("with nothing to show the pane still has %d notices element(s)", n)
	}
}

func shot(t *testing.T, p *cdpPage, dir, name string) {
	t.Helper()
	if dir == "" {
		return
	}
	r := p.call(t, "Page.captureScreenshot", map[string]any{"format": "png"})
	var v struct{ Data string }
	if err := json.Unmarshal(r, &v); err != nil {
		t.Fatal(err)
	}
	b, err := base64.StdEncoding.DecodeString(v.Data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
		t.Fatal(err)
	}
}
