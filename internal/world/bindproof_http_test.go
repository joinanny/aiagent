package world

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// The shared known answer (relaycrypto/bindproof_test.go, aiagentMobile relay/docs/BIND_PROOF.md):
// x25519 private 0x01*32, ed25519 seed 0x02*32, nonce 0x03*16, issuedAt 1798286400000, apple, 2000000100000001.
const (
	bpPath      = "/aiagent/api/relay/bind-proof"
	bpServerID  = "6eng226tozmabgpxupzqq6cb4k"
	bpIssuedAt  = int64(1798286400000)
	bpSignature = "27403bae2a03f1e39e5cbd4a0c5f27259426b85cd91cf33a3caa4655a3b76f8d3cec4e4a29b5708fa5e69c953e0cce10f1f11b157937de81a2f86825aed48b0a"
	bpApple     = `{"store":"apple","sid":"2000000100000001"}`
)

func bpEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	id, err := relaycrypto.NewServerIdentity(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	e.svc.RelayBindSigner = id
	e.svc.bindNow = func() time.Time { return time.UnixMilli(bpIssuedAt) }
	e.svc.bindRand = bytes.NewReader(bytes.Repeat([]byte{3}, 4096))
	admin, _ := e.store.Enable("test")
	return e, admin
}

// bpCall is pairCall with one extra request header.
func bpCall(t *testing.T, e *env, token, body, hk, hv string) (int, string, string) {
	t.Helper()
	req := httptest.NewRequest("POST", bpPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	if hk != "" {
		req.Header.Set(hk, hv)
	}
	resp, err := e.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Cache-Control"), string(b)
}

type bpAnswer struct {
	Details relaycrypto.BindProof `json:"details"`
}

func TestBindProofKnownAnswerAndRoundTrip(t *testing.T) {
	e, admin := bpEnv(t)
	code, cc, body := bpCall(t, e, admin, bpApple, "", "")
	if code != 200 || !strings.Contains(cc, "no-store") {
		t.Fatalf("%d %q %s", code, cc, body)
	}
	var a bpAnswer
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatal(err)
	}
	p := a.Details
	sig, _ := base64.RawURLEncoding.DecodeString(p.Sig)
	if hex.EncodeToString(sig) != bpSignature || p.IssuedAt != bpIssuedAt {
		t.Fatalf("known answer differs: %+v", p)
	}
	if err := relaycrypto.VerifyBindProof(bpServerID, "apple", "2000000100000001", p); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if strings.Contains(strings.ToLower(body), "seed") || strings.Contains(strings.ToLower(body), "private") {
		t.Fatalf("answer mentions a private key: %s", body)
	}
}

func TestBindProofGoogleAndRealRandomNonce(t *testing.T) {
	e, admin := bpEnv(t)
	e.svc.bindNow, e.svc.bindRand = nil, nil // real clock and crypto/rand
	sid := strings.Repeat("ab", 32)
	var seen [2]string
	for i := range seen {
		code, _, body := bpCall(t, e, admin, `{"store":"google","sid":"`+sid+`"}`, "", "")
		if code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		var a bpAnswer
		_ = json.Unmarshal([]byte(body), &a)
		if err := relaycrypto.VerifyBindProof(bpServerID, "google", sid, a.Details); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(time.UnixMilli(a.Details.IssuedAt)); d < -time.Second || d > time.Minute {
			t.Fatalf("issuedAt is not the server clock: %v", d)
		}
		seen[i] = a.Details.Nonce
	}
	if seen[0] == seen[1] {
		t.Fatal("nonce repeated")
	}
}

func TestBindProofAuthorization(t *testing.T) {
	e, admin := bpEnv(t)
	e.svc.AllowSharedUsers = true
	nok, user, _ := e.store.AddUser("nok", "")
	_, phone, _ := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "p"})
	if code, _, _ := bpCall(t, e, "", bpApple, "", ""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _, _ := bpCall(t, e, "wrong", bpApple, "", ""); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	if code, _, body := bpCall(t, e, user, bpApple, "", ""); code != 403 {
		t.Fatalf("user: %d %s", code, body)
	}
	// an admin's paired phone may ask: it already holds admin power over this host
	if code, _, body := bpCall(t, e, phone, bpApple, "", ""); code != 200 {
		t.Fatalf("admin's paired phone: %d %s", code, body)
	}
	// a user's paired phone is held to the user routes, which do not list it
	_, userPhone, _ := e.store.AddDevice(Identity{Role: RoleUser, Name: nok.Name, OSUser: nok.OSUser, UserID: nok.ID}, DeviceInfo{Name: "up"})
	if code, _, body := bpCall(t, e, userPhone, bpApple, "", ""); code != 403 {
		t.Fatalf("user's paired phone: %d %s", code, body)
	}
	if code, _, _ := bpCall(t, e, admin, bpApple, "", ""); code != 200 {
		t.Fatalf("admin: %d", code)
	}
}

func TestBindProofRefusedWhenMarkedAsRelay(t *testing.T) {
	e, admin := bpEnv(t)
	code, _, body := bpCall(t, e, admin, bpApple, ViaRelayHeader, "1")
	if code != 403 || strings.Contains(body, "sig") {
		t.Fatalf("relay path: %d %s", code, body)
	}
}

func TestBindProofNoIdentity(t *testing.T) {
	e, admin := bpEnv(t)
	e.svc.RelayBindSigner = nil
	code, _, body := bpCall(t, e, admin, bpApple, "", "")
	if code != 503 || !strings.Contains(body, "relay-noise") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestBindProofValidation(t *testing.T) {
	e, admin := bpEnv(t)
	for name, b := range map[string]string{
		"not json":      `nope`,
		"empty":         `{}`,
		"bad store":     `{"store":"stripe","sid":"2000000100000001"}`,
		"upper store":   `{"store":"Apple","sid":"2000000100000001"}`,
		"empty sid":     `{"store":"apple","sid":""}`,
		"apple letters": `{"store":"apple","sid":"20000001abc"}`,
		"apple long":    `{"store":"apple","sid":"` + strings.Repeat("1", 21) + `"}`,
		"apple space":   `{"store":"apple","sid":"2000 0001"}`,
		"google short":  `{"store":"google","sid":"abc123"}`,
		"google upper":  `{"store":"google","sid":"` + strings.Repeat("AB", 32) + `"}`,
		"google long":   `{"store":"google","sid":"` + strings.Repeat("ab", 33) + `"}`,
		"extra field":   `{"store":"apple","sid":"1","serverId":"x"}`,
	} {
		if code, _, body := bpCall(t, e, admin, b, "", ""); code != 400 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _, _ := bpCall(t, e, admin, `{"store":"apple","sid":"1","x":"`+strings.Repeat("a", 2000)+`"}`, "", ""); code != 413 {
		t.Errorf("big body: %d", code)
	}
}

func TestBindProofRateLimit(t *testing.T) {
	e, admin := bpEnv(t)
	now := time.UnixMilli(bpIssuedAt)
	e.svc.bindNow = func() time.Time { return now }
	for i := 0; i < bindProofBurst; i++ {
		if code, _, body := bpCall(t, e, admin, bpApple, "", ""); code != 200 {
			t.Fatalf("call %d: %d %s", i, code, body)
		}
	}
	if code, _, _ := bpCall(t, e, admin, bpApple, "", ""); code != 429 {
		t.Fatalf("over the limit: %d", code)
	}
	now = now.Add(bindProofWindow + time.Second)
	if code, _, _ := bpCall(t, e, admin, bpApple, "", ""); code != 200 {
		t.Fatalf("after the window: %d", code)
	}
}
