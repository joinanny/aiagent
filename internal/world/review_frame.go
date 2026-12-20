package world

import (
	"bytes"
	"encoding/base64"
	"io/fs"
	"regexp"
	"sync"
)

// reviewFrameScript adds a verdict bar to every section of a review page (the
// elements marked data-item, else each h2) and reports the verdicts to the
// window that framed it (in the phone app the page is the top window, so the
// report lands on itself). It also gives every page an enlarge that works
// where the Fullscreen API does not, and says when the page covers its view.
// The frame is sandboxed without same-origin, so the parent can only hear it
// through postMessage. The parent keeps the verdicts as a draft and sends
// them back (aiagentReviewRestore) when the page is opened again, so closing
// the dialog loses nothing.
const reviewFrameScript = `(function () {
  var marked = Array.prototype.slice.call(document.querySelectorAll('[data-item]'));
  var nodes = marked.length ? marked : Array.prototype.slice.call(document.querySelectorAll('h2'));
  var state = nodes.map(function (el, i) {
    var label = marked.length ? (el.getAttribute('data-item') || '') : '';
    var heading = el.tagName === 'H2' ? el : el.querySelector('h2, h3');
    var title = (label || (heading ? heading.textContent : '') || ('ข้อ ' + (i + 1))).replace(/\s+/g, ' ').trim();
    return { el: el, title: title, verdict: '', note: '' };
  });
  // focus: the section a verdict was just pressed in, so the parent can show
  // its card as the current item (a restore or a re-ask reports none)
  function report(focus) {
    var m = { aiagentReview: true, items: state.map(function (s) {
      return { title: s.title, verdict: s.verdict, note: s.verdict === 'revise' ? s.note : '' };
    }) };
    if (typeof focus === 'number') m.focus = focus;
    window.parent.postMessage(m, '*');
  }
  function button(label, cls) {
    var b = document.createElement('button');
    b.type = 'button';
    b.textContent = label;
    b.className = 'aiagent-verdict ' + cls;
    return b;
  }
  // The words of the bar: Thai until the parent, which knows the page
  // language, sends its own (aiagentReviewLabels). Only strings are taken.
  var NOTE_MAX = 4000;
  var words = { ok: 'ผ่าน', fix: 'ต้องแก้ไข', placeholder: 'ต้องแก้อะไร (บังคับเมื่อเลือกต้องแก้ไข)', here: '\ud83d\udccd ตรงนี้', grip: 'ลากมุมขวาล่างของช่องเพื่อขยาย' };
  function setWords(l) {
    ['ok', 'fix', 'placeholder'].forEach(function (k) { if (typeof l[k] === 'string' && l[k]) words[k] = l[k].slice(0, 80); });
    if (typeof l.here === 'string' && l.here) words.here = '\ud83d\udccd ' + l.here.slice(0, 40);
    if (typeof l.grip === 'string' && l.grip) { words.grip = l.grip.slice(0, 60); state.forEach(function (s) { if (s.gripEl) s.gripEl.textContent = '\u21f2 ' + words.grip; }); }
    state.forEach(function (s) { s.ok.textContent = words.ok; s.fix.textContent = words.fix; s.area.placeholder = words.placeholder; });
  }
  state.forEach(function (s, idx) {
    var bar = document.createElement('div');
    bar.setAttribute('style', 'margin:12px 0;padding:10px 12px;border-radius:12px;background:#FFF4DC;color:#513622;font:15px/1.4 system-ui,sans-serif;display:flex;flex-wrap:wrap;gap:10px;align-items:center');
    var ok = button(words.ok, 'ok');
    var fix = button(words.fix, 'fix');
    var area = document.createElement('textarea');
    area.rows = 2;
    area.maxLength = NOTE_MAX;
    area.placeholder = words.placeholder;
    area.setAttribute('style', 'display:none;flex:1 1 100%;min-height:52px;resize:vertical;border-radius:10px;border:1px solid #E2C9A0;padding:8px;font:inherit;color:inherit;background:#fff');
    // under the box: a visible hint that it can be resized, and "n/4000"
    // (characters, the same limit the server applies; an emoji counts as one)
    var foot = document.createElement('div');
    foot.setAttribute('style', 'display:none;flex:1 1 100%;justify-content:space-between;align-items:center;gap:10px;font:600 13px/1.3 system-ui,sans-serif;color:#513622');
    var grip = document.createElement('span');
    grip.setAttribute('data-note-grip', '1');
    grip.setAttribute('style', 'padding:2px 10px;border-radius:999px;background:#513622;color:#FFF4DC');
    grip.textContent = '\u21f2 ' + words.grip;
    var count = document.createElement('span');
    count.setAttribute('data-note-count', '1');
    count.setAttribute('style', 'margin-left:auto;font-variant-numeric:tabular-nums');
    count.textContent = '0/' + NOTE_MAX;
    foot.appendChild(grip);
    foot.appendChild(count);
    function recount() {
      var n = Array.from(area.value || '').length;
      count.textContent = n + '/' + NOTE_MAX;
      var near = n >= NOTE_MAX * 0.9;
      count.setAttribute('data-near', near ? '1' : '0');
      count.style.color = near ? '#A12A00' : '#513622';
    }
    s.recount = recount;
    s.gripEl = grip;
    // an unchosen button has no inline outline at all: WebKit reads 'none'
    // back as "medium", and pages that look at the outline saw it chosen.
    // aria-pressed and data-verdict say the same in every browser.
    function paint() {
      ok.style.outline = s.verdict === 'approve' ? '2px solid #04281A' : '';
      fix.style.outline = s.verdict === 'revise' ? '2px solid #3A2400' : '';
      ok.style.outlineOffset = fix.style.outlineOffset = '2px';
      ok.setAttribute('aria-pressed', String(s.verdict === 'approve'));
      fix.setAttribute('aria-pressed', String(s.verdict === 'revise'));
      bar.setAttribute('data-verdict', s.verdict);
      area.style.display = s.verdict === 'revise' ? 'block' : 'none';
      foot.style.display = s.verdict === 'revise' ? 'flex' : 'none';
    }
    paint();
    s.paint = paint;
    s.area = area;
    s.ok = ok;
    s.fix = fix;
    ok.addEventListener('click', function () { s.verdict = s.verdict === 'approve' ? '' : 'approve'; paint(); report(idx); });
    fix.addEventListener('click', function () { s.verdict = s.verdict === 'revise' ? '' : 'revise'; paint(); report(idx); if (s.verdict === 'revise') area.focus(); });
    area.addEventListener('input', function () { s.note = area.value; recount(); report(); });
    bar.appendChild(ok);
    bar.appendChild(fix);
    bar.appendChild(area);
    bar.appendChild(foot);
    s.bar = bar;
    if (marked.length) s.el.insertBefore(bar, s.el.firstChild);
    else s.el.parentNode.insertBefore(bar, s.el.nextSibling);
  });
  // one restore per load: a draft that matches nothing reports the page
  // unjudged again, and the parent would answer that with the draft again
  var restored = false;
  // Jump: the parent's list asks for the Nth section. Only the parent window
  // may ask, and only with a whole number that names a section. The section
  // (its heading and its verdict bar) is scrolled to the middle of the view,
  // or its top when it is taller, and marked for 1.2 s: an outline and a
  // small "here" note, so it is not colour alone.
  var unmark = null;
  function mark(s) {
    if (unmark) unmark();
    var targets = marked.length ? [s.el] : [s.el, s.bar];
    var undo = targets.map(function (el) { return [el, el.style.outline, el.style.outlineOffset]; });
    targets.forEach(function (el) { el.style.outline = '3px solid #2563EB'; el.style.outlineOffset = '3px'; });
    var note = document.createElement('span');
    note.textContent = words.here;
    note.setAttribute('style', 'margin-left:auto;padding:2px 10px;border-radius:999px;background:#2563EB;color:#fff;font:600 14px/1.4 system-ui,sans-serif');
    s.bar.appendChild(note);
    var done = false;
    unmark = function () {
      if (done) return;
      done = true;
      undo.forEach(function (u) { u[0].style.outline = u[1]; u[0].style.outlineOffset = u[2]; });
      if (note.remove) note.remove();
      unmark = null;
    };
    setTimeout(unmark, 1200);
  }
  function jump(i) {
    var s = state[i];
    var reduce = !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
    var a = s.el.getBoundingClientRect ? s.el.getBoundingClientRect() : null;
    var b = s.bar.getBoundingClientRect ? s.bar.getBoundingClientRect() : null;
    if (a && b && window.scrollTo) {
      var top = Math.min(a.top, b.top), height = Math.max(a.bottom, b.bottom) - top;
      var y = top + (window.pageYOffset || 0) - Math.max(16, ((window.innerHeight || 0) - height) / 2);
      window.scrollTo({ top: Math.max(0, y), behavior: reduce ? 'auto' : 'smooth' });
    } else if (s.el.scrollIntoView) {
      s.el.scrollIntoView({ block: 'center', behavior: reduce ? 'auto' : 'smooth' });
    }
    mark(s);
  }
  window.addEventListener('message', function (e) {
    if (e.source === window.parent && e.data && typeof e.data.aiagentReviewJump === 'number') {
      var n = e.data.aiagentReviewJump;
      if (Number.isInteger(n) && n >= 0 && n < state.length) jump(n);
      return;
    }
    if (e.source === window.parent && e.data && e.data.aiagentReviewLabels && typeof e.data.aiagentReviewLabels === 'object') { setWords(e.data.aiagentReviewLabels); return; }
    // the app hooks in after the first report went out: it asks again
    if (e.data && e.data.aiagentReviewAsk === true) { report(); return; }
    if (restored || e.source !== window.parent || !e.data || e.data.aiagentReviewRestore !== true || !Array.isArray(e.data.items)) return;
    restored = true;
    var saved = e.data.items;
    state.forEach(function (s, i) {
      var d = null;
      for (var j = 0; j < saved.length; j++) if (saved[j] && saved[j].title === s.title) { d = saved[j]; break; }
      if (!d && saved.length === state.length) d = saved[i];
      if (!d) return;
      s.verdict = d.verdict === 'approve' || d.verdict === 'revise' ? d.verdict : '';
      s.note = typeof d.note === 'string' ? d.note : '';
      s.area.value = s.note;
      s.recount();
      s.paint();
    });
    report();
  });
  report();

  // Enlarge. An iPhone has no Fullscreen API for anything but a video, and a
  // framed page may be refused it: there requestFullscreen covers the view
  // with the element instead, until exitFullscreen or Esc.
  var full = null;
  function cover(el) {
    if (full) uncover();
    full = { el: el, style: el.getAttribute('style') };
    el.style.cssText += ';position:fixed!important;inset:0!important;width:100%!important;height:100%!important;max-width:none!important;max-height:none!important;margin:0!important;z-index:2147483646!important;background:#000;object-fit:contain;overflow:auto';
    document.dispatchEvent(new Event('fullscreenchange'));
    wide();
  }
  function uncover() {
    if (!full) return;
    if (full.style === null) full.el.removeAttribute('style'); else full.el.setAttribute('style', full.style);
    full = null;
    document.dispatchEvent(new Event('fullscreenchange'));
    wide();
  }
  var EP = window.Element && window.Element.prototype;
  if (EP) {
    var realFull = EP.requestFullscreen || EP.webkitRequestFullscreen;
    var able = document.fullscreenEnabled || document.webkitFullscreenEnabled;
    EP.requestFullscreen = EP.webkitRequestFullscreen = function () {
      var el = this;
      if (!realFull || !able) { cover(el); return Promise.resolve(); }
      try {
        var p = realFull.apply(el, arguments);
        return p && p.catch ? p.catch(function () { cover(el); }) : p;
      } catch (err) { cover(el); return Promise.resolve(); }
    };
    var realExit = document.exitFullscreen || document.webkitExitFullscreen;
    document.exitFullscreen = document.webkitExitFullscreen = function () {
      if (full) { uncover(); return Promise.resolve(); }
      return realExit ? realExit.call(document) : Promise.resolve();
    };
    var fe = Object.getOwnPropertyDescriptor(Document.prototype, 'fullscreenElement');
    Object.defineProperty(document, 'fullscreenElement', { configurable: true, get: function () {
      return full ? full.el : fe && fe.get ? fe.get.call(document) : null;
    } });
    document.addEventListener('keydown', function (e) { if (e.key === 'Escape') uncover(); });
  }
  // A page covering its whole view (its own enlarge overlay, or the cover
  // above) asks for room: the web lets the frame fill the window, the app
  // hides its own bar. Looked at after each click and key.
  var wideNow = false;
  function wide() {
    var on = !!full;
    if (!on && document.elementFromPoint) {
      for (var el = document.elementFromPoint(innerWidth / 2, innerHeight / 2); el && el !== document.body; el = el.parentElement) {
        var r = el.getBoundingClientRect();
        if (getComputedStyle(el).position === 'fixed' && r.width >= innerWidth * 0.9 && r.height >= innerHeight * 0.9) { on = true; break; }
      }
    }
    if (on === wideNow) return;
    wideNow = on;
    window.parent.postMessage({ aiagentReviewFull: on }, '*');
  }
  if (document.elementFromPoint) ['click', 'keyup'].forEach(function (k) {
    window.addEventListener(k, function () { setTimeout(wide, 60); }, true);
  });
})();`

