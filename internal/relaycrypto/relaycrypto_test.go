package relaycrypto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock is a test clock the server reads through Options.Now.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestServer(t *testing.T) (*Server, *fakeClock) {
	t.Helper()
	id, err := GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	return NewServer(id, Options{Now: clk.Now}), clk
}

func newTestDevice(t *testing.T, ticket PairingTicket) *Device {
	t.Helper()
	key, err := GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewDevice(key, ticket.ServerID, ticket.ServerPublic, ticket.ServerSigningPublic, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// pairedState is what a successful pair + confirm leaves behind.
type pairedState struct {
	dev     *Device
	devSess *Session
	srvSess *Session
}

func pairAndConfirm(t *testing.T, srv *Server) pairedState {
	t.Helper()
	ticket, err := srv.OpenPairing()
	if err != nil {
		t.Fatal(err)
	}
	dev := newTestDevice(t, ticket)
	dp, msg1, err := dev.StartPairing(ticket.Secret)
	if err != nil {
		t.Fatal(err)
	}
	msg2, sp, err := srv.AcceptPairing(msg1)
	if err != nil {
		t.Fatalf("AcceptPairing: %v", err)
	}
	devSess, sas, confirmFrame, err := dp.Finish(msg2)
	if err != nil {
		t.Fatalf("device Finish: %v", err)
	}
	if err := sp.Complete(confirmFrame); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	srvSess, err := srv.Confirm(sp.DeviceHash(), sas)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	return pairedState{dev: dev, devSess: devSess, srvSess: srvSess}
}

func reconnect(t *testing.T, srv *Server, dev *Device) (*Session, *Session, error) {
	t.Helper()
	dr, msg1, err := dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	msg2, srvSess, err := srv.AcceptReconnect(msg1)
	if err != nil {
		return nil, nil, err
	}
	devSess, err := dr.Finish(msg2)
	if err != nil {
		t.Fatalf("device reconnect Finish: %v", err)
	}
	return devSess, srvSess, nil
}

func exchange(t *testing.T, a, b *Session, msg string) {
	t.Helper()
	ct, err := a.Seal([]byte(msg))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if bytes.Contains(ct, []byte(msg)) {
		t.Fatalf("ciphertext contains plaintext")
	}
	pt, err := b.Open(ct)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if string(pt) != msg {
		t.Fatalf("got %q, want %q", pt, msg)
	}
}

// --- identity -------------------------------------------------------------

func TestServerIDIsSelfCertifying(t *testing.T) {
	a, _ := GenerateServerIdentity(nil)
	b, _ := GenerateServerIdentity(nil)
	re := regexp.MustCompile(`^[a-z2-7]{26}$`)
	if !re.MatchString(a.ServerID()) {
		t.Fatalf("serverId %q does not match %s", a.ServerID(), re)
	}
	// Recompute from the definition, independently of ServerID().
	h := sha256.New()
	h.Write([]byte("aiagent-server-id-v1\x00"))
	h.Write(a.StaticPublic())
	h.Write(a.SigningPublic())
	want := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(h.Sum(nil)))[:26]
	if a.ServerID() != want {
		t.Fatalf("serverId %q, want %q = base32(SHA-256(label || x25519Pub || ed25519Pub))[:26]", a.ServerID(), want)
	}
	if a.ServerID() != ServerID(a.StaticPublic(), a.SigningPublic()) {
		t.Fatal("ServerID() and ServerID(x, ed) disagree")
	}
	if a.ServerID() == b.ServerID() {
		t.Fatal("two identities share a serverId")
	}
	// Each key changes the id on its own.
	if ServerID(a.StaticPublic(), b.SigningPublic()) == a.ServerID() || ServerID(b.StaticPublic(), a.SigningPublic()) == a.ServerID() {
		t.Fatal("serverId does not depend on both public keys")
	}
}

func TestLoadOrCreateServerIdentityPersists0600(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	first, err := LoadOrCreateServerIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, IdentityFileName))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("identity file mode %v, want 0600", st.Mode().Perm())
	}
	again, err := LoadOrCreateServerIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again.ServerID() != first.ServerID() || !bytes.Equal(again.SigningPublic(), first.SigningPublic()) {
		t.Fatal("reloaded identity differs from the stored one")
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".relay-identity-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

func TestLoadServerIdentityRefusesLooseMode(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOrCreateServerIdentity(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, IdentityFileName), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateServerIdentity(dir); err == nil {
		t.Fatal("a group/other-readable identity file was accepted")
	}
}

func TestRelayChallenge(t *testing.T) {
	id, _ := GenerateServerIdentity(nil)
	challenge := []byte("relay-nonce-0123456789abcdef")
	sig := id.SignRelayChallenge(challenge)
	if err := VerifyRelayChallenge(id.ServerID(), id.StaticPublic(), id.SigningPublic(), challenge, sig); err != nil {
		t.Fatalf("valid challenge rejected: %v", err)
	}
	other, _ := GenerateServerIdentity(nil)
	if err := VerifyRelayChallenge(other.ServerID(), id.StaticPublic(), id.SigningPublic(), challenge, sig); !errors.Is(err, ErrServerIDMismatch) {
		t.Fatalf("serverId that does not match the keys: got %v, want ErrServerIDMismatch", err)
	}
	if err := VerifyRelayChallenge(id.ServerID(), id.StaticPublic(), id.SigningPublic(), []byte("other"), sig); err == nil {
		t.Fatal("signature over a different challenge was accepted")
	}
}

// TestSquatterWithOwnSigningKeyIsRejected: the victim's X25519 key is public
// (it is in every pairing link). A squatter that pairs it with ITS OWN
// Ed25519 key must fail both the relay challenge and the device's check,
// because serverId hashes both public keys.
func TestSquatterWithOwnSigningKeyIsRejected(t *testing.T) {
	victim, _ := GenerateServerIdentity(nil)
	squatter, _ := GenerateServerIdentity(nil)
	challenge := []byte("relay-nonce")
	// Best effort for the squatter: sign the victim's serverId and X25519 key
	// with its own Ed25519 key, and present that Ed25519 key.
	msg := relayChallengeMessage(victim.ServerID(), victim.StaticPublic(), squatter.SigningPublic(), challenge)
	sig := ed25519.Sign(squatter.sign, msg)
	if err := VerifyRelayChallenge(victim.ServerID(), victim.StaticPublic(), squatter.SigningPublic(), challenge, sig); !errors.Is(err, ErrServerIDMismatch) {
		t.Fatalf("squatter at relay: got %v, want ErrServerIDMismatch", err)
	}
	// Claiming the victim's Ed25519 key instead needs the victim's private key.
	msg = relayChallengeMessage(victim.ServerID(), victim.StaticPublic(), victim.SigningPublic(), challenge)
	sig = ed25519.Sign(squatter.sign, msg)
	if err := VerifyRelayChallenge(victim.ServerID(), victim.StaticPublic(), victim.SigningPublic(), challenge, sig); err == nil {
		t.Fatal("signature by the squatter's key accepted for the victim's Ed25519 key")
	}
	// A pairing link carrying the victim's id and X25519 key with the
	// squatter's Ed25519 key is refused by the device.
	key, _ := GenerateDeviceKey(nil)
	if _, err := NewDevice(key, victim.ServerID(), victim.StaticPublic(), squatter.SigningPublic(), nil); !errors.Is(err, ErrServerIDMismatch) {
		t.Fatalf("squatter link at device: got %v, want ErrServerIDMismatch", err)
	}
}

// --- positive paths -------------------------------------------------------

func TestPairConfirmAndExchangeFrames(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	exchange(t, p.devSess, p.srvSess, `{"id":1,"method":"GET","path":"/api/health"}`)
	exchange(t, p.srvSess, p.devSess, `{"id":1,"status":200}`)
	exchange(t, p.devSess, p.srvSess, "second frame")
	if !srv.IsAllowed(p.dev.Hash()) {
		t.Fatal("confirmed device is not on the allowlist")
	}
	if !bytes.Equal(p.devSess.HandshakeHash(), p.srvSess.HandshakeHash()) {
		t.Fatal("handshake hashes differ")
	}
}

func TestReconnectWithIK(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	devSess, srvSess, err := reconnect(t, srv, p.dev)
	if err != nil {
		t.Fatalf("IK reconnect of an allowed device failed: %v", err)
	}
	exchange(t, devSess, srvSess, "hello again")
	exchange(t, srvSess, devSess, "welcome back")
}

// --- pairing negatives ----------------------------------------------------

func TestPairingWrongSecretFails(t *testing.T) {
	srv, _ := newTestServer(t)
	ticket, _ := srv.OpenPairing()
	dev := newTestDevice(t, ticket)
	wrong := bytes.Repeat([]byte{7}, 32)
	dp, msg1, err := dev.StartPairing(wrong)
	if err != nil {
		t.Fatal(err)
	}
	msg2, sp, err := srv.AcceptPairing(msg1)
	if err != nil {
		t.Fatalf("server cannot tell a wrong P from msg1 under psk2, AcceptPairing should answer: %v", err)
	}
	if _, _, _, err := dp.Finish(msg2); !errors.Is(err, ErrHandshake) {
		t.Fatalf("device Finish with wrong P: got %v, want ErrHandshake", err)
	}
	// A device without P cannot produce a valid key-confirmation frame.
	if err := sp.Complete([]byte("forged confirmation frame........")); err == nil {
		t.Fatal("forged confirmation accepted")
	}
	if srv.IsAllowed(dev.Hash()) {
		t.Fatal("device with wrong P was allowed")
	}
	if _, err := srv.Confirm(dev.Hash(), "000000"); err == nil {
		t.Fatal("Confirm succeeded for a device that never completed pairing")
	}
}

func TestPairingExpiredSecretFails(t *testing.T) {
	srv, clk := newTestServer(t)
	ticket, _ := srv.OpenPairing()
	if got := ticket.ExpiresAt.Sub(clk.Now()); got != PairingWindow {
		t.Fatalf("pairing window %v, want %v", got, PairingWindow)
	}
	clk.Advance(PairingWindow)
	dev := newTestDevice(t, ticket)
	_, msg1, _ := dev.StartPairing(ticket.Secret)
	if _, _, err := srv.AcceptPairing(msg1); !errors.Is(err, ErrNoPairing) {
		t.Fatalf("expired P: got %v, want ErrNoPairing", err)
	}
}

func TestPairingSecretReusedFails(t *testing.T) {
	t.Run("after success", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ticket, _ := srv.OpenPairing()
		dev := newTestDevice(t, ticket)
		_, msg1, _ := dev.StartPairing(ticket.Secret)
		if _, _, err := srv.AcceptPairing(msg1); err != nil {
			t.Fatal(err)
		}
		dev2 := newTestDevice(t, ticket)
		_, msg1b, _ := dev2.StartPairing(ticket.Secret)
		if _, _, err := srv.AcceptPairing(msg1b); !errors.Is(err, ErrNoPairing) {
			t.Fatalf("second use of P: got %v, want ErrNoPairing", err)
		}
	})
	t.Run("after a failed attempt", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ticket, _ := srv.OpenPairing()
		if _, _, err := srv.AcceptPairing([]byte("garbage, not a noise message")); err == nil {
			t.Fatal("garbage msg1 accepted")
		}
		dev := newTestDevice(t, ticket)
		_, msg1, _ := dev.StartPairing(ticket.Secret)
		if _, _, err := srv.AcceptPairing(msg1); !errors.Is(err, ErrNoPairing) {
			t.Fatalf("P after a failed attempt: got %v, want ErrNoPairing", err)
		}
	})
	t.Run("new ticket replaces the old", func(t *testing.T) {
		srv, _ := newTestServer(t)
		old, _ := srv.OpenPairing()
		if _, err := srv.OpenPairing(); err != nil {
			t.Fatal(err)
		}
		dev := newTestDevice(t, old)
		dp, msg1, _ := dev.StartPairing(old.Secret)
		msg2, _, err := srv.AcceptPairing(msg1)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := dp.Finish(msg2); err == nil {
			t.Fatal("a superseded P still paired")
		}
	})
}

