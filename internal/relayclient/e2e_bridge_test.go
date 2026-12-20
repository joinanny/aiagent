package relayclient

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/relaymux"
	"github.com/hotkhwan/aiagent/internal/world"
)

// wsTransport is the device's relaymux.Transport over the relay WebSocket.
type wsTransport struct{ c Conn }

func (w wsTransport) Send(m []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	return w.c.Write(ctx, Binary, m)
}

func (w wsTransport) Recv() ([]byte, error) {
	for {
		t, b, err := w.c.Read(context.Background())
		if err != nil {
			return nil, io.EOF
		}
		if t == Binary {
			return b, nil
		}
	}
}

func (w wsTransport) Close() error { return w.c.Close() }

// TestBridgeOverRealWorker is slice A5 end to end: the real world app, the Go server started as --relay-noise
// does (StartNoise), the real local Worker (wrangler dev --local), a Go test device speaking Noise IK and the
// mux. GET /me and GET /snapshot return what plain HTTP returns, and a revoked device's next request fails.
// Skips unless the Worker is available; AIAGENT_REQUIRE_WRANGLER=1 makes that a failure.
func TestBridgeOverRealWorker(t *testing.T) {
	base := startWorker(t)
	f := newWorldFix(t)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	rt, err := StartNoise(ctx, Options{URL: base, StateDir: dir}, FiberApp(f.app, "localhost"))
	if err != nil {
		t.Fatal(err)
	}
	f.store.OnDevicesRevoked = rt.DevicesRevoked
	t.Cleanup(cancel)

	k, _ := relaycrypto.GenerateDeviceKey(nil)
	if _, err := rt.Server.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: f.adminDev.ID, Name: f.adminDev.Name, TokenHash: f.adminDev.Hash}); err != nil {
		t.Fatal(err)
	}
	rt.Client.NotifyDevicesChanged()
	dev, err := relaycrypto.NewDevice(k, rt.ServerID(), mustPub(t, dir), mustSign(t, dir), nil)
	if err != nil {
		t.Fatal(err)
	}

	var td *testDevice
	waitUntil(t, "the device to connect through the Worker", 40*time.Second, func() bool {
		x, err := dialDevice(base, rt.ServerID(), dev, nil)
		if err != nil {
			return false
		}
		if err := x.handshake(); err != nil {
			x.close()
			return false
		}
		td = x
		return true
	})
	t.Cleanup(td.close)
	mc, err := relaymux.NewConn(relaymux.RoleClient, wsTransport{td.conn}, td.sess, relaymux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rig := &muxRig{client: mc}

	for _, path := range []string{"/me", "/snapshot"} {
		hs, hct, hb := f.http(t, path, f.adminTok)
		got, err := rig.call(t, req("GET", path, f.adminTok), nil)
		if err != nil {
			t.Fatalf("%s over the relay: %v", path, err)
		}
		if got.Status != hs || got.Headers["content-type"] != hct || string(got.Body) != hb {
			t.Fatalf("%s: relay %d %q %q\n http  %d %q %q", path, got.Status, got.Headers["content-type"], got.Body, hs, hct, hb)
		}
	}
	// the root admin token is refused over the relay even though HTTP would take it
	if got, err := rig.call(t, req("GET", "/me", f.rootTok), nil); err != nil || got.Status != 403 || code(string(got.Body)) != CodeDeviceMismatch {
		t.Fatalf("root token: %+v %v", got, err)
	}
	if got, err := rig.call(t, req("GET", "/tokens", f.adminTok), nil); err != nil || got.Status != 404 || code(string(got.Body)) != CodeRoute {
		t.Fatalf("not-allowlisted route: %+v %v", got, err)
	}

	// revoke the phone in the world: the hook revokes the relay device, the session ends, the next request fails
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
	if got, err := rig.call(t, req("GET", "/me", f.adminTok), nil); err == nil && got.Status == 200 {
		t.Fatalf("revoked device served: %+v", got)
	}
	if rt.Server.IsAllowed(dev.Hash()) {
		t.Fatal("revoked device still allowed at the server")
	}
}

func mustPub(t *testing.T, dir string) []byte {
	t.Helper()
	id, err := relaycrypto.LoadOrCreateServerIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	return id.StaticPublic()
}

func mustSign(t *testing.T, dir string) []byte {
	t.Helper()
	id, err := relaycrypto.LoadOrCreateServerIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	return id.SigningPublic()
}
