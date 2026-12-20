package relayclient

import (
	"context"
	"strings"
	"testing"

	"github.com/hotkhwan/aiagent/internal/world"
)

// The bind proof route is host-only, direct HTTP only (docs/BIND_PROOF_HOST.md): the relay allowlist has no
// route for it, and every request the bridge does forward is marked so the handler can refuse it anyway.
func TestBridgeNeverForwardsBindProof(t *testing.T) {
	for _, path := range []string{"/relay/bind-proof", "/aiagent/api/relay/bind-proof"} {
		for _, method := range []string{"POST", "GET"} {
			b, app, _, hA, _ := bridgeEnv(t)
			r := b.Do(context.Background(), hA, req(method, path, tokA), false)
			body := readBody(t, r)
			if r.Status != 404 || code(body) != CodeRoute || app.count() != 0 {
				t.Fatalf("%s %s: %d %q, handler calls %d", method, path, r.Status, body, app.count())
			}
		}
	}
	for p := range routes {
		if strings.Contains(routes[p].appPath, "bind-proof") {
			t.Fatalf("allowlist route %s reaches the bind proof", p)
		}
	}
}

func TestBridgeMarksEveryForwardedRequest(t *testing.T) {
	if ViaRelayHeader != world.ViaRelayHeader {
		t.Fatalf("relayclient %q and world %q name different headers", ViaRelayHeader, world.ViaRelayHeader)
	}
	b, app, _, hA, _ := bridgeEnv(t)
	r := b.Do(context.Background(), hA, req("GET", "/me", tokA), false)
	readBody(t, r)
	if app.count() != 1 || app.calls[0].Header.Get(ViaRelayHeader) != "1" {
		t.Fatalf("forwarded request is not marked: %v", app.calls)
	}
	// a client that sends the marker itself changes nothing (it only ever gets refused)
	b, app, _, hA, _ = bridgeEnv(t)
	r = b.Do(context.Background(), hA, []byte(`{"method":"GET","path":"/me","headers":{"X-Aiagent-Token":"`+tokA+`","`+ViaRelayHeader+`":"0"}}`), false)
	readBody(t, r)
	if app.count() != 1 || app.calls[0].Header.Get(ViaRelayHeader) != "1" {
		t.Fatalf("client-sent marker was kept: %v", app.calls)
	}
}