// darkQueryRE finds a page's dark-mode media queries.
var darkQueryRE = regexp.MustCompile(`(?i)prefers-color-scheme\s*:\s*dark`)

// lightOnly keeps a review page in its light design wherever it is shown. A
// browser in dark mode (the web page's own color-scheme: dark, an iPhone in
// dark mode in the app's web view) tells a framed page it is dark, and agents'
// pages often carry half-done dark rules: code chips came out white on white.
// The dark queries are made unknown, so they never match, and the page says
// it is light.
func lightOnly(page []byte) []byte {
	page = darkQueryRE.ReplaceAll(page, []byte("aiagent-light-only"))
	meta := append([]byte(`<meta name="color-scheme" content="light"><style>:root{color-scheme:light}</style>`), maliStyle()...)
	lower := bytes.ToLower(page)
	if i := bytes.Index(lower, []byte("<head>")); i >= 0 {
		i += len("<head>")
		return append(append(append([]byte{}, page[:i]...), meta...), page[i:]...)
	}
	return append(meta, page...)
}

const (
	maliThai  = "U+02D7,U+0303,U+0331,U+0E01-0E5B,U+200C-200D,U+25CC"
	maliLatin = "U+0000-00FF,U+0131,U+0152-0153,U+02BB-02BC,U+02C6,U+02DA,U+02DC,U+0304,U+0308,U+0329,U+2000-206F,U+20AC,U+2122,U+2191,U+2193,U+2212,U+2215,U+FEFF,U+FFFD"
)