func TestSASMismatchNeverAddsDevice(t *testing.T) {
	srv, _ := newTestServer(t)
	ticket, _ := srv.OpenPairing()
	dev := newTestDevice(t, ticket)
	dp, msg1, _ := dev.StartPairing(ticket.Secret)
	msg2, sp, err := srv.AcceptPairing(msg1)
	if err != nil {
		t.Fatal(err)
	}
	_, sas, confirmFrame, err := dp.Finish(msg2)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(sas) {
		t.Fatalf("SAS %q is not 6 digits", sas)
	}
	if err := sp.Complete(confirmFrame); err != nil {
		t.Fatal(err)
	}
	wrong := "000000"
	if sas == wrong {
		wrong = "000001"
	}
	if _, err := srv.Confirm(dev.Hash(), wrong); !errors.Is(err, ErrSASMismatch) {
		t.Fatalf("wrong SAS: got %v, want ErrSASMismatch", err)
	}
	if srv.IsAllowed(dev.Hash()) {
		t.Fatal("device added despite SAS mismatch")
	}
	// One attempt only: the right SAS afterwards must not rescue it.
	if _, err := srv.Confirm(dev.Hash(), sas); err == nil {
		t.Fatal("correct SAS accepted after a mismatch")
	}
	if _, _, err := reconnect(t, srv, dev); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("IK after SAS mismatch: got %v, want ErrNotAllowed", err)
	}
}

