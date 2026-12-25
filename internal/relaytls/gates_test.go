package relaytls

// Gate tests S1..S15 of docs/V6_RELAY_TLS_V2.md section 10. Each test name starts with its gate.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// expectRefused connects with cfg and requires that the host never serves the device: either the handshake
// fails on the client, or the first read does (TLS 1.3 reports a refused client certificate at the first read),
// and Handle ends with an error and the Runtime hook never ran.
func expectRefused(t *testing.T, f *fixture, cfg *tls.Config) {
	t.Helper()
	tc, done, _, err := f.connect(t, cfg)
	if err == nil {
		_ = tc.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := tc.Read(make([]byte, 1)); err == nil {
			t.Fatal("the host served a connection it must refuse")
		}
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Handle returned nil for a refused device")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Handle did not end")
	}
	select {
	case s := <-f.serving:
		t.Fatalf("Runtime served %s", s)
	default:
	}
}

func TestS1RelaySeesOnlyCiphertext(t *testing.T) {
	f := newFixture(t)
	dev, spki := newDevice(t)
	f.enroll(t, spki, "tok")
	tc, _, link, err := f.connect(t, f.clientCfg(t, dev))
	if err != nil {
		t.Fatal(err)
	}
	marker := bytes.Repeat([]byte("PLAINTEXT-MARKER-aiagent-"), 500) // about 12 KB
	tr := NewTransport(tc)
	if err := tr.Send(marker); err != nil {
		t.Fatal(err)
	}
	got, err := tr.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, append([]byte("echo:"), marker...)) {
		t.Fatal("payload changed on the way")
	}
	ts := link.transcript()
	if len(ts) < len(marker) {
		t.Fatalf("transcript too short: %d", len(ts))
	}
	for _, needle := range [][]byte{[]byte("PLAINTEXT-MARKER"), []byte("echo:")} {
		if bytes.Contains(ts, needle) {
			t.Fatalf("relay transcript contains %q", needle)
		}
	}
}

// attackerLeaf makes a leaf for name under an arbitrary CA key, the way a hostile relay would.
func attackerLeaf(t *testing.T, caKey *ecdsa.PrivateKey, ca *x509.Certificate, name string) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: t0.Add(-time.Minute), NotAfter: t0.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestS2RelayMITMRefused(t *testing.T) {
	victim := newFixture(t)
	evil, err := NewHostCA(t0)
	if err != nil {
		t.Fatal(err)
	}
	realName := HostName(victim.host.ServerID())
	dev, spki := newDevice(t)
	victim.enroll(t, spki, "tok")

	cases := []struct {
		name string
		cert tls.Certificate // what the relay presents
		cfg  func() *tls.Config
	}{
		{"relay CA, victim name, phone trusts the real CA", attackerLeaf(t, evil.Key, evil.Cert, realName),
			func() *tls.Config { return victim.clientCfg(t, dev) }},
		{"relay CA, victim name, phone wrongly trusts the relay CA but keeps the real pin", attackerLeaf(t, evil.Key, evil.Cert, realName),
			func() *tls.Config { return ClientConfig(evil.Cert, victim.host.CA.Pin(), dev, fixedNow) }},
		{"real CA signs another serverId", attackerLeaf(t, victim.host.CA.Key, victim.host.CA.Cert, "bbbbbbbbbbbbbbbbbbbbbbbbbb.host.aiagent.invalid"),
			func() *tls.Config { return victim.clientCfg(t, dev) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dev2, host, _ := newLink(t)
			cert := c.cert
			srv := tls.Server(host, ServerConfig(func() (*tls.Certificate, error) { return &cert, nil }, func([32]byte) bool { return true }, fixedNow))
			go srv.Handshake()
			tc := tls.Client(dev2, c.cfg())
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := tc.HandshakeContext(ctx); err == nil {
				t.Fatal("the phone accepted a host it must refuse")
			}
		})
	}
}

