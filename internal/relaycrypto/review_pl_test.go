package relaycrypto

import "testing"

func TestReviewPLRelayOriginRefusals(t *testing.T) {
	for _, raw := range []string{
		"wss://relay.example.com\x00", "wss://relay.example.com\n", "wss://rel\tay.example.com", "wss://relay.example.com.",
		"wss://relay..example.com", "wss://-relay.example.com", "wss://relay.example.com:443", "wss://xn--rlay-v4d.example.com",
		"wss://relay_x.example.com", "wss://relay.example.com%2eevil.com", "ws://localhost.", "ws://[::1]", "ws://[::ffff:7f00:1]:1",
		"wss://[2001:db8::1]:443", "wss://1.2.3.4", "wss://127.0.0.1", "wss://[::1]:1", "wss://999.999.999.999",
		"wss://a:b", "wss://ａ.example.com", "wss://relay.example.com:00443",
	} {
		if o, err := PairLinkRelayOrigin(raw); err == nil {
			t.Errorf("accepted %q -> %q", raw, o)
		}
	}
}
