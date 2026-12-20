package relayclient

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/world"
)

// pairClock is the one clock of a rig: the gate and the Noise server read it, so a test can move both.
type pairClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *pairClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *pairClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// pairRig is the whole A3 server side without a network: a real world.Service (tickets, mint, HTTP redeem
// and the confirm route), a real device store and Noise server, the real NoiseHandler and PairGate. Frames
// the handler sends to a connection are caught per connection.
type pairRig struct {
	t     *testing.T
	f     *worldFix
	clk   *pairClock
	id    *relaycrypto.ServerIdentity
	st    *relaycrypto.DeviceStore
	srv   *relaycrypto.Server
	h     *NoiseHandler
	g     *PairGate
	mu    sync.Mutex
	wins  []time.Time // every OnWindow call: the relay's pair window opened (until) or closed (zero)
	sent  map[connRef]chan []byte
	allow int // OnAllowChanged calls
}

func newPairRig(t *testing.T) *pairRig {
	t.Helper()
	r := &pairRig{t: t, f: newWorldFix(t), clk: &pairClock{t: time.Now()}, sent: map[connRef]chan []byte{}}
	r.id = mustID(t)
	var err error
	if r.st, err = relaycrypto.OpenDeviceStore(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	r.srv = relaycrypto.NewServer(r.id, relaycrypto.Options{Store: r.st, Now: r.clk.Now})
	r.h = &NoiseHandler{Server: r.srv}
	r.g = &PairGate{Server: r.srv, Backend: r.f.svc, Now: r.clk.Now,
		OnWindow:       func(u time.Time) { r.mu.Lock(); r.wins = append(r.wins, u); r.mu.Unlock() },
		OnAllowChanged: func() { r.mu.Lock(); r.allow++; r.mu.Unlock() }}
	r.h.Pairing = r.g
	r.f.svc.RelayPairing = r.g
	return r
}

func (r *pairRig) windows() []time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Time(nil), r.wins...)
}

// conn opens relayed connection (id, gen 1) and returns its channel of server frames.
func (r *pairRig) conn(id uint32) (connRef, chan []byte) {
	k := connRef{id, 1}
	ch := make(chan []byte, 8)
	r.mu.Lock()
	r.sent[k] = ch
	r.mu.Unlock()
	r.h.OpenGen(k.id, k.gen, func(p []byte) error {
		select {
		case ch <- append([]byte(nil), p...):
			return nil
		default:
			return errors.New("test sender full")
		}
	})
	return k, ch
}

func (r *pairRig) device() *relaycrypto.Device {
	k, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		r.t.Fatal(err)
	}
	d, err := relaycrypto.NewDevice(k, r.id.ServerID(), r.id.StaticPublic(), r.id.SigningPublic(), nil)
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

