package relaycrypto

import (
	"encoding/base64"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// The pairing link fragment (V6 relay slice "pairlink"). One canonical spelling, shared as known answers with
// the browser parser (internal/relaycrypto/testdata/pairlink.json, read by both test suites):
//
//	v=1&s=<serverId, 26 chars>&k=<base64url of X25519 public || Ed25519 public, 86 chars>&t=<pair_ ticket, 48 chars>&r=<relay origin>
//
// Fixed field order, no percent-encoding, no padding. The ticket is the IKpsk2 pre-shared key: the only secret.
// The link never carries the root or any token. About 190 to 230 characters in all.

var (
	pairLinkTicketRE = regexp.MustCompile(`^pair_[A-Za-z0-9_-]{43}$`)
)

// PairLinkRelayOrigin checks a relay origin for a link and returns it unchanged. One spelling per origin, the
// same rules as the JavaScript parser (web/relay/src/link.mjs; shared vectors in testdata/pairlink.json):
//
//   - wss://<DNS name>[:port]: lower-case labels of [a-z0-9-] (not starting or ending with '-'), two or more
//     labels, the last one starting with a letter (so no dotted-number or 0x7f.1 forms), no "xn--" label (no
//     IDN), no trailing dot, no empty label; never an IP literal; port 1..65535 without a leading zero and not
//     the default 443 (leave it out);
//   - ws://localhost:<port>, ws://127.0.0.1:<port>, ws://[::1]:<port>: a local test Worker only, the port
//     written out and not 80;
//   - no path (not even "/"), query, fragment, credentials, space, control or non-ASCII character.
func PairLinkRelayOrigin(raw string) (string, error) {
	bad := errors.New("relaycrypto: relay origin is not a canonical wss:// (or loopback ws://) origin")
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok || (scheme != "wss" && scheme != "ws") || len(raw) > 300 {
		return "", bad
	}
	host, port := rest, ""
	if strings.HasPrefix(rest, "[") {
		end := strings.Index(rest, "]")
		if end < 0 {
			return "", bad
		}
		host = rest[:end+1]
		switch tail := rest[end+1:]; {
		case tail == "":
		case strings.HasPrefix(tail, ":"):
			port = tail[1:]
		default:
			return "", bad
		}
	} else if h, p, cut := strings.Cut(rest, ":"); cut {
		host, port = h, p
		if strings.Contains(p, ":") {
			return "", bad
		}
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return "", bad
		}
	}
	if scheme == "ws" {
		if port == "" || port == "80" || (host != "localhost" && host != "127.0.0.1" && host != "[::1]") {
			return "", bad
		}
		return raw, nil
	}
	if port == "443" || !pairLinkDNSName(host) {
		return "", bad
	}
	return raw, nil
}

// pairLinkDNSName: a lower-case DNS name with two or more labels, the last one starting with a letter.
func pairLinkDNSName(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' || strings.HasPrefix(l, "xn--") {
			return false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	return last[0] >= 'a' && last[0] <= 'z'
}

// PairLinkFragment builds the fragment (without '#'). The server id is derived from both public keys here, so
// a link cannot name a different server than its keys.
func PairLinkFragment(x25519Pub, ed25519Pub []byte, ticket, relayOrigin string) (string, error) {
	if len(x25519Pub) != keyLen || len(ed25519Pub) != keyLen {
		return "", errors.New("relaycrypto: server public keys must be 32 bytes each")
	}
	if !pairLinkTicketRE.MatchString(ticket) {
		return "", errors.New("relaycrypto: not a pairing ticket")
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(ticket[5:]); err != nil {
		return "", errors.New("relaycrypto: not a canonical pairing ticket") // one secret, one spelling
	}
	r, err := PairLinkRelayOrigin(relayOrigin)
	if err != nil {
		return "", err
	}
	k := make([]byte, 0, 2*keyLen)
	k = append(append(k, x25519Pub...), ed25519Pub...)
	return "v=1&s=" + ServerID(x25519Pub, ed25519Pub) + "&k=" + base64.RawURLEncoding.EncodeToString(k) +
		"&t=" + ticket + "&r=" + r, nil
}