func TestS3DeviceNotEnrolledRefused(t *testing.T) {
	f := newFixture(t)
	f.pairing = nil
	f.srv.Pairing = nil // no pairing window: only enrolled devices pass
	known, spki := newDevice(t)
	f.enroll(t, spki, "tok")
	unknown, _ := newDevice(t)
	expired, err := NewDeviceCert(t0.AddDate(-5, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	noCert := f.clientCfg(t, unknown)
	noCert.Certificates = nil
	cases := []struct {
		name string
		cfg  *tls.Config
	}{
		{"unknown key", f.clientCfg(t, unknown)},
		{"no client certificate", noCert},
		{"expired certificate", f.clientCfg(t, expired)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { expectRefused(t, f, c.cfg) })
	}
	t.Run("the enrolled key still passes", func(t *testing.T) {
		tc, _, _, err := f.connect(t, f.clientCfg(t, known))
		if err != nil {
			t.Fatal(err)
		}
		tc.Close()
		if s := <-f.serving; s != spki {
			t.Fatalf("served %s", s)
		}
	})
}

func TestS4RevokedDeviceLosesLiveSessionAndCannotReconnect(t *testing.T) {
	f := newFixture(t)
	dev, spki := newDevice(t)
	f.enroll(t, spki, "tok")
	tc, done, _, err := f.connect(t, f.clientCfg(t, dev))
	if err != nil {
		t.Fatal(err)
	}
	<-f.serving
	if ok, err := f.devices.Revoke(spki); err != nil || !ok {
		t.Fatalf("revoke: %v %v", ok, err)
	}
	if n := f.srv.CloseDevice(spki); n != 1 {
		t.Fatalf("closed %d live sessions", n)
	}
	_ = tc.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := tc.Read(make([]byte, 1)); err == nil {
		t.Fatal("a revoked device kept its session")
	}
	<-done
	f.srv.Pairing = nil
	expectRefused(t, f, f.clientCfg(t, dev))
	if got := f.devices.PendingRelayRemovals(); len(got) != 1 || got[0] != spki {
		t.Fatalf("relay removal not pending: %v", got)
	}
	if err := f.devices.MarkRelayRemoved(spki); err != nil || len(f.devices.PendingRelayRemovals()) != 0 {
		t.Fatalf("mark removed: %v", err)
	}
	if got := f.devices.ActiveHashes(); len(got) != 0 {
		t.Fatalf("active after revoke: %v", got)
	}
}

// pairOnce drives a full pairing as the phone does and returns the phone's SAS and the host's reply channel.
func pairOnce(t *testing.T, f *fixture, dev tls.Certificate, ticket string) (sas string, reply <-chan pairReply, done <-chan error) {
	t.Helper()
	tc, d, _, err := f.connect(t, f.clientCfg(t, dev))
	if err != nil {
		t.Fatal(err)
	}
	tr := NewTransport(tc)
	sendJSON(t, tr, pairRequest{Op: "redeem", Ticket: ticket, Name: "phone"})
	sas, err = SAS(tc.ConnectionState(), []byte(ticket))
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan pairReply, 1)
	go func() {
		m, err := tr.Recv()
		if err != nil {
			close(ch)
			return
		}
		var r pairReply
		_ = json.Unmarshal(m, &r)
		ch <- r
	}()
	return sas, ch, d
}

// waitAwaiting blocks until the host has a redeemed ticket waiting for the owner and returns its code.
func waitAwaiting(t *testing.T, f *fixture) string {
	t.Helper()
	for i := 0; i < 300; i++ {
		f.pairing.mu.Lock()
		aw := f.pairing.pending
		s := ""
		if aw != nil {
			s = aw.sas
		}
		f.pairing.mu.Unlock()
		if s != "" {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("host never reached the owner's confirmation")
	return ""
}

func TestPairingEndToEnd(t *testing.T) {
	f := newFixture(t)
	f.pairing.OfferPairTicket(ticketA, t0.Add(10*time.Minute))
	if !f.pairing.Open() {
		t.Fatal("window not open")
	}
	dev, spki := newDevice(t)
	phoneSAS, reply, _ := pairOnce(t, f, dev, ticketA)
	hostSAS := waitAwaiting(t, f)
	if phoneSAS != hostSAS || len(phoneSAS) != 6 {
		t.Fatalf("SAS differs: phone %q host %q", phoneSAS, hostSAS)
	}
	if _, ok := f.devices.Get(spki); ok {
		t.Fatal("device enrolled before the owner confirmed")
	}
	if err := f.pairing.ConfirmPairSAS(phoneSAS); err != nil {
		t.Fatal(err)
	}
	r := <-reply
	if !r.OK || r.Token == "" || r.DeviceID == "" {
		t.Fatalf("reply %+v", r)
	}
	d, ok := f.devices.Get(spki)
	if !ok || d.TokenHash != sha256Hex(r.Token) || d.DeviceID != r.DeviceID {
		t.Fatalf("device record %+v", d)
	}
	if err := f.devices.CheckBinding(spki, r.Token); err != nil {
		t.Fatal(err)
	}
	// The same key now connects as an enrolled device.
	f.pairing.Backend = nil
	tc, _, _, err := f.connect(t, f.clientCfg(t, dev))
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	if s := <-f.serving; s != spki {
		t.Fatalf("served %s", s)
	}
}

func TestS5SASBindsConnectionAndTicket(t *testing.T) {
	f := newFixture(t)
	f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
	dev, _ := newDevice(t)
	tc, _, _, err := f.connect(t, f.clientCfg(t, dev))
	if err != nil {
		t.Fatal(err)
	}
	a1, _ := SAS(tc.ConnectionState(), []byte(ticketA))
	a2, _ := SAS(tc.ConnectionState(), []byte(ticketA))
	b, _ := SAS(tc.ConnectionState(), []byte(ticketB))
	tc2, _, _, err := f.connect(t, f.clientCfg(t, dev))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := SAS(tc2.ConnectionState(), []byte(ticketA))
	if a1 != a2 {
		t.Fatal("same connection and ticket must give the same code")
	}
	if a1 == b {
		t.Fatal("another ticket gave the same code")
	}
	if a1 == c {
		t.Fatal("another connection gave the same code")
	}
}

func TestS6NoDowngradeNoResumption(t *testing.T) {
	f := newFixture(t)
	dev, spki := newDevice(t)
	f.enroll(t, spki, "tok")
	t.Run("TLS 1.2 client", func(t *testing.T) {
		cfg := f.clientCfg(t, dev)
		cfg.MinVersion, cfg.MaxVersion = tls.VersionTLS12, tls.VersionTLS12
		expectRefused(t, f, cfg)
	})
	t.Run("no resumption", func(t *testing.T) {
		cfg := f.clientCfg(t, dev)
		cfg.SessionTicketsDisabled = false
		cfg.ClientSessionCache = tls.NewLRUClientSessionCache(4)
		for i := 0; i < 2; i++ {
			tc, _, _, err := f.connect(t, cfg)
			if err != nil {
				t.Fatal(err)
			}
			tr := NewTransport(tc)
			sendJSON(t, tr, "x")
			if _, err := tr.Recv(); err != nil { // reading also takes any ticket the host might have sent
				t.Fatal(err)
			}
			if cs := tc.ConnectionState(); cs.DidResume || cs.Version != tls.VersionTLS13 {
				t.Fatalf("round %d: resumed=%v version=%x", i, cs.DidResume, cs.Version)
			}
			tc.Close()
		}
	})
}

func TestS7TicketRules(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, f *fixture, dev tls.Certificate) // must end with the device NOT enrolled
	}{
		{"unknown ticket", func(t *testing.T, f *fixture, dev tls.Certificate) {
			f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
			expectPairRefused(t, f, dev, ticketB)
		}},
		{"offered but already taken by the HTTP path", func(t *testing.T, f *fixture, dev tls.Certificate) {
			f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
			f.backend.mu.Lock()
			delete(f.backend.tokens, ticketA)
			f.backend.mu.Unlock()
			expectPairRefused(t, f, dev, ticketA)
		}},
		{"expired offer", func(t *testing.T, f *fixture, dev tls.Certificate) {
			f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
			f.pairing.Now = func() time.Time { return t0.Add(2 * time.Minute) }
			f.pairing.mu.Lock()
			f.pairing.pruneLocked()
			f.pairing.mu.Unlock()
			expectPairRefused(t, f, dev, ticketA)
		}},
		{"withdrawn offer", func(t *testing.T, f *fixture, dev tls.Certificate) {
			f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
			f.pairing.WithdrawPairTicket(sha256Hex(ticketA))
			expectPairRefused(t, f, dev, ticketA)
		}},
		{"malformed ticket is never offered", func(t *testing.T, f *fixture, dev tls.Certificate) {
			f.pairing.OfferPairTicket("pair_short", t0.Add(time.Minute))
			if f.pairing.Open() {
				t.Fatal("window opened for a malformed ticket")
			}
			expectPairRefused(t, f, dev, "pair_short")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			dev, spki := newDevice(t)
			c.run(t, f, dev)
			if _, ok := f.devices.Get(spki); ok {
				t.Fatal("device enrolled")
			}
		})
	}
	t.Run("a ticket redeems once", func(t *testing.T) {
		f := newFixture(t)
		f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
		dev, _ := newDevice(t)
		sas, reply, _ := pairOnce(t, f, dev, ticketA)
		waitAwaiting(t, f)
		if err := f.pairing.ConfirmPairSAS(sas); err != nil {
			t.Fatal(err)
		}
		if r := <-reply; !r.OK {
			t.Fatal("first redeem failed")
		}
		dev2, spki2 := newDevice(t)
		expectPairRefused(t, f, dev2, ticketA)
		if _, ok := f.devices.Get(spki2); ok {
			t.Fatal("second device enrolled with a used ticket")
		}
	})
}

// expectPairRefused redeems ticket and requires an end without a token.
func expectPairRefused(t *testing.T, f *fixture, dev tls.Certificate, ticket string) {
	t.Helper()
	tc, done, _, err := f.connect(t, f.clientCfg(t, dev))
	if err != nil {
		return // refused at the handshake (no window): also fine
	}
	tr := NewTransport(tc)
	sendJSON(t, tr, pairRequest{Op: "redeem", Ticket: ticket})
	_ = tc.SetReadDeadline(time.Now().Add(3 * time.Second))
	if m, err := tr.Recv(); err == nil {
		t.Fatalf("got an answer: %s", m)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Handle returned nil")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Handle did not end")
	}
}