const maliStack = "'Mali','IBM Plex Sans Thai','Noto Sans Thai',system-ui,sans-serif"

// verdictCSS styles the pass / needs-fix buttons: soft before they are
// chosen, solid (and a mark, not colour alone) once chosen.
const verdictCSS = `button.aiagent-verdict{font:600 15px/1.2 ` + maliStack + `;min-height:44px;min-width:120px;padding:0 20px;border-radius:999px;cursor:pointer}` +
	`button.aiagent-verdict.ok{background:#E3F6EA;color:#14532D;border:1px solid #86D3A3}` +
	`button.aiagent-verdict.fix{background:#FFEBD1;color:#7A3E00;border:1px solid #F2B36B}` +
	`button.aiagent-verdict.ok:hover{background:#CFEFDB}button.aiagent-verdict.fix:hover{background:#FFDFB5}` +
	`button.aiagent-verdict:focus-visible{outline:3px solid #2563EB;outline-offset:2px}` +
	`button.aiagent-verdict.ok[aria-pressed=true]{background:#15803D;border-color:#15803D;color:#fff}` +
	`button.aiagent-verdict.fix[aria-pressed=true]{background:#B45309;border-color:#B45309;color:#fff}` +
	`button.aiagent-verdict.ok[aria-pressed=true]::before{content:'\2713\00a0'}` +
	`button.aiagent-verdict.fix[aria-pressed=true]::before{content:'\270E\00a0'}`

