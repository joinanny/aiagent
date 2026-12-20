//go:build browser

// The sub-agent cap select in the policy box, in a real browser at a phone
// and a desktop width: it posts with the tiers, shows its custom field only
// when chosen, and the page does not overflow sideways. SUBAGENT_CAP_SHOTS=<dir>
// saves a PNG at each size.
//
//	go test -tags browser -run TestSubagentCapSelectInBrowser ./internal/world/ -count=1
package world

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestSubagentCapSelectInBrowser(t *testing.T) {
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
	p := startChrome(t)
	p.signIn(t, "http://"+ln.Addr().String(), root)
	p.waitFor(t, "the tiers box", "document.querySelector('.policy select[data-cap]') !== null")

	shot := func(name string, w int) {
		dir := os.Getenv("SUBAGENT_CAP_SHOTS")
		p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": 900, "deviceScaleFactor": 1, "mobile": w < 600})
		// on a phone the panel is a sheet; on a desktop it is the side panel
		p.eval(t, "(() => { const d = $('panelPop'); if (window.innerWidth < 600) { if (!d.open) openPanelSheet() } else if (d.open) { d.close(); closePanelSheet() } return true })()", nil)
		time.Sleep(400 * time.Millisecond)
		var over bool
		p.eval(t, "document.documentElement.scrollWidth > window.innerWidth + 1", &over)
		if over {
			t.Errorf("width %d: the page scrolls sideways", w)
		}
		p.eval(t, "document.querySelector('.policy select[data-cap]').scrollIntoView({block:'center'}), true", nil)
		var sel bool
		p.eval(t, "(() => { const r = document.querySelector('.policy select[data-cap]').getBoundingClientRect(); return r.left >= 0 && r.right <= window.innerWidth })()", &sel)
		var vis bool
		p.eval(t, "document.querySelector('.policy select[data-cap]').offsetParent !== null", &vis)
		if !vis || !sel {
			t.Errorf("width %d: the cap select is hidden or cut off (visible %v, inside %v)", w, vis, sel)
		}
		if dir == "" {
			return
		}
		r := p.call(t, "Page.captureScreenshot", map[string]any{"format": "png"})
		var out struct{ Data string }
		_ = json.Unmarshal(r, &out)
		b, _ := base64.StdEncoding.DecodeString(out.Data)
		if err := os.WriteFile(filepath.Join(dir, name+"-"+strconv.Itoa(w)+".png"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shot("off", 390)
	shot("off", 1440)

	// custom: its field appears, and the cap is saved with the tiers
	p.eval(t, `(() => { const s = document.querySelector('.policy select[data-cap]'); s.value = '*'; s.onchange(); return true })()`, nil)
	var shown bool
	p.eval(t, "document.querySelector('.policy input[data-cap=custom]').style.display !== 'none'", &shown)
	if !shown {
		t.Fatal("the custom field stays hidden")
	}
	p.eval(t, `(() => { document.querySelector('.policy input[data-cap=custom]').value = 'claude-sonnet-5-5'; return true })()`, nil)
	shot("custom", 390)
	shot("custom", 1440)
	e.next()
	p.eval(t, `(() => { const b = Array.from(document.querySelectorAll('.policy button.pri')); b[1].click(); return true })()`, nil)
	for i := 0; i < 50 && e.svc.LoadPolicy().Tiers.ClaudeSubagentCap == ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if got := e.svc.LoadPolicy().Tiers.ClaudeSubagentCap; got != "claude-sonnet-5-5" {
		t.Fatalf("saved cap = %q (console: %s)", got, p.consoleText())
	}
	// Sonnet from the list, then back to off
	e.next()
	p.eval(t, `(() => { const s = document.querySelector('.policy select[data-cap]'); s.value = 'sonnet'; s.onchange(); Array.from(document.querySelectorAll('.policy button.pri'))[1].click(); return true })()`, nil)
	for i := 0; i < 50 && e.svc.LoadPolicy().Tiers.ClaudeSubagentCap != "sonnet"; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if got := e.svc.LoadPolicy().Tiers.ClaudeSubagentCap; got != "sonnet" {
		t.Fatalf("saved cap = %q", got)
	}
	shot("sonnet", 390)
	shot("sonnet", 1440)
}
