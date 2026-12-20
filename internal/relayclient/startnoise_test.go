package relayclient

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

func noApp(context.Context, Request) (Response, error) { return Response{}, context.Canceled }

// Behaviour 9: StartNoise rejects bad options before touching the state dir, and a good one starts the
// client in its own goroutine (an unreachable relay never delays the caller), persists the identity and the
// allowlist in the state dir, and routes a world-side revoke to the relay device.
func TestStartNoiseValidatesThenStartsWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	for name, o := range map[string]Options{
		"no url":   {StateDir: dir},
		"echo too": {URL: "ws://127.0.0.1:1", StateDir: dir, Echo: true},
		"bad url":  {URL: "http://x.example.com", StateDir: dir},
		"no state": {URL: "ws://127.0.0.1:1"},
		"bad id":   {URL: "ws://127.0.0.1:1", StateDir: dir, ServerID: "NOT-THE-ID"},
	} {
		if rt, err := StartNoise(context.Background(), o, noApp); err == nil || rt != nil {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	if _, err := StartNoise(context.Background(), Options{URL: "ws://127.0.0.1:1", StateDir: dir}, nil); err == nil {
		t.Error("nil app accepted")
	}
	// a server id that is not the identity's own is refused (it would name a room nobody can reach)
	if rt, err := StartNoise(context.Background(), Options{URL: "ws://127.0.0.1:1", StateDir: t.TempDir(), ServerID: testID}, noApp); err == nil || rt != nil {
		t.Error("a server id that is not the identity's was accepted")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("rejected options left files in the state dir: %v", ents)
	}

	ctx, cancel := context.WithCancel(context.Background())
	began := time.Now()
	rt, err := StartNoise(ctx, Options{URL: "ws://127.0.0.1:1", StateDir: dir, Stream: noApp}, noApp)
	if err != nil || rt == nil {
		t.Fatalf("StartNoise: %v", err)
	}
	if rt.Handler.Bridge.Stream == nil {
		t.Fatal("the stream app (GET /events, A6) is not handed to the bridge")
	}
	if time.Since(began) > time.Second {
		t.Fatal("StartNoise blocked on an unreachable relay")
	}
	defer cancel()
	for _, f := range []string{relaycrypto.IdentityFileName} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	// the server id is the identity's own, and a matching --relay-server-id is accepted
	id, _ := relaycrypto.LoadOrCreateServerIdentity(dir)
	if rt.ServerID() != id.ServerID() {
		t.Fatalf("server id %q, identity %q", rt.ServerID(), id.ServerID())
	}

	// a world-side revoke of the device's token revokes the relay device bound to it
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	h, err := rt.Server.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: "eeeeeeeeeeee", Name: "x", TokenHash: sha("tok")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, relaycrypto.DeviceStoreFile)); err != nil {
		t.Fatalf("the allowlist is not persisted in the state dir: %v", err)
	}
	rt.DevicesRevoked([]string{"eeeeeeeeeeee"})
	if rt.Server.IsAllowed(h) || rt.Store.CheckBinding(h, "tok") == nil {
		t.Fatal("device still allowed after its token was revoked")
	}
}
