package relayclient

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaymux"
	"github.com/joinanny/aiagent/internal/relaytls"
	"github.com/joinanny/aiagent/internal/world"
)

// tlsDevice is a Go stand-in for a phone: the v2 WebSocket to the Worker, TLS 1.3 over it, a mux on top.
type tlsDevice struct {
	ws   Conn
	pipe *relaytls.Pipe
	tc   *tls.Conn
	spki string
}

func dialTLSDevice(base string, rt *TLSRuntime, cert tls.Certificate) (*tlsDevice, error) {
	h, err := relaytls.SPKIHash(cert.Certificate[0])
	if err != nil {
		return nil, err
	}
	spki := hex.EncodeToString(h[:])
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := DialDeviceV2(ctx, base, rt.ServerID(), spki)
	if err != nil {
		return nil, err
	}
	pipe := relaytls.NewPipe(func(b []byte) error {
		wctx, wcancel := context.WithTimeout(context.Background(), deviceTimeout)
		defer wcancel()
		return ws.Write(wctx, Binary, b)
	}, 512)
	go func() {
		defer pipe.Close()
		for {
			mt, b, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			if mt == Binary && !pipe.Push(b) {
				return
			}
		}
	}()
	tc := tls.Client(pipe, relaytls.ClientConfig(rt.Host.CA.Cert, rt.Host.CA.Pin(), cert, nil))
	if err := tc.HandshakeContext(ctx); err != nil {
		ws.Close()
		return nil, err
	}
	return &tlsDevice{ws: ws, pipe: pipe, tc: tc, spki: spki}, nil
}

func (d *tlsDevice) close() { d.pipe.Close(); d.ws.Close() }

// TestTLSOverRealWorker is relay v2 end to end: the real world app, the Go host started as --relay-tls does
// (StartTLS), the real local Worker on its /v2/ route, a Go device speaking TLS 1.3 with mutual authentication
// and the mux. It covers pairing with the owner's six digits, GET /me and /snapshot equal to plain HTTP, the
// token binding, and revocation. Skips unless the Worker is available; AIAGENT_REQUIRE_WRANGLER=1 fails instead.
func TestTLSOverRealWorker(t *testing.T) {
	base := startWorker(t)
	f := newWorldFix(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rt, err := StartTLS(ctx, Options{URL: base, StateDir: t.TempDir()}, FiberApp(f.app, "localhost"))
	if err != nil {
		t.Fatal(err)
	}
	f.store.OnDevicesRevoked = rt.DevicesRevoked
	bk := &stubTicketBackend{dev: f.adminDev.ID, token: f.adminTok}
	rt.Pairing.Backend = bk

	// 1. pairing: a phone with a new key, a ticket, and the owner typing the phone's code
	const ticket = "pair_QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVowMTIzNDU"
	rt.Pairing.OfferPairTicket(ticket, time.Now().Add(5*time.Minute))
	cert, err := relaytls.NewDeviceCert(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var dev *tlsDevice
	waitUntil(t, "the pairing window to open at the Worker and the device to connect", 40*time.Second, func() bool {
		d, err := dialTLSDevice(base, rt, cert)
		if err != nil {
			t.Logf("dial: %v", err)
			return false
		}
		dev = d
		return true
	})
	tr := relaytls.NewTransport(dev.tc)
	b, _ := json.Marshal(map[string]string{"op": "redeem", "ticket": ticket, "name": "Test phone"})
	if err := tr.Send(b); err != nil {
		t.Fatal(err)
	}
	sas, err := relaytls.SAS(dev.tc.ConnectionState(), []byte(ticket))
	if err != nil {
		t.Fatal(err)
	}
	var cerr error
	waitUntil(t, "the owner's confirmation", 10*time.Second, func() bool {
		if cerr = rt.Pairing.ConfirmPairSAS(sas); cerr == nil {
			return true
		}
		return false
	})
	m, err := tr.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
	}
	if json.Unmarshal(m, &reply) != nil || !reply.OK || reply.Token != f.adminTok {
		t.Fatalf("pairing reply %s", m)
	}
	dev.close()

	// 2. reconnect as an enrolled device and call the API through the mux
	waitUntil(t, "the enrolled device to connect", 40*time.Second, func() bool {
		d, err := dialTLSDevice(base, rt, cert)
		if err != nil {
			return false
		}
		dev = d
		return true
	})
	t.Cleanup(dev.close)
	mc, err := relaymux.NewConn(relaymux.RoleClient, relaytls.NewTransport(dev.tc), relaytls.NullSealer{}, relaymux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rig := &muxRig{client: mc}
	for _, path := range []string{"/me", "/snapshot"} {
		hs, hct, hb := f.http(t, path, f.adminTok)
		got, err := rig.call(t, req("GET", path, f.adminTok), nil)
		if err != nil {
			t.Fatalf("%s over relay v2: %v", path, err)
		}
		if got.Status != hs || got.Headers["content-type"] != hct || string(got.Body) != hb {
			t.Fatalf("%s: relay %d %q %q\n http  %d %q %q", path, got.Status, got.Headers["content-type"], got.Body, hs, hct, hb)
		}
	}
	if got, err := rig.call(t, req("GET", "/me", f.rootTok), nil); err != nil || got.Status != 403 || code(string(got.Body)) != CodeDeviceMismatch {
		t.Fatalf("root token: %+v %v", got, err)
	}

	// 3. revoke in the world: the live session ends and the Worker refuses the key
	if err := f.store.RevokeDevice(world.Identity{Role: world.RoleAdmin}, f.adminDev.ID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the revoked device's session to end", 15*time.Second, func() bool {
		select {
		case <-mc.Done():
			return true
		default:
			return false
		}
	})
	waitUntil(t, "the Worker to refuse the revoked key", 20*time.Second, func() bool {
		d, err := dialTLSDevice(base, rt, cert)
		if err == nil {
			d.close()
		}
		return err != nil && strings.Contains(err.Error(), "403")
	})
	if rt.Devices.Active(mustSPKI(t, cert)) {
		t.Fatal("revoked device still active at the host")
	}
}

func mustSPKI(t *testing.T, c tls.Certificate) [32]byte {
	t.Helper()
	h, err := relaytls.SPKIHash(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// stubTicketBackend stands in for the world's ticket store: one ticket, one minted token bound to the
// world device the fixture already has.
type stubTicketBackend struct {
	mu    sync.Mutex
	dev   string
	token string // the world's device token the fixture already has
	used  bool
}

func (b *stubTicketBackend) TakePairTicket(string) (func(name, platform, model string) (string, string, error), bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used {
		return nil, false
	}
	b.used = true
	return func(string, string, string) (string, string, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.dev, b.token, nil
	}, true
}

func (b *stubTicketBackend) taken() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}
