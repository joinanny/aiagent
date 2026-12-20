package relayclient

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/world"
)

// blockingBackend holds TakePairTicket until released, then answers ok=false.
type blockingBackend struct {
	in      chan struct{}
	release chan struct{}
}

func (b *blockingBackend) TakePairTicket(string) (func(string, string, string) (string, string, error), bool) {
	close(b.in)
	<-b.release
	return nil, false
}

// H1: a connection closed while begin() is inside TakePairTicket is decremented twice.
func TestReview_H1_AwaitCounterUnderflowsWhenCloseRacesBegin(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	bb := &blockingBackend{in: make(chan struct{}), release: make(chan struct{})}
	r.g.Backend = bb
	k, _ := r.conn(1)
	_, frame := r.pairStart(r.device(), secretOf(t, ticket))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _, _ = r.h.ServeGen(k.id, k.gen, frame) }()
	<-bb.in
	r.h.ClosedGen(k.id, k.gen) // relay says the connection closed (attacker closes right after M1)
	close(bb.release)
	wg.Wait()
	if n := r.g.awaiting(); n != 0 {
		t.Fatalf("awaiting() = %d after the only pairing connection ended, want 0", n)
	}
}

// M1: after a token frame send failure the revoke is not announced to the relay again.
func TestReview_M1_SendFailureDoesNotNotifyTheRelayOfTheRevoke(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	d := r.pairUntilSAS(1, ticket)
	// make the sender fail: fill its channel (cap 8)
	for i := 0; i < 8; i++ {
		d.ch <- []byte{0}
	}
	before := func() int { r.mu.Lock(); defer r.mu.Unlock(); return r.allow }
	code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`)
	t.Logf("confirm status %d (send failed), OnAllowChanged calls = %d, allowed now = %v", code, before(), r.srv.IsAllowed(d.dev.Hash()))
	if r.srv.IsAllowed(d.dev.Hash()) {
		t.Fatal("device still allowed after the failed delivery")
	}
	if got := len(r.st.PendingRelayRemovals()); got != 1 {
		t.Fatalf("pending relay removals = %d", got)
	}
	if before() < 2 {
		t.Fatalf("OnAllowChanged called %d time(s): the relay was told of the add but not of the revoke, so the Worker keeps the device until the next wake-up", before())
	}
}

// M2: revoke of the new world device between the mint and the store write.
type revokingBackend struct {
	inner PairBackend
	r     *pairRig
}

func (b revokingBackend) TakePairTicket(tk string) (func(string, string, string) (string, string, error), bool) {
	mint, ok := b.inner.TakePairTicket(tk)
	if !ok {
		return nil, false
	}
	return func(n, p, m string) (string, string, error) {
		id, tok, err := mint(n, p, m)
		if err == nil {
			if e := b.r.f.store.RevokeDevice(world.Identity{Role: world.RoleAdmin}, id); e != nil {
				return "", "", e
			}
			(&DeviceRevoker{Store: b.r.st, Handler: b.r.h}).DevicesRevoked([]string{id})
		}
		return id, tok, err
	}, true
}

// PairedTokenValid lets the gate re-check the token after the store write, as the world service does.
func (b revokingBackend) PairedTokenValid(tok string) bool { return b.r.f.svc.PairedTokenValid(tok) }

func TestReview_M2_RevokeBetweenMintAndStoreWriteLeavesAnAllowedDevice(t *testing.T) {
	r := newPairRig(t)
	r.g.Backend = revokingBackend{inner: r.f.svc, r: r}
	d := r.pairUntilSAS(1, r.issue())
	before := r.devices()
	code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`)
	t.Logf("confirm=%d allowed on relay=%v", code, r.srv.IsAllowed(d.dev.Hash()))
	if r.srv.IsAllowed(d.dev.Hash()) {
		t.Fatal("device of a revoked world token stays allowed on the relay (orphan)")
	}
	if code == 200 {
		t.Fatal("the owner is told the pairing worked, but the token was already dead")
	}
	noFrame(t, d.ch) // a dead token is never handed to the phone
	if got := len(r.st.ActiveHashes()); got != 0 {
		t.Fatalf("%d active relay device(s) remain", got)
	}
	_ = before
}

