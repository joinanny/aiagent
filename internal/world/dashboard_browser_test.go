//go:build browser

// The Dashboard in a real browser (it replaced the Evening Brief and its b04
// test): the embedded web UI is served on 127.0.0.1, the ledgers and a review
// are seeded on disk, a command is sent from the page itself, and a headless
// Chrome reads what the page shows. Nothing leaves the machine.
//
//	go test -tags browser -run TestDashboardInBrowser ./internal/world/ -count=1
//
// AIAGENT_SHOTS=<dir> also saves the page at 390 and 1440 px wide.
package world

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

type dashView struct {
	Tiles    []string   `json:"tiles"`
	Channels []string   `json:"channels"`
	Reviews  []string   `json:"reviews"`
	Rows     [][]string `json:"rows"`
	Heads    []string   `json:"heads"`
	Text     string     `json:"text"`
	Cols     int        `json:"cols"`
	Range    string     `json:"range"`
}

const readDashJS = `JSON.stringify((() => {
  const box = document.getElementById('dash')
  const all = s => Array.from(box.querySelectorAll(s))
  const secs = all('section.dashSec')
  const sec = i => secs[i] ? Array.from(secs[i].querySelectorAll('.dashRow')).map(r => r.innerText.replace(/\s+/g, ' ').trim()) : []
  return {
    tiles: all('.dashTile').map(t => t.innerText.replace(/\s+/g, ' ').trim()),
    channels: sec(1),
    reviews: sec(2),
    rows: all('.dashTable tbody tr').map(tr => Array.from(tr.cells).map(c => c.innerText.replace(/\s+/g, ' ').trim())),
    heads: secs.map(s => s.querySelector('h3').textContent),
    text: box.innerText,
    cols: all('.dashCol').length,
    range: (box.querySelector('.dashRange button.on') || {}).textContent || ''
  }
})())`

func (p *cdpPage) readDash(t *testing.T) dashView {
	t.Helper()
	var raw string
	p.eval(t, readDashJS, &raw)
	var v dashView
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// shot saves the page at a width when AIAGENT_SHOTS names a directory.
func (p *cdpPage) shot(t *testing.T, name string, width int) {
	t.Helper()
	dir := os.Getenv("AIAGENT_SHOTS")
	if dir == "" {
		return
	}
	// the board scrolls inside the page: make the window tall enough for all
	// of it, measured at this width
	var m struct {
		H float64 `json:"h"`
	}
	height := 900.0
	for i := 0; i < 3; i++ {
		p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": int(height), "deviceScaleFactor": 2, "mobile": width < 600})
		time.Sleep(400 * time.Millisecond)
		p.eval(t, `(() => { const d = document.getElementById('dash'); return { h: d.getBoundingClientRect().top + d.scrollHeight + (window.innerHeight - d.getBoundingClientRect().bottom) + 8 } })()`, &m)
		if m.H <= height {
			break
		}
		height = m.H
	}
	m.H = height
	r := p.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true,
		"clip": map[string]any{"x": 0, "y": 0, "width": width, "height": m.H, "scale": 1}})
	var out struct{ Data string }
	_ = json.Unmarshal(r, &out)
	b, _ := base64.StdEncoding.DecodeString(out.Data)
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
		t.Fatal(err)
	}
	p.call(t, "Emulation.clearDeviceMetricsOverride", nil)
}

