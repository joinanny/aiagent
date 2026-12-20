package relaycrypto

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"
	"time"
)

// Known answers shared with the Worker's test (aiagentMobile relay/test/bindproof.test.ts).
// Keys: x25519 private = 0x01 * 32, ed25519 seed = 0x02 * 32, nonce = 0x03 * 16.
// Ed25519 signatures are deterministic, so the signature is a fixed vector too.
const (
	kaServerID  = "6eng226tozmabgpxupzqq6cb4k"
	kaIssuedAt  = int64(1798286400000)
	kaMessage   = "61696167656e742d62696e642d76310036656e67323236746f7a6d616267707875707a7171366362346b851c5f9133b06fae54ef6299bf42a452fcb039d0065ca286f7a77a7af6069cce000001a2b238da0003030303030303030303030303030303"
	kaSignature = "27403bae2a03f1e39e5cbd4a0c5f27259426b85cd91cf33a3caa4655a3b76f8d3cec4e4a29b5708fa5e69c953e0cce10f1f11b157937de81a2f86825aed48b0a"
)

func kaIdentity(t *testing.T) *ServerIdentity {
	t.Helper()
	id, err := NewServerIdentity(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func kaNonce() []byte { return bytes.Repeat([]byte{3}, BindNonceLen) }

func TestBindProofKnownAnswer(t *testing.T) {
	id := kaIdentity(t)
	msg, err := BindProofMessage(id.ServerID(), "apple", "2000000100000001", kaIssuedAt, kaNonce())
	if err != nil {
		t.Fatal(err)
	}
	p, err := id.SignBindProof("apple", "2000000100000001", kaIssuedAt, kaNonce())
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(p.Sig)
	t.Logf("serverId=%s", id.ServerID())
	t.Logf("message=%s", hex.EncodeToString(msg))
	t.Logf("signature=%s", hex.EncodeToString(sig))
	t.Logf("x25519=%s ed25519=%s nonce=%s", p.X25519, p.Ed25519, p.Nonce)
	if id.ServerID() != kaServerID || hex.EncodeToString(msg) != kaMessage || hex.EncodeToString(sig) != kaSignature {
		t.Fatal("known answer differs")
	}
}

func TestBindProofVerifyAndRejects(t *testing.T) {
	id := kaIdentity(t)
	now := time.UnixMilli(kaIssuedAt)
	p, err := id.NewBindProof("google", "abc123", now, bytes.NewReader(bytes.Repeat([]byte{9}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyBindProof(id.ServerID(), "google", "abc123", p); err != nil {
		t.Fatalf("good proof: %v", err)
	}
	other, _ := GenerateServerIdentity(nil)
	if err := VerifyBindProof(other.ServerID(), "google", "abc123", p); !errors.Is(err, ErrServerIDMismatch) {
		t.Fatalf("another serverId: %v", err)
	}
	for name, tc := range map[string]struct{ store, sid string }{
		"other subscription": {"google", "abc124"},
		"other store":        {"apple", "abc123"},
	} {
		if VerifyBindProof(id.ServerID(), tc.store, tc.sid, p) == nil {
			t.Errorf("%s verified", name)
		}
	}
	// a squatter's own keys under the victim's serverId
	forged, _ := other.NewBindProof("google", "abc123", now, nil)
	if VerifyBindProof(id.ServerID(), "google", "abc123", forged) == nil {
		t.Error("foreign keys verified under the victim's id")
	}
	tampered := p
	tampered.IssuedAt++
	if VerifyBindProof(id.ServerID(), "google", "abc123", tampered) == nil {
		t.Error("changed time verified")
	}
	if _, err := id.SignBindProof("paypal", "x", 1, kaNonce()); err == nil {
		t.Error("unknown store signed")
	}
	if _, err := id.SignBindProof("apple", "x", 1, []byte{1}); err == nil {
		t.Error("short nonce signed")
	}
}
