package world

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Slice W2: with no RelayTestOrigin the page CSP is byte for byte what it was; with one, only connect-src gains
// that single origin (no wildcard, no scheme-wide ws:/wss:, no inline allowance).
func TestRelayTestOriginExtendsOnlyConnectSrc(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	get := func() string {
		resp, err := e.app.Test(httptest.NewRequest("GET", "/aiagent/relay/relay-client.js", nil))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("relay client: %v %v", resp, err)
		}
		return resp.Header.Get("Content-Security-Policy")
	}
	if got := get(); got != securityHeader {
		t.Fatalf("default CSP changed: %q", got)
	}
	e.svc.RelayTestOrigin = "wss://relay.example.test"
	got := get()
	want := strings.Replace(securityHeader, "connect-src 'self'", "connect-src 'self' wss://relay.example.test", 1)
	if got != want {
		t.Fatalf("CSP = %q, want %q", got, want)
	}
	for _, bad := range []string{"unsafe-inline", "unsafe-eval", " wss: ", " ws: ", "*"} {
		if strings.Contains(got, bad) {
			t.Errorf("CSP contains %q", bad)
		}
	}
}

// A value that could carry a directive or a wildcard never reaches the header, even if a caller sets it.
func TestRelayTestOriginWithCSPCharactersFallsBack(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"wss://*.example.com", "wss://x.example;script-src", "wss://a,b", "wss://a b", "wss://a'b"} {
		e.svc.RelayTestOrigin = bad
		resp, err := e.app.Test(httptest.NewRequest("GET", "/aiagent/relay/relay-client.js", nil))
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Header.Get("Content-Security-Policy"); got != securityHeader {
			t.Errorf("origin %q reached the CSP: %q", bad, got)
		}
	}
}
