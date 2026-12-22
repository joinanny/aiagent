package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/relayclient"
	"github.com/joinanny/aiagent/internal/world"
)

func TestRelayNoiseIsOffUnlessAskedFor(t *testing.T) {
	for _, c := range []struct {
		flag bool
		env  string
		want bool
	}{{false, "", false}, {false, "0", false}, {false, "true", false}, {false, "yes", false}, {false, " 1", false}, {false, "1", true}, {true, "", true}} {
		if got := relayNoiseOn(c.flag, c.env); got != c.want {
			t.Errorf("relayNoiseOn(%v, %q) = %v, want %v", c.flag, c.env, got, c.want)
		}
	}
}

// relaySpy is a stand-in relay: it counts connection attempts.
func relaySpy(t *testing.T) (url string, hits *atomic.Int32) {
	t.Helper()
	hits = new(atomic.Int32)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); http.Error(w, "no", 404) }))
	t.Cleanup(s.Close)
	return "ws" + strings.TrimPrefix(s.URL, "http"), hits
}

// Flag off: nothing changes. No relay connection, no new route, no revoke hook, nothing in the state dir.
func TestFlagOffOpensNoRelayConnectionAndAddsNothing(t *testing.T) {
	url, hits := relaySpy(t)
	dir := t.TempDir()
	app := fiber.New()
	app.Get("/x", func(c fiber.Ctx) error { return c.SendString("x") })
	routesBefore := len(app.GetRoutes())
	store := world.NewStore(dir)

	// the serve flags as an operator who never heard of the relay leaves them: no URL, no noise
	if rt, err := startRelay(context.Background(), app, store, relayNoiseOn(false, ""), relayclient.Options{StateDir: dir}); err != nil || rt != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("flag off made %d relay connection(s)", hits.Load())
	}
	if len(app.GetRoutes()) != routesBefore {
		t.Fatalf("routes %d -> %d", routesBefore, len(app.GetRoutes()))
	}
	if store.OnDevicesRevoked != nil {
		t.Fatal("revoke hook set with the flag off")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("state dir touched: %v", ents)
	}
	_ = url
}

// Flag on: the relay client dials, the hook is set, and no route is added to the app.
func TestFlagOnDialsRelayAndHooksRevoke(t *testing.T) {
	url, hits := relaySpy(t)
	dir := t.TempDir()
	app := fiber.New()
	routesBefore := len(app.GetRoutes())
	store := world.NewStore(dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt, err := startRelay(ctx, app, store, true, relayclient.Options{URL: url, StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if rt == nil || rt.Handler.Bridge.Stream == nil {
		t.Fatal("GET /events is not carried over the relay (no stream app, A6)")
	}
	deadline := time.Now().Add(5 * time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if hits.Load() == 0 {
		t.Fatal("flag on never dialed the relay")
	}
	if store.OnDevicesRevoked == nil {
		t.Fatal("revoke hook not set")
	}
	if len(app.GetRoutes()) != routesBefore {
		t.Fatal("the relay added routes to the app")
	}
	// bad combination is an error, not a silent fallback
	if _, err := startRelay(ctx, app, store, true, relayclient.Options{StateDir: dir}); err == nil {
		t.Fatal("noise without a URL accepted")
	}
}

// With the flag on, pairing over the relay joins the world and the relay: tickets the world issues reach the
// relay's gate, and the gate takes and mints through the world. With the flag off the world has no relay
// pairing at all (A3).
func TestWirePairingJoinsWorldAndRelayOnlyWithTheFlag(t *testing.T) {
	url, _ := relaySpy(t)
	// Not t.TempDir(): the relay client and the state watcher write into dir
	// until their goroutines see the cancel, which can be after the test
	// function returns, and TempDir's cleanup then fails on a non-empty
	// directory. Removal here is best effort (seen once in a full run, 2026-12-14).
	dir, err := os.MkdirTemp("", "wirepairing")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { time.Sleep(200 * time.Millisecond); _ = os.RemoveAll(dir) })
	store := world.NewStore(dir)
	svc := world.NewService(store, nil, nil)
	app := fiber.New()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rtOff, err := startRelay(ctx, app, store, false, relayclient.Options{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	wirePairing(rtOff, svc)
	if svc.RelayPairing != nil {
		t.Fatal("the world has a relay pairing with the flag off")
	}

	rt, err := startRelay(ctx, app, store, true, relayclient.Options{URL: url, StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	wirePairing(rt, svc)
	if svc.RelayPairing == nil || rt.Handler.Pairing == nil || rt.Pairing.Backend == nil {
		t.Fatalf("pairing is not wired: %v %v", svc.RelayPairing, rt.Pairing)
	}
	if rt.Handler.Pairing != rt.Pairing || rt.Pairing.OnWindow == nil || rt.Pairing.OnAllowChanged == nil || rt.Pairing.Server != rt.Server {
		t.Fatal("the gate is not joined to the handler, the client and the Noise server")
	}
}

// Slice W2: the page may open a WebSocket only to the relay the operator configured, and only with the noise
// path on; with it off the origin is empty and the CSP is unchanged.
func TestRelayTestOrigin(t *testing.T) {
	rt := &relayclient.NoiseRuntime{}
	for in, want := range map[string]string{
		"wss://relay.example.com/x": "wss://relay.example.com",
		"ws://127.0.0.1:8787":       "ws://127.0.0.1:8787",
		"https://relay.example.com": "wss://relay.example.com",
		"http://127.0.0.1:1":        "ws://127.0.0.1:1",
		"ftp://relay.example.com":   "",
		"":                          "",
		"://bad":                    "",
	} {
		if got := relayTestOrigin(rt, in); got != want {
			t.Errorf("relayTestOrigin(%q) = %q, want %q", in, got, want)
		}
	}
	if got := relayTestOrigin(nil, "wss://relay.example.com"); got != "" {
		t.Errorf("noise off: %q", got)
	}
}

// The per-host switch's status adapter: no runtime means no link (the status route says "available": false),
// and a running one maps field for field, with nothing else (no tier, no token) in the way.
func TestRelayLinkAdapter(t *testing.T) {
	if relayLinkOf(nil) != nil {
		t.Fatal("a nil runtime must give a nil link")
	}
	got := toLinkStatus(relayclient.Status{Connected: true, Bound: true, Refused: "entitlement expired", MinutesToday: 7, BytesThisMonth: 99})
	want := world.RelayLinkStatus{Connected: true, Bound: true, Refused: "entitlement expired", MinutesToday: 7, BytesThisMonth: 99}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// Noise on but the per-host switch off (the default): the relay is never dialed. Turning it on dials.
func TestRelaySwitchOffNeverDialsAndOnDoes(t *testing.T) {
	url, hits := relaySpy(t)
	dir, err := os.MkdirTemp("", "relayswitch") // the client goroutine may still be writing when the test ends
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { time.Sleep(200 * time.Millisecond); _ = os.RemoveAll(dir) })
	store := world.NewStore(dir)
	svc := world.NewService(store, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := startRelay(ctx, fiber.New(), store, true, relayclient.Options{URL: url, StateDir: dir, Gate: svc.RelayEnabled}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("the relay was dialed %d time(s) with the switch off", hits.Load())
	}
	if _, err := svc.SetUseRelay(true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second) // the gate is looked at every 2 s
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if hits.Load() == 0 {
		t.Fatal("the switch was turned on but the relay was never dialed")
	}
}
