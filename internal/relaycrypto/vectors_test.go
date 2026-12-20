package relaycrypto

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var updateVectors = flag.Bool("update", false, "rewrite testdata/vectors.json")

const vectorsPath = "testdata/vectors.json"

type transportVector struct {
	Direction  string `json:"direction"` // "deviceToServer" | "serverToDevice"
	Plaintext  string `json:"plaintext"`
	Ciphertext string `json:"ciphertext"`
}

type handshakeVector struct {
	Protocol                  string            `json:"protocol"`
	Psk                       string            `json:"psk,omitempty"`
	InitiatorEphemeralPrivate string            `json:"initiatorEphemeralPrivate"`
	ResponderEphemeralPrivate string            `json:"responderEphemeralPrivate"`
	Message1                  string            `json:"message1"`
	Message2                  string            `json:"message2"`
	HandshakeHash             string            `json:"handshakeHash"`
	Sas                       string            `json:"sas,omitempty"`
	Transport                 []transportVector `json:"transport"`
}

type vectorFile struct {
	Comment              string          `json:"comment"`
	ServerStaticPrivate  string          `json:"serverStaticPrivate"`
	ServerStaticPublic   string          `json:"serverStaticPublic"`
	ServerEd25519Seed    string          `json:"serverEd25519Seed"`
	ServerEd25519Public  string          `json:"serverEd25519Public"`
	ServerID             string          `json:"serverId"`
	DeviceStaticPrivate  string          `json:"deviceStaticPrivate"`
	DeviceStaticPublic   string          `json:"deviceStaticPublic"`
	DeviceHash           string          `json:"deviceHash"`
	Prologue             string          `json:"prologue"`
	ServerIDLabel        string          `json:"serverIdLabel"`
	SasLabel             string          `json:"sasLabel"`
	PairConfirmPlaintext string          `json:"pairConfirmPlaintext"`
	Pairing              handshakeVector `json:"pairing"`
	Reconnect            handshakeVector `json:"reconnect"`
	// Version 2 additions. The version 1 fields above are unchanged.
	Version  int       `json:"version"`
	TestOnly string    `json:"testOnly"`
	V2       vectorsV2 `json:"v2"`
}

func fill(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func seq(start byte) []byte {
	out := make([]byte, 32)
	for i := range out {
		out[i] = start + byte(i)
	}
	return out
}

// buildVectors runs both handshakes with fixed keys, P and ephemerals.
func buildVectors(t *testing.T) vectorFile {
	t.Helper()
	sPriv, sSeed, dPriv, psk := seq(0x01), seq(0x21), seq(0x41), seq(0x61)
	pairIE, pairRE, recIE, recRE := fill(0xa1), fill(0xb2), fill(0xc3), fill(0xd4)

	id, err := NewServerIdentity(sPriv, sSeed)
	if err != nil {
		t.Fatal(err)
	}
	dKey, err := DeviceKeyFromPrivate(dPriv)
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)}
	srvRand := bytes.NewReader(bytes.Join([][]byte{psk, pairRE, recRE}, nil))
	srv := NewServer(id, Options{Now: clk.Now, Rand: srvRand})
	ticket, err := srv.OpenPairing()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ticket.Secret, psk) {
		t.Fatal("deterministic P not used")
	}
	dev, err := NewDevice(dKey, ticket.ServerID, ticket.ServerPublic, ticket.ServerSigningPublic, bytes.NewReader(append(clone(pairIE), recIE...)))
	if err != nil {
		t.Fatal(err)
	}

	// Pairing.
	dp, m1, err := dev.StartPairing(ticket.Secret)
	if err != nil {
		t.Fatal(err)
	}
	m2, sp, err := srv.AcceptPairing(m1)
	if err != nil {
		t.Fatal(err)
	}
	dSess, sas, confirm, err := dp.Finish(m2)
	if err != nil {
		t.Fatal(err)
	}
	if err := sp.Complete(confirm); err != nil {
		t.Fatal(err)
	}
	sSess, err := srv.Confirm(dev.Hash(), sas)
	if err != nil {
		t.Fatal(err)
	}
	pairing := handshakeVector{
		Protocol: ProtocolPairing, Psk: hex.EncodeToString(psk),
		InitiatorEphemeralPrivate: hex.EncodeToString(pairIE), ResponderEphemeralPrivate: hex.EncodeToString(pairRE),
		Message1: hex.EncodeToString(m1), Message2: hex.EncodeToString(m2),
		HandshakeHash: hex.EncodeToString(dSess.HandshakeHash()), Sas: sas,
		Transport: []transportVector{{"deviceToServer", hex.EncodeToString([]byte(pairConfirmLabel)), hex.EncodeToString(confirm)}},
	}
	pairing.Transport = append(pairing.Transport, frames(t, dSess, sSess)...)

	// Reconnect.
	dr, r1, err := dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	r2, sSess2, err := srv.AcceptReconnect(r1)
	if err != nil {
		t.Fatal(err)
	}
	dSess2, err := dr.Finish(r2)
	if err != nil {
		t.Fatal(err)
	}
	reconnectV := handshakeVector{
		Protocol:                  ProtocolReconnect,
		InitiatorEphemeralPrivate: hex.EncodeToString(recIE), ResponderEphemeralPrivate: hex.EncodeToString(recRE),
		Message1: hex.EncodeToString(r1), Message2: hex.EncodeToString(r2),
		HandshakeHash: hex.EncodeToString(dSess2.HandshakeHash()),
		Transport:     frames(t, dSess2, sSess2),
	}

	return vectorFile{
		Comment: "aiagent relay E2EE PROTOTYPE vectors (NOT reviewed). All byte fields are lowercase hex. " +
			"Noise per noiseprotocol.org rev 34; psk placement 2; empty handshake payloads; transport AD empty. " +
			"sas = decimal(uint64_be(SHA-256(sasLabel || handshakeHash)[0:8]) mod 1000000), zero-padded to 6. " +
			"serverId = lowercase(base32_nopad(SHA-256(serverIdLabel || serverStaticPublic || serverEd25519Public)))[0:26]; deviceHash = hex(SHA-256(deviceStaticPublic)). " +
			"prologue = 'aiagent-relay-v1' || 0x00 || serverId. Version 2 adds the section v2 (see docs/V6_VECTORS.md). Regenerate: go test ./internal/relaycrypto -run TestGenerateVectors -update; check: go test ./internal/relaycrypto -run TestVectors",
		ServerStaticPrivate: hex.EncodeToString(sPriv), ServerStaticPublic: hex.EncodeToString(id.StaticPublic()),
		ServerEd25519Seed: hex.EncodeToString(sSeed), ServerEd25519Public: hex.EncodeToString(id.SigningPublic()),
		ServerID:            id.ServerID(),
		DeviceStaticPrivate: hex.EncodeToString(dPriv), DeviceStaticPublic: hex.EncodeToString(dKey.Public),
		DeviceHash: dev.Hash(), Prologue: hex.EncodeToString(Prologue(id.ServerID())),
		ServerIDLabel: hex.EncodeToString([]byte(serverIDLabel)),
		SasLabel:      hex.EncodeToString([]byte(sasLabel)), PairConfirmPlaintext: hex.EncodeToString([]byte(pairConfirmLabel)),
		Pairing: pairing, Reconnect: reconnectV,
		Version: 2, TestOnly: testOnlyNotice,
		V2: buildV2(t),
	}
}