func TestUnconfirmedDeviceCannotIK(t *testing.T) {
	srv, clk := newTestServer(t)
	ticket, _ := srv.OpenPairing()
	dev := newTestDevice(t, ticket)
	dp, msg1, _ := dev.StartPairing(ticket.Secret)
	msg2, sp, _ := srv.AcceptPairing(msg1)
	_, sas, confirmFrame, err := dp.Finish(msg2)
	if err != nil {
		t.Fatal(err)
	}
	if err := sp.Complete(confirmFrame); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reconnect(t, srv, dev); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("unconfirmed IK: got %v, want ErrNotAllowed", err)
	}
	// Unconfirmed devices expire with the pairing window.
	clk.Advance(PairingWindow)
	if _, err := srv.Confirm(dev.Hash(), sas); !errors.Is(err, ErrPairingExpired) {
		t.Fatalf("Confirm after window: got %v, want ErrPairingExpired", err)
	}
	if srv.IsAllowed(dev.Hash()) {
		t.Fatal("expired pending device was allowed")
	}
}

func TestRevokedDeviceCannotIK(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	devSess, srvSess, err := reconnect(t, srv, p.dev)
	if err != nil {
		t.Fatal(err)
	}
	if !srv.Revoke(p.dev.Hash()) {
		t.Fatal("Revoke reported the device unknown")
	}
	if _, _, err := reconnect(t, srv, p.dev); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("revoked IK: got %v, want ErrNotAllowed", err)
	}
	// Live sessions end at once too, not just future handshakes.
	for name, s := range map[string]*Session{"pairing": p.srvSess, "reconnect": srvSess} {
		if _, err := s.Seal([]byte("x")); !errors.Is(err, ErrSessionClosed) {
			t.Fatalf("%s server session after revoke: got %v, want ErrSessionClosed", name, err)
		}
	}
	ct, _ := devSess.Seal([]byte("still there?"))
	if _, err := srvSess.Open(ct); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("Open on revoked session: got %v, want ErrSessionClosed", err)
	}
}