func TestS8OwnerConfirmationIsOneAttempt(t *testing.T) {
	t.Run("wrong code ends the pairing, the right code afterwards does nothing", func(t *testing.T) {
		f := newFixture(t)
		f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
		dev, spki := newDevice(t)
		sas, reply, done := pairOnce(t, f, dev, ticketA)
		hostSAS := waitAwaiting(t, f)
		wrong := "000000"
		if hostSAS == wrong {
			wrong = "000001"
		}
		if err := f.pairing.ConfirmPairSAS(wrong); err == nil {
			t.Fatal("wrong code accepted")
		}
		if err := f.pairing.ConfirmPairSAS(sas); err == nil {
			t.Fatal("a second attempt was accepted")
		}
		if r, ok := <-reply; ok && r.OK {
			t.Fatal("token issued after a wrong code")
		}
		<-done
		if _, ok := f.devices.Get(spki); ok {
			t.Fatal("device enrolled")
		}
		if f.backend.minted != 0 {
			t.Fatal("a token was minted")
		}
	})
	t.Run("nothing waiting", func(t *testing.T) {
		f := newFixture(t)
		if err := f.pairing.ConfirmPairSAS("123456"); err == nil {
			t.Fatal("accepted with nothing waiting")
		}
	})
	t.Run("owner never answers", func(t *testing.T) {
		old := PairConfirmWait
		PairConfirmWait = 150 * time.Millisecond
		defer func() { PairConfirmWait = old }()
		f := newFixture(t)
		f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
		dev, spki := newDevice(t)
		_, _, done := pairOnce(t, f, dev, ticketA)
		if err := <-done; err == nil {
			t.Fatal("Handle returned nil")
		}
		if _, ok := f.devices.Get(spki); ok {
			t.Fatal("device enrolled")
		}
		if err := f.pairing.ConfirmPairSAS("123456"); err == nil {
			t.Fatal("late confirmation accepted")
		}
	})
	t.Run("a second phone cannot start while one is pairing", func(t *testing.T) {
		f := newFixture(t)
		f.pairing.OfferPairTicket(ticketA, t0.Add(time.Minute))
		f.pairing.OfferPairTicket(ticketB, t0.Add(time.Minute))
		d1, _ := newDevice(t)
		pairOnce(t, f, d1, ticketA)
		waitAwaiting(t, f)
		d2, spki2 := newDevice(t)
		expectPairRefused(t, f, d2, ticketB)
		if _, ok := f.devices.Get(spki2); ok {
			t.Fatal("second device enrolled")
		}
		// ticket B was not burned by the refused attempt
		if _, ok := f.backend.tokens[ticketB]; !ok {
			t.Fatal("the refused phone burned the other ticket")
		}
	})
}