func frames(t *testing.T, dev, srv *Session) []transportVector {
	t.Helper()
	var out []transportVector
	for _, f := range []struct {
		dir string
		pt  string
	}{
		{"deviceToServer", `{"id":1,"method":"GET","path":"/api/health"}`},
		{"serverToDevice", `{"id":1,"status":200,"body":"ok"}`},
		{"deviceToServer", "second frame"},
	} {
		from, to := dev, srv
		if f.dir == "serverToDevice" {
			from, to = srv, dev
		}
		ct, err := from.Seal([]byte(f.pt))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := to.Open(ct); err != nil {
			t.Fatal(err)
		}
		out = append(out, transportVector{f.dir, hex.EncodeToString([]byte(f.pt)), hex.EncodeToString(ct)})
	}
	return out
}

// TestGenerateVectors rewrites testdata/vectors.json. It does nothing unless
// -update is given, so a plain `go test ./...` never touches the file.
func TestGenerateVectors(t *testing.T) {
	if !*updateVectors {
		t.Skip("run with -update to rewrite testdata/vectors.json")
	}
	got, err := json.MarshalIndent(buildVectors(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if err := os.MkdirAll(filepath.Dir(vectorsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vectorsPath, got, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestVectors is the CI-style check: regenerating gives the stored bytes.
func TestVectors(t *testing.T) {
	got, err := json.MarshalIndent(buildVectors(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	want, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatalf("%v (run TestGenerateVectors with -update to create)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("generator output differs from testdata/vectors.json; an unintended change breaks Dart/JS interop (regenerate with TestGenerateVectors -update only if the change is intended)")
	}
	// Determinism: a second run gives the same bytes.
	again, _ := json.MarshalIndent(buildVectors(t), "", "  ")
	if !bytes.Equal(append(again, '\n'), got) {
		t.Fatal("vector generation is not deterministic")
	}
}

// TestVectorsIndependentCheck recomputes the parts a port must reproduce
// from the stored file alone (no Server/Device API), so the file is
// self-describing.
func TestVectorsIndependentCheck(t *testing.T) {
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var v vectorFile
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	pub, _ := hex.DecodeString(v.ServerStaticPublic)
	edPub, _ := hex.DecodeString(v.ServerEd25519Public)
	if ServerID(pub, edPub) != v.ServerID {
		t.Fatal("serverId in file does not match its public key")
	}
	dpub, _ := hex.DecodeString(v.DeviceStaticPublic)
	if DeviceHash(dpub) != v.DeviceHash {
		t.Fatal("deviceHash in file does not match its public key")
	}
	h, _ := hex.DecodeString(v.Pairing.HandshakeHash)
	if deriveSAS(h) != v.Pairing.Sas {
		t.Fatal("SAS in file does not match its handshake hash")
	}
	if v.Pairing.Protocol != "Noise_IKpsk2_25519_ChaChaPoly_SHA256" || v.Reconnect.Protocol != "Noise_IK_25519_ChaChaPoly_SHA256" {
		t.Fatal("protocol names changed")
	}
}