func TestDeviceRejectsServerIDMismatch(t *testing.T) {
	real, _ := GenerateServerIdentity(nil)
	other, _ := GenerateServerIdentity(nil)
	key, _ := GenerateDeviceKey(nil)
	if _, err := NewDevice(key, other.ServerID(), real.StaticPublic(), real.SigningPublic(), nil); !errors.Is(err, ErrServerIDMismatch) {
		t.Fatalf("mismatched serverId: got %v, want ErrServerIDMismatch", err)
	}
	if _, err := NewDevice(key, real.ServerID(), other.StaticPublic(), real.SigningPublic(), nil); !errors.Is(err, ErrServerIDMismatch) {
		t.Fatalf("swapped X25519 key: got %v, want ErrServerIDMismatch", err)
	}
	if _, err := NewDevice(key, real.ServerID(), real.StaticPublic()[:31], real.SigningPublic(), nil); err == nil {
		t.Fatal("short server key accepted")
	}
	if _, err := NewDevice(key, real.ServerID(), real.StaticPublic(), real.SigningPublic()[:31], nil); err == nil {
		t.Fatal("short signing key accepted")
	}
	d, err := NewDevice(key, real.ServerID(), real.StaticPublic(), real.SigningPublic(), nil)
	if err != nil {
		t.Fatalf("matching link refused: %v", err)
	}
	if !bytes.Equal(d.ServerSigningPublic(), real.SigningPublic()) {
		t.Fatal("device does not pin the server's Ed25519 key")
	}
}