// reviewContrastScript keeps text readable on any background a page paints.
// A page that sets light text on a dark body and then light rows, cells, code
// or badges without a text colour draws light on light. After load and after
// DOM changes (rate-limited) it finds each element with text of its own whose
// colour is under 4.5:1 (WCAG AA) against its effective background (the
// layers above it, semi-transparent ones composited) and sets an inline text
// colour, near-black or near-white, whichever reads better. An element that
// already passes is left alone; so are images, canvas, svg and anything on a
// gradient or picture, where the background is unknown. Only colour changes,
// never layout.
const reviewContrastScript = `(function () {
  var MIN = 4.5, LIMIT = 4000, SKIP = /^(SCRIPT|STYLE|NOSCRIPT|IMG|CANVAS|SVG|VIDEO|AUDIO|IFRAME|OBJECT|EMBED|HEAD|META|LINK|TITLE)$/;
  var orig = new WeakMap(), timer = 0, busy = false;
  function parse(s) {
    var m = /rgba?\(([^)]+)\)/.exec(s || '');
    if (!m) return null;
    var p = m[1].split(/[ ,\/]+/).filter(Boolean).map(Number);
    return { r: p[0], g: p[1], b: p[2], a: p.length > 3 ? p[3] : 1 };
  }
  function over(f, b) {
    return { r: f.r * f.a + b.r * (1 - f.a), g: f.g * f.a + b.g * (1 - f.a), b: f.b * f.a + b.b * (1 - f.a), a: 1 };
  }
  function lum(c) {
    function f(v) { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }
    return 0.2126 * f(c.r) + 0.7152 * f(c.g) + 0.0722 * f(c.b);
  }
  function ratio(a, b) {
    var x = lum(a), y = lum(b);
    return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
  }
  // the colour behind el, or null when it cannot be known (a picture or
  // gradient on the way up, or nothing opaque at all: the dialog shows through)
  function backdrop(el) {
    var layers = [], e, opaque = false;
    for (e = el; e && e.nodeType === 1; e = e.parentElement) {
      var cs = getComputedStyle(e);
      if (cs.backgroundImage && cs.backgroundImage !== 'none') return null;
      var c = parse(cs.backgroundColor);
      if (c && c.a > 0) { layers.push(c); if (c.a >= 1) { opaque = true; break; } }
    }
    if (!opaque) return null;
    var base = layers.pop();
    while (layers.length) base = over(layers.pop(), base);
    return base;
  }
  function hasText(el) {
    if (/^(INPUT|TEXTAREA|SELECT|BUTTON)$/.test(el.tagName)) return true;
    for (var n = el.firstChild; n; n = n.nextSibling) {
      if (n.nodeType === 3 && /\S/.test(n.nodeValue)) return true;
    }
    return false;
  }
  function check(el) {
    if (SKIP.test(el.tagName.toUpperCase()) || !hasText(el) || el.closest('svg')) return;
    if (orig.has(el)) {
      var o = orig.get(el);
      if (o) el.style.setProperty('color', o.v, o.p); else el.style.removeProperty('color');
      orig.delete(el);
    }
    var cs = getComputedStyle(el);
    if (cs.visibility === 'hidden' || cs.display === 'none') return;
    var bg = backdrop(el), fg = parse(cs.color);
    if (!bg || !fg) return;
    if (ratio(over(fg, bg), bg) >= MIN) return;
    var dark = { r: 17, g: 20, b: 33, a: 1 }, light = { r: 255, g: 255, b: 255, a: 1 };
    var pick = ratio(dark, bg) >= ratio(light, bg) ? 'rgb(17, 20, 33)' : 'rgb(255, 255, 255)';
    var had = el.style.getPropertyValue('color');
    orig.set(el, had ? { v: had, p: el.style.getPropertyPriority('color') } : null);
    el.style.setProperty('color', pick, 'important');
  }
  function run() {
    timer = 0;
    if (!document.body) return;
    busy = true;
    var all = document.body.getElementsByTagName('*'), n = Math.min(all.length, LIMIT);
    for (var i = 0; i < n; i++) check(all[i]);
    if (obs) obs.takeRecords();
    busy = false;
  }
  function soon() { if (!timer && !busy) timer = setTimeout(run, 120); }
  var obs = null;
  if (typeof MutationObserver === 'function') {
    obs = new MutationObserver(soon);
    obs.observe(document.documentElement, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ['class', 'style', 'hidden'] });
  }
  run();
  window.addEventListener('load', soon);
  if (document.fonts && document.fonts.ready) document.fonts.ready.then(soon);
})();`

