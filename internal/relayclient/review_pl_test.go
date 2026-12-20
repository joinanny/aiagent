package relayclient

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// M3: an attacker (or an abandoned tab) parks a pairing at the SAS step; the owner presses "New code" and
// expects the new link to work. It must not stay busy until the idle timeout.
func TestReviewPLNewCodeRecoversFromAParkedPairing(t *testing.T) {
	r := newPairRig(t)
	t1 := r.issue()
	_ = r.pairUntilSAS(1, t1) // parked at the owner's 6 digits, never confirmed
	t2 := r.issue()           // owner: "New code" (the dialog cancels t1 and issues t2)
	k, _ := r.conn(2)
	_, frame := r.pairStart(r.device(), secretOf(t, t2))
	if _, err := r.h.ServeGen(k.id, k.gen, frame); err != nil {
		t.Fatalf("the new code cannot be used while an old parked pairing lingers: %v", err)
	}
}

// M3b: after New code the owner types the digits of the NEW device; the parked old pairing must not be the one checked.
func TestReviewPLConfirmChecksTheOldParkedPairing(t *testing.T) {
	r := newPairRig(t)
	t1 := r.issue()
	old := r.pairUntilSAS(1, t1)
	_ = r.issue()
	// the owner types the old (parked) device's digits: it is still accepted although its ticket was replaced
	code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+old.sas+`"}`)
	if code == 200 {
		t.Fatalf("the digits of a pairing whose code was replaced were accepted")
	}
}

func ticketIDOf(ticket string) string {
	sum := sha256.Sum256([]byte(ticket))
	return hex.EncodeToString(sum[:])
}

// A: offers are per ticket. A second ticket (a second admin tab) does not delete the first one's offer: when the
// second goes away the first pairs again.
func TestReviewPLOffersArePerTicket(t *testing.T) {
	r := newPairRig(t)
	t1 := r.issue()
	t2 := r.issue()
	r.g.WithdrawPairTicket(ticketIDOf(t2))
	d := r.pairUntilSAS(1, t1)
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+d.sas+`"}`); code != 200 {
		t.Fatalf("the first tab's ticket no longer pairs after the second was withdrawn: %d", code)
	}
}

// M3: withdrawing the ticket a parked pairing took ends that pairing: its digits are refused and the slot is free.
func TestReviewPLWithdrawEndsTheParkedPairingOfThatTicket(t *testing.T) {
	r := newPairRig(t)
	t1 := r.issue()
	old := r.pairUntilSAS(1, t1)
	r.g.WithdrawPairTicket(ticketIDOf(t1))
	if code, _ := r.post("/aiagent/api/connect/pair/confirm", r.f.rootTok, `{"sas":"`+old.sas+`"}`); code == 200 {
		t.Fatal("the digits of a withdrawn code were accepted")
	}
	if r.srv.IsAllowed(old.dev.Hash()) {
		t.Fatal("a withdrawn pairing was allowed")
	}
}

// the window follows the live offers: closed only when none is left
func TestReviewPLWindowStaysOpenWhileAnotherOfferLives(t *testing.T) {
	r := newPairRig(t)
	t1 := r.issue()
	t2 := r.issue()
	r.mu.Lock()
	n := len(r.wins)
	r.mu.Unlock()
	r.g.WithdrawPairTicket(ticketIDOf(t2))
	r.mu.Lock()
	last := r.wins[len(r.wins)-1]
	r.mu.Unlock()
	if len(r.wins) <= n || last.IsZero() {
		t.Fatalf("the window closed with another offer still live: %v", r.wins)
	}
	r.g.WithdrawPairTicket(ticketIDOf(t1))
	r.mu.Lock()
	last = r.wins[len(r.wins)-1]
	r.mu.Unlock()
	if !last.IsZero() {
		t.Fatal("the window stayed open with no offer")
	}
}

// hasOffer says whether the relay still holds an offer for this ticket (it does until the world withdraws it:
// cancel, expiry of the dialog, sign-out), without taking anything.
func (g *PairGate) hasOffer(ticket string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.offers[ticketIDOf(ticket)] != nil
}