// --- transport negatives --------------------------------------------------

func TestTamperedFrameRejected(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	ct, _ := p.devSess.Seal([]byte("rm -rf nothing"))
	ct[len(ct)/2] ^= 0x01
	if _, err := p.srvSess.Open(ct); !errors.Is(err, ErrFrameAuth) {
		t.Fatalf("tampered frame: got %v, want ErrFrameAuth", err)
	}
	// Fail closed: the session is dead after an authentication failure.
	good, _ := p.devSess.Seal([]byte("next"))
	if _, err := p.srvSess.Open(good); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("after tamper: got %v, want ErrSessionClosed", err)
	}
}

func TestReplayedFrameRejected(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	ct, _ := p.devSess.Seal([]byte("delete session 7"))
	if _, err := p.srvSess.Open(ct); err != nil {
		t.Fatal(err)
	}
	if _, err := p.srvSess.Open(ct); !errors.Is(err, ErrFrameAuth) {
		t.Fatalf("replayed frame: got %v, want ErrFrameAuth", err)
	}
}

func TestReorderedFrameRejected(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	first, _ := p.devSess.Seal([]byte("one"))
	second, _ := p.devSess.Seal([]byte("two"))
	_ = first
	if _, err := p.srvSess.Open(second); !errors.Is(err, ErrFrameAuth) {
		t.Fatalf("reordered frame: got %v, want ErrFrameAuth", err)
	}
}

func TestReflectedFrameRejected(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	ct, _ := p.devSess.Seal([]byte("to server"))
	// A relay bouncing the device's own frame back must not decrypt.
	if _, err := p.devSess.Open(ct); !errors.Is(err, ErrFrameAuth) {
		t.Fatalf("reflected frame: got %v, want ErrFrameAuth", err)
	}
}

