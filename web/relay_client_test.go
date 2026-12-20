package web

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// Slice W2/V2: the JavaScript relay client's tests (the V2 vector harness against internal/relaycrypto's
// testdata/vectors.json, the client against a fake relay, the bundle checks) run under `go test ./web`, so a
// failing vector fails the Go suite and CI. They need node and web/relay/node_modules (cd web/relay && npm ci
// --ignore-scripts). Without them the test skips, unless AIAGENT_REQUIRE_WRANGLER=1 (CI), where it fails.
func TestRelayClientNodeTests(t *testing.T) {
	missing := func(format string, args ...any) {
		t.Helper()
		if os.Getenv("AIAGENT_REQUIRE_WRANGLER") == "1" {
			t.Fatalf("AIAGENT_REQUIRE_WRANGLER=1 but the JS relay tests cannot run: "+format, args...)
		}
		t.Skipf(format+" (set AIAGENT_REQUIRE_WRANGLER=1 to make this a failure)", args...)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		missing("node is not installed")
	}
	if _, err := os.Stat("relay/node_modules/@noble/curves"); err != nil {
		missing("web/relay/node_modules is missing: run `cd web/relay && npm ci --ignore-scripts`")
	}
	cmd := exec.Command(node, "--test", "--test-timeout=120000", "vectors.test.mjs", "test/*.test.mjs")
	cmd.Dir = "relay"
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node tests failed: %v\n%s", err, out)
	}
	if m := regexp.MustCompile(`(\d+)/(\d+) vectors pass, 0 fail`).FindStringSubmatch(string(out)); m == nil || m[1] != m[2] || atoi(m[1]) < 149 {
		t.Fatalf("the vector harness did not report every vector passing (68 old + the handshake sets and faults):\n%s", out)
	}
}

// The client is embedded, never named by index.html (it loads only when the Relay (test) switch is on), and the
// switch is off unless this browser stored "1" for this user.
func TestRelayClientIsEmbeddedAndOnlyLoadedBySwitch(t *testing.T) {
	for _, f := range []string{"relay/relay-client.js", "relay/relay-ui.js"} {
		b, err := FS.ReadFile(f)
		if err != nil || len(b) < 100 {
			t.Fatalf("%s is not embedded: %v", f, err)
		}
	}
	if strings.Contains(readWebFile(t, "index.html"), "relay") {
		t.Error("index.html must not load or name the relay client: only the switch loads it")
	}
	app := readWebFile(t, "app.js")
	for _, want := range []string{"localStorage.getItem(relayTestKey()) === '1'", "/aiagent/relay/", "frag && relayTestOn()", "relayPendingFragment", "resetRelayTest()"} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lost %q (default off, loaded by the switch only)", want)
		}
	}
}

// relay-ui.js is CSP-safe (no inline handler or style attribute, no innerHTML, no eval) and every string it
// shows has an entry in all five languages.
func TestRelayUIIsCSPSafeAndTranslated(t *testing.T) {
	ui := readWebFile(t, "relay/relay-ui.js")
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "eval(", "new Function", "document.write", "localStorage", "sessionStorage", "console.", "'style'", "onclick=", "location.hash"} {
		if strings.Contains(ui, bad) {
			t.Errorf("relay-ui.js contains %q", bad)
		}
	}
	keyRE := regexp.MustCompile(`(?m)^\s*'((?:[^'\\]|\\.)*)':`)
	tables := map[string]map[string]bool{}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		tables[f] = map[string]bool{}
		for _, m := range keyRE.FindAllStringSubmatch(readWebFile(t, f), -1) {
			tables[f][m[1]] = true
		}
	}
	used := regexp.MustCompile(`tr\('((?:[^'\\]|\\.)*)'\)`)
	srcs := ui + readWebFile(t, "app.js")
	n := 0
	for _, m := range used.FindAllStringSubmatch(srcs, -1) {
		k := m[1]
		if !regexp.MustCompile(`[\x{0E00}-\x{0E7F}]`).MatchString(k) || !strings.Contains(ui+relayAppSection(t), k) {
			continue
		}
		n++
		for f, tab := range tables {
			if !tab[k] {
				t.Errorf("%s has no entry for %q", f, k)
			}
		}
	}
	if n < 20 {
		t.Errorf("only %d relay strings found; the scan is broken", n)
	}
}

// relayAppSection is the Relay (test) part of app.js.
func relayAppSection(t *testing.T) string {
	app := readWebFile(t, "app.js")
	i := strings.Index(app, "// ---------- Relay (test), V6 slice W2")
	j := strings.Index(app, "// The room chip: which room")
	if i < 0 || j < i {
		t.Fatal("Relay (test) section of app.js not found")
	}
	return app[i:j]
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

// W3: the relay event source sits behind the switch, and the HTTP event path (ticket + EventSource) is untouched.
func TestRelayEventSourceIsBehindTheSwitch(t *testing.T) {
	app := readWebFile(t, "app.js")
	i := strings.Index(app, "function ensureEvents ()")
	j := strings.Index(app, "function stopEvents ()")
	if i < 0 || j < i {
		t.Fatal("ensureEvents not found")
	}
	ensure := app[i:j]
	for _, want := range []string{"relayTestOn()", "runRelayEvents(ev)", "else runEvents(ev)"} {
		if !strings.Contains(ensure, want) {
			t.Errorf("ensureEvents lost %q", want)
		}
	}
	// with a room selected (st.as) the relay is not used: the relay carries no X-Aiagent-As
	if !strings.Contains(ensure, "!st.as") {
		t.Error("the relay stream must not be used while viewing another room")
	}
	// the HTTP path as it was: a ticket, then an EventSource with it
	k := strings.Index(app, "async function runEvents (ev)")
	l := strings.Index(app, "function onEvent (ev, name, data)")
	if k < 0 || l < k {
		t.Fatal("runEvents not found")
	}
	run := app[k:l]
	for _, want := range []string{"fetch('/aiagent/api/events/ticket'", "new EventSource('/aiagent/api/events?ticket='", "es.addEventListener('error'", "const down", "relay"} {
		has := strings.Contains(run, want)
		if want == "relay" {
			if has {
				t.Error("runEvents (the HTTP path) must not mention the relay")
			}
			continue
		}
		if !has {
			t.Errorf("runEvents lost %q", want)
		}
	}
	// the relay path hands events to the same handler, and both stop paths cancel it
	if !strings.Contains(app, "onEvent(ev, e.name, e.data)") || !strings.Contains(app, "st.ev.relay.stop()") {
		t.Error("relay events must reach onEvent and stopEvents must stop the relay stream")
	}
	if i := strings.Index(app, "function signOut ()"); i < 0 || !strings.Contains(app[i:i+300], "stopEvents()") {
		t.Error("signOut must stop every stream first")
	}
	if i := strings.Index(app, "function showLogin ("); i < 0 || !strings.Contains(app[i:i+200], "resetRelayTest()") {
		t.Error("showLogin must drop the relay client (a login screen means no signed-in user)")
	}
}