// H1 (serve/Complete variant): the connection ends while the confirm frame is being checked; nothing may be left
// pending or counted.
func TestReview_H1_CloseDuringCompleteLeavesNothingBehind(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	k, _ := r.conn(1)
	dev := r.device()
	dp, frame := r.pairStart(dev, secretOf(t, ticket))
	reply, err := r.h.ServeGen(k.id, k.gen, frame)
	if err != nil {
		t.Fatal(err)
	}
	_, _, confirm := finishPair(t, dp, reply)
	r.h.ClosedGen(k.id, k.gen)
	if _, err := r.h.ServeGen(k.id, k.gen, confirm); err == nil {
		t.Fatal("a confirm frame on a closed pairing connection was accepted")
	}
	if n := r.g.awaiting(); n != 0 {
		t.Fatalf("awaiting() = %d", n)
	}
	if err := r.g.ConfirmPairSAS("000000"); err == nil {
		t.Fatal("something is still waiting for the owner")
	}
}

// H1: each way out of a pairing leaves awaiting() at zero (counted once, released once).
func TestReview_H1_AwaitIsReleasedExactlyOnce(t *testing.T) {
	r := newPairRig(t)
	d := r.pairUntilSAS(1, r.issue()) // proved: no longer awaiting
	if n := r.g.awaiting(); n != 0 {
		t.Fatalf("awaiting() = %d after the proof", n)
	}
	r.h.ClosedGen(d.k.id, d.k.gen) // a later drop must not decrement again
	r.h.ClosedGen(d.k.id, d.k.gen)
	if n := r.g.awaiting(); n != 0 {
		t.Fatalf("awaiting() = %d after drops", n)
	}
	k, _ := r.conn(2)
	_, frame := r.pairStart(r.device(), secretOf(t, r.issue()))
	if _, err := r.h.ServeGen(k.id, k.gen, frame); err != nil {
		t.Fatal(err)
	}
	if n := r.g.awaiting(); n != 1 {
		t.Fatalf("awaiting() = %d with one unproven pairing", n)
	}
	r.h.ClosedGen(k.id, k.gen)
	if n := r.g.awaiting(); n != 0 {
		t.Fatalf("awaiting() = %d after the close", n)
	}
}

// L6: message 6 of one connection, through the gate's serve (not ServeGen, whose close would reset the count).
func TestReview_L6_SixthMessageIsRefusedByTheCap(t *testing.T) {
	r := newPairRig(t)
	d := r.pairUntilSAS(1, r.issue()) // messages 1 (PAIR_M1) and 2 (confirm)
	junk := bytes.Repeat([]byte{7}, 33)
	for i := 3; i <= maxHandshakeMsgs; i++ {
		if _, _, err := r.g.serve(r.h, d.k, junk); !errors.Is(err, errPairState) {
			t.Fatalf("message %d: %v, want the state refusal", i, err)
		}
	}
	if _, _, err := r.g.serve(r.h, d.k, junk); !errors.Is(err, errPairTooMany) {
		t.Fatalf("message %d: %v, want the message cap", maxHandshakeMsgs+1, err)
	}
}

// L6: 7 IK handshakes in flight plus 1 pairing that has not proven the ticket is 8: the next one is refused.
func TestReview_L6_SevenPendingPlusOneAwaitingIsTheCap(t *testing.T) {
	r := newPairRig(t)
	k, _ := r.conn(1)
	_, frame := r.pairStart(r.device(), secretOf(t, r.issue()))
	if _, err := r.h.ServeGen(k.id, k.gen, frame); err != nil {
		t.Fatal(err)
	}
	r.h.mu.Lock()
	r.h.pending = map[connRef]uint64{}
	for i := 0; i < maxUnfinished-1; i++ {
		r.h.pending[connRef{uint32(100 + i), 1}] = uint64(i + 1)
	}
	r.h.mu.Unlock()
	k2, _ := r.conn(2)
	_, m1, _ := r.device().StartReconnect()
	if _, err := r.h.ServeGen(k2.id, k2.gen, m1); err == nil || !strings.Contains(err.Error(), "unfinished") {
		t.Fatalf("7 pending + 1 awaiting did not hit the cap: %v", err)
	}
}