func TestFrameOver64KiBRejected(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	if MaxFrameLen > 64*1024 {
		t.Fatalf("MaxFrameLen %d exceeds 64 KiB", MaxFrameLen)
	}
	if _, err := p.devSess.Seal(make([]byte, MaxPlaintextLen+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized plaintext: got %v, want ErrFrameTooLarge", err)
	}
	ct, err := p.devSess.Seal(make([]byte, MaxPlaintextLen))
	if err != nil {
		t.Fatalf("max-size plaintext refused: %v", err)
	}
	if len(ct) != MaxFrameLen {
		t.Fatalf("max frame is %d bytes, want %d", len(ct), MaxFrameLen)
	}
	if _, err := p.srvSess.Open(ct); err != nil {
		t.Fatalf("max-size frame refused: %v", err)
	}
	if _, err := p.srvSess.Open(make([]byte, 64*1024+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("frame > 64 KiB: got %v, want ErrFrameTooLarge", err)
	}
}

// TestReplayedFirstIKMessage answers reviewer question 7.1. IK's first
// message is 0-RTT: it carries no freshness from the server, so a relay that
// recorded it can replay it and the server WILL answer with a new msg2. What
// stops this mattering: (1) the server refuses any 0-RTT payload, so a replay
// triggers no action; (2) the replayer lacks the device's ephemeral and
// static private keys, so it cannot read msg2 or any server frame, and
// cannot produce a single frame the server accepts.
func TestReplayedFirstIKMessage(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	dr, msg1, _ := p.dev.StartReconnect()
	msg2, srvSess, err := srv.AcceptReconnect(msg1)
	if err != nil {
		t.Fatal(err)
	}
	devSess, err := dr.Finish(msg2)
	if err != nil {
		t.Fatal(err)
	}
	exchange(t, devSess, srvSess, "genuine")

	// The relay replays msg1 later.
	_, replaySess, err := srv.AcceptReconnect(msg1)
	if err != nil {
		t.Fatalf("documented property changed: replayed IK msg1 now refused (%v); update the doc", err)
	}
	// The replayer can only resend frames it has seen; they fail on the new keys.
	seen, _ := devSess.Seal([]byte("captured frame"))
	if _, err := replaySess.Open(seen); !errors.Is(err, ErrFrameAuth) {
		t.Fatalf("captured frame on replayed session: got %v, want ErrFrameAuth", err)
	}
	// What the server sends on the replayed session is unreadable to the original keys.
	out, _ := (func() ([]byte, error) {
		_, s2, _ := srv.AcceptReconnect(msg1)
		return s2.Seal([]byte("secret reply"))
	})()
	if _, err := devSess.Open(out); err == nil {
		t.Fatal("old session decrypted a frame from a replayed handshake")
	}

	// 0-RTT data is refused outright, so a replay cannot carry an action.
	if _, _, err := srv.AcceptReconnect(p.dev.unsafeReconnectWithEarlyData(t, []byte("POST /api/x"))); !errors.Is(err, ErrEarlyData) {
		t.Fatalf("IK msg1 with payload: got %v, want ErrEarlyData", err)
	}
}

// TestConcurrentTrafficAndRevoke gives -race something to check: frames
// flow both ways on several goroutines while the device is revoked.
func TestConcurrentTrafficAndRevoke(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	frames := make(chan []byte, 64)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { // device -> server sender
		defer wg.Done()
		defer close(frames)
		for i := 0; i < 50; i++ {
			ct, err := p.devSess.Seal([]byte("tick"))
			if err != nil {
				return
			}
			frames <- ct
		}
	}()
	go func() { // server receiver
		defer wg.Done()
		for ct := range frames {
			if _, err := p.srvSess.Open(ct); err != nil && !errors.Is(err, ErrSessionClosed) {
				t.Errorf("Open: %v", err)
			}
		}
	}()
	go func() { // server sender, then revoke
		defer wg.Done()
		for i := 0; i < 20; i++ {
			_, _ = p.srvSess.Seal([]byte("tock"))
			_ = srv.IsAllowed(p.dev.Hash())
		}
		srv.Revoke(p.dev.Hash())
	}()
	wg.Wait()
	if _, err := p.srvSess.Seal([]byte("x")); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("after concurrent revoke: got %v, want ErrSessionClosed", err)
	}
}

// AllowDevice is the pre-provisioned allowlist entry used by the relay T1
// slice (no pairing). It must admit exactly the key given, refuse malformed
// keys, and be undone by Revoke.
func TestAllowDeviceProvisionsAllowlist(t *testing.T) {
	id, err := GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(id, Options{})
	devKey, _ := GenerateDeviceKey(nil)
	otherKey, _ := GenerateDeviceKey(nil)

	if _, err := srv.AllowDevice([]byte("short")); err == nil {
		t.Fatal("a key that is not 32 bytes must be refused")
	}
	dh, err := srv.AllowDevice(devKey.Public)
	if err != nil {
		t.Fatal(err)
	}
	if dh != DeviceHash(devKey.Public) || !srv.IsAllowed(dh) {
		t.Fatal("device not on the allowlist after AllowDevice")
	}

	dev, _ := NewDevice(devKey, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	rc, m1, _ := dev.StartReconnect()
	m2, sess, err := srv.AcceptReconnect(m1)
	if err != nil {
		t.Fatalf("provisioned device refused: %v", err)
	}
	if _, err := rc.Finish(m2); err != nil || sess == nil {
		t.Fatalf("device finish: %v", err)
	}

	other, _ := NewDevice(otherKey, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	_, om1, _ := other.StartReconnect()
	if _, _, err := srv.AcceptReconnect(om1); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("device that was never provisioned: got %v, want ErrNotAllowed", err)
	}

	srv.Revoke(dh)
	_, m1b, _ := dev.StartReconnect()
	if _, _, err := srv.AcceptReconnect(m1b); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("after Revoke: got %v, want ErrNotAllowed", err)
	}
}