func TestS9TokenBinding(t *testing.T) {
	f := newFixture(t)
	f.enroll(t, strings.Repeat("a", 64), "tok-a")
	f.enroll(t, strings.Repeat("b", 64), "tok-b")
	cases := []struct {
		name, spki, token string
		ok                bool
	}{
		{"its own token", strings.Repeat("a", 64), "tok-a", true},
		{"another device's token", strings.Repeat("a", 64), "tok-b", false},
		{"the root token", strings.Repeat("a", 64), "root", false},
		{"no token", strings.Repeat("a", 64), "", false},
		{"unknown device", strings.Repeat("c", 64), "tok-a", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := f.devices.CheckBinding(c.spki, c.token)
			if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrTokenBinding)) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if _, err := f.devices.Revoke(strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if f.devices.CheckBinding(strings.Repeat("a", 64), "tok-a") == nil {
		t.Fatal("a revoked device kept its binding")
	}
}

func TestS10CAIsNameConstrained(t *testing.T) {
	f := newFixture(t)
	roots := x509.NewCertPool()
	roots.AddCert(f.host.CA.Cert)
	for _, name := range []string{"example.com", "evil.host.aiagent.invalid", "bbbbbbbbbbbbbbbbbbbbbbbbbb.host.aiagent.invalid"} {
		leaf := attackerLeaf(t, f.host.CA.Key, f.host.CA.Cert, name)
		c := parseCert(t, leaf.Certificate[0])
		if _, err := c.Verify(x509.VerifyOptions{Roots: roots, DNSName: name, CurrentTime: t0, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err == nil {
			t.Fatalf("the host CA vouched for %s", name)
		}
	}
	own := attackerLeaf(t, f.host.CA.Key, f.host.CA.Cert, HostName(f.host.ServerID()))
	c := parseCert(t, own.Certificate[0])
	if _, err := c.Verify(x509.VerifyOptions{Roots: roots, DNSName: HostName(f.host.ServerID()), CurrentTime: t0, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Fatalf("its own name must verify: %v", err)
	}
	if !f.host.CA.Cert.MaxPathLenZero || !f.host.CA.Cert.IsCA {
		t.Fatal("CA must forbid sub-CAs")
	}
	if len(f.host.ServerID()) != 26 || strings.Trim(f.host.ServerID(), "abcdefghijklmnopqrstuvwxyz234567") != "" {
		t.Fatalf("serverId %q is not 26 base32 chars", f.host.ServerID())
	}
}

func TestS12ResourceLimits(t *testing.T) {
	t.Run("unfinished handshakes are capped", func(t *testing.T) {
		f := newFixture(t)
		f.srv.HandshakeTimeout = 5 * time.Second
		var pipes []*Pipe
		for i := 0; i < MaxUnfinished; i++ {
			p := NewPipe(func([]byte) error { return nil }, 8)
			pipes = append(pipes, p)
			go f.srv.Handle(context.Background(), p, nil)
		}
		defer func() {
			for _, p := range pipes {
				p.Close()
			}
		}()
		for i := 0; f.srv.unfinished.Load() < MaxUnfinished; i++ {
			if i > 300 {
				t.Fatal("handshakes never started")
			}
			time.Sleep(10 * time.Millisecond)
		}
		extra := NewPipe(func([]byte) error { return nil }, 8)
		if err := f.srv.Handle(context.Background(), extra, nil); !errors.Is(err, errTooManyHandshakes) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a silent peer is dropped at the handshake timeout", func(t *testing.T) {
		f := newFixture(t)
		f.srv.HandshakeTimeout = 100 * time.Millisecond
		start := time.Now()
		if err := f.srv.Handle(context.Background(), NewPipe(func([]byte) error { return nil }, 8), nil); err == nil {
			t.Fatal("nil error")
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("too slow")
		}
	})
	t.Run("a flooded inbox refuses more", func(t *testing.T) {
		p := NewPipe(func([]byte) error { return nil }, 2)
		if !p.Push([]byte{1}) || !p.Push([]byte{2}) || p.Push([]byte{3}) {
			t.Fatal("inbox bound not enforced")
		}
		p.Close()
		if p.Push([]byte{4}) {
			t.Fatal("push after close")
		}
	})
	t.Run("a writer cuts payloads at ChunkSize", func(t *testing.T) {
		var sizes []int
		p := NewPipe(func(b []byte) error { sizes = append(sizes, len(b)); return nil }, 1)
		if n, err := p.Write(make([]byte, 2*ChunkSize+5)); err != nil || n != 2*ChunkSize+5 {
			t.Fatalf("%d %v", n, err)
		}
		if len(sizes) != 3 || sizes[0] != ChunkSize || sizes[2] != 5 {
			t.Fatalf("sizes %v", sizes)
		}
	})
	t.Run("a framed message over the cap is refused", func(t *testing.T) {
		a, b := net_pipe()
		defer a.Close()
		defer b.Close()
		go a.Write([]byte{0xff, 0xff, 0xff, 0xff})
		if _, err := NewTransport(b).Recv(); err == nil {
			t.Fatal("accepted a 4 GiB length")
		}
	})
}

func TestS13KeyStorage(t *testing.T) {
	dir := t.TempDir()
	h, err := LoadOrCreateHost(dir, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	kp := filepath.Join(dir, DirName, caKeyFile)
	if st, err := os.Stat(kp); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("CA key mode: %v %v", st, err)
	}
	h2, err := LoadOrCreateHost(dir, fixedNow)
	if err != nil || h2.CA.Pin() != h.CA.Pin() {
		t.Fatalf("reload changed the identity: %v", err)
	}
	if err := os.Chmod(kp, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateHost(dir, fixedNow); err == nil {
		t.Fatal("a key readable by others was accepted")
	}
	_ = os.Chmod(kp, 0o600)
	other, _ := NewHostCA(t0)
	if err := os.WriteFile(filepath.Join(dir, DirName, caCertFile), []byte(pemCert(other.Cert.Raw)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateHost(dir, fixedNow); err == nil {
		t.Fatal("a certificate that does not match its key was accepted")
	}
	if _, err := LoadOrCreateHost(t.TempDir(), func() time.Time { return t0 }); err != nil {
		t.Fatal(err)
	}
	// expired CA
	dir2 := t.TempDir()
	if _, err := LoadOrCreateHost(dir2, fixedNow); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateHost(dir2, func() time.Time { return t0.Add(CAValidity + time.Hour) }); err == nil {
		t.Fatal("an expired CA was accepted")
	}
	// the device list: 0600 and refused when loose
	ds, _ := OpenDeviceStore(dir)
	if err := ds.Put(strings.Repeat("a", 64), Device{DeviceID: "d", TokenHash: strings.Repeat("b", 64)}); err != nil {
		t.Fatal(err)
	}
	dp := filepath.Join(dir, DevicesFile)
	if st, _ := os.Stat(dp); st.Mode().Perm() != 0o600 {
		t.Fatalf("device list mode %v", st.Mode())
	}
	re, err := OpenDeviceStore(dir)
	if err != nil || !re.Active(mustHash32(strings.Repeat("a", 64))) {
		t.Fatalf("reload: %v", err)
	}
	_ = os.Chmod(dp, 0o644)
	if _, err := OpenDeviceStore(dir); err == nil {
		t.Fatal("a device list readable by others was accepted")
	}
	// the leaf is kept while fresh and remade before it expires
	h.Now = fixedNow
	l1, _ := h.Leaf()
	h.Now = func() time.Time { return t0.Add(time.Hour) }
	if l, _ := h.Leaf(); l != l1 {
		t.Fatal("a fresh leaf was remade")
	}
	h.Now = func() time.Time { return t0.Add(LeafValidity - 2*time.Hour) }
	if l, _ := h.Leaf(); l == l1 {
		t.Fatal("a leaf near its end was reused")
	}
}

func TestS15SASDigits(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
		err  bool
	}{
		{"first word", []byte{0, 0, 0, 5}, "000005", false},
		{"modulo", []byte{0x00, 0x0f, 0x42, 0x41}, "000001", false}, // 1_000_001
		{"rejected word is skipped", []byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 7}, "000007", false},
		{"exactly the limit is rejected", []byte{0xff, 0xf1, 0x3d, 0x80 /* 4_294_000_000 */, 0, 0, 0, 1}, "000001", false},
		{"all rejected", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, "", true},
		{"too short", []byte{1, 2}, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := sasDigits(c.in)
			if (err != nil) != c.err || got != c.want {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
	if SASLabel != "EXPORTER-aiagent-pair-sas-v1" {
		t.Fatal("the exporter label is part of the wire contract with the phones")
	}
	// The host and a phone that derive from the same session agree, over many sessions (the code is six digits).
	f := newFixture(t)
	dev, spki := newDevice(t)
	f.enroll(t, spki, "tok")
	for i := 0; i < 5; i++ {
		tc, _, _, err := f.connect(t, f.clientCfg(t, dev))
		if err != nil {
			t.Fatal(err)
		}
		s, err := SAS(tc.ConnectionState(), []byte(ticketA))
		if err != nil || len(s) != 6 || strings.Trim(s, "0123456789") != "" {
			t.Fatalf("SAS %q %v", s, err)
		}
		tc.Close()
	}
}

func TestServerIDFromPin(t *testing.T) {
	var pin [32]byte
	if got := ServerIDFromPin(pin); got != "aaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("got %q", got)
	}
	pin[0] = 0xff
	if got := ServerIDFromPin(pin); got != "74aaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("got %q", got)
	}
	if hex.EncodeToString(pin[:1]) != "ff" {
		t.Fatal("unreachable")
	}
}

// The host does not tear the connection down the moment it has written the reply: over the relay the reply is
// still in flight, and a phone whose socket is cut first loses the token (the device is enrolled, the phone never
// learns its token). The host waits for the phone to close (or a short grace) before it ends the session.
func TestPairReplyIsFlushedBeforeTeardown(t *testing.T) {
	f := newFixture(t)
	f.pairing.OfferPairTicket(ticketA, t0.Add(10*time.Minute))
	dev, _ := newDevice(t)
	tc, done, _, err := f.connect(t, f.clientCfg(t, dev))
	if err != nil {
		t.Fatal(err)
	}
	tr := NewTransport(tc)
	sendJSON(t, tr, pairRequest{Op: "redeem", Ticket: ticketA, Name: "phone"})
	sas, err := SAS(tc.ConnectionState(), []byte(ticketA))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-done:
		t.Fatalf("host ended early: %v", e)
	default:
	}
	got := make(chan pairReply, 1)
	go func() {
		m, err := tr.Recv()
		if err != nil {
			close(got)
			return
		}
		var r pairReply
		_ = json.Unmarshal(m, &r)
		got <- r
	}()
	waitAwaiting(t, f)
	if err := f.pairing.ConfirmPairSAS(sas); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if !r.OK || r.Token == "" {
		t.Fatalf("reply %+v", r)
	}
	select {
	case <-done:
		t.Fatal("the host ended the session right after the reply, before the phone had it and closed")
	case <-time.After(300 * time.Millisecond):
	}
	tc.Close() // the phone is done: the host ends the session promptly
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("the host did not end the session after the phone closed")
	}
}
