package relaycrypto

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type pairLinkVectors struct {
	Version int `json:"version"`
	Valid   []struct {
		Name       string `json:"name"`
		X25519     string `json:"x25519"`
		Ed25519    string `json:"ed25519"`
		Ticket     string `json:"ticket"`
		Relay      string `json:"relay"`
		ServerID   string `json:"serverId"`
		Fragment   string `json:"fragment"`
		RelayParse string `json:"relayParsed"`
	} `json:"valid"`
	EncoderRefuses []struct {
		Name    string `json:"name"`
		X25519  string `json:"x25519"`
		Ed25519 string `json:"ed25519"`
		Ticket  string `json:"ticket"`
		Relay   string `json:"relay"`
	} `json:"encoderRefuses"`
	RelayRefuses  []string `json:"relayRefuses"`
	RelayAccepts  []string `json:"relayAccepts"`
	ParserRefuses []struct {
		Name     string `json:"name"`
		Fragment string `json:"fragment"`
	} `json:"parserRefuses"`
}

func loadPairLinkVectors(t *testing.T) pairLinkVectors {
	t.Helper()
	b, err := os.ReadFile("testdata/pairlink.json")
	if err != nil {
		t.Fatal(err)
	}
	var v pairLinkVectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPairLinkFragmentKnownAnswers(t *testing.T) {
	v := loadPairLinkVectors(t)
	if len(v.Valid) < 3 {
		t.Fatalf("only %d valid vectors", len(v.Valid))
	}
	for _, c := range v.Valid {
		t.Run(c.Name, func(t *testing.T) {
			x, e := mustHex(t, c.X25519), mustHex(t, c.Ed25519)
			got, err := PairLinkFragment(x, e, c.Ticket, c.Relay)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.Fragment {
				t.Fatalf("fragment\n got %s\nwant %s", got, c.Fragment)
			}
			if !strings.Contains(got, "&s="+ServerID(x, e)+"&") || ServerID(x, e) != c.ServerID {
				t.Fatalf("server id is not derived from both keys")
			}
		})
	}
}

func TestPairLinkFragmentRefusals(t *testing.T) {
	v := loadPairLinkVectors(t)
	if len(v.EncoderRefuses) < 8 {
		t.Fatalf("only %d refusal vectors", len(v.EncoderRefuses))
	}
	for _, c := range v.EncoderRefuses {
		t.Run(c.Name, func(t *testing.T) {
			if got, err := PairLinkFragment(mustHex(t, c.X25519), mustHex(t, c.Ed25519), c.Ticket, c.Relay); err == nil {
				t.Fatalf("encoded %q", got)
			}
		})
	}
}

// the same relay origin rules as the JavaScript parser: every spelling the file lists as refused is refused here,
// every accepted one passes unchanged
func TestPairLinkRelayOriginSharedVectors(t *testing.T) {
	v := loadPairLinkVectors(t)
	if len(v.RelayRefuses) < 30 || len(v.RelayAccepts) < 5 {
		t.Fatalf("only %d refusals and %d accepts", len(v.RelayRefuses), len(v.RelayAccepts))
	}
	for _, r := range v.RelayRefuses {
		if o, err := PairLinkRelayOrigin(r); err == nil {
			t.Errorf("accepted %q -> %q", r, o)
		}
	}
	for _, r := range v.RelayAccepts {
		if o, err := PairLinkRelayOrigin(r); err != nil || o != r {
			t.Errorf("refused %q: %v", r, err)
		}
	}
}
