package relayclient

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// staleConn drops the allow and deny control messages once frozen: a relay that never hears about revocations,
// so its allow list stays as it was.
type staleConn struct {
	Conn
	frozen *atomic.Bool
}

func (c staleConn) Write(ctx context.Context, t MsgType, b []byte) error {
	if t == Text && c.frozen.Load() && (strings.Contains(string(b), `"op":"allow"`) || strings.Contains(string(b), `"op":"deny"`)) {
		return nil
	}
	return c.Conn.Write(ctx, t, b)
}

func waitUntil(t *testing.T, what string, within time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestRevokeOverRealWorker is slice A4 against the real Worker (wrangler dev --local): revoke closes the live
// session at once, the next handshake is refused, and the server refuses the next IK even when the relay's
// allow list is stale. Skips unless the Worker is available; AIAGENT_REQUIRE_WRANGLER=1 makes that a failure.
func TestRevokeOverRealWorker(t *testing.T) {
	base := startWorker(t)
	const token = "a4-device-token-0123"

	id, _ := relaycrypto.GenerateServerIdentity(nil)
	st, err := relaycrypto.OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	h := &NoiseHandler{Server: srv, Token: token}
	mk := func(devID string) *relaycrypto.Device {
		k, _ := relaycrypto.GenerateDeviceKey(nil)
		if _, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: devID, Name: "Phone " + devID, TokenHash: tokenHashHex(token + devID)}); err != nil {
			t.Fatal(err)
		}
		d, err := relaycrypto.NewDevice(k, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	devA, devB := mk("aaaaaaaaaaaa"), mk("bbbbbbbbbbbb")

	var frozen atomic.Bool
	c := &Client{
		URL: base, ServerID: id.ServerID(), KeyPath: filepath.Join(t.TempDir(), "relay-server.key"),
		Handler: h, AllowFn: st.ActiveHashes, Revocations: st,
	}
	c.Dial = func(ctx context.Context, url string, hd httpHeader) (Conn, error) {
		conn, err := dialWebSocket(ctx, url, hd)
		if err != nil {
			return nil, err
		}
		return staleConn{conn, &frozen}, nil
	}
	h.CloseConn = c.CloseConn
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	revoker := &DeviceRevoker{Store: st, Handler: h, Notify: c.NotifyDevicesChanged}

	// connect retries until the server socket and its allow list have reached the Worker
	connectDev := func(d *relaycrypto.Device) *testDevice {
		var td *testDevice
		waitUntil(t, "device "+d.Hash()[:8]+" to connect", 30*time.Second, func() bool {
			x, err := dialDevice(base, id.ServerID(), d, nil)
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
		return td
	}
	req := FrameRequest{Method: "GET", Path: "/snapshot", Headers: map[string]string{"X-Aiagent-Token": token}}

	t.Run("revoke closes the live session and the relay refuses the next connection", func(t *testing.T) {
		a := connectDev(devA)
		if r, err := a.send(req); err != nil || r.Status != 200 {
			t.Fatalf("before revoke: %+v, %v", r, err)
		}
		revoker.DevicesRevoked([]string{"aaaaaaaaaaaa"})
		if err := a.expectClosed(10 * time.Second); err != nil {
			t.Fatalf("live session after revoke: %v", err)
		}
		if _, err := a.send(req); err == nil {
			t.Fatal("a request on the revoked device's session was answered")
		}
		waitUntil(t, "the relay to refuse the revoked device", 15*time.Second, func() bool {
			x, err := dialDevice(base, id.ServerID(), devA, nil)
			if err == nil {
				x.close()
				return false
			}
			return true
		})
		waitUntil(t, "the relay's confirmation to be recorded", 15*time.Second, func() bool { return len(st.PendingRelayRemovals()) == 0 })
		if srv.IsAllowed(devA.Hash()) {
			t.Fatal("still allowed at the server")
		}
	})

	t.Run("the server refuses the next IK even when the relay's allow list is stale", func(t *testing.T) {
		b := connectDev(devB)
		if r, err := b.send(req); err != nil || r.Status != 200 {
			t.Fatalf("before revoke: %+v, %v", r, err)
		}
		frozen.Store(true) // from now on the relay hears neither allow nor deny
		revoker.DevicesRevoked([]string{"bbbbbbbbbbbb"})
		if err := b.expectClosed(10 * time.Second); err != nil {
			t.Fatalf("live session after revoke: %v", err)
		}
		// the relay still lists device B, so the WebSocket opens, but the server answers nothing
		x, err := dialDevice(base, id.ServerID(), devB, nil)
		if err != nil {
			t.Fatalf("the relay should still admit B (its allow list is stale): %v", err)
		}
		defer x.close()
		if err := x.handshake(); err == nil {
			t.Fatal("a revoked device completed a Noise handshake through a stale relay")
		}
		if len(st.PendingRelayRemovals()) != 1 {
			t.Fatalf("pending = %v, want device B still waiting for the relay", st.PendingRelayRemovals())
		}
	})
}
