package relayclient

import (
	"context"
	"testing"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/world"
)

// bridgeStatus runs one request through the bridge and returns status, content-type and body.
func bridgeGet(t *testing.T, b *Bridge, hash, path, tok string) (int, string, string) {
	t.Helper()
	r := b.Do(context.Background(), hash, req("GET", path, tok), false)
	return r.Status, r.Header["content-type"], readBody(t, r)
}

// Parity: the bridge runs the same handler chain, so for every allowlisted route the status, content-type and
// body are byte-identical to a normal HTTP request with the same token.
func TestBridgeParityWithHTTP(t *testing.T) {
	f := newWorldFix(t)
	st, err := relaycrypto.OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hAdmin := f.bind(t, st, f.adminDev)
	hUser := f.bind(t, st, f.userDev)
	b := &Bridge{App: FiberApp(f.app, "localhost"), Store: st}

	for _, c := range []struct {
		who, path, tok, hash string
	}{
		{"admin phone", "/me", f.adminTok, hAdmin},
		{"admin phone", "/snapshot", f.adminTok, hAdmin},
		{"user phone", "/me", f.userTok, hUser},
		{"user phone", "/snapshot", f.userTok, hUser},
	} {
		t.Run(c.who+c.path, func(t *testing.T) {
			hs, hct, hb := f.http(t, c.path, c.tok)
			bs, bct, bb := bridgeGet(t, b, c.hash, c.path, c.tok)
			if hs != 200 {
				t.Fatalf("http baseline is %d %s", hs, hb)
			}
			if bs != hs || bct != hct || bb != hb {
				t.Fatalf("bridge %d %q %q\n http  %d %q %q", bs, bct, bb, hs, hct, hb)
			}
		})
	}
}

// The app's own refusals pass through untouched: a token the world no longer knows (revoked a moment before
// the relay store heard of it) is the same 401 envelope over both paths, and a switched-off service the same
// 404.
func TestBridgeParityOfAppErrors(t *testing.T) {
	f := newWorldFix(t)
	st, _ := relaycrypto.OpenDeviceStore(t.TempDir())
	hAdmin := f.bind(t, st, f.adminDev)
	b := &Bridge{App: FiberApp(f.app, "localhost"), Store: st}

	same := func(name, path, tok, hash string, want int) {
		t.Helper()
		hs, hct, hb := f.http(t, path, tok)
		bs, bct, bb := bridgeGet(t, b, hash, path, tok)
		if hs != want || bs != hs || bct != hct || bb != hb {
			t.Fatalf("%s: bridge %d %q %q\n http %d %q %q (want %d)", name, bs, bct, bb, hs, hct, hb, want)
		}
	}
	// 401: the world revokes the phone's token; the relay store still binds it (a race the world layer must win)
	if err := f.store.RevokeDevice(world.Identity{Role: world.RoleAdmin}, f.adminDev.ID); err != nil {
		t.Fatal(err)
	}
	same("revoked at world /me", "/me", f.adminTok, hAdmin, 401)
	same("revoked at world /snapshot", "/snapshot", f.adminTok, hAdmin, 401)
	// 404: the switch is off, every route answers the hidden envelope
	if err := f.store.Disable("test"); err != nil {
		t.Fatal(err)
	}
	same("switch off /me", "/me", f.adminTok, hAdmin, 404)
	same("switch off /snapshot", "/snapshot", f.adminTok, hAdmin, 404)
}

// Over the real world, the relay-only refusals: the root admin token, another phone's token and a device
// revoked in the relay store never reach the handler chain, whatever the world would say. The same requests
// over plain HTTP are not changed by any of this (the root token still works there).
func TestBridgeRefusalsOverRealWorld(t *testing.T) {
	f := newWorldFix(t)
	st, _ := relaycrypto.OpenDeviceStore(t.TempDir())
	hAdmin := f.bind(t, st, f.adminDev)
	hUser := f.bind(t, st, f.userDev)
	var reached int
	app := FiberApp(f.app, "localhost")
	b := &Bridge{App: func(ctx context.Context, r Request) (Response, error) { reached++; return app(ctx, r) }, Store: st}

	if s, _, _ := f.http(t, "/me", f.rootTok); s != 200 {
		t.Fatalf("root token over HTTP must still work, got %d", s)
	}
	for name, c := range map[string]struct{ hash, tok string }{
		"root admin token":      {hAdmin, f.rootTok},
		"user phone token":      {hAdmin, f.userTok},
		"admin phone, user dev": {hUser, f.adminTok},
	} {
		s, _, body := bridgeGet(t, b, c.hash, "/me", c.tok)
		if s != 403 || code(body) != CodeDeviceMismatch {
			t.Fatalf("%s: %d %s", name, s, body)
		}
	}
	if reached != 0 {
		t.Fatalf("handler reached %d times by refused requests", reached)
	}
	// revoke in the relay store (A4 path): the next request is refused, the other device is not
	if _, err := st.Revoke(hAdmin); err != nil {
		t.Fatal(err)
	}
	if s, _, body := bridgeGet(t, b, hAdmin, "/me", f.adminTok); s != 403 || code(body) != CodeDeviceMismatch {
		t.Fatalf("revoked relay device: %d %s", s, body)
	}
	if s, _, _ := bridgeGet(t, b, hUser, "/me", f.userTok); s != 200 {
		t.Fatalf("other device after revoke: %d", s)
	}
}
