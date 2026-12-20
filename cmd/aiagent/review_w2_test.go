package main

import (
	"testing"

	"github.com/hotkhwan/aiagent/internal/relayclient"
	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// Review round (W2 finding M1, Low): an operator-supplied --relay-url must not be able to put a wildcard, a
// directive separator, a list comma, whitespace or a quote into the page CSP, and only wss:// (ws:// only to a
// loopback host, for the local test Worker) is accepted. "No wildcard" stays true.
func TestRelayTestOriginRefusesCSPInjection(t *testing.T) {
	rt := &relayclient.NoiseRuntime{}
	for _, in := range []string{"wss://relay.example.com;script-src", "wss://relay.example.com script-src", "wss://relay.example.com\tx", "wss://user:pw@relay.example.com", "wss://relay.example.com:99999", "wss://relay.example.com:abc", "ws://relay.example.com", "wss://", "wss://exa mple.com", "wss://relay.example.com\"x", "wss://[::1", "wss://relay_underscore.example.com", "wss://rel*ay.example.com", "wss://%2A.example.com", "wss://relay.example.com;script-src", "wss://relay.example.com;object-src", "wss://*.example.com", "wss://relay.example.com,", "wss://*"} {
		got := relayTestOrigin(rt, in)
		t.Logf("OBSERVED relayTestOrigin(%q) = %q", in, got)
		if got != "" {
			t.Errorf("relayTestOrigin(%q) = %q, want it refused (empty)", in, got)
		}
	}
}

// PL review L3: the CSP origin and the pairing link name the relay in one spelling, so an upper-case host in
// --relay-url does not give a CSP entry and no link.
func TestReviewPLRelayTestOriginIsLowerCaseAndTheLinkAcceptsIt(t *testing.T) {
	rt := &relayclient.NoiseRuntime{}
	got := relayTestOrigin(rt, "wss://RELAY.Example.com:8443/x")
	if got != "wss://relay.example.com:8443" {
		t.Fatalf("relayTestOrigin = %q", got)
	}
	if o, err := relaycrypto.PairLinkRelayOrigin(got); err != nil || o != got {
		t.Fatalf("the link refuses the origin the CSP names: %v", err)
	}
}