// pageCSS is the reading base: size, spacing, headings, links, quotes, code
// and tables that scroll sideways instead of widening the page. Element
// selectors only, so any rule of the agent's own wins.
const pageCSS = `body{max-width:72ch;margin:0 auto;padding:16px;box-sizing:border-box;font-size:17px;line-height:1.7;color:#1B1F2E;overflow-wrap:break-word}` +
	`p,ul,ol,dl,blockquote,pre,table{margin:.8em 0}li{margin:.35em 0}ul,ol{padding-left:1.4em}` +
	`h1{font-size:1.6em;line-height:1.3;margin:.8em 0 .5em}` +
	`h2{font-size:1.3em;line-height:1.35;margin:1.6em 0 .6em;padding-bottom:.3em;border-bottom:1px solid #D9DDEA}` +
	`h3{font-size:1.1em;line-height:1.4;margin:1.3em 0 .4em}` +
	`strong,b{font-weight:700}em,i{font-style:italic}` +
	`a{color:#0B6B4A;text-decoration:underline;text-underline-offset:2px}` +
	`blockquote{border-left:4px solid #00B86B;padding:.2em 1em;background:#F4F7F5;color:#2B3245}` +
	`code{background:#EEF1F8;padding:.1em .4em;border-radius:6px;font-size:.9em}` +
	`pre{padding:12px 14px;border-radius:10px;background:#F2F4FA;overflow-x:auto;line-height:1.5;font-size:.9em}pre code{background:none;padding:0}` +
	`img,video{max-width:100%;height:auto}` +
	`table{display:block;overflow-x:auto;max-width:100%;border-collapse:collapse;font-variant-numeric:tabular-nums}` +
	`th,td{border:1px solid #D9DDEA;padding:8px 10px;text-align:left;vertical-align:top}` +
	`th{font-weight:700;background:#E8ECF6}tr:nth-child(even) td{background:#F7F8FC}` +
	`th,tr:nth-child(even) td,blockquote,code,pre{color:#1B1F2E}`

