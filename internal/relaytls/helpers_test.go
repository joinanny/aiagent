package relaytls

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"net"
	"sync"
	"testing"
	"time"
)

// The host puts read deadlines on the wall clock, so the tests' "now" must not lie in the past.
var t0 = time.Now().UTC().Truncate(time.Second)

func fixedNow() time.Time { return t0 }

// relayLink joins two Pipes the way the blind Worker does: payloads cross unchanged except that their
// boundaries are re-cut at random, and everything is recorded.
type relayLink struct {
	mu  sync.Mutex
	rec bytes.Buffer
	rng *rand.Rand
}

func (l *relayLink) cross(dst *Pipe) func([]byte) error {
	return func(b []byte) error {
		l.mu.Lock()
		l.rec.Write(b)
		var parts [][]byte
		for len(b) > 0 {
			n := 1 + l.rng.Intn(len(b))
			if n > 700 {
				n = 700
			}
			parts = append(parts, b[:n])
			b = b[n:]
		}
		l.mu.Unlock()
		for _, p := range parts {
			if !dst.Push(p) {
				return errPipeFull
			}
		}
		return nil
	}
}

func (l *relayLink) transcript() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]byte(nil), l.rec.Bytes()...)
}

// newLink returns (device side, host side, link).
func newLink(t *testing.T) (dev, host *Pipe, l *relayLink) {
	t.Helper()
	l = &relayLink{rng: rand.New(rand.NewSource(7))}
	dev = NewPipe(nil, 4096)
	host = NewPipe(nil, 4096)
	dev.send = l.cross(host)
	host.send = l.cross(dev)
	// a closed end is seen as a closed connection by the other end, like the relay's close
	go func() { <-host.Done(); dev.Close() }()
	go func() { <-dev.Done(); host.Close() }()
	t.Cleanup(func() { dev.Close(); host.Close() })
	return dev, host, l
}

type fixture struct {
	host    *Host
	devices *DeviceStore
	pairing *Pairing
	srv     *Server
	backend *fakeBackend
	// runtime records the sessions the Runtime hook served.
	mu      sync.Mutex
	served  []string
	serving chan string
}

type fakeBackend struct {
	mu     sync.Mutex
	tokens map[string]bool
	minted int
}

func (b *fakeBackend) TakePairTicket(ticket string) (func(name, platform, model string) (string, string, error), bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.tokens[ticket] {
		return nil, false
	}
	delete(b.tokens, ticket)
	return func(name, platform, model string) (string, string, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.minted++
		return "dev_" + hex.EncodeToString([]byte{byte(b.minted)}), "tok_secret_" + hex.EncodeToString([]byte{byte(b.minted)}), nil
	}, true
}

const ticketA = "pair_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
const ticketB = "pair_BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	host, err := LoadOrCreateHost(dir, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{host: host, devices: ds, backend: &fakeBackend{tokens: map[string]bool{ticketA: true, ticketB: true}}, serving: make(chan string, 8)}
	f.pairing = &Pairing{Backend: f.backend, Host: host, Devices: ds, Now: fixedNow}
	f.srv = &Server{Host: host, Devices: ds, Pairing: f.pairing, Now: fixedNow, HandshakeTimeout: 3 * time.Second}
	f.srv.Runtime = func(ctx context.Context, spki string, c net.Conn) {
		f.serving <- spki
		// echo one message through the framing, then wait for the end of the session
		tr := NewTransport(c)
		for {
			m, err := tr.Recv()
			if err != nil {
				return
			}
			if tr.Send(append([]byte("echo:"), m...)) != nil {
				return
			}
		}
	}
	t.Cleanup(func() { time.Sleep(0) })
	return f
}

// connect runs a device (client) against the host's Handle over a re-chunking link.
func (f *fixture) connect(t *testing.T, cfg *tls.Config) (*tls.Conn, <-chan error, *relayLink, error) {
	t.Helper()
	dev, hostSide, l := newLink(t)
	done := make(chan error, 1)
	go func() { done <- f.srv.Handle(context.Background(), hostSide, nil) }()
	tc := tls.Client(dev, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := tc.HandshakeContext(ctx)
	return tc, done, l, err
}

func (f *fixture) clientCfg(t *testing.T, dev tls.Certificate) *tls.Config {
	t.Helper()
	return ClientConfig(f.host.CA.Cert, f.host.CA.Pin(), dev, fixedNow)
}

func newDevice(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	c, err := NewDeviceCert(t0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := SPKIHash(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return c, hex.EncodeToString(h[:])
}

func (f *fixture) enroll(t *testing.T, spki, token string) {
	t.Helper()
	if err := f.devices.Put(spki, Device{DeviceID: "dev1", Name: "phone", TokenHash: sha256Hex(token)}); err != nil {
		t.Fatal(err)
	}
}

func sendJSON(t *testing.T, tr *Transport, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if err := tr.Send(b); err != nil {
		t.Fatal(err)
	}
}

func parseCert(t *testing.T, der []byte) *x509.Certificate {
	t.Helper()
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func sha256Hex(s string) string {
	h := sha256Sum([]byte(s))
	return hex.EncodeToString(h[:])
}
