package relayclient

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"
)

// Test helper only: the real signer lives in the push Worker (aiagentMobile), never in this repo's production
// code. It exists so the Go side and the Worker's TypeScript verifier agree on the token format, byte for byte
// (docs/V6_RELAY_QUOTA.md). The seed below is a public test constant.

const entitlementDomain = "aiagent.entitlement.v1\n"

type testEntitlement struct {
	SID        string `json:"sid"`
	Tier       string `json:"tier"`
	Exp        int64  `json:"exp"`
	Iat        int64  `json:"iat"`
	MaxDevices int    `json:"maxDevices"`
}

func testEntitlementKey() ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i)
	}
	return ed25519.NewKeyFromSeed(seed)
}

// signTestEntitlement returns "v1.<payload b64url>.<signature b64url>"; the signature covers
// entitlementDomain + the payload's base64url text, so the verifier signs/verifies the exact bytes it read.
func signTestEntitlement(priv ed25519.PrivateKey, e testEntitlement) string {
	raw, _ := json.Marshal(e)
	p := base64.RawURLEncoding.EncodeToString(raw)
	sig := ed25519.Sign(priv, []byte(entitlementDomain+p))
	return "v1." + p + "." + base64.RawURLEncoding.EncodeToString(sig)
}

var katEntitlement = testEntitlement{SID: "abcdefghijklmnopqrstuvwxyz", Tier: "starter", Exp: 2000000000, Iat: 1700000000, MaxDevices: 3}

// katToken is the known-answer token; relay/test/entitlement.test.ts holds the same string and the public key.
const katToken = "v1.eyJzaWQiOiJhYmNkZWZnaGlqa2xtbm9wcXJzdHV2d3h5eiIsInRpZXIiOiJzdGFydGVyIiwiZXhwIjoyMDAwMDAwMDAwLCJpYXQiOjE3MDAwMDAwMDAsIm1heERldmljZXMiOjN9.7dTcOk0QUYaDCMU4QGaz5qSyvNsCfu-DQ-TJP-mZ_8n_ZoTjtLd2WX2rt7autdWNqx__cEkOjv7fbWuaxZhZAw"

func TestEntitlementKnownAnswer(t *testing.T) {
	priv := testEntitlementKey()
	got := signTestEntitlement(priv, katEntitlement)
	pub := base64.RawURLEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	if got != katToken {
		t.Fatalf("known-answer token changed:\ntoken=%s\npub=%s", got, pub)
	}
}
