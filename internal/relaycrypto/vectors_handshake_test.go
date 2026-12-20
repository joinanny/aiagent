package relaycrypto

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/flynn/noise"
)

// Slice W2 / ADR 0004 condition 2: more IKpsk2 (and IK) vectors. Two additions to v2 of vectors.json, nothing
// else in the file changes:
//
//   handshakeSets    further complete key / psk / ephemeral sets, each with a pairing (IKpsk2) and a reconnect (IK)
//                    handshake and its transport frames, so one positive vector no longer carries the whole path
//   handshakeFaults  messages a receiver must refuse, each with the REASON it must refuse for (auth, dh, length,
//                    payload): single bytes flipped at several positions, low-order points as an ephemeral key and
//                    as the encrypted static key, a wrong prologue, truncated and extended messages, and a payload in
//                    message 1 or 2
//
// The generator derives every fault with raw Noise (flynn/noise, the same configuration as handshake.go) and
// checks the reason it records against what a raw receiver reports; the replay test does the same from the
// stored file and also feeds each fault to the real Server and Device.

type handshakeSet struct {
	Name                string          `json:"name"`
	Description         string          `json:"description"`
	ServerStaticPrivate string          `json:"serverStaticPrivate"`
	ServerStaticPublic  string          `json:"serverStaticPublic"`
	ServerEd25519Seed   string          `json:"serverEd25519Seed"`
	ServerEd25519Public string          `json:"serverEd25519Public"`
	ServerID            string          `json:"serverId"`
	DeviceStaticPrivate string          `json:"deviceStaticPrivate"`
	DeviceStaticPublic  string          `json:"deviceStaticPublic"`
	DeviceHash          string          `json:"deviceHash"`
	Prologue            string          `json:"prologue"`
	Pairing             handshakeVector `json:"pairing"`
	Reconnect           handshakeVector `json:"reconnect"`
}

type handshakeFault struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Protocol    string `json:"protocol"`
	Receiver    string `json:"receiver"` // "server" | "device"
	Message     string `json:"message"`
	Fault       string `json:"fault"`  // bitflip | low_order | low_order_static | wrong_prologue | truncated | extended | payload
	Reason      string `json:"reason"` // auth | dh | length | payload
	Error       string `json:"error"`  // the shared class: handshake
}

// the low-order X25519 points a receiver must never accept as a public key
var lowOrderPoints = []struct{ name, hex string }{
	{"zero", strings.Repeat("00", 32)},
	{"one", "01" + strings.Repeat("00", 31)},
	{"order8_a", "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800"},
	{"p_minus_1", "ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"},
}

const orderEightB = "5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157"

// buildSet runs both handshakes of one key / psk / ephemeral set through the real Server and Device.
func buildSet(t *testing.T, name, desc string, sPriv, sSeed, dPriv, psk, pairIE, pairRE, recIE, recRE []byte) handshakeSet {
	t.Helper()
	id, err := NewServerIdentity(sPriv, sSeed)
	if err != nil {
		t.Fatal(err)
	}
	dKey, err := DeviceKeyFromPrivate(dPriv)
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)}
	srv := NewServer(id, Options{Now: clk.Now, Rand: bytes.NewReader(bytes.Join([][]byte{psk, pairRE, recRE}, nil))})
	ticket, err := srv.OpenPairing()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := NewDevice(dKey, ticket.ServerID, ticket.ServerPublic, ticket.ServerSigningPublic, bytes.NewReader(append(clone(pairIE), recIE...)))
	if err != nil {
		t.Fatal(err)
	}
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
	return handshakeSet{
		Name: name, Description: desc,
		ServerStaticPrivate: hex.EncodeToString(sPriv), ServerStaticPublic: hex.EncodeToString(id.StaticPublic()),
		ServerEd25519Seed: hex.EncodeToString(sSeed), ServerEd25519Public: hex.EncodeToString(id.SigningPublic()),
		ServerID: id.ServerID(), DeviceStaticPrivate: hex.EncodeToString(dPriv), DeviceStaticPublic: hex.EncodeToString(dKey.Public),
		DeviceHash: dev.Hash(), Prologue: hex.EncodeToString(Prologue(id.ServerID())),
		Pairing: pairing,
		Reconnect: handshakeVector{
			Protocol:                  ProtocolReconnect,
			InitiatorEphemeralPrivate: hex.EncodeToString(recIE), ResponderEphemeralPrivate: hex.EncodeToString(recRE),
			Message1: hex.EncodeToString(r1), Message2: hex.EncodeToString(r2),
			HandshakeHash: hex.EncodeToString(dSess2.HandshakeHash()),
			Transport:     frames(t, dSess2, sSess2),
		},
	}
}

