//go:build browser

package world

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// contrastPage is what an agent writes when it paints rows light and forgets
// the text colour: the page sets a dark body with light text, then light zebra
// rows, a light cell, a light code block and a light badge without a colour.
const contrastPage = `<!doctype html><html><head><meta charset="utf-8"><title>t</title><style>
body{background:#0b0b1f;color:#e8ecff}
table{border-collapse:collapse;width:100%}
th,td{border:1px solid #223;padding:6px}
tr:nth-child(odd){background:#f7f9ff}
td.hot{background:#fff}
pre{background:#eef1f8;padding:8px}
.badge{background:#fff3cd;padding:2px 8px;border-radius:8px}
</style></head><body>
<h2>1. Table</h2>
<table><tr><th>Item</th><th>Change</th></tr>
<tr><td>Header logo</td><td>48px to 180px <span class="badge">new</span></td></tr>
<tr><td>Main button</td><td class="hot">Try the beta to App Store</td></tr>
<tr><td>Version</td><td>split server v1.32.25 and iPhone 1.37.4</td></tr>
<tr><td>Trust</td><td>cut a claim, keep known gaps</td></tr></table>
<pre><code>catalog/productCatalog.json</code></pre>
<p>Plain paragraph on the dark body.</p>
<h2>2. Second</h2><p>More <b>bold</b> text and <a href="#x">a link</a>.</p>
</body></html>`

// contrastProbeJS lists every visible text node whose colour has a WCAG
// contrast below 4.5 against the first opaque background above it (semi-
// transparent layers are composited). It is written apart from the frame's
// own script so it checks the result, not the implementation.
const contrastProbeJS = `(() => {
  const parse = s => { const m = s.match(/rgba?\(([^)]+)\)/); if (!m) return null; const p = m[1].split(/[ ,\/]+/).filter(Boolean).map(Number); return { r: p[0], g: p[1], b: p[2], a: p.length > 3 ? p[3] : 1 } }
  const over = (f, b) => ({ r: f.r * f.a + b.r * (1 - f.a), g: f.g * f.a + b.g * (1 - f.a), b: f.b * f.a + b.b * (1 - f.a), a: 1 })
  const lum = c => { const f = v => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4) }; return 0.2126 * f(c.r) + 0.7152 * f(c.g) + 0.0722 * f(c.b) }
  const ratio = (a, b) => { const x = lum(a), y = lum(b); return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05) }
  const bgOf = el => { const layers = []; for (let e = el; e; e = e.parentElement) { const c = parse(getComputedStyle(e).backgroundColor); if (c && c.a > 0) { layers.push(c); if (c.a >= 1) break } } let base = { r: 255, g: 255, b: 255, a: 1 }; for (let i = layers.length - 1; i >= 0; i--) base = over(layers[i], base); return base }
  const bad = []; let n = 0
  const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
  for (let t = w.nextNode(); t; t = w.nextNode()) {
    if (!t.nodeValue.trim()) continue
    const el = t.parentElement
    if (!el || el.closest('script,style,noscript') || !el.getClientRects().length) continue
    const cs = getComputedStyle(el); if (cs.visibility === 'hidden') continue
    const bg = bgOf(el), fg = over(parse(cs.color), bg), r = ratio(fg, bg); n++
    if (r < 4.5) bad.push(el.tagName + ' "' + t.nodeValue.trim().slice(0, 30) + '" ' + cs.color + ' on ' + 'rgb(' + [bg.r, bg.g, bg.b].map(Math.round) + ') = ' + r.toFixed(2))
  }
  return JSON.stringify({ n, bad })
})()`

