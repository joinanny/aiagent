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
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/world"
)

// TestRelayTestClientInBrowser is slice W2 end to end: headless Chrome loads the real page from the real world
// app, the "Relay (test)" switch loads the JavaScript Noise client, which pairs through the real local Worker
// (wrangler dev --local) with the Go server (StartNoise joined to the world as cmd/aiagent does), shows the
// 6-digit code, the owner's digits go through POST /connect/pair/confirm, and /snapshot and /me come back over
// the relay. Then: reload and reconnect with the stored keys, revoke at the server and the next call fails,
// and the negative cases (wrong ticket, wrong digits, a used link, a wiped key store).
//
//	go test -tags browser -run InBrowser ./internal/relayclient/ -count=1
//
// RELAY_W2_SHOTS=<dir> also writes screenshots at 360, 768 and 1280 px. Nothing leaves the machine; no
// production Worker, no token, only test keys.
func TestRelayTestClientInBrowser(t *testing.T) {
	base := startWorker(t) // ws://127.0.0.1:<port>
	f := newWorldFix(t)
	f.svc.RelayTestOrigin = base
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	rt, err := StartNoise(ctx, Options{URL: base, StateDir: dir}, FiberApp(f.app, "localhost"))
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
	shots := os.Getenv("RELAY_W2_SHOTS")

	p := startChrome(t)
	p.signIn(t, page, f.rootTok)
	rootTokRE := regexp.MustCompile(`kaw_[A-Za-z0-9_-]{43}`)

	// the pairing lives in a database per signed-in user
	const dbExpr = `(async () => { const l = await indexedDB.databases(); const n = l.map(d => d.name).filter(n => n.startsWith('aiagent-relay-test:')); return n })()`
	dbName := func() string {
		var n string
		p.eval(t, `'aiagent-relay-test:' + encodeURIComponent(relayIdentity())`, &n)
		return n
	}
	withDB := func(js string) string {
		return "(async () => { const DB = " + fmt.Sprintf("%q", dbName()) + "; return await " + js + " })()"
	}

	// 1. off by default: nothing of the relay client is fetched or defined
	var off struct {
		Defined bool
		Fetched bool
		Key     string
	}
	p.eval(t, `({Defined: typeof AiagentRelay !== 'undefined', Fetched: performance.getEntriesByType('resource').some(r => r.name.includes('/relay/')), Key: Object.keys(localStorage).filter(k => k.startsWith('aiagentRelayTest')).join()})`, &off)
	if off.Defined || off.Fetched || off.Key != "" {
		t.Fatalf("the relay client must be off by default: %+v", off)
	}

	// 2. the switch loads the client and opens the panel
	p.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	p.waitFor(t, "the switch", "document.getElementById('relayTestSwitch')")
	p.eval(t, `(() => { document.getElementById('relayTestSwitch').click(); return true })()`, nil)
	state := func() string {
		var s string
		p.eval(t, `(document.querySelector('#relayDlg .relayState') || {dataset: {}}).dataset.state || ''`, &s)
		return s
	}
	waitState := func(what string, want ...string) string {
		t.Helper()
		var got string
		for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
			got = state()
			for _, w := range want {
				if got == w {
					return got
				}
			}
		}
		var txt string
		p.eval(t, "document.getElementById('relayDlg') ? document.getElementById('relayDlg').innerText : ''", &txt)
		t.Fatalf("waiting for %s: state %q, want %v; panel:\n%s\nconsole:\n%s", what, got, want, txt, p.consoleText())
		return ""
	}
	waitState("the panel", "not_paired")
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
			_ = os.WriteFile(filepath.Join(shots, fmt.Sprintf("relay-%s-%d.png", name, w)), b, 0o644)
		}
		p.call(t, "Emulation.clearDeviceMetricsOverride", nil)
	}
	shot("1-not-paired")

	pairWith := func(text string) {
		p.eval(t, fmt.Sprintf(`(() => { const i = document.getElementById('relayLink'); i.value = %q; document.querySelector('#relayDlg .relayPair').click(); return true })()`, text), nil)
	}
	confirm := func(sas string) int {
		var last int
		waitUntil(t, "the server to take the confirm frame", 20*time.Second, func() bool {
			last, _ = rig.post("/aiagent/api/connect/pair/confirm", f.rootTok, `{"sas":"`+sas+`"}`)
			return last == 200
		})
		return last
	}
	readSAS := func() string {
		p.waitFor(t, "the six digits", "document.getElementById('relaySas') && /^[0-9]{6}$/.test(document.getElementById('relaySas').textContent)")
		var s string
		p.eval(t, `document.getElementById('relaySas').textContent`, &s)
		return s
	}

	// 3. wrong ticket: the handshake fails in the page, nothing is stored
	good := rig.issue()
	wrong := "pair_" + strings.Repeat("A", 43)
	pairWith(link(wrong))
	waitState("a wrong ticket", "failed")
	var stored bool
	p.eval(t, withDB(`new Promise(res => { const r = indexedDB.open(DB); r.onsuccess = () => { const db = r.result; const ok = db.objectStoreNames.contains('kv'); if (!ok) { db.close(); return res(false) } const g = db.transaction('kv').objectStore('kv').get('pairing'); g.onsuccess = () => { db.close(); res(!!g.result) } }; r.onerror = () => res(false) })`), &stored)
	if stored {
		t.Fatal("a failed pairing left a secret record behind")
	}
	_ = good // the wrong attempt took the open ticket (win or lose, plan 4.2): a fresh one is needed

	// 4. wrong digits: the owner types other digits, the server mints nothing, the page fails
	tk := rig.issue()
	p.eval(t, `(() => { document.querySelector('#relayDlg .relayPair'); return true })()`, nil)
	pairWith(link(tk))
	sas := readSAS()
	shot("2-sas")
	wrongSAS := fmt.Sprintf("%06d", (atoi(sas)+1)%1000000)
	time.Sleep(time.Second) // the confirm frame reaches the server; every refusal is one generic 404
	if code, _ := rig.post("/aiagent/api/connect/pair/confirm", f.rootTok, `{"sas":"`+wrongSAS+`"}`); code == 200 {
		t.Fatal("the server accepted the wrong digits")
	}
	waitState("wrong digits", "failed")

	// 5. the good flow, by pasting the link
	tk = rig.issue()
	pairWith(link(tk))
	sas = readSAS()
	if code := confirm(sas); code != 200 {
		t.Fatalf("confirm = %d", code)
	}
	waitState("the pairing", "connected")
	shot("3-connected")
	var head, body string
	p.eval(t, `(() => { document.getElementById('relayGetSnapshot').click(); return true })()`, nil)
	p.waitFor(t, "the snapshot", "document.getElementById('relayResultHead') && document.getElementById('relayResultHead').textContent.includes('/snapshot')")
	p.eval(t, `document.getElementById('relayResultHead').textContent`, &head)
	p.eval(t, `document.getElementById('relayResult').textContent`, &body)
	if !strings.Contains(head, "→ 200") || !strings.HasPrefix(strings.TrimSpace(body), "{") {
		t.Fatalf("snapshot over the relay: %q %.200q", head, body)
	}
	hs, _, hb := f.http(t, "/snapshot", f.rootTok)
	if hs != 200 || !strings.Contains(hb, `"version"`) || !strings.Contains(body, `"version"`) {
		t.Fatalf("the relay's snapshot differs from HTTP (version missing): http %d", hs)
	}
	p.eval(t, `(() => { document.getElementById('relayGetMe').click(); return true })()`, nil)
	p.waitFor(t, "/me", "document.getElementById('relayResultHead').textContent.includes('/me')")

	// 6. hygiene: no pairing secret in storage, URL, DOM or console; the device key is non-extractable
	var hyg struct {
		Hash, Cookie, Local, Session, Text, Attrs, Raw string
		Extractable                                    bool
		HasSecret                                      bool
	}
	p.eval(t, withDB(`new Promise(res => { const r = indexedDB.open(DB); r.onsuccess = () => { const db = r.result; const tx = db.transaction('kv'); const g = tx.objectStore('kv').get('pairing'); tx.oncomplete = () => { db.close(); const rec = g.result || {}; res({ Hash: location.href, Cookie: document.cookie, Local: JSON.stringify(localStorage), Session: JSON.stringify(sessionStorage), Text: document.body.innerText, Attrs: [...document.querySelectorAll('*')].flatMap(e => [...e.attributes].map(a => a.name + '=' + a.value)).join('\\n'), Raw: [...(rec.ct || []), ...(rec.iv || [])].map(c => String.fromCharCode(c)).join('') + Object.keys(rec).join(','), Extractable: !!(rec.device && rec.device.privateKey.extractable) || !!(rec.wrap && rec.wrap.extractable), HasSecret: !!(rec.ct && rec.ct.length > 16) }) } } })`), &hyg)
	if hyg.Extractable || !hyg.HasSecret || strings.Contains(hyg.Hash, "pair_") || strings.Contains(hyg.Hash, "#v=1") {
		t.Fatalf("storage hygiene: %+v", hyg)
	}
	for name, v := range map[string]string{"url": hyg.Hash, "cookie": hyg.Cookie, "local": hyg.Local, "session": hyg.Session, "dom": hyg.Text, "dom attributes": hyg.Attrs, "indexeddb record": hyg.Raw, "console": p.consoleText()} {
		for _, m := range rootTokRE.FindAllString(v, -1) {
			if m != f.rootTok {
				t.Errorf("a token other than the root login is in the %s: %.8s…", name, m)
			}
		}
		if strings.Contains(v, tk) || strings.Contains(v, strings.TrimPrefix(tk, "pair_")) {
			t.Errorf("the pairing ticket is in the %s", name)
		}
	}

	// 7. a page reload reconnects with IK from the stored keys
	p.call(t, "Page.navigate", map[string]any{"url": page + "/aiagent/?lang=en"})
	p.waitFor(t, "the app", "document.readyState === 'complete' && st.me && st.snap")
	p.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	p.waitFor(t, "the open button", "document.getElementById('relayTestOpen')")
	p.eval(t, `(() => { document.getElementById('relayTestOpen').click(); return true })()`, nil)
	waitState("the reconnect", "connected")
	p.eval(t, `(() => { document.getElementById('relayGetMe').click(); return true })()`, nil)
	p.waitFor(t, "/me after reconnect", "document.getElementById('relayResultHead') && document.getElementById('relayResultHead').textContent.includes('→ 200')")

	// 8. the used link is not usable again (single use), even after "forget"
	p.eval(t, `(() => { document.getElementById('relayForget').click(); return true })()`, nil)
	waitState("forget", "not_paired")
	pairWith(link(tk))
	waitState("a used link", "failed")

	// 9. a link as the page's own fragment: read once at load and removed from the address bar, shown for
	// confirmation (server id and relay host), and never paired without a click. Cancel sends nothing.
	openFragment := func(ticket string) {
		p.call(t, "Page.navigate", map[string]any{"url": "about:blank"}) // a hash-only change would not reload the page
		p.call(t, "Page.navigate", map[string]any{"url": page + "/aiagent/?lang=en#" + strings.SplitN(link(ticket), "#", 2)[1]})
		p.waitFor(t, "the app", "document.readyState === 'complete' && st.me && st.snap")
		var hashAfter string
		p.eval(t, `location.hash + '|' + location.href`, &hashAfter)
		if strings.Contains(hashAfter, "pair_") || strings.Contains(hashAfter, "v=1") {
			t.Fatalf("the fragment is still in the address bar: %s", hashAfter)
		}
	}
	tk2 := rig.issue()
	p.eval(t, `(() => { document.querySelector('#relayDlg') && document.querySelector('#relayDlg').close(); return true })()`, nil)
	openFragment(tk2) // the switch is on for this user (localStorage survived the navigation)
	p.waitFor(t, "the confirmation", "document.getElementById('relayPendingId')")
	var shown struct{ ID, Host string }
	p.eval(t, `({ID: document.getElementById('relayPendingId').textContent, Host: document.getElementById('relayPendingHost').textContent})`, &shown)
	if shown.ID != rt.ServerID() || "ws://"+shown.Host != base {
		t.Fatalf("the confirmation shows %+v, want server %s and relay %s", shown, rt.ServerID(), base)
	}
	shot("5-confirm")
	time.Sleep(1500 * time.Millisecond)
	if st := state(); st == "pairing" || st == "sas" || st == "connected" {
		t.Fatalf("a fragment link paired without a click (state %s)", st)
	}
	p.eval(t, `(() => { document.getElementById('relayCancelPair').click(); return true })()`, nil)
	p.waitFor(t, "cancel", "!document.getElementById('relayPendingId')")
	// the same ticket still works afterwards: nothing was sent
	openFragment(tk2)
	p.waitFor(t, "the confirmation", "document.getElementById('relayConfirmPair')")
	p.eval(t, `(() => { document.getElementById('relayConfirmPair').click(); return true })()`, nil)
	sas = readSAS()
	if code := confirm(sas); code != 200 {
		t.Fatalf("confirm = %d", code)
	}
	waitState("the fragment pairing", "connected")

	// 9b. a link while paired asks before it replaces the pairing; Cancel keeps it
	tk2b := rig.issue()
	openFragment(tk2b)
	p.waitFor(t, "the replace warning", "document.getElementById('relayConfirmPair') && document.querySelector('#relayDlg [role=alert]')")
	p.eval(t, `(() => { document.getElementById('relayCancelPair').click(); return true })()`, nil)
	waitState("the kept pairing", "connected", "connecting")
	p.eval(t, `(() => { document.getElementById('relayGetMe').click(); return true })()`, nil)
	p.waitFor(t, "/me on the kept pairing", "document.getElementById('relayResultHead') && document.getElementById('relayResultHead').textContent.includes('→ 200')")

	// 9c. with the switch off a link is still removed from the address bar, and nothing is loaded
	p.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	p.waitFor(t, "the switch", "document.getElementById('relayTestSwitch')")
	p.eval(t, `(() => { document.getElementById('relayTestSwitch').click(); return true })()`, nil) // off
	p.eval(t, `(() => !document.getElementById('relayDlg') && window.AiagentRelayUI.state() === 'off')()`, &stored)
	if !stored {
		t.Fatal("turning the switch off must reset the client and remove the panel")
	}
	openFragment(tk2b)
	var offState struct {
		Defined bool
		Fetched bool
		Dlg     bool
	}
	time.Sleep(500 * time.Millisecond)
	p.eval(t, `({Defined: typeof AiagentRelay !== 'undefined', Fetched: performance.getEntriesByType('resource').some(r => r.name.includes('/relay/')), Dlg: !!document.getElementById('relayDlg')})`, &offState)
	if offState.Defined || offState.Fetched || offState.Dlg {
		t.Fatalf("with the switch off nothing of the relay client may load: %+v", offState)
	}
	// back on: the stored pairing is still there
	p.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	p.waitFor(t, "the switch", "document.getElementById('relayTestSwitch')")
	p.eval(t, `(() => { document.getElementById('relayTestSwitch').click(); return true })()`, nil) // on
	waitState("the stored pairing after the switch came back", "connected")

	// 10. revoke at the server: the next call fails visibly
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
	if err := f.store.RevokeDevice(world.Identity{Role: world.RoleAdmin}, devID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	p.eval(t, `(() => { document.getElementById('relayGetSnapshot').click(); return true })()`, nil)
	waitState("the revoked device", "lost") // a refused connection: revoked or relay down, the page says both
	var alert string
	p.eval(t, `(document.querySelector('#relayDlg [role=alert]') || {textContent: ''}).textContent`, &alert)
	if alert == "" {
		t.Fatal("a revoked device must show an alert")
	}
	if !strings.Contains(alert, "revoked") && !strings.Contains(alert, "relay is down") {
		t.Fatalf("the alert should name both revoked and relay down: %q", alert)
	}
	shot("4-revoked")

	// 11. the stored keys are wiped (another tab, "clear site data"): the page says it is not paired
	tk3 := rig.issue()
	p.eval(t, `(() => { document.getElementById('relayForget').click(); return true })()`, nil)
	waitState("forget", "not_paired")
	pairWith(link(tk3))
	sas = readSAS()
	if code := confirm(sas); code != 200 {
		t.Fatalf("confirm = %d", code)
	}
	waitState("pairing again", "connected")

	// 12. another account in the same browser profile sees nothing of this pairing, and sign-out closes it
	p.eval(t, `(() => { signOut(); return true })()`, nil)
	var gone bool
	p.eval(t, `!document.getElementById('relayDlg') && window.AiagentRelayUI.state() === 'off'`, &gone)
	if !gone {
		t.Fatal("sign-out must close the relay client and remove the panel")
	}
	p.signIn(t, page, f.userTok)
	p.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	p.waitFor(t, "the switch", "document.getElementById('relayTestSwitch')")
	p.eval(t, `(() => { document.getElementById('relayTestSwitch').click(); return true })()`, nil)
	waitState("the second account", "not_paired")
	var dbs []string
	p.eval(t, dbExpr, &dbs)
	if len(dbs) != 2 {
		t.Fatalf("each account has its own relay database, have %v", dbs)
	}
	p.eval(t, `(() => { signOut(); return true })()`, nil)
	p.signIn(t, page, f.rootTok)
	p.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	p.waitFor(t, "the switch", "document.getElementById('relayTestSwitch')")
	p.eval(t, `(() => { document.getElementById('relayTestSwitch').click(); return true })()`, nil)
	waitState("the first account's own pairing", "connected")
	shot("6-connected-again")

	// 13. the stored keys are wiped: the next call says not paired
	p.eval(t, withDB(`new Promise(res => { const r = indexedDB.deleteDatabase(DB); r.onsuccess = () => res(true); r.onerror = () => res(false) })`), nil)
	p.eval(t, `(() => { document.getElementById('relayGetMe').click(); return true })()`, nil)
	waitState("the wiped store", "not_paired")

	// the page never logged a token or a ticket
	for _, c := range []string{tk, tk2, tk2b, tk3} {
		if strings.Contains(p.consoleText(), strings.TrimPrefix(c, "pair_")) {
			t.Error("a pairing ticket reached the console")
		}
	}
	for _, m := range rootTokRE.FindAllString(p.consoleText(), -1) {
		t.Errorf("a token reached the console: %.8s…", m)
	}
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}
