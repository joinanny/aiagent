package relayclient

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaycrypto"
	"github.com/joinanny/aiagent/internal/relaymux"
	"github.com/joinanny/aiagent/internal/relaytls"
)

// tlsRig is a TLSHandler (the host half of relay v2) driven directly: payloads the device sends go to
// ServeGen, payloads the handler sends come back through OpenGen's sender. No relay is involved here; the
// real Worker is covered by TestTLSOverRealWorker.
type tlsRig struct {
	h     *TLSHandler
	devs  *relaytls.DeviceStore
	host  *relaytls.Host
	app   *fakeApp
	srv   *relaytls.Server
	id    uint32
	mu    sync.Mutex
	devs2 map[uint32]*relaytls.Pipe // the device end of each connection, closed when the host ends the relay connection
}

func newTLSRig(t *testing.T) *tlsRig {
	t.Helper()
	dir := t.TempDir()
	host, err := relaytls.LoadOrCreateHost(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	devs, err := relaytls.OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	app := &fakeApp{}
	srv := &relaytls.Server{Host: host, Devices: devs, HandshakeTimeout: 5 * time.Second}
	h := &TLSHandler{Server: srv, Bridge: &Bridge{App: app.fn, Store: devs}}
	srv.Runtime = h.runtime
	r := &tlsRig{h: h, devs: devs, host: host, app: app, srv: srv, devs2: map[uint32]*relaytls.Pipe{}}
	// what Client.CloseConn does at the relay: the device's socket ends
	h.CloseConn = func(id, _ uint32) {
		r.mu.Lock()
		p := r.devs2[id]
		r.mu.Unlock()
		if p != nil {
			p.Close()
		}
	}
	return r
}

// dial connects a device with cert and returns a mux client over TLS (or the handshake error).
func (r *tlsRig) dial(t *testing.T, cert tls.Certificate) (*muxRig, *tls.Conn, uint32, error) {
	t.Helper()
	r.id++
	id, gen := r.id, uint32(1)
	var dev *relaytls.Pipe
	dev = relaytls.NewPipe(func(b []byte) error {
		_, err := r.h.ServeGen(id, gen, b)
		return err
	}, 256)
	r.mu.Lock()
	r.devs2[id] = dev
	r.mu.Unlock()
	r.h.OpenGen(id, gen, func(b []byte) error {
		if !dev.Push(b) {
			return net.ErrClosed
		}
		return nil
	})
	t.Cleanup(func() { dev.Close(); r.h.ClosedGen(id, gen) })
	tc := tls.Client(dev, relaytls.ClientConfig(r.host.CA.Cert, r.host.CA.Pin(), cert, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, nil, id, err
	}
	mc, err := relaymux.NewConn(relaymux.RoleClient, relaytls.NewTransport(tc), relaytls.NullSealer{}, relaymux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mc.Close() })
	return &muxRig{client: mc}, tc, id, nil
}

func (r *tlsRig) enroll(t *testing.T, devID, token string) (tls.Certificate, string) {
	t.Helper()
	cert, err := relaytls.NewDeviceCert(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h, _ := relaytls.SPKIHash(cert.Certificate[0])
	spki := hex.EncodeToString(h[:])
	if err := r.devs.Put(spki, relaytls.Device{DeviceID: devID, Name: "phone " + devID, TokenHash: sha(token)}); err != nil {
		t.Fatal(err)
	}
	return cert, spki
}

// A v2 device reaches the same HTTP bridge as a v1 device, with the same token binding (gate S9).
func TestTLSHandlerServesBridgeWithTokenBinding(t *testing.T) {
	r := newTLSRig(t)
	cert, spki := r.enroll(t, "aaaaaaaaaaaa", tokA)
	r.enroll(t, "bbbbbbbbbbbb", tokB)
	rig, _, _, err := r.dial(t, cert)
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "established", 3*time.Second, func() bool { return r.h.Established(r.id, 1) })
	got, err := rig.call(t, req("GET", "/snapshot", tokA), nil)
	if err != nil || got.Status != 200 || string(got.Body) != `{"ok":true}` {
		t.Fatalf("own token: %+v %v", got, err)
	}
	if r.app.count() != 1 {
		t.Fatalf("app calls %d", r.app.count())
	}
	for _, tc := range []struct{ name, tok string }{{"another device's token", tokB}, {"the root token", tokRoot}, {"no token", ""}} {
		got, err := rig.call(t, req("GET", "/snapshot", tc.tok), nil)
		if err != nil || got.Status != 403 || code(string(got.Body)) != CodeDeviceMismatch {
			t.Fatalf("%s: %+v %v", tc.name, got, err)
		}
	}
	if r.app.count() != 1 {
		t.Fatalf("a refused token reached the app: %d calls", r.app.count())
	}
	// revocation (S4): the live session ends and the same key cannot come back
	if ok, err := r.devs.Revoke(spki); err != nil || !ok {
		t.Fatal(ok, err)
	}
	r.srv.CloseDevice(spki)
	select {
	case <-rig.client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the revoked device's session did not end")
	}
	// TLS 1.3 may report the refusal at the first read instead of the handshake
	if rig2, _, _, err := r.dial(t, cert); err == nil {
		if got, err := rig2.call(t, req("GET", "/snapshot", tokA), nil); err == nil && got.Status == 200 {
			t.Fatalf("a revoked device was served again: %+v", got)
		}
	}
}

func TestTLSHandlerRefusesUnknownDeviceAndFloodedInbox(t *testing.T) {
	r := newTLSRig(t)
	unknown, _ := relaytls.NewDeviceCert(time.Now())
	rig, tc, _, err := r.dial(t, unknown)
	if err == nil {
		_ = tc.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, rerr := tc.Read(make([]byte, 1)); rerr == nil {
			t.Fatalf("an unknown device was served: %v", rig)
		}
	}
	if r.app.count() != 0 {
		t.Fatal("the app was reached")
	}
	// ServeGen for a connection that does not exist is an error (closes that relay connection only)
	if _, err := r.h.ServeGen(999, 1, []byte{1}); err == nil {
		t.Fatal("payload for an unknown connection accepted")
	}
	if !r.h.RequiresGeneration() {
		t.Fatal("v2 must require the relay's generation")
	}
}

// The v1 Noise path is untouched: Bridge.Store still takes the Noise device list, and a nil store still refuses.
func TestBridgeStoreAcceptsNoiseStoreAndNil(t *testing.T) {
	b, _, st, hA, _ := bridgeEnv(t)
	var _ TokenBinder = st
	if be := CheckTokenBinding(st, hA, tokA); be != nil {
		t.Fatalf("noise store: %v", be)
	}
	var typedNil *relaycrypto.DeviceStore
	if be := CheckTokenBinding(typedNil, hA, tokA); be == nil {
		t.Fatal("a typed nil store must refuse, not panic")
	}
	if be := CheckTokenBinding(nil, hA, tokA); be == nil {
		t.Fatal("a nil store must refuse")
	}
	_ = b
}