// TestReviewFrameTextIsReadableInBrowser: whatever backgrounds a review page
// paints, every text node reads at 4.5:1 or better (WCAG AA) once the frame
// has run. Owner, 2026-12-14: light zebra rows under the page's light body
// text were white on white.
func TestReviewFrameTextIsReadableInBrowser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", reviewViewCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(withReviewFrame([]byte(contrastPage)))
	}))
	defer srv.Close()

	p := startChrome(t)
	shots := os.Getenv("CONTRAST_SHOTS")
	tag := os.Getenv("CONTRAST_TAG")
	for _, size := range []struct {
		name string
		w, h int
	}{{"w360", 360, 740}, {"w768", 768, 1024}, {"w1280", 1280, 800}} {
		t.Run(size.name, func(t *testing.T) {
			p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": size.w, "height": size.h, "deviceScaleFactor": 1, "mobile": size.w < 700})
			p.call(t, "Page.navigate", map[string]any{"url": srv.URL + "/"})
			p.waitFor(t, "the page and its verdict bars", "document.readyState === 'complete' && document.querySelector('button.aiagent-verdict')")
			time.Sleep(500 * time.Millisecond) // the frame's observer is rate-limited
			var raw string
			p.eval(t, contrastProbeJS, &raw)
			var got struct {
				N   int      `json:"n"`
				Bad []string `json:"bad"`
			}
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			if got.N < 10 {
				t.Fatalf("only %d text nodes probed; the page did not render", got.N)
			}
			if shots != "" {
				r := p.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true})
				var s struct{ Data string }
				_ = json.Unmarshal(r, &s)
				b, _ := base64.StdEncoding.DecodeString(s.Data)
				_ = os.WriteFile(filepath.Join(shots, fmt.Sprintf("%s-%s.png", tag, size.name)), b, 0o644)
			}
			// text that already read is left alone: no inline colour, and the
			// page keeps its own layout
			var plain string
			p.eval(t, `document.querySelector('p').getAttribute('style') || ''`, &plain)
			if plain != "" {
				t.Errorf("a paragraph that already passed was restyled: %q", plain)
			}
			for _, b := range got.Bad {
				t.Errorf("unreadable text: %s", b)
			}
		})
	}
}

// TestReviewFrameNoteBoxInBrowser: choosing "needs changes" opens a note box
// with a visible resize hint and an "n/4000" counter inside the frame, the
// counter follows typing, nothing overflows at phone width, and the text on
// the new line still reads at 4.5:1. Owner, 2026-12-15.
func TestReviewFrameNoteBoxInBrowser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", reviewViewCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(withReviewFrame([]byte(contrastPage)))
	}))
	defer srv.Close()
	p := startChrome(t)
	shots := os.Getenv("CONTRAST_SHOTS")
	for _, size := range []struct {
		name string
		w, h int
	}{{"w360", 360, 740}, {"w1280", 1280, 800}} {
		t.Run(size.name, func(t *testing.T) {
			p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": size.w, "height": size.h, "deviceScaleFactor": 1, "mobile": size.w < 700})
			p.call(t, "Page.navigate", map[string]any{"url": srv.URL + "/"})
			p.waitFor(t, "the verdict bars", "document.readyState === 'complete' && document.querySelectorAll('button.aiagent-verdict').length >= 2")
			p.eval(t, `(() => { document.querySelectorAll('button.aiagent-verdict')[1].click(); const a = document.querySelector('textarea'); a.value = 'กขค😀'; a.dispatchEvent(new Event('input', {bubbles:true})); return 1 })()`, new(int))
			time.Sleep(500 * time.Millisecond)
			var raw string
			p.eval(t, `(() => { const c = document.querySelector('[data-note-count]'), g = document.querySelector('[data-note-grip]'), a = document.querySelector('textarea');
			  const r = e => { const b = e.getBoundingClientRect(); return { x: b.x, y: b.y, w: b.width, h: b.height, vw: innerWidth } };
			  return JSON.stringify({ count: c.textContent, grip: g.textContent, resize: getComputedStyle(a).resize, max: a.maxLength,
			    c: r(c), g: r(g), a: r(a), over: document.documentElement.scrollWidth > innerWidth + 1 }) })()`, &raw)
			var got struct {
				Count   string                           `json:"count"`
				Grip    string                           `json:"grip"`
				Resize  string                           `json:"resize"`
				Max     int                              `json:"max"`
				C, G, A struct{ X, Y, W, H, Vw float64 } `json:"c,g,a"`
				Over    bool                             `json:"over"`
			}
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatalf("%v: %s", err, raw)
			}
			if got.Count != "4/4000" || got.Max != 4000 || got.Resize != "vertical" {
				t.Fatalf("counter %q maxlength %d resize %q, want 4/4000, 4000, vertical", got.Count, got.Max, got.Resize)
			}
			if got.Over {
				t.Errorf("the page scrolls sideways at %d px", size.w)
			}
			var bad string
			p.eval(t, contrastProbeJS, &bad)
			var pr struct{ Bad []string }
			_ = json.Unmarshal([]byte(bad), &pr)
			for _, b := range pr.Bad {
				t.Errorf("unreadable text: %s", b)
			}
			if shots != "" {
				r := p.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true})
				var s struct{ Data string }
				_ = json.Unmarshal(r, &s)
				b, _ := base64.StdEncoding.DecodeString(s.Data)
				_ = os.WriteFile(filepath.Join(shots, fmt.Sprintf("notebox-%s.png", size.name)), b, 0o644)
			}
		})
	}
}