func buildHandshakeSets(t *testing.T) []handshakeSet {
	t.Helper()
	inc := func(start byte, step byte) []byte { // a different byte pattern per set
		out := make([]byte, 32)
		for i := range out {
			out[i] = start + byte(i)*step
		}
		return out
	}
	return []handshakeSet{
		buildSet(t, "set_b", "Another server and device key pair, psk and four ephemerals (byte patterns with step 3).",
			inc(0x81, 3), inc(0x11, 3), inc(0x05, 3), inc(0xe1, 3), fill(0x15), fill(0x26), fill(0x37), fill(0x48)),
		buildSet(t, "set_c", "Keys and psk with high bytes set (step 7), ephemerals 0x59, 0x6a, 0x7b, 0x8c.",
			inc(0xf3, 7), inc(0x9d, 7), inc(0x2b, 7), inc(0x44, 7), fill(0x59), fill(0x6a), fill(0x7b), fill(0x8c)),
		buildSet(t, "set_d", "A psk that is not a counting pattern, and ephemerals 0x01, 0x02, 0x03, 0x04 repeated.",
			fill(0x33), fill(0x66), fill(0x99), inc(0xaa, 0x0d), fill(0x01), fill(0x02), fill(0x03), fill(0x04)),
	}
}

// ---- raw Noise, the same configuration as handshake.go -------------------------------------------------