// M1/L6: a send failure revokes the device, tells the relay, and leaves the world device for the owner.
// (see TestReview_M1_...: it fills the sender)

// M3a: HTTP redeem and a cancel withdraw the offer.
func TestReview_M3_CancelClosesTheRelayWindow(t *testing.T) {
	r := newPairRig(t)
	ticket := r.issue()
	if c, b := r.post("/aiagent/api/connect/pair/cancel", r.f.rootTok, `{"id":"`+sha256hex(ticket)+`"}`); c != 200 {
		t.Fatalf("cancel %d %s", c, b)
	}
	if w := r.windows(); len(w) != 2 || !w[1].IsZero() {
		t.Fatalf("windows after a cancel: %v", w)
	}
	// withdrawing some other ticket does not close the open window
	t2 := r.issue()
	r.g.WithdrawPairTicket(sha256hex(ticket))
	if w := r.windows(); !w[len(w)-1].After(r.clk.Now()) {
		t.Fatalf("an unrelated withdraw closed the window: %v", w)
	}
	_ = t2
}

// M3b/M3c: the window writer.
type slowPairConn struct {
	*fakeConn
	gate   chan struct{}
	holdMu sync.Mutex
	held   int
}

func (c *slowPairConn) Write(ctx context.Context, t MsgType, b []byte) error {
	if t == Text && bytes.Contains(b, []byte(`"op":"pair"`)) {
		c.holdMu.Lock()
		first := c.held == 0
		c.held++
		c.holdMu.Unlock()
		if first {
			select {
			case <-c.gate:
			case <-ctx.Done():
			}
		}
	}
	return c.fakeConn.Write(ctx, t, b)
}

func TestReview_M3_SetPairWindowNeverBlocksAndTheLatestValueWins(t *testing.T) {
	fc := &slowPairConn{fakeConn: newFakeConn(), gate: make(chan struct{})}
	d, _ := fakeDialer2(fc)
	c := newTestClient(t, d)
	clk := &pairClock{t: time.Now()}
	c.Now = clk.Now
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	fc.waitWritten(t, isText(`{"op":"allow","devices":[]}`))
	start := time.Now()
	c.SetPairWindow(clk.Now().Add(5 * time.Minute)) // its write blocks on the socket
	time.Sleep(50 * time.Millisecond)
	c.SetPairWindow(time.Time{}) // must not wait for the first write
	if time.Since(start) > 2*time.Second {
		t.Fatal("SetPairWindow blocked on the socket write")
	}
	close(fc.gate)
	fc.waitWritten(t, isText(`{"op":"pair","until":0}`))
	var last int64 = -1
	for _, fr := range fc.written() {
		if u, ok := pairUntilOf(t, fr); ok {
			last = u
		}
	}
	if last != 0 {
		t.Fatalf("the last pair message is until=%d, the close was overtaken", last)
	}
}

func fakeDialer2(c Conn) (DialFunc, *int) {
	n := 0
	return func(ctx context.Context, url string, h httpHeader) (Conn, error) {
		if n > 0 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		n++
		return c, nil
	}, &n
}

// L5: the window we ask for stays well under the Worker's 600 s limit (relay/src/proto.ts).
func TestReview_L5_PairWindowKeepsAMarginUnderTheWorkersLimit(t *testing.T) {
	if maxPairWindow > 600*time.Second-30*time.Second {
		t.Fatalf("maxPairWindow = %v leaves less than 30 s under the Worker's 600 s", maxPairWindow)
	}
}
