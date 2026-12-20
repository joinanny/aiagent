//go:build browser

package relayclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/hotkhwan/aiagent/internal/world"
)

// TestRelayEventsInBrowser is slice W3 end to end: headless Chrome, the real page and world app, the real local
// Worker (wrangler dev --local) and the Go server as --relay-noise runs it (StartNoise with the stream app).
// With the "Relay (test)" switch on and a stored pairing the page takes GET /events over the relay instead of
// EventSource. Checked, in order: another tab holding the stream keeps the page on HTTP (multi-tab policy);
// an event arrives through the relay (hello, then a real change) and no EventSource is open; closing the stream
// sends CANCEL and the world's stream slot comes back; one stream per tab; a Worker close 1013 triggers backoff
// and the stream recovers; sign-out stops everything and nothing reconnects; signing in again resumes; revoking
// the device at the server stops the stream and no new socket is opened.
//
//	go test -tags browser -run EventsInBrowser ./internal/relayclient/ -count=1
//
// RELAY_W3_SHOTS=<dir> writes screenshots at 360, 768 and 1280 px. Nothing leaves the machine; no production
// Worker, no token of an account, only test keys.
func TestRelayEventsInBrowser(t *testing.T) {
	base := startWorker(t)
	f := newWorldFix(t)
	f.svc.RelayTestOrigin = base
	tr := f.liveSession(t, "4747", "1001", "s-ev-w3")
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	rt, err := StartNoise(ctx, Options{URL: base, StateDir: dir, Stream: FiberStream(f.app, "localhost")}, FiberApp(f.app, "localhost"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	f.store.OnDevicesRevoked = rt.DevicesRevoked
	rt.Pairing.Backend = f.svc
	f.svc.RelayPairing = rt.Pairing
	f.svc.RelayServerID = rt.ServerID()
	rig := &pairRig{t: t, f: f}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = f.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = f.app.ShutdownWithTimeout(2 * time.Second) })
	page := "http://" + ln.Addr().String()
	waitUntil(t, "the server to reach the Worker", 40*time.Second, func() bool { return rt.Client.cur.Load() != nil })
	time.Sleep(500 * time.Millisecond)

	keys := append(append([]byte{}, mustPub(t, dir)...), mustSign(t, dir)...)
	link := func(ticket string) string {
		return "https://www.joinanny.com/pair#v=1&s=" + rt.ServerID() + "&k=" + base64.RawURLEncoding.EncodeToString(keys) + "&t=" + ticket + "&r=" + base
	}
	shots := os.Getenv("RELAY_W3_SHOTS")

	p := startChrome(t)
	p.signIn(t, page, f.rootTok)
	rootTokRE := regexp.MustCompile(`kaw_[A-Za-z0-9_-]{43}`)

	// every WebSocket the page opens is recorded, with its close code (a Worker close 1013 is read from here)
	p.eval(t, `(() => { const W = window.WebSocket; window.__wss = []; window.__closes = []; window.WebSocket = class extends W { constructor(...a) { super(...a); window.__wss.push(this); this.addEventListener('close', e => window.__closes.push(e.code)) } }; return true })()`, nil)
	relaySockets := func() (n int) {
		p.eval(t, `window.__wss.filter(w => w.url.includes('/v0/device/')).length`, &n)
		return n
	}
	openRelaySockets := func() (n int) {
		p.eval(t, `window.__wss.filter(w => w.url.includes('/v0/device/') && w.readyState === 1).length`, &n)
		return n
	}
	evState := func() (s string) {
		p.eval(t, `(window.AiagentRelayUI ? window.AiagentRelayUI.eventsState() : 'none')`, &s)
		return s
	}
	waitEv := func(what string, within time.Duration, want ...string) string {
		t.Helper()
		var got string
		for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			got = evState()
			for _, w := range want {
				if got == w {
					return got
				}
			}
		}
		var txt string
		p.eval(t, "document.getElementById('relayDlg') ? document.getElementById('relayDlg').innerText : ''", &txt)
		t.Fatalf("waiting for %s: events state %q, want %v; panel:\n%s\nconsole:\n%s", what, got, want, txt, p.consoleText())
		return ""
	}
	panelState := func() (s string) {
		p.eval(t, `(document.querySelector('#relayDlg .relayState') || {dataset: {}}).dataset.state || ''`, &s)
		return s
	}
	shot := func(name string) {
		if shots == "" {
			return
		}
		for _, w := range []int{360, 768, 1280} {
			p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": 800, "deviceScaleFactor": 1, "mobile": w < 700})
			time.Sleep(250 * time.Millisecond)
			r := p.call(t, "Page.captureScreenshot", map[string]any{"format": "png"})
			var s struct{ Data string }
			_ = json.Unmarshal(r, &s)
			b, _ := base64.StdEncoding.DecodeString(s.Data)
			_ = os.WriteFile(filepath.Join(shots, fmt.Sprintf("relay-w3-%s-%d.png", name, w)), b, 0o644)
		}
		p.call(t, "Emulation.clearDeviceMetricsOverride", nil)
	}
	// the page's HTTP event stream (EventSource) before anything else
	p.waitFor(t, "the HTTP event stream", "st.ev && st.ev.up && st.ev.es && !st.ev.relay")
	waitUntil(t, "one world event stream (HTTP)", 5*time.Second, func() bool { return worldStreams() == 1 })

	// record every event the page's own handler gets, whichever source delivers it
	p.eval(t, `(() => { window.__evs = []; const o = window.onEvent; window.onEvent = function (ev, name, data) { window.__evs.push({name, relay: !!ev.relay, data}); return o.apply(this, arguments) }; return true })()`, nil)

	// 1. the switch, with nothing paired yet: the page keeps its HTTP stream
	p.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	p.waitFor(t, "the switch", "document.getElementById('relayTestSwitch')")
	p.eval(t, `(() => { document.getElementById('relayTestSwitch').click(); return true })()`, nil)
	p.waitFor(t, "the panel", "document.querySelector('#relayDlg .relayState')")
	time.Sleep(800 * time.Millisecond)
	var httpStill bool
	p.eval(t, `!!(st.ev && st.ev.es && !st.ev.relay)`, &httpStill)
	if !httpStill {
		t.Fatal("switch on but not paired: the page must keep its HTTP event stream")
	}

	// 2. multi-tab policy: another tab (here: a lock held by this page) owns the relay stream, so after pairing
	// this tab keeps the HTTP stream and says so
	p.eval(t, `(() => { window.__other = null; navigator.locks.request('aiagent-relay-events:' + relayIdentity(), () => new Promise(r => { window.__other = r })); return true })()`, nil)
	pairWith := func(text string) {
		p.eval(t, fmt.Sprintf(`(() => { const i = document.getElementById('relayLink'); i.value = %q; document.querySelector('#relayDlg .relayPair').click(); return true })()`, text), nil)
	}
	tk := rig.issue()
	pairWith(link(tk))
	p.waitFor(t, "the six digits", "document.getElementById('relaySas') && /^[0-9]{6}$/.test(document.getElementById('relaySas').textContent)")
	var sas string
	p.eval(t, `document.getElementById('relaySas').textContent`, &sas)
	waitUntil(t, "the server to take the confirm frame", 20*time.Second, func() bool {
		code, _ := rig.post("/aiagent/api/connect/pair/confirm", f.rootTok, `{"sas":"`+sas+`"}`)
		return code == 200
	})
	waitPanel := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
			if panelState() == want {
				return
			}
		}
		t.Fatalf("panel state %q, want %q", panelState(), want)
	}
	waitPanel("connected")
	p.waitFor(t, "the other-tab note", "document.getElementById('relayEventsOther')")
	var other struct {
		HTTP  bool
		Relay bool
		Panel string
	}
	p.eval(t, `({HTTP: !!(st.ev && st.ev.es), Relay: !!(st.ev && st.ev.relay), Panel: document.getElementById('relayEventsOther').textContent})`, &other)
	if !other.HTTP || other.Relay || other.Panel == "" || evState() != "off" {
		t.Fatalf("another tab holds the relay stream: this tab keeps HTTP: %+v events %s", other, evState())
	}
	shot("1-other-tab")

	// 3. the other tab lets go: this page moves to the relay stream; the HTTP stream is closed, one world stream remains
	p.eval(t, `(() => { window.__other(); stopEvents(); ensureEvents(); return true })()`, nil)
	waitEv("the relay stream", 40*time.Second, "streaming")
	p.waitFor(t, "the relay source", "st.ev && st.ev.relay && !st.ev.es && st.ev.up")
	waitUntil(t, fmt.Sprintf("exactly one relay event stream (have %d)", relayPumps()), 5*time.Second, func() bool { return relayPumps() == 1 })
	p.waitFor(t, "a hello that came over the relay", "window.__evs.some(e => e.name === 'hello' && e.relay)")
	var hello string
	p.eval(t, `window.__evs.filter(e => e.name === 'hello' && e.relay)[0].data`, &hello)
	if !strings.Contains(hello, `"version"`) {
		t.Fatalf("hello over the relay: %q", hello)
	}

	// 3b. an event for a real change arrives through the relay: the session's transcript changes
	before := 0
	p.eval(t, `window.__evs.filter(e => e.name !== 'hello').length`, &before)
	time.Sleep(300 * time.Millisecond)
	appendTranscript(t, tr, "m1", "a change for the stream")
	p.waitFor(t, "a change event over the relay", fmt.Sprintf("window.__evs.filter(e => e.name !== 'hello' && e.relay).length > %d", before))
	var ev struct{ Name, Data string }
	p.eval(t, `(() => { const e = window.__evs.filter(e => e.name !== 'hello' && e.relay).slice(-1)[0]; return {Name: e.name, Data: e.data} })()`, &ev)
	if ev.Name != "snapshot" && ev.Name != "session" && ev.Name != "sent" {
		t.Fatalf("unexpected event %+v", ev)
	}
	shot("2-streaming")
	var live struct{ Dot, Why string }
	p.eval(t, `({Dot: document.getElementById('relayEventsState').dataset.state, Why: (document.getElementById('relayEventsWhy') || {textContent: ''}).textContent})`, &live)
	if live.Dot != "streaming" {
		t.Fatalf("panel row: %+v", live)
	}

	// 4. one stream per tab: asking again opens nothing; stopping sends CANCEL and the world's slot comes back
	p.eval(t, `(() => { ensureEvents(); ensureEvents(); return true })()`, nil)
	time.Sleep(700 * time.Millisecond)
	if n := relayPumps(); n != 1 {
		t.Fatalf("one events stream per tab, the bridge has %d", n)
	}
	p.eval(t, `(() => { stopEvents(); return true })()`, nil)
	released := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if relayPumps() == 0 {
			released = true
			break
		}
	}
	if !released {
		t.Fatalf("cancel did not release the relay stream slot: %d still open", relayPumps())
	}
	if evState() != "off" {
		t.Fatalf("after stopEvents the stream is %s", evState())
	}
	// the page's own poll starts it again (ensureEvents) on its next round
	waitEv("the stream back after the poll", 30*time.Second, "streaming")
	waitUntil(t, "one stream again", 5*time.Second, func() bool { return relayPumps() == 1 })

	// 5. the Worker closes this socket with 1013 (over its frame budget): the client backs off, the panel says
	// why, and the stream recovers on a fresh connection
	socketsBefore := relaySockets()
	p.eval(t, `(() => { const w = window.__wss.filter(w => w.url.includes('/v0/device/') && w.readyState === 1).slice(-1)[0]; for (let i = 0; i < 400; i++) w.send(new Uint8Array(40)); return true })()`, nil)
	waitEv("backoff after 1013", 15*time.Second, "reconnecting")
	var busy struct {
		Codes []int
		Why   string
		Retry string
	}
	p.eval(t, `({Codes: window.__closes, Why: (document.getElementById('relayEventsWhy') || {textContent: ''}).textContent})`, &busy)
	hit1013 := false
	for _, c := range busy.Codes {
		if c == 1013 {
			hit1013 = true
		}
	}
	if !hit1013 || !strings.Contains(busy.Why, "1013") {
		t.Fatalf("expected the Worker's close 1013 and its text in the panel: codes %v, why %q", busy.Codes, busy.Why)
	}
	shot("3-reconnecting-1013")
	t0 := time.Now()
	waitEv("recovery after 1013", 60*time.Second, "streaming")
	if d := time.Since(t0); d < 1500*time.Millisecond {
		t.Logf("recovered %s after the panel showed reconnecting", d)
	}
	if relaySockets() <= socketsBefore {
		t.Fatalf("recovery must dial a fresh connection (sockets %d -> %d)", socketsBefore, relaySockets())
	}
	waitUntil(t, "one stream after recovery", 8*time.Second, func() bool { return relayPumps() == 1 })

	// 6. sign-out stops everything: CANCEL, the lock, the timers, the socket; nothing reconnects
	socketsBefore = relaySockets()
	p.eval(t, `(() => { signOut(); return true })()`, nil)
	var out struct {
		Dlg   bool
		State string
		Ev    bool
	}
	p.eval(t, `({Dlg: !!document.getElementById('relayDlg'), State: window.AiagentRelayUI.state(), Ev: !!st.ev})`, &out)
	if out.Dlg || out.State != "off" || out.Ev {
		t.Fatalf("sign-out left the relay client or a stream behind: %+v", out)
	}
	waitUntil(t, "the relay stream slot after sign-out", 3*time.Second, func() bool { return relayPumps() == 0 })
	time.Sleep(6 * time.Second) // longer than the first backoff step, with jitter
	if relaySockets() != socketsBefore || openRelaySockets() != 0 || relayPumps() != 0 {
		t.Fatalf("after sign-out: %d sockets (was %d), %d open, %d relay streams", relaySockets(), socketsBefore, openRelaySockets(), relayPumps())
	}
	var locked bool
	p.eval(t, `navigator.locks.query().then(q => q.held.some(l => l.name.startsWith('aiagent-relay-events:')))`, &locked)
	if locked {
		t.Fatal("sign-out must release the tab's stream lock")
	}

	// 7. signing in again resumes the relay stream from the stored pairing
	// (the login form itself, not p.signIn: that one clears localStorage, where the switch is remembered, and reloads)
	p.eval(t, fmt.Sprintf(`(() => { window.__evs = []; document.getElementById('loginToken').value = %q; document.getElementById('loginForm').requestSubmit(); return true })()`, f.rootTok), nil)
	p.waitFor(t, "sign-in", "!document.getElementById('login').open && st.me && st.snap")
	waitEv("the stream after signing in again", 40*time.Second, "streaming")
	p.waitFor(t, "relay hello after sign-in", "st.ev && st.ev.relay && st.ev.up")

	p.eval(t, `(() => { window.AiagentRelayUI.open(); return true })()`, nil)
	p.waitFor(t, "the panel with the stream row", "document.getElementById('relayEventsState') && document.getElementById('relayEventsState').dataset.state === 'streaming'")

	// 8. revoke at the server: the stream ends, is not reopened, no new socket is dialled
	_, _, devs := f.http(t, "/connect/devices", f.rootTok)
	var devID string
	for _, m := range regexp.MustCompile(`"id":"([^"]+)"`).FindAllStringSubmatch(devs, -1) {
		if m[1] != f.adminDev.ID && m[1] != f.userDev.ID {
			devID = m[1]
		}
	}
	if devID == "" {
		t.Fatalf("no relay-paired device in %s", devs)
	}
	p.eval(t, `(() => { window.__wss0 = (window.__wss || []).length; return true })()`, nil)
	if err := f.store.RevokeDevice(world.Identity{Role: world.RoleAdmin}, devID); err != nil {
		t.Fatal(err)
	}
	// the server tells the device (ERROR(0, E_REVOKED), or the Worker's close 1008): revoked, not "refused"
	final := waitEv("revoked", 40*time.Second, "revoked")
	waitUntil(t, "the relay stream slot after revoke", 5*time.Second, func() bool { return relayPumps() == 0 })
	var closes []int
	p.eval(t, `window.__closes`, &closes)
	t.Logf("after revoke the stream ended as %q; socket close codes seen: %v", final, closes)
	var panelText string
	p.eval(t, `(document.getElementById('relayDlg') || {innerText: ''}).innerText`, &panelText)
	if !strings.Contains(panelText, "revoked") && !strings.Contains(panelText, "Revoked") {
		t.Fatalf("the panel must say revoked: %q", panelText)
	}
	socketsAfterRevoke := relaySockets()
	time.Sleep(12 * time.Second) // more than the whole backoff ladder up to the refused limit
	if st := evState(); st != final {
		t.Fatalf("the stream left %q after revoke: now %q", final, st)
	}
	if relaySockets() != socketsAfterRevoke || relayPumps() != 0 {
		t.Fatalf("a revoked device kept dialling: sockets %d -> %d, world streams %d", socketsAfterRevoke, relaySockets(), relayPumps())
	}
	shot("4-revoked")

	// hygiene: no ticket, no token in the console, the DOM or the address bar
	var dom string
	p.eval(t, `document.documentElement.outerHTML + location.href`, &dom)
	for name, v := range map[string]string{"console": p.consoleText(), "dom": dom} {
		for _, m := range rootTokRE.FindAllString(v, -1) {
			if m != f.rootTok {
				t.Errorf("a token other than the login is in the %s: %.8s…", name, m)
			}
		}
		if strings.Contains(v, tk) || strings.Contains(v, strings.TrimPrefix(tk, "pair_")) {
			t.Errorf("the pairing ticket is in the %s", name)
		}
	}
	if strings.Contains(dom, f.adminTok) {
		t.Error("the paired device's token is in the DOM")
	}
}

func appendTranscript(t *testing.T, path, id, text string) {
	t.Helper()
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	if _, err := fh.WriteString(transcriptLine(id, text)); err != nil {
		t.Fatal(err)
	}
}

// relayPumps counts the bridge's running event-stream pumps: one per open relay event stream, each holding one of
// the session's 8 stream slots and one subscription of the world. (The page's own HTTP stream is not counted:
// a closed EventSource frees its world slot only at the next failed write, up to the 20 s keepalive.)
func relayPumps() int {
	buf := make([]byte, 1<<20)
	return strings.Count(string(buf[:runtime.Stack(buf, true)]), "relayclient.pumpStream(")
}