// post sends a JSON POST through the real fiber app with a token.
func (r *pairRig) post(path, tok, body string) (int, string) {
	r.t.Helper()
	rq := httptest.NewRequest("POST", path, strings.NewReader(body))
	rq.Header.Set("Content-Type", "application/json")
	if tok != "" {
		rq.Header.Set(world.TokenHeader, tok)
	}
	resp, err := r.f.app.Test(rq, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// issue asks the world for a pairing ticket as the owner's page would (root admin token).
func (r *pairRig) issue() string {
	r.t.Helper()
	code, body := r.post("/aiagent/api/connect/pair", r.f.rootTok, `{"origin":"https://aiagent.example.com"}`)
	if code != 200 {
		r.t.Fatalf("issue: %d %s", code, body)
	}
	var env struct {
		Details struct {
			Code      string `json:"code"`
			RelayLink string `json:"relayLink"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		r.t.Fatal(err)
	}
	// with a relay link the relay's ticket is the link's own (relayOnly) one; the QR's is the phone's
	if k := strings.Index(env.Details.RelayLink, "t=pair_"); k >= 0 {
		return env.Details.RelayLink[k+2 : k+2+48]
	}
	i := strings.Index(env.Details.Code, "c=")
	j := strings.Index(env.Details.Code, "&u=")
	if i < 0 || j < i {
		r.t.Fatalf("code = %q", env.Details.Code)
	}
	return env.Details.Code[i+2 : j]
}

func (r *pairRig) redeemHTTP(ticket string) int {
	r.t.Helper()
	code, _ := r.post("/aiagent/pair", "", `{"code":"`+ticket+`"}`)
	return code
}

func secretOf(t *testing.T, ticket string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ticket, "pair_"))
	if err != nil || len(b) != 32 {
		t.Fatalf("ticket %q: %v", ticket, err)
	}
	return b
}

func pairM1Frame(m1 []byte) []byte { return append([]byte{0x01, 0x01}, m1...) }

// pairStart is the device's first step: PAIR_M1 for a connection.
func (r *pairRig) pairStart(dev *relaycrypto.Device, secret []byte) (*relaycrypto.DevicePairing, []byte) {
	r.t.Helper()
	dp, m1, err := dev.StartPairing(secret)
	if err != nil {
		r.t.Fatal(err)
	}
	return dp, pairM1Frame(m1)
}

func recvFrame(t *testing.T, ch chan []byte) []byte {
	t.Helper()
	select {
	case b := <-ch:
		return b
	case <-time.After(5 * time.Second):
		t.Fatal("no frame from the server")
		return nil
	}
}

func noFrame(t *testing.T, ch chan []byte) {
	t.Helper()
	select {
	case b := <-ch:
		t.Fatalf("unexpected frame from the server (%d bytes)", len(b))
	case <-time.After(100 * time.Millisecond):
	}
}

// finish reads PAIR_M2 and returns the device session, the SAS and the confirm frame.
func finishPair(t *testing.T, dp *relaycrypto.DevicePairing, reply []byte) (*relaycrypto.Session, string, []byte) {
	t.Helper()
	if len(reply) < 2 || reply[0] != 0x01 || reply[1] != 0x02 {
		t.Fatalf("reply is not a PAIR_M2 frame: % x", reply[:min(len(reply), 4)])
	}
	sess, sas, confirm, err := dp.Finish(reply[2:])
	if err != nil {
		t.Fatalf("device Finish: %v", err)
	}
	return sess, sas, confirm
}

// fullPair runs a pairing up to (not including) the owner's confirm and returns what the device holds.
type pairedDev struct {
	dev  *relaycrypto.Device
	k    connRef
	ch   chan []byte
	sess *relaycrypto.Session
	sas  string
	m1   []byte
}

func (r *pairRig) pairUntilSAS(connID uint32, ticket string) *pairedDev {
	r.t.Helper()
	k, ch := r.conn(connID)
	dev := r.device()
	dp, frame := r.pairStart(dev, secretOf(r.t, ticket))
	reply, err := r.h.ServeGen(k.id, k.gen, frame)
	if err != nil {
		r.t.Fatalf("PAIR_M1: %v", err)
	}
	sess, sas, confirm := finishPair(r.t, dp, reply)
	if reply2, err := r.h.ServeGen(k.id, k.gen, confirm); err != nil || len(reply2) != 0 {
		r.t.Fatalf("confirm frame: %v %d bytes", err, len(reply2))
	}
	return &pairedDev{dev: dev, k: k, ch: ch, sess: sess, sas: sas, m1: frame}
}

func (r *pairRig) devices() int {
	st, _ := r.f.store.Load()
	return len(st.Devices)
}

// tokenFrom decrypts the server's first response and returns the token.
func tokenFrom(t *testing.T, d *pairedDev) (token, deviceID string) {
	t.Helper()
	pt, err := d.sess.Open(recvFrame(t, d.ch))
	if err != nil {
		t.Fatalf("token frame: %v", err)
	}
	var v struct {
		OK       bool   `json:"ok"`
		Token    string `json:"token"`
		DeviceID string `json:"deviceId"`
	}
	if json.Unmarshal(pt, &v) != nil || !v.OK || v.Token == "" {
		t.Fatalf("token frame body: %s", pt)
	}
	return v.Token, v.DeviceID
}

// ---------------------------------------------------------------------------------------------------------

func TestPairOverRelayHappyPath(t *testing.T) {
	r := newPairRig(t)
	before := r.devices()
	ticket := r.issue()
	if w := r.windows(); len(w) != 1 || w[0].IsZero() || !w[0].After(r.clk.Now()) {
		t.Fatalf("the relay's pair window should have opened once: %v", w)
	}
	d := r.pairUntilSAS(7, ticket)
	if w := r.windows(); len(w) != 2 || !w[1].IsZero() {
		t.Fatalf("taking the ticket must close the relay's pair window: %v", w)
	}
	noFrame(t, d.ch) // nothing is minted or sent before the owner types the digits
	if r.devices() != before {
		t.Fatal("a device token was minted before the owner confirmed")
	}
	if r.srv.IsAllowed(d.dev.Hash()) {
		t.Fatal("device on the allowlist before the owner confirmed")
	}

	code, body := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`)
	if code != 200 || strings.Contains(body, "token") {
		t.Fatalf("confirm: %d %s", code, body)
	}
	token, devID := tokenFrom(t, d)
	if r.devices() != before+1 {
		t.Fatalf("devices %d -> %d, want one more", before, r.devices())
	}
	// the token is the world's device token, with the page's scope, never the root token
	who, ok := r.f.store.Identify(token)
	if !ok || who.DeviceID != devID || who.Role != world.RoleAdmin || token == r.f.rootTok {
		t.Fatalf("minted token resolves to %+v %v", who, ok)
	}
	// bound to the Noise deviceHash like A4: this token, no other, passes the binding for this device
	if be := CheckTokenBinding(r.st, d.dev.Hash(), token); be != nil {
		t.Fatalf("minted token is not bound to the device: %+v", be)
	}
	for name, other := range map[string]string{"root": r.f.rootTok, "another phone": r.f.adminTok, "none": ""} {
		if be := CheckTokenBinding(r.st, d.dev.Hash(), other); be == nil || be.Code != CodeDeviceMismatch {
			t.Fatalf("%s token passed the binding", name)
		}
	}
	if !r.srv.IsAllowed(d.dev.Hash()) {
		t.Fatal("device not on the allowlist after the owner confirmed")
	}
	r.mu.Lock()
	allowed := r.allow
	r.mu.Unlock()
	if allowed == 0 {
		t.Fatal("the relay was not told about the new device")
	}
	// the ticket was spent: neither path takes it again
	if c := r.redeemHTTP(ticket); c != 404 {
		t.Fatalf("http redeem of a relay-spent ticket: %d", c)
	}
	// a second connection with the same ticket secret gets nothing
	k2, ch2 := r.conn(8)
	dp, frame := r.pairStart(r.device(), secretOf(t, ticket))
	_ = dp
	if _, err := r.h.ServeGen(k2.id, k2.gen, frame); err == nil {
		t.Fatal("a second pairing with a spent ticket was answered")
	}
	noFrame(t, ch2)
	// and the device reconnects with IK, no ticket: the same handler answers (A4/A5 path)
	k3, _ := r.conn(9)
	rc, m1, err := d.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	m2, err := r.h.ServeGen(k3.id, k3.gen, m1)
	if err != nil {
		t.Fatalf("IK after pairing: %v", err)
	}
	if _, err := rc.Finish(m2); err != nil {
		t.Fatalf("IK finish: %v", err)
	}
}

func TestPairOverRelayWrongTicket(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	before := r.devices()

	t.Run("an honest device with the wrong secret cannot finish", func(t *testing.T) {
		k, _ := r.conn(1)
		dev := r.device()
		wrong := bytes.Repeat([]byte{0x42}, 32)
		dp, frame := r.pairStart(dev, wrong)
		reply, err := r.h.ServeGen(k.id, k.gen, frame)
		if err != nil {
			t.Fatalf("the server cannot tell a wrong P from message 1 and answers: %v", err)
		}
		if _, _, _, err := dp.Finish(reply[2:]); err == nil {
			t.Fatal("a device with the wrong ticket finished the handshake")
		}
		r.h.ClosedGen(k.id, k.gen) // the device gives up; the in-flight slot is free again
	})
	// the first M1 burned the ticket (win or lose): the right device now finds the pairing gone
	t.Run("a device that skips the check is refused at the confirm frame", func(t *testing.T) {
		ticket2 := r.issue()
		k, ch := r.conn(2)
		dev := r.device()
		wrong := bytes.Repeat([]byte{0x43}, 32)
		_, frame := r.pairStart(dev, wrong)
		if _, err := r.h.ServeGen(k.id, k.gen, frame); err != nil {
			t.Fatal(err)
		}
		// it cannot build a valid confirm frame without the right P: any frame fails
		if _, err := r.h.ServeGen(k.id, k.gen, bytes.Repeat([]byte{0x99}, 40)); err == nil {
			t.Fatal("a forged confirm frame was accepted")
		}
		noFrame(t, ch)
		if r.srv.IsAllowed(dev.Hash()) {
			t.Fatal("device allowed with a wrong ticket")
		}
		_ = ticket2
	})
	if r.devices() != before {
		t.Fatalf("a token was minted for a wrong ticket: %d -> %d", before, r.devices())
	}
	_ = ticket
}

func TestPairOverRelayTicketReusedViaHTTPThenRelay(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	if c := r.redeemHTTP(ticket); c != 200 {
		t.Fatalf("http redeem: %d", c)
	}
	before := r.devices()
	k, ch := r.conn(1)
	dev := r.device()
	_, frame := r.pairStart(dev, secretOf(t, ticket))
	if _, err := r.h.ServeGen(k.id, k.gen, frame); err == nil {
		t.Fatal("the relay paired with a ticket that HTTP had redeemed")
	}
	noFrame(t, ch)
	if r.devices() != before || r.srv.IsAllowed(dev.Hash()) {
		t.Fatal("a device was added with a ticket HTTP had already used")
	}
}

func TestPairOverRelayTicketReusedViaRelayThenHTTP(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	d := r.pairUntilSAS(1, ticket)
	// the ticket is spent at the first handshake message, before the owner has confirmed
	if c := r.redeemHTTP(ticket); c != 404 {
		t.Fatalf("http redeem after the relay took the ticket: %d", c)
	}
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`); code != 200 {
		t.Fatalf("confirm: %d", code)
	}
	tokenFrom(t, d)
}

func TestPairOverRelayConcurrentHTTPAndRelayHaveOneWinner(t *testing.T) {
	for i := 0; i < 20; i++ {
		r := newPairRig(t)
		ticket := r.issue()
		k, _ := r.conn(1)
		_, frame := r.pairStart(r.device(), secretOf(t, ticket))
		var wg sync.WaitGroup
		var httpOK, relayOK bool
		wg.Add(2)
		go func() { defer wg.Done(); httpOK = r.redeemHTTP(ticket) == 200 }()
		go func() { defer wg.Done(); _, err := r.h.ServeGen(k.id, k.gen, frame); relayOK = err == nil }()
		wg.Wait()
		if httpOK == relayOK {
			t.Fatalf("round %d: http=%v relay=%v, want exactly one winner", i, httpOK, relayOK)
		}
	}
}

func TestPairOverRelaySASMismatchRefuses(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	before := r.devices()
	d := r.pairUntilSAS(1, ticket)
	wrong := "000000"
	if d.sas == wrong {
		wrong = "000001"
	}
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+wrong+`"}`); code != 404 {
		t.Fatalf("wrong digits: %d, want the one generic refusal", code)
	}
	noFrame(t, d.ch)
	if r.devices() != before || r.srv.IsAllowed(d.dev.Hash()) {
		t.Fatal("a SAS mismatch added a device or minted a token")
	}
	// one attempt only: the right digits now find nothing pending
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`); code != 404 {
		t.Fatalf("second attempt with the right digits: %d", code)
	}
	noFrame(t, d.ch)
	if r.devices() != before {
		t.Fatal("a token was minted on the second attempt")
	}
	// the connection is closed: a further frame is not answered
	if _, err := r.h.ServeGen(d.k.id, d.k.gen, []byte("x")); err == nil {
		t.Fatal("the pairing connection stayed open after a SAS mismatch")
	}
}

func TestPairOverRelayConfirmWithNothingPending(t *testing.T) {
	r := newPairRig(t)
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"123456"}`); code != 404 {
		t.Fatalf("confirm with nothing pending: %d", code)
	}
}

func TestPairOverRelayExpiredOrClosedWindowIsRefused(t *testing.T) {
	t.Run("offer expired before the first message", func(t *testing.T) {
		r := newPairRig(t)
		ticket := r.issue()
		r.clk.Advance(11 * time.Minute)
		k, ch := r.conn(1)
		_, frame := r.pairStart(r.device(), secretOf(t, ticket))
		if _, err := r.h.ServeGen(k.id, k.gen, frame); err == nil {
			t.Fatal("an expired window answered a pairing")
		}
		noFrame(t, ch)
	})
	t.Run("no offer at all", func(t *testing.T) {
		r := newPairRig(t)
		k, _ := r.conn(1)
		_, frame := r.pairStart(r.device(), bytes.Repeat([]byte{1}, 32))
		if _, err := r.h.ServeGen(k.id, k.gen, frame); err == nil {
			t.Fatal("a pairing was answered with no ticket open")
		}
	})
	t.Run("a canceled ticket is not taken", func(t *testing.T) {
		r := newPairRig(t)
		ticket := r.issue()
		code, body := r.post("/aiagent/api/connect/pair", r.f.rootTok, `{"origin":"https://aiagent.example.com"}`)
		_ = code
		_ = body
		// cancel the first ticket by its id (sha256 hex of the ticket)
		id := sha256hex(ticket)
		if c, b := r.post("/aiagent/api/connect/pair/cancel", r.f.rootTok, `{"id":"`+id+`"}`); c != 200 {
			t.Fatalf("cancel: %d %s", c, b)
		}
		// the relay offer is the newest ticket (the second), so offer the canceled one again as a stale window
		r.g.OfferPairTicket(ticket, r.clk.Now().Add(5*time.Minute))
		k, ch := r.conn(1)
		_, frame := r.pairStart(r.device(), secretOf(t, ticket))
		if _, err := r.h.ServeGen(k.id, k.gen, frame); err == nil {
			t.Fatal("a canceled ticket paired a device")
		}
		noFrame(t, ch)
	})
	t.Run("owner confirms after the window ended", func(t *testing.T) {
		r := newPairRig(t)
		ticket := r.issue()
		before := r.devices()
		d := r.pairUntilSAS(1, ticket)
		r.clk.Advance(11 * time.Minute)
		if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`); code != 404 {
			t.Fatalf("late confirm: %d", code)
		}
		noFrame(t, d.ch)
		if r.devices() != before || r.srv.IsAllowed(d.dev.Hash()) {
			t.Fatal("a late confirm minted a token")
		}
	})
}

func TestPairOverRelayReplayedIKpsk2MessageIsRefused(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	d := r.pairUntilSAS(1, ticket)
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`); code != 200 {
		t.Fatalf("confirm: %d", code)
	}
	tokenFrom(t, d)
	// the relay (or anyone on the path) replays the captured PAIR_M1 while a fresh ticket with the same
	// secret is open: the replay memory refuses it, whatever the ticket says
	r.g.OfferPairTicket(ticket, r.clk.Now().Add(5*time.Minute))
	r.g.Backend = alwaysGrant{}
	k, ch := r.conn(2)
	if _, err := r.h.ServeGen(k.id, k.gen, d.m1); err == nil {
		t.Fatal("a replayed PAIR_M1 was answered")
	}
	noFrame(t, ch)
	// and the replay did not consume the open offer: a fresh message with it is answered
	k2, _ := r.conn(3)
	_, frame := r.pairStart(r.device(), secretOf(t, ticket))
	if _, err := r.h.ServeGen(k2.id, k2.gen, frame); err != nil {
		t.Fatalf("the offer was burned by a replay: %v", err)
	}
}

// alwaysGrant is a PairBackend that takes any ticket and mints nothing, to isolate the replay memory.
type alwaysGrant struct{}

func (alwaysGrant) TakePairTicket(string) (func(string, string, string) (string, string, error), bool) {
	return func(string, string, string) (string, string, error) { return "", "", errors.New("test") }, true
}

func TestPairOverRelayOnePairingInFlight(t *testing.T) {
	r := newPairRig(t)
	t1 := r.issue()
	first := r.pairUntilSAS(1, t1)
	// the owner's attempt on the first pairing is running (a parked one is dropped by a new code, see
	// TestReviewPLNewCodeRecoversFromAParkedPairing): a second pairing must wait
	r.g.mu.Lock()
	r.g.conns[first.k].state = pairConfirming
	r.g.mu.Unlock()
	t2 := r.issue()
	k, ch := r.conn(2)
	_, frame := r.pairStart(r.device(), secretOf(t, t2))
	if _, err := r.h.ServeGen(k.id, k.gen, frame); err == nil {
		t.Fatal("a second pairing started while one was waiting for the owner")
	}
	noFrame(t, ch)
	// the refused attempt must not have spent the second ticket
	if c := r.redeemHTTP(t2); c != 200 {
		t.Fatalf("the second ticket was burned by the refused attempt: %d", c)
	}
	// once the first connection ends, the slot is free
	r.h.ClosedGen(first.k.id, first.k.gen)
	t3 := r.issue()
	d3 := r.pairUntilSAS(3, t3)
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d3.sas+`"}`); code != 200 {
		t.Fatalf("confirm of the third: %d", code)
	}
	tokenFrom(t, d3)
	// the first one, dropped before the owner confirmed, was forgotten and can never be confirmed
	if r.srv.IsAllowed(first.dev.Hash()) {
		t.Fatal("a dropped pairing was allowed")
	}
}

func TestPairOverRelayHandshakeCaps(t *testing.T) {
	t.Run("message cap per connection", func(t *testing.T) {
		g := &PairGate{}
		k := connRef{1, 1}
		for i := 1; i <= maxHandshakeMsgs; i++ {
			if !g.admitMsg(k) {
				t.Fatalf("message %d was refused, the cap is %d", i, maxHandshakeMsgs)
			}
		}
		if g.admitMsg(k) {
			t.Fatalf("message %d was admitted", maxHandshakeMsgs+1)
		}
		if !g.admitMsg(connRef{2, 1}) {
			t.Fatal("the cap of one connection counted against another")
		}
		g.forgetMsgs(k)
		if !g.admitMsg(k) {
			t.Fatal("a closed connection's count was kept")
		}
	})
	t.Run("a pairing connection is closed at the first frame it should not send", func(t *testing.T) {
		r := newPairRig(t)
		d := r.pairUntilSAS(1, r.issue())
		if _, err := r.h.ServeGen(d.k.id, d.k.gen, bytes.Repeat([]byte{1}, 33)); err == nil {
			t.Fatal("a device that talks while the owner decides was tolerated")
		}
	})
	t.Run("at most 8 unfinished handshakes", func(t *testing.T) {
		r := newPairRig(t)
		r.h.mu.Lock()
		r.h.pending = map[connRef]uint64{}
		for i := 0; i < maxUnfinished; i++ {
			r.h.pending[connRef{uint32(100 + i), 1}] = uint64(i + 1)
		}
		r.h.mu.Unlock()
		k, _ := r.conn(1)
		dev := r.device()
		_, m1, _ := dev.StartReconnect()
		if _, err := r.h.ServeGen(k.id, k.gen, m1); err == nil || !strings.Contains(err.Error(), "unfinished") {
			t.Fatalf("a 9th unfinished handshake was not refused by the cap: %v", err)
		}
		// the same cap holds for a pairing
		ticket := r.issue()
		k2, _ := r.conn(2)
		_, frame := r.pairStart(r.device(), secretOf(t, ticket))
		if _, err := r.h.ServeGen(k2.id, k2.gen, frame); err == nil {
			t.Fatal("a pairing was started past the unfinished-handshake cap")
		}
		if c := r.redeemHTTP(ticket); c != 200 {
			t.Fatalf("the refused pairing burned the ticket: %d", c)
		}
		r.h.mu.Lock()
		delete(r.h.pending, connRef{100, 1})
		r.h.mu.Unlock()
		k3, _ := r.conn(3)
		// under the cap the handshake is looked at (and refused for another reason: this key is not paired)
		if _, err := r.h.ServeGen(k3.id, k3.gen, m1); err == nil || strings.Contains(err.Error(), "unfinished") {
			t.Fatalf("a handshake under the cap was refused by the cap: %v", err)
		}
	})
}

func TestPairSquatterThatNeverConfirmsIsForgotten(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	k, _ := r.conn(1)
	dev := r.device() // knows the server's public keys (they are in every link) but not the ticket
	_, frame := r.pairStart(dev, bytes.Repeat([]byte{5}, 32))
	if _, err := r.h.ServeGen(k.id, k.gen, frame); err != nil {
		t.Fatal(err)
	}
	if r.h.Established(k.id, k.gen) {
		t.Fatal("a pairing that has not proven the ticket counts as established (it would escape the 10 s deadline)")
	}
	r.h.ClosedGen(k.id, k.gen) // the client's handshake deadline
	// the slot is free again, but the squatter burned the ticket: the owner issues a new one
	_ = ticket
	d := r.pairUntilSAS(2, r.issue())
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`); code != 200 {
		t.Fatalf("confirm after a squatter: %d", code)
	}
	tokenFrom(t, d)
}

func TestPairConfirmedConnectionIsEstablishedForTheIdleTimer(t *testing.T) {
	r := newPairRig(t)
	d := r.pairUntilSAS(1, r.issue())
	if !r.h.Established(d.k.id, d.k.gen) {
		t.Fatal("a device that proved the ticket must not hit the 10 s handshake deadline while the owner reads the digits")
	}
}

func TestPairWithoutAGateIsNotAnswered(t *testing.T) {
	srv := relaycrypto.NewServer(mustID(t), relaycrypto.Options{})
	h := &NoiseHandler{Server: srv}
	_, frame := (&pairRig{t: t}).pairStart(func() *relaycrypto.Device {
		id := mustID(t)
		k, _ := relaycrypto.GenerateDeviceKey(nil)
		d, _ := relaycrypto.NewDevice(k, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
		return d
	}(), bytes.Repeat([]byte{1}, 32))
	if _, err := h.ServeGen(1, 1, frame); err == nil {
		t.Fatal("a handler without a pairing gate answered PAIR_M1")
	}
}

func sha256hex(s string) string { return tokenHashHex(s) }

func TestPairOfferIsUsedOnceEvenWhenTheBackendWouldAllowMore(t *testing.T) {
	r := newPairRig(t)
	r.g.Backend = alwaysGrant{}
	secret := bytes.Repeat([]byte{0x21}, 32)
	r.g.OfferPairTicket("pair_"+base64.RawURLEncoding.EncodeToString(secret), r.clk.Now().Add(5*time.Minute))
	k, _ := r.conn(1)
	_, frame := r.pairStart(r.device(), secret)
	if _, err := r.h.ServeGen(k.id, k.gen, frame); err != nil {
		t.Fatal(err)
	}
	r.h.ClosedGen(k.id, k.gen)
	k2, ch := r.conn(2)
	_, frame2 := r.pairStart(r.device(), secret)
	if _, err := r.h.ServeGen(k2.id, k2.gen, frame2); err == nil {
		t.Fatal("an offer served two pairings")
	}
	noFrame(t, ch)
}
