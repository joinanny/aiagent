package relayclient

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/relaymux"
)

// TestPairOverRealWorker is slice A3 end to end: the real world app, the Go server started as --relay-noise
// does (StartNoise, joined to the world as cmd/aiagent does), the real local Worker (wrangler dev --local)
// and a Go test device that is NOT on any allow list. It checks, against the Worker's own pair window:
// no ticket open means the socket is refused; a ticket opens the window; the device pairs with IKpsk2, the
// owner types the digits (through the HTTP confirm route), the device gets a token over Noise, taking the
// ticket closes the window again, and the device then reconnects with IK and calls GET /me with its token
// (and not with another's). The relay never sees the ticket or the token. Skips unless the Worker is
// available; AIAGENT_REQUIRE_WRANGLER=1 makes that a failure.
func TestPairOverRealWorker(t *testing.T) {
	base := startWorker(t)
	f := newWorldFix(t)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	rt, err := StartNoise(ctx, Options{URL: base, StateDir: dir}, FiberApp(f.app, "localhost"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	f.store.OnDevicesRevoked = rt.DevicesRevoked
	rt.Pairing.Backend = f.svc // what cmd/aiagent wirePairing does
	f.svc.RelayPairing = rt.Pairing
	rig := &pairRig{t: t, f: f}
	sid := rt.ServerID()

	k, _ := relaycrypto.GenerateDeviceKey(nil)
	dev, err := relaycrypto.NewDevice(k, sid, mustPub(t, dir), mustSign(t, dir), nil)
	if err != nil {
		t.Fatal(err)
	}
	stranger, _ := relaycrypto.GenerateDeviceKey(nil)
	strangerDev, _ := relaycrypto.NewDevice(stranger, sid, mustPub(t, dir), mustSign(t, dir), nil)

	waitUntil(t, "the server to reach the Worker", 40*time.Second, func() bool { return rt.Client.cur.Load() != nil })
	time.Sleep(500 * time.Millisecond) // the first allow message is on its way

	// 1. no ticket open: the Worker refuses an unknown device before any socket exists
	if x, err := dialDevice(base, sid, dev, nil); err == nil {
		x.close()
		t.Fatal("the Worker admitted an unknown device with no pairing window open")
	}

	// 2. the owner's page asks for a pairing code; the relay's window opens with it
	ticket := rig.issue()
	rec := &recorder{}
	var td *testDevice
	waitUntil(t, "the Worker to open the pair window", 20*time.Second, func() bool {
		x, err := dialDevice(base, sid, dev, rec)
		if err != nil {
			return false
		}
		td = x
		return true
	})
	t.Cleanup(func() {
		if td != nil {
			td.close()
		}
	})

	// 3. IKpsk2 pairing: PAIR_M1 -> PAIR_M2 -> confirm frame
	dp, frame := rig.pairStart(dev, secretOf(t, ticket))
	if err := td.writeBinary(frame); err != nil {
		t.Fatal(err)
	}
	m2, err := td.readBinary()
	if err != nil {
		t.Fatalf("no PAIR_M2: %v", err)
	}
	sess, sas, confirm := finishPair(t, dp, m2)
	if err := td.writeBinary(confirm); err != nil {
		t.Fatal(err)
	}

	// 4. taking the ticket closed the window: another unknown device is refused again
	waitUntil(t, "the Worker to close the pair window", 20*time.Second, func() bool {
		x, err := dialDevice(base, sid, strangerDev, nil)
		if err != nil {
			return true
		}
		x.close()
		return false
	})

	// 5. the owner types the digits; the token comes back inside the Noise session
	waitUntil(t, "the confirm frame to reach the server", 20*time.Second, func() bool {
		code, _ := rig.post("/aiagent/api/connect/pair/confirm", f.rootTok, `{"sas":"`+sas+`"}`)
		return code == 200
	})
	enc, err := td.readBinary()
	if err != nil {
		t.Fatalf("no token frame: %v", err)
	}
	pt, err := sess.Open(enc)
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		OK       bool   `json:"ok"`
		Token    string `json:"token"`
		DeviceID string `json:"deviceId"`
	}
	if json.Unmarshal(pt, &tok) != nil || !tok.OK || tok.Token == "" {
		t.Fatalf("token frame: %s", pt)
	}
	td.close()
	// six digits can occur by chance in random bytes, so only the ticket and the token are searched for
	if rec.contains(ticket) || rec.contains(tok.Token) {
		t.Fatal("the ticket or the token reached the relay in the clear")
	}
	if rec.size() == 0 {
		t.Fatal("recorder saw nothing")
	}

	// 6. reconnect with IK (no ticket): the allow list reaches the Worker, then GET /me with the minted token
	var td2 *testDevice
	waitUntil(t, "the paired device to reconnect with IK", 40*time.Second, func() bool {
		x, err := dialDevice(base, sid, dev, nil)
		if err != nil {
			return false
		}
		if err := x.handshake(); err != nil {
			x.close()
			return false
		}
		td2 = x
		return true
	})
	t.Cleanup(td2.close)
	mc, err := relaymux.NewConn(relaymux.RoleClient, wsTransport{td2.conn}, td2.sess, relaymux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	mrig := &muxRig{client: mc}
	hs, _, hb := f.http(t, "/me", tok.Token)
	got, err := mrig.call(t, req("GET", "/me", tok.Token), nil)
	if err != nil || got.Status != hs || string(got.Body) != hb {
		t.Fatalf("GET /me over the relay with the minted token: %+v %v (http %d %s)", got, err, hs, hb)
	}
	if got, err := mrig.call(t, req("GET", "/me", f.adminTok), nil); err != nil || got.Status != 403 || code(string(got.Body)) != CodeDeviceMismatch {
		t.Fatalf("another phone's token over this device: %+v %v", got, err)
	}
	if strings.Contains(string(pt), f.rootTok) {
		t.Fatal("the root token was handed to the phone")
	}
}