// maliStyle is the base style of every review page: the product's Mali font
// (embedded as data: URLs, the only font source the frame's CSP allows) as the
// default for text, headings and form controls. It sits before the agent's own
// CSS, so a page that sets its own font still wins; code keeps the browser's
// monospace because no rule here touches it. Built once.
var maliStyle = sync.OnceValue(func() []byte {
	var b bytes.Buffer
	b.WriteString("<style id=\"aiagent-mali\">")
	for _, w := range []string{"400", "600", "700"} {
		for _, sub := range []struct{ name, rng string }{{"thai", maliThai}, {"latin", maliLatin}} {
			f, err := fs.ReadFile(uiFS, "fonts/mali-"+w+"-"+sub.name+".woff2")
			if err != nil {
				continue
			}
			b.WriteString("@font-face{font-family:'Mali';font-style:normal;font-weight:" + w + ";font-display:swap;src:url(data:font/woff2;base64," +
				base64.StdEncoding.EncodeToString(f) + ") format('woff2');unicode-range:" + sub.rng + "}")
		}
	}
	b.WriteString("html{font-family:" + maliStack + ";font-synthesis:style}button,input,select,textarea,option{font:inherit}html,body,body :not(pre):not(code):not(kbd):not(samp):not(pre *):not(code *):not(kbd *):not(samp *){font-family:" + maliStack + " !important}" + pageCSS + verdictCSS + "</style>")
	return b.Bytes()
})

// withReviewFrame returns the page, light only, with the verdict script before </body>.
func withReviewFrame(page []byte) []byte {
	page = lightOnly(page)
	tag := []byte("<script>" + reviewFrameScript + "</script><script>" + reviewContrastScript + "</script>")
	i := bytes.LastIndex(bytes.ToLower(page), []byte("</body>"))
	if i < 0 {
		return append(append([]byte{}, page...), tag...)
	}
	out := make([]byte, 0, len(page)+len(tag))
	out = append(out, page[:i]...)
	out = append(out, tag...)
	return append(out, page[i:]...)
}
