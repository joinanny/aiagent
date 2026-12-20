//go:build browser

// The API-key card of the Accounts page in a real browser, at a phone and a
// desktop width: no horizontal overflow, the key goes through a password
// field and is never written into the page. APIJOBS_SHOTS=<dir> saves a PNG
// at each size.
//
//	go test -tags browser -run TestAPIJobsCardInBrowser ./internal/world/ -count=1
package world

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestAPIJobsCardInBrowser(t *testing.T) {
	e := newEnv(t)
	root, err := e.store.Enable("test")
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
	p.signIn(t, base, root)
	p.waitFor(t, "the page", "typeof st === 'object' && st.snap")
	p.eval(t, "openAccounts(), true", nil)
	p.waitFor(t, "the card", "document.querySelector('#apiJobsCard input[type=password]') !== null")
	// add keys through the page: provider select, a name, the password field
	const oai = "sk-proj-FAKE-NOT-A-REAL-KEY-000000000000000000000"
	addKey := func(prov, label, key string) {
		e.next() // the server spaces writes; the test steps the clock
		p.eval(t, `(() => { const c = document.getElementById('apiJobsCard'); c.querySelector('.apiAdd select').value = '`+prov+`'
		  c.querySelector('.apiAdd input[type=text]').value = '`+label+`'; c.querySelector('input[type=password]').value = '`+key+`'
		  c.querySelector('button.pri').click(); return true })()`, nil)
	}
	addKey("anthropic", "work", apiTestKey)
	p.waitFor(t, "key saved", "document.querySelector('#apiJobsCard .pill.normal') !== null")
	addKey("openai", "promo Dec", oai)
	p.waitFor(t, "openai saved", "document.querySelectorAll('#apiJobsCard .apiKeyRow').length === 2")
	addKey("openai", "home", "sk-"+strings.Repeat("q7", 25))
	p.waitFor(t, "second openai saved", "document.querySelectorAll('#apiJobsCard .apiKeyRow').length === 3")
	// switch the active OpenAI key: the second row's "Set active" button
	e.next()
	p.eval(t, `(() => { const b = document.querySelector('#apiJobsCard .apiKeyRow button.ghost'); b.click(); return true })()`, nil)
	p.waitFor(t, "switched", "document.querySelector('#apiJobsCard .apiKeyRow button.ghost') === null || document.querySelectorAll('#apiJobsCard .apiKeyRow button.ghost').length === 1")
	// with the first OpenAI key active, "home" is the one offering Set active; after the click it is active
	p.waitFor(t, "home active", "[...document.querySelectorAll('#apiJobsCard .apiKeyRow')].some(r => r.textContent.includes('home') && r.querySelector('.pill.normal'))")
	for _, size := range []struct{ w, h int }{{390, 844}, {1440, 900}} {
		p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": size.w, "height": size.h, "deviceScaleFactor": 1, "mobile": size.w < 700})
		var out struct {
			Over    int    `json:"over"`
			Html    bool   `json:"html"`
			Pill    string `json:"pill"`
			Spend   string `json:"spend"`
			Typed   string `json:"typed"`
			Rows    int    `json:"rows"`
			NoRun   int    `json:"noRun"`
			Login   int    `json:"login"`
			Pwd     bool   `json:"pwd"`
			Scrolls bool   `json:"scrolls"`
		}
		p.eval(t, `(() => {
		  const c = document.getElementById('apiJobsCard'); const r = c.getBoundingClientRect()
		  const over = [...c.querySelectorAll('*')].filter(n => n.getBoundingClientRect().right > r.right + 1).length
		  c.scrollIntoView()
		  return { over, html: document.body.innerHTML.includes('`+apiTestKey[10:40]+`'), pill: c.querySelector('.pill').textContent,
		    spend: c.querySelector('.apiSpend').textContent, typed: c.querySelector('input[type=password]').value, rows: c.querySelectorAll('.apiKeyRow').length,
		    noRun: [...c.querySelectorAll('.pill.reserve')].filter(n => n.textContent.includes('runner')).length,
		    login: [...c.querySelectorAll('.pill.reserve')].filter(n => n.textContent.includes('login')).length,
		    pwd: !!c.querySelector('input[type=password]'), scrolls: document.documentElement.scrollWidth > window.innerWidth + 1 }
		})()`, &out)
		if out.Over != 0 || out.Scrolls {
			t.Errorf("%dpx: %d element(s) stick out of the card, page scrolls sideways: %v", size.w, out.Over, out.Scrolls)
		}
		if out.Html || out.Typed != "" || !out.Pwd {
			t.Errorf("%dpx: the key is in the page or the field was not cleared: %+v", size.w, out)
		}
		if !strings.Contains(out.Pill, apiTestKey[len(apiTestKey)-4:]) || !strings.Contains(out.Spend, "$0.00") {
			t.Errorf("%dpx: pill %q spend %q", size.w, out.Pill, out.Spend)
		}
		if out.Rows != 3 || out.NoRun != 4 || out.Login != 3 {
			t.Errorf("%dpx: rows %d, no-runner marks %d, login marks %d", size.w, out.Rows, out.NoRun, out.Login)
		}
		if dir := os.Getenv("APIJOBS_SHOTS"); dir != "" {
			r := p.call(t, "Page.captureScreenshot", map[string]any{"format": "png"})
			var s struct{ Data string }
			_ = json.Unmarshal(r, &s)
			b, _ := base64.StdEncoding.DecodeString(s.Data)
			_ = os.WriteFile(filepath.Join(dir, "apikey-"+strconv.Itoa(size.w)+".png"), b, 0o644)
		}
	}
	// Remove asks first: Cancel keeps the row, OK removes it
	p.eval(t, `(() => { [...document.querySelectorAll('#apiJobsCard .apiKeyRow')].find(r => r.textContent.includes('promo Dec')).querySelector('button.warn').click(); return true })()`, nil)
	p.waitFor(t, "the confirm", "document.getElementById('confirm').open")
	p.eval(t, `(() => { document.getElementById('confirm').close('cancel'); return true })()`, nil)
	if n := 0; true {
		p.eval(t, `document.querySelectorAll('#apiJobsCard .apiKeyRow').length`, &n)
		if n != 3 {
			t.Fatalf("a cancelled remove removed a key: %d rows", n)
		}
	}
	e.next()
	p.eval(t, `(() => { [...document.querySelectorAll('#apiJobsCard .apiKeyRow')].find(r => r.textContent.includes('promo Dec')).querySelector('button.warn').click(); return true })()`, nil)
	p.waitFor(t, "the confirm again", "document.getElementById('confirm').open")
	p.eval(t, `(() => { document.getElementById('confirmOk').click(); return true })()`, nil)
	p.waitFor(t, "the key removed", "document.querySelectorAll('#apiJobsCard .apiKeyRow').length === 2")
}