func rawHS(t *testing.T, initiator bool, prologue, psk, eph []byte, static noise.DHKey, peer []byte) *noise.HandshakeState {
	t.Helper()
	cfg := noise.Config{CipherSuite: suite, Random: bytes.NewReader(eph), Pattern: noise.HandshakeIK, Initiator: initiator, Prologue: prologue, StaticKeypair: static}
	if initiator {
		cfg.PeerStatic = peer
	}
	if psk != nil {
		cfg.PresharedKey = psk
		cfg.PresharedKeyPlacement = 2
	}
	hs, err := noise.NewHandshakeState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

// reasonOf names why a raw receiver refused: the shared reason vocabulary of docs/V6_VECTORS.md.
func reasonOf(err error) string {
	switch s := err.Error(); {
	case strings.Contains(s, "low order"):
		return "dh"
	case strings.Contains(s, "message authentication failed"):
		return "auth"
	default:
		return "other: " + s
	}
}

// rawReceive feeds msg to a raw receiver built like the real one. It returns "accepted", "payload" (the message
// was valid but carried data) or the reason of the refusal.
func rawReceive(t *testing.T, receiver string, prologue, psk []byte, sPriv, dPriv, ie, re, msg []byte) string {
	t.Helper()
	sKey, err := DeviceKeyFromPrivate(sPriv)
	if err != nil {
		t.Fatal(err)
	}
	dKey, err := DeviceKeyFromPrivate(dPriv)
	if err != nil {
		t.Fatal(err)
	}
	var hs *noise.HandshakeState
	if receiver == "server" {
		hs = rawHS(t, false, prologue, psk, re, sKey, nil)
	} else {
		hs = rawHS(t, true, prologue, psk, ie, dKey, sKey.Public)
		if _, _, _, err := hs.WriteMessage(nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	payload, _, _, err := hs.ReadMessage(nil, msg)
	switch {
	case err != nil:
		return reasonOf(err)
	case len(payload) != 0:
		return "payload"
	}
	return "accepted"
}

func flipAt(b []byte, i int) []byte {
	out := clone(b)
	out[i] ^= 0x01
	return out
}

// handshakeFaults builds the refusals for the main key set of the file (sPriv ... recRE as in buildVectors).
func buildHandshakeFaults(t *testing.T) []handshakeFault {
	t.Helper()
	sPriv, sSeed, dPriv, psk := seq(0x01), seq(0x21), seq(0x41), seq(0x61)
	pairIE, pairRE, recIE, recRE := fill(0xa1), fill(0xb2), fill(0xc3), fill(0xd4)
	id, err := NewServerIdentity(sPriv, sSeed)
	if err != nil {
		t.Fatal(err)
	}
	sKey, _ := DeviceKeyFromPrivate(sPriv)
	dKey, _ := DeviceKeyFromPrivate(dPriv)
	prologue := Prologue(id.ServerID())
	otherPrologue := Prologue(strings.Repeat("a", 26))

	var out []handshakeFault
	for _, mode := range []struct {
		prefix, proto string
		psk, ie, re   []byte
	}{{"reconnect", ProtocolReconnect, nil, recIE, recRE}, {"pairing", ProtocolPairing, psk, pairIE, pairRE}} {
		add := func(name, desc, receiver string, msg []byte, fault, reason string) {
			// the generator checks the reason it records against a raw receiver
			got := rawReceive(t, receiver, prologue, mode.psk, sPriv, dPriv, mode.ie, mode.re, msg)
			if reason == "length" {
				if got == "accepted" || got == "payload" {
					t.Fatalf("generator: %s_%s was accepted by a raw receiver", mode.prefix, name)
				}
			} else if got != reason {
				t.Fatalf("generator: %s_%s: raw receiver says %q, recorded reason %q", mode.prefix, name, got, reason)
			}
			out = append(out, handshakeFault{Name: mode.prefix + "_" + name, Description: desc, Protocol: mode.proto, Receiver: receiver, Message: hx(msg), Fault: fault, Reason: reason, Error: "handshake"})
		}
		// the genuine messages
		ini := rawHS(t, true, prologue, mode.psk, mode.ie, dKey, sKey.Public)
		m1, _, _, err := ini.WriteMessage(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp := rawHS(t, false, prologue, mode.psk, mode.re, sKey, nil)
		if _, _, _, err := resp.ReadMessage(nil, m1); err != nil {
			t.Fatal(err)
		}
		m2, _, _, err := resp.WriteMessage(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, pos := range []int{0, 31, 32, 63, 64, 95} {
			add("m1_flip_byte_"+itoa(pos), "IK"+pskNote(mode.psk)+" message 1 with one bit flipped in byte "+itoa(pos)+"; the server must refuse it (an AEAD tag fails).", "server", flipAt(m1, pos), "bitflip", "auth")
		}
		for _, pos := range []int{0, 31, 32, 47} {
			add("m2_flip_byte_"+itoa(pos), "IK"+pskNote(mode.psk)+" message 2 with one bit flipped in byte "+itoa(pos)+"; the device must refuse it.", "device", flipAt(m2, pos), "bitflip", "auth")
		}
		for _, lo := range lowOrderPoints {
			low, _ := hex.DecodeString(lo.hex)
			add("m1_low_order_ephemeral_"+lo.name, "Message 1 whose ephemeral key is the low-order point "+lo.name+"; the server must refuse the Diffie-Hellman input.", "server", append(clone(low), m1[32:]...), "low_order", "dh")
			add("m2_low_order_ephemeral_"+lo.name, "Message 2 whose ephemeral key is the low-order point "+lo.name+"; the device must refuse the Diffie-Hellman input.", "device", append(clone(low), m2[32:]...), "low_order", "dh")
		}
		for _, lo := range []struct{ name, hex string }{{"zero", lowOrderPoints[0].hex}, {"order8_b", orderEightB}} {
			low, _ := hex.DecodeString(lo.hex)
			bad := noise.DHKey{Private: dKey.Private, Public: low}
			li := rawHS(t, true, prologue, mode.psk, mode.ie, bad, sKey.Public)
			lm1, _, _, err := li.WriteMessage(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			add("m1_low_order_static_"+lo.name, "A well-formed message 1 whose encrypted static key is the low-order point "+lo.name+"; the server must refuse the static Diffie-Hellman.", "server", lm1, "low_order_static", "dh")
		}
		wp := rawHS(t, true, otherPrologue, mode.psk, mode.ie, dKey, sKey.Public)
		wm1, _, _, err := wp.WriteMessage(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		add("m1_wrong_prologue", "A well-formed message 1 made with the prologue of another serverId; the server must refuse it (the prologue is part of the transcript).", "server", wm1, "wrong_prologue", "auth")
		for _, n := range []int{95, 64, 32, 0} {
			add("m1_truncated_"+itoa(n), "Message 1 cut to "+itoa(n)+" bytes (a full one is 96); refused as too short.", "server", clone(m1[:n]), "truncated", "length")
		}
		for _, n := range []int{47, 32, 0} {
			add("m2_truncated_"+itoa(n), "Message 2 cut to "+itoa(n)+" bytes (a full one is 48); refused as too short.", "device", clone(m2[:n]), "truncated", "length")
		}
		add("m1_extended", "Message 1 with one extra byte after the payload tag; refused (the extra bytes are not a valid payload).", "server", append(clone(m1), 0x00), "extended", "auth")
		add("m2_extended", "Message 2 with one extra byte after the payload tag; refused.", "device", append(clone(m2), 0x00), "extended", "auth")
		pi := rawHS(t, true, prologue, mode.psk, mode.ie, dKey, sKey.Public)
		pm1, _, _, err := pi.WriteMessage(nil, []byte{0x01})
		if err != nil {
			t.Fatal(err)
		}
		add("m1_payload", "A valid message 1 that carries one byte of payload; the relay's handshakes carry none (no 0-RTT data), so it is refused.", "server", pm1, "payload", "payload")
		pr := rawHS(t, false, prologue, mode.psk, mode.re, sKey, nil)
		if _, _, _, err := pr.ReadMessage(nil, m1); err != nil {
			t.Fatal(err)
		}
		pm2, _, _, err := pr.WriteMessage(nil, []byte{0x01})
		if err != nil {
			t.Fatal(err)
		}
		add("m2_payload", "A valid message 2 that carries one byte of payload; refused by the device.", "device", pm2, "payload", "payload")
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }

func pskNote(psk []byte) string {
	if psk != nil {
		return "psk2"
	}
	return ""
}

// ---- replay of the stored file ------------------------------------------------------------------------

// replayRefusal feeds msg to the REAL Server or Device built from the main key set and returns its error.
func replayRefusal(t *testing.T, file vectorFile, proto, receiver string, msg []byte) error {
	t.Helper()
	sPriv, sSeed, dPriv := unhex(t, file.ServerStaticPrivate), unhex(t, file.ServerEd25519Seed), unhex(t, file.DeviceStaticPrivate)
	psk := unhex(t, file.Pairing.Psk)
	pairIE, pairRE := unhex(t, file.Pairing.InitiatorEphemeralPrivate), unhex(t, file.Pairing.ResponderEphemeralPrivate)
	recIE, recRE := unhex(t, file.Reconnect.InitiatorEphemeralPrivate), unhex(t, file.Reconnect.ResponderEphemeralPrivate)
	id, err := NewServerIdentity(sPriv, sSeed)
	if err != nil {
		t.Fatal(err)
	}
	dKey, err := DeviceKeyFromPrivate(dPriv)
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)}
	switch {
	case proto == ProtocolReconnect && receiver == "server":
		srv := NewServer(id, Options{Rand: bytes.NewReader(recRE)})
		if _, err := srv.AllowDevice(dKey.Public); err != nil {
			t.Fatal(err)
		}
		_, _, err := srv.AcceptReconnect(msg)
		return err
	case proto == ProtocolReconnect && receiver == "device":
		dev, err := NewDevice(dKey, id.ServerID(), id.StaticPublic(), id.SigningPublic(), bytes.NewReader(recIE))
		if err != nil {
			t.Fatal(err)
		}
		dr, _, err := dev.StartReconnect()
		if err != nil {
			t.Fatal(err)
		}
		_, err = dr.Finish(msg)
		return err
	case proto == ProtocolPairing && receiver == "server":
		srv := NewServer(id, Options{Now: clk.Now, Rand: bytes.NewReader(append(clone(psk), pairRE...))})
		if _, err := srv.OpenPairing(); err != nil {
			t.Fatal(err)
		}
		_, _, err := srv.AcceptPairing(msg)
		return err
	case proto == ProtocolPairing && receiver == "device":
		srv := NewServer(id, Options{Now: clk.Now, Rand: bytes.NewReader(append(clone(psk), pairRE...))})
		ticket, err := srv.OpenPairing()
		if err != nil {
			t.Fatal(err)
		}
		dev, err := NewDevice(dKey, ticket.ServerID, ticket.ServerPublic, ticket.ServerSigningPublic, bytes.NewReader(pairIE))
		if err != nil {
			t.Fatal(err)
		}
		dp, _, err := dev.StartPairing(ticket.Secret)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, err = dp.Finish(msg)
		return err
	}
	t.Fatalf("unknown receiver %s/%s", proto, receiver)
	return nil
}

// Every fault is refused by the real Server or Device, and the recorded reason is what a raw Noise receiver says.
func TestVectorsV2HandshakeFaults(t *testing.T) {
	file := loadVectors(t)
	if n := len(file.V2.HandshakeFaults); n < 60 {
		t.Fatalf("only %d handshake faults in the file", n)
	}
	sPriv, dPriv := unhex(t, file.ServerStaticPrivate), unhex(t, file.DeviceStaticPrivate)
	prologue := unhex(t, file.Prologue)
	reasons := map[string]int{}
	for _, f := range file.V2.HandshakeFaults {
		t.Run(f.Name, func(t *testing.T) {
			msg := unhex(t, f.Message)
			err := replayRefusal(t, file, f.Protocol, f.Receiver, msg)
			if err == nil {
				t.Fatal("the message was accepted")
			}
			if !errors.Is(err, ErrHandshake) && !errors.Is(err, ErrEarlyData) {
				t.Fatalf("refused with %v, want ErrHandshake or ErrEarlyData", err)
			}
			if f.Reason == "payload" && f.Receiver == "server" && !errors.Is(err, ErrEarlyData) {
				t.Fatalf("a payload in message 1 must give ErrEarlyData, got %v", err)
			}
			var psk []byte
			ie, re := unhex(t, file.Reconnect.InitiatorEphemeralPrivate), unhex(t, file.Reconnect.ResponderEphemeralPrivate)
			if f.Protocol == ProtocolPairing {
				psk = unhex(t, file.Pairing.Psk)
				ie, re = unhex(t, file.Pairing.InitiatorEphemeralPrivate), unhex(t, file.Pairing.ResponderEphemeralPrivate)
			}
			got := rawReceive(t, f.Receiver, prologue, psk, sPriv, dPriv, ie, re, msg)
			switch f.Reason {
			case "length":
				if len(msg) >= map[string]int{"server": 96, "device": 48}[f.Receiver] || got == "accepted" || got == "payload" {
					t.Fatalf("length fault: %d bytes, raw receiver %q", len(msg), got)
				}
			default:
				if got != f.Reason {
					t.Fatalf("a raw Noise receiver refuses for %q, the file says %q", got, f.Reason)
				}
			}
		})
		reasons[f.Reason]++
	}
	for _, r := range []string{"auth", "dh", "length", "payload"} {
		if reasons[r] == 0 {
			t.Errorf("no fault with reason %q", r)
		}
	}
}

// Each set reproduces byte for byte through the real Server and Device from the stored keys, and is distinct from
// the main set.
func TestVectorsV2HandshakeSets(t *testing.T) {
	file := loadVectors(t)
	if len(file.V2.HandshakeSets) < 3 {
		t.Fatalf("%d handshake sets, want at least 3", len(file.V2.HandshakeSets))
	}
	seen := map[string]bool{file.ServerID: true, file.Pairing.Message1: true}
	for _, s := range file.V2.HandshakeSets {
		t.Run(s.Name, func(t *testing.T) {
			if seen[s.ServerID] || seen[s.Pairing.Message1] {
				t.Fatal("set repeats keys or messages of another set")
			}
			seen[s.ServerID], seen[s.Pairing.Message1] = true, true
			again := buildSet(t, s.Name, s.Description, unhex(t, s.ServerStaticPrivate), unhex(t, s.ServerEd25519Seed), unhex(t, s.DeviceStaticPrivate),
				unhex(t, s.Pairing.Psk), unhex(t, s.Pairing.InitiatorEphemeralPrivate), unhex(t, s.Pairing.ResponderEphemeralPrivate),
				unhex(t, s.Reconnect.InitiatorEphemeralPrivate), unhex(t, s.Reconnect.ResponderEphemeralPrivate))
			if again.Pairing.Message1 != s.Pairing.Message1 || again.Pairing.Message2 != s.Pairing.Message2 || again.Pairing.HandshakeHash != s.Pairing.HandshakeHash || again.Pairing.Sas != s.Pairing.Sas {
				t.Fatal("the IKpsk2 handshake of the set does not reproduce")
			}
			if again.Reconnect.Message1 != s.Reconnect.Message1 || again.Reconnect.Message2 != s.Reconnect.Message2 || again.Reconnect.HandshakeHash != s.Reconnect.HandshakeHash {
				t.Fatal("the IK handshake of the set does not reproduce")
			}
			if ServerID(unhex(t, s.ServerStaticPublic), unhex(t, s.ServerEd25519Public)) != s.ServerID || DeviceHash(unhex(t, s.DeviceStaticPublic)) != s.DeviceHash {
				t.Fatal("identity fields do not match the keys")
			}
		})
	}
}