func TestDashboardInBrowser(t *testing.T) {
	e := outboxEnv(t)
	admin, _ := e.store.Enable("test")
	_, user, err := e.store.AddUser("ทีมหนึ่ง", "alice")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	writeUsageLedger(t, e.store.dir,
		usageRecord{T: at(time.Minute), SID: "lead-1", Prov: "anthropic", Model: "claude-opus-5-5", Name: "lead", In: 9000, Out: 3000},
		usageRecord{T: at(time.Minute), SID: "lead-1/agent-x", Parent: "lead-1", Prov: "anthropic", Name: "lead", In: 1000, Out: 300},
		usageRecord{T: at(26 * time.Hour), SID: "codex-2", Prov: "openai", Name: "codex two", Owner: "alice", Room: "alice", In: 4000, Out: 1000},
	)
	var cmd strings.Builder
	for _, r := range []commandRecord{
		{T: at(time.Hour), SID: "lead-1", Ch: chIOS},
		{T: at(time.Hour), SID: "lead-1", Ch: chAndroid},
		{T: at(30 * time.Hour), SID: "codex-2", Ch: chWeb, Room: "alice"},
	} {
		j, _ := json.Marshal(r)
		cmd.Write(append(j, '\n'))
	}
	writeFile(t, commandLedgerPath(e.store.dir), cmd.String())
	e.now = now
	rv, err := FileReview(e.home, "landing", "", "lead-1", "claudeCode", "", nil, []byte("<p>x</p>"), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.col.DecideReview(t.Context(), rv.ID, "approve", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := FileReview(e.home, "pending", "", "lead-1", "claudeCode", "", nil, []byte("<p>y</p>"), now); err != nil {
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
	p.signIn(t, base, admin)

	// a command sent from the page itself is counted under Web
	var sent struct {
		OK bool   `json:"ok"`
		E  string `json:"e"`
	}
	p.eval(t, `api('/sessions/`+outboxSession+`/message', { method: 'POST', body: { message: 'from the web page' } }).then(() => ({ ok: true }), e => ({ ok: false, e: String(e && e.message) }))`, &sent)
	if !sent.OK {
		t.Fatalf("the page could not send a command: %s", sent.E)
	}
	e.svc.commands().wait()

	p.waitFor(t, "the dashboard button", "!document.getElementById('viewDash').hidden")
	p.eval(t, "document.getElementById('viewDash').click(), true", nil)
	p.waitFor(t, "the dashboard", "document.querySelectorAll('#dash .dashTile').length === 4")
	v := p.readDash(t)

	t.Run("seven days by default", func(t *testing.T) {
		if v.Range != "7 days" || v.Cols != 7 {
			t.Errorf("range %q with %d day columns, want 7 days / 7", v.Range, v.Cols)
		}
	})
	t.Run("tiles", func(t *testing.T) {
		want := []string{"Total tokens 18.3k Input 14.0k · Output 4.3k", "Active sessions 3", "All commands 4", "Reviewed 1"}
		for i, w := range want {
			if i >= len(v.Tiles) || !strings.HasPrefix(v.Tiles[i], w) {
				t.Errorf("tiles = %q, want tile %d to start %q", v.Tiles, i, w)
			}
		}
	})
	t.Run("channels with terminal unknown", func(t *testing.T) {
		got := strings.Join(v.Channels, " | ")
		for _, w := range []string{"Web 2 · 50%", "iOS 1 · 25%", "Android 1 · 25%", "Terminal Unknown"} {
			if !strings.Contains(got, w) {
				t.Errorf("channels = %s, want %q", got, w)
			}
		}
	})
	t.Run("reviews", func(t *testing.T) {
		if len(v.Reviews) != 3 || !strings.HasSuffix(v.Reviews[0], "1 · 50%") || !strings.HasSuffix(v.Reviews[2], "1 · 50%") {
			t.Errorf("reviews = %q, want approved 1, changes 0, waiting 1", v.Reviews)
		}
	})
	t.Run("one row per session, sub-agent folded in", func(t *testing.T) {
		if len(v.Rows) != 3 {
			t.Fatalf("rows = %v, want lead-1, codex-2 and the web-messaged session", v.Rows)
		}
		lead := v.Rows[0]
		if !strings.HasPrefix(lead[0], "lead") || lead[1] != "13.3k" || lead[3] != "1" || lead[4] != "1" || lead[5] != "—" || lead[6] != "1" {
			t.Errorf("lead row = %q, want 13.3k tokens, iOS 1, Android 1, terminal —, reviewed 1", lead)
		}
		if !strings.Contains(lead[0], "1 sub-agents (sub-agent)") {
			t.Errorf("lead row = %q, want its sub-agent counted on it", lead[0])
		}
		for _, r := range v.Rows {
			if strings.Contains(r[0], "agent-x") {
				t.Errorf("a sub-agent has a row of its own: %q", r)
			}
		}
	})
	t.Run("admin sees task records", func(t *testing.T) {
		if !strings.Contains(strings.Join(v.Heads, "|"), "Recorded tasks") {
			t.Errorf("sections = %v, want the task records", v.Heads)
		}
	})
	p.shot(t, "dashboard-1440.png", 1440)
	p.shot(t, "dashboard-390.png", 390)

	t.Run("one day range", func(t *testing.T) {
		p.eval(t, `Array.from(document.querySelectorAll('#dash .dashRange button')).find(b => b.textContent === '1 day').click(), true`, nil)
		p.waitFor(t, "the 1-day range", "document.querySelectorAll('#dash .dashCol').length === 1")
		d := p.readDash(t)
		if len(d.Rows) != 2 {
			t.Errorf("1 day rows = %v, want codex-2 (26 h ago) left out", d.Rows)
		}
	})

	t.Run("a user sees its own sessions and no records", func(t *testing.T) {
		p.signIn(t, base, user)
		p.eval(t, `localStorage.setItem('aiagentView', 'dash'), true`, nil)
		p.call(t, "Page.reload", nil)
		p.waitFor(t, "the user dashboard", "document.readyState === 'complete' && typeof st !== 'undefined' && st.me && st.view === 'dash' && document.querySelectorAll('#dash .dashTile').length === 4")
		d := p.readDash(t)
		if len(d.Rows) != 1 || !strings.HasPrefix(d.Rows[0][0], "codex two") {
			t.Errorf("user rows = %v, want only codex two", d.Rows)
		}
		if strings.Contains(d.Text, "lead") || strings.Contains(strings.Join(d.Heads, "|"), "Recorded tasks") {
			t.Errorf("a user's dashboard shows the admin's sessions or records:\n%s", d.Text)
		}
	})

	t.Run("no token in DOM, no page errors", func(t *testing.T) {
		var dom string
		p.eval(t, `document.documentElement.outerHTML`, &dom)
		if strings.Contains(dom, admin) || strings.Contains(dom, user) {
			t.Error("a token is in the DOM")
		}
		if c := p.consoleText(); strings.Contains(c, "exceptionDetails") || strings.Contains(c, `"type":"error"`) {
			t.Errorf("the page logged errors:\n%s", c)
		}
	})
}
