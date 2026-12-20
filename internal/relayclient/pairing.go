package relayclient

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// Pairing over the relay (V6 relay slice A3, docs/V6_RELAY_PHASE1.md 4.2).
//
// Wire: the device's first payload on a pairing connection is PAIR_M1 = 0x01 0x01 || IKpsk2 message 1 (98
// bytes). The server answers PAIR_M2 = 0x01 0x02 || message 2. The device then sends its key-confirmation
// frame (the Noise transport frame of relaycrypto, no outer header), and waits. After the owner has typed
// the 6 digits, the server's only answer is one Noise frame holding {"ok":true,"token":..,"deviceId":..}.
// An IK first message is exactly 96 bytes with no header (T1), so the two cannot be mistaken for each other.
//
// The pre-shared key is the 32 bytes of the world's one-time pairing ticket. The world takes the ticket
// (PairBackend.TakePairTicket, the same atomic take as the HTTP redeem) at the first handshake message,
// win or lose, so a ticket pairs once, over HTTP or over the relay, never both.

const (
	pairVer    = 0x01
	pairTypeM1 = 0x01
	pairTypeM2 = 0x02
	pairM1Len  = 2 + 96 // header + Noise IK message 1 with an empty payload

	// maxHandshakeMsgs is the plan's cap of 4.2: handshake messages from one connection before it is closed.
	maxHandshakeMsgs = 5
	// maxUnfinished is the plan's cap of 4.2 on handshakes that have not finished, relay-wide (the relay's
	// own device cap is the same number).
	maxUnfinished = 8
)

// PairTokenChecker is an optional extra of a PairBackend: it says whether a minted device token still exists.
type PairTokenChecker interface {
	PairedTokenValid(token string) bool
}

// PairBackend is the world's side of a pairing ticket. *world.Service implements it.
type PairBackend interface {
	// TakePairTicket consumes ticket once (the same step as the HTTP redeem). ok false: unknown, used,
	// expired or its page token is gone. mint is called after the owner's confirmation and returns the new
	// device's id and token.
	TakePairTicket(ticket string) (mint func(name, platform, model string) (deviceID, token string, err error), ok bool)
}

var (
	errPairNoOffer  = errors.New("relay pairing: no ticket is open")
	errPairBusy     = errors.New("relay pairing: a pairing is already in flight")
	errPairCap      = errors.New("relay pairing: too many unfinished handshakes")
	errPairReplay   = errors.New("relay pairing: handshake message replayed")
	errPairState    = errors.New("relay pairing: unexpected message")
	errPairTooMany  = errors.New("relay pairing: too many handshake messages on this connection")
	errPairNothing  = errors.New("relay pairing: nothing is waiting for the owner")
	errPairNoSender = errors.New("relay pairing: no sender for this connection")
)

type pairState int

const (
	pairAwaitConfirm pairState = iota + 1 // M2 sent, the device has not proven it knew the ticket
	pairAwaitSAS                          // proven; waiting for the owner's 6 digits
	pairConfirming                        // the owner's attempt is running (one attempt only)
	pairDone                              // token sent, or the attempt failed; nothing more is accepted
)

type pairOffer struct {
	secret  [32]byte
	expires time.Time
	id      string // hex SHA-256 of the ticket string, as pair.go names it
	seq     uint64 // order of offering: the newest live offer is the one a PAIR_M1 uses
}

type pairConn struct {
	state      pairState
	sp         *relaycrypto.ServerPairing
	mint       func(name, platform, model string) (string, string, error)
	send       func([]byte) error
	sum        [32]byte // hash of PAIR_M1, the replay-memory key
	deviceHash string
	ticketID   string // the offer this pairing took (hex SHA-256 of its ticket)
	counted    bool   // true while this connection is in g.await; changed only under g.mu, so it is released once
}

// PairGate runs pairing over the relay for a NoiseHandler. Zero value plus Server and Backend is usable.
// It implements world.RelayPairing (OfferPairTicket, ConfirmPairSAS).
type PairGate struct {
	// Server is the Noise server whose allowlist a paired device joins. It needs a device store.
	Server *relaycrypto.Server
	// Backend takes tickets and mints tokens; nil refuses every pairing.
	Backend PairBackend
	// Now is the clock for offer expiry; nil is time.Now.
	Now func() time.Time
	// OnWindow is told when the relay's pair window must open (until) or close (zero time): Client.SetPairWindow.
	OnWindow func(until time.Time)
	// OnAllowChanged tells the relay the allowlist changed: Client.NotifyDevicesChanged.
	OnAllowChanged func()
	// Logger gets error classes only, never a ticket, token, key or SAS.
	Logger interface{ Printf(string, ...any) }

	mu      sync.Mutex
	h       *NoiseHandler
	offers  map[string]*pairOffer // one per ticket id: a new offer never replaces another ticket's
	offered uint64
	conns   map[connRef]*pairConn
	msgs    map[connRef]int
	await   atomic.Int32 // connections in pairAwaitConfirm
}

func (g *PairGate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *PairGate) logf(format string, args ...any) {
	if g.Logger != nil {
		g.Logger.Printf(format, args...)
	}
}

// ticketOf is the ticket string of 32 secret bytes (pair.go: pair_ + base64url).
func ticketOf(secret [32]byte) string {
	return "pair_" + base64.RawURLEncoding.EncodeToString(secret[:])
}

// OfferPairTicket records a ticket the world issued for the relay (world.RelayPairing), one entry per ticket:
// another ticket's offer is not replaced, and withdrawing one leaves the others. A PAIR_M1 uses the newest live
// offer (under psk2 the server cannot tell which ticket a device used before it takes one, so with two live
// offers a device holding the older ticket fails; the world offers only a dialog's own link ticket, one per
// dialog). A pairing parked at the owner's 6 digits belongs to an older ticket and is dropped, so a new code
// always works at once and the old digits are never checked against the new code. The relay is told to open
// its pair window until the latest offer ends. A malformed ticket is ignored. The ticket is not stored by
// string: only its 32 bytes, which are the pre-shared key.
func (g *PairGate) OfferPairTicket(ticket string, expires time.Time) {
	raw, err := base64.RawURLEncoding.DecodeString(trimPairPrefix(ticket))
	if err != nil || len(raw) != 32 || !g.now().Before(expires) {
		return
	}
	sum := sha256.Sum256([]byte(ticket))
	o := &pairOffer{expires: expires, id: hex.EncodeToString(sum[:])}
	copy(o.secret[:], raw)
	clear(raw)
	g.mu.Lock()
	if g.offers == nil {
		g.offers = map[string]*pairOffer{}
	}
	if old := g.offers[o.id]; old != nil {
		clear(old.secret[:])
	}
	g.offered++
	o.seq = g.offered
	g.offers[o.id] = o
	g.pruneOffersLocked()
	until := g.windowLocked()
	g.mu.Unlock()
	g.dropParked("")
	if g.OnWindow != nil {
		g.OnWindow(until)
	}
}

// pruneOffersLocked forgets expired offers. g.mu is held.
func (g *PairGate) pruneOffersLocked() {
	now := g.now()
	for id, o := range g.offers {
		if !now.Before(o.expires) {
			clear(o.secret[:])
			delete(g.offers, id)
		}
	}
}

// windowLocked is when the relay's pair window should end: the latest live offer, or zero when there is none.
func (g *PairGate) windowLocked() time.Time {
	var until time.Time
	for _, o := range g.offers {
		if o.expires.After(until) {
			until = o.expires
		}
	}
	return until
}

// newestOfferLocked is the live offer a PAIR_M1 uses, or nil. g.mu is held.
func (g *PairGate) newestOfferLocked() *pairOffer {
	g.pruneOffersLocked()
	var best *pairOffer
	for _, o := range g.offers {
		if best == nil || o.seq > best.seq {
			best = o
		}
	}
	return best
}

// WithdrawPairTicket drops the offer for the ticket whose id (hex SHA-256 of the ticket string) is given: the
// world calls it when that ticket was redeemed over HTTP or cancelled, so the relay's pair window closes with
// it (world.RelayPairing). A pairing that took that ticket and waits for the owner's digits goes with it.
func (g *PairGate) WithdrawPairTicket(id string) {
	g.mu.Lock()
	o := g.offers[id]
	if o != nil {
		clear(o.secret[:])
		delete(g.offers, id)
	}
	until := g.windowLocked()
	g.mu.Unlock()
	g.dropParked(id)
	if o != nil && g.OnWindow != nil {
		g.OnWindow(until)
	}
}

// dropParked ends every pairing that is waiting (for the device's proof or for the owner's digits) and took the
// ticket with this id; an empty id means every such pairing. The device's pending key is forgotten and its
// connection closed; the allowlist is never touched. A pairing the owner is confirming right now is left alone.
func (g *PairGate) dropParked(id string) {
	g.mu.Lock()
	var ks []connRef
	for k, pc := range g.conns {
		if (pc.state == pairAwaitConfirm || pc.state == pairAwaitSAS) && (id == "" || pc.ticketID == id) {
			ks = append(ks, k)
		}
	}
	h := g.h
	g.mu.Unlock()
	for _, k := range ks {
		g.drop(k)
		g.closeConn(h, k)
	}
}

func trimPairPrefix(t string) string {
	if len(t) > 5 && t[:5] == "pair_" {
		return t[5:]
	}
	return ""
}

// isPairM1 says whether a first payload is PAIR_M1. The test is the exact length and header, so an IK
// message 1 (96 bytes) is never taken for one.
func isPairM1(p []byte) bool {
	return len(p) == pairM1Len && p[0] == pairVer && p[1] == pairTypeM1
}

// admitMsg counts one handshake message of connection k and reports whether it is still within the cap.
func (g *PairGate) admitMsg(k connRef) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.msgs == nil {
		g.msgs = map[connRef]int{}
	}
	g.msgs[k]++
	return g.msgs[k] <= maxHandshakeMsgs
}

func (g *PairGate) forgetMsgs(k connRef) {
	g.mu.Lock()
	delete(g.msgs, k)
	g.mu.Unlock()
}

// awaiting is how many pairings have answered M2 and not yet proven the ticket.
func (g *PairGate) awaiting() int {
	if g == nil {
		return 0
	}
	return int(g.await.Load())
}

// established says whether connection k has proven the ticket: from then the 10 s handshake deadline no
// longer applies (the owner may take minutes) and the idle timeout does.
func (g *PairGate) established(k connRef) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	pc := g.conns[k]
	return pc != nil && pc.state >= pairAwaitSAS
}

// serve handles a payload of a connection that is not an established IK session. handled false: it is not a
// pairing message and the caller treats it as IK message 1.
func (g *PairGate) serve(h *NoiseHandler, k connRef, payload []byte) (handled bool, reply []byte, err error) {
	g.mu.Lock()
	g.h = h
	pc := g.conns[k]
	g.mu.Unlock()
	if pc == nil {
		if !isPairM1(payload) {
			return false, nil, nil
		}
		if !g.admitMsg(k) {
			return true, nil, errPairTooMany
		}
		reply, err = g.begin(h, k, payload)
		return true, reply, err
	}
	if !g.admitMsg(k) {
		return true, nil, errPairTooMany
	}
	g.mu.Lock()
	st := pc.state
	still := g.conns[k] == pc
	g.mu.Unlock()
	if !still {
		return true, nil, errPairState // dropped while this message was on its way
	}
	if st != pairAwaitConfirm {
		return true, nil, errPairState // while the owner decides the device says nothing
	}
	if err := pc.sp.Complete(payload); err != nil {
		return true, nil, err
	}
	g.mu.Lock()
	if g.conns[k] != pc { // closed while Complete ran: Complete parked the device after drop looked, so forget it here
		hash := pc.deviceHash
		g.mu.Unlock()
		g.Server.DropPending(hash)
		return true, nil, errPairState
	}
	pc.state = pairAwaitSAS
	g.uncountLocked(pc)
	g.mu.Unlock()
	h.keepM1(pc.sum)
	return true, nil, nil
}

// uncountLocked takes pc out of the awaiting count, once. g.mu is held.
func (g *PairGate) uncountLocked(pc *pairConn) {
	if pc.counted {
		pc.counted = false
		g.await.Add(-1)
	}
}

// begin answers PAIR_M1: replay memory, the in-flight and unfinished caps, then the one atomic ticket take,
// then message 2. Anything that fails before the take leaves the open ticket untouched.
func (g *PairGate) begin(h *NoiseHandler, k connRef, frame []byte) ([]byte, error) {
	if g.Backend == nil || g.Server == nil {
		return nil, errPairNoOffer
	}
	sum := sha256.Sum256(frame)
	send := h.senderFor(k)
	if send == nil {
		return nil, errPairNoSender
	}
	if !h.reserveM1(sum) {
		return nil, errPairReplay
	}
	release := func() { h.releaseM1(sum) }

	g.mu.Lock()
	// the cap is checked where the connection is registered, under g.mu, so two pairings cannot both pass it
	if h.pendingCount()+g.awaiting() >= maxUnfinished {
		g.mu.Unlock()
		release()
		return nil, errPairCap
	}
	for _, other := range g.conns {
		if other.state != pairDone {
			g.mu.Unlock()
			release()
			return nil, errPairBusy
		}
	}
	o := g.newestOfferLocked()
	if o == nil {
		g.mu.Unlock()
		release()
		return nil, errPairNoOffer
	}
	delete(g.offers, o.id) // taken: win or lose, this ticket is not offered again
	until := g.windowLocked()
	defer clear(o.secret[:])
	pc := &pairConn{state: pairAwaitConfirm, send: send, sum: sum, counted: true, ticketID: o.id}
	if g.conns == nil {
		g.conns = map[connRef]*pairConn{}
	}
	g.conns[k] = pc // holds the in-flight slot from here
	g.await.Add(1)
	g.mu.Unlock()
	if g.OnWindow != nil {
		g.OnWindow(until) // the relay's window closes with the ticket (when no other offer is live)
	}

	fail := func(err error) ([]byte, error) {
		g.mu.Lock()
		if g.conns[k] == pc {
			delete(g.conns, k)
		}
		g.uncountLocked(pc)
		g.mu.Unlock()
		release()
		return nil, err
	}
	mint, ok := g.Backend.TakePairTicket(ticketOf(o.secret))
	if !ok {
		return fail(relaycrypto.ErrNoPairing)
	}
	msg2, sp, err := g.Server.AcceptPairingWith(frame[2:], o.secret[:], o.expires)
	if err != nil {
		return fail(err)
	}
	g.mu.Lock()
	if g.conns[k] != pc { // the connection ended while the ticket was being taken
		g.mu.Unlock()
		release()
		return nil, errPairState
	}
	pc.sp, pc.mint, pc.deviceHash = sp, mint, sp.DeviceHash()
	g.mu.Unlock()
	return append([]byte{pairVer, pairTypeM2}, msg2...), nil
}

// drop forgets everything about connection k (closed by either side). A pairing the owner has not decided
// is cancelled; the allowlist is never touched.
func (g *PairGate) drop(k connRef) {
	g.mu.Lock()
	pc := g.conns[k]
	h := g.h
	delete(g.conns, k)
	delete(g.msgs, k)
	var st pairState
	var hash string
	var sum [32]byte
	if pc != nil {
		st, hash, sum = pc.state, pc.deviceHash, pc.sum
		g.uncountLocked(pc)
	}
	g.mu.Unlock()
	if pc == nil {
		return
	}
	if st == pairAwaitConfirm && h != nil {
		h.releaseM1(sum)
	}
	if (st == pairAwaitConfirm || st == pairAwaitSAS) && hash != "" && g.Server != nil {
		g.Server.DropPending(hash)
	}
}

// dropID is drop for every connection with that id (the id-only close path).
func (g *PairGate) dropID(id uint32) {
	g.mu.Lock()
	var ks []connRef
	for k := range g.conns {
		if k.id == id {
			ks = append(ks, k)
		}
	}
	for k := range g.msgs {
		if k.id == id {
			ks = append(ks, k)
		}
	}
	g.mu.Unlock()
	for _, k := range ks {
		g.drop(k)
	}
}

// ConfirmPairSAS is the owner typing the 6 digits (world.RelayPairing). One attempt for the one pairing
// that is waiting. A match mints the device token (the HTTP redeem's code), persists the binding to its
// deviceHash, allows the device and sends the token to it inside the Noise session. Every failure closes the
// pairing connection and returns one error.
func (g *PairGate) ConfirmPairSAS(sas string) error {
	g.mu.Lock()
	var k connRef
	var pc *pairConn
	for ck, c := range g.conns {
		if c.state == pairAwaitSAS {
			k, pc = ck, c
			break
		}
	}
	if pc == nil {
		g.mu.Unlock()
		return errPairNothing
	}
	pc.state = pairConfirming
	h := g.h
	g.mu.Unlock()

	var token, devID string
	short := pc.deviceHash
	if len(short) > 8 {
		short = short[:8]
	}
	sess, err := g.Server.ConfirmBound(pc.deviceHash, sas, func() (relaycrypto.DeviceBinding, error) {
		id, tok, err := pc.mint("relay "+short, "", "")
		if err != nil {
			return relaycrypto.DeviceBinding{}, err
		}
		sum := sha256.Sum256([]byte(tok))
		token, devID = tok, id
		return relaycrypto.DeviceBinding{DeviceID: id, Name: "relay " + short, TokenHash: hex.EncodeToString(sum[:])}, nil
	}, func(b relaycrypto.DeviceBinding) {
		g.logf("relay pairing: device %.8s could not be stored; its token (id %s) is not delivered, revoke it in the device list", pc.deviceHash, b.DeviceID)
	})
	finish := func() {
		g.mu.Lock()
		pc.state = pairDone
		g.mu.Unlock()
	}
	if err != nil {
		finish()
		g.closeConn(h, k)
		return err
	}
	defer sess.Close() // the pairing session ends here; the device comes back with IK
	// the world token may have been revoked between the mint and the store write (the revoke hook found no
	// relay record then). The record exists now, so a revoke from here on is seen; this check covers the one before.
	if tc, ok := g.Backend.(PairTokenChecker); ok && !tc.PairedTokenValid(token) {
		g.logf("relay pairing: the token for device %.8s was revoked while it was being paired", pc.deviceHash)
		_, _ = g.Server.RevokeDevice(pc.deviceHash)
		finish()
		g.closeConn(h, k)
		if g.OnAllowChanged != nil {
			g.OnAllowChanged()
		}
		return errPairState
	}
	if g.OnAllowChanged != nil {
		g.OnAllowChanged()
	}
	body, _ := json.Marshal(struct {
		OK       bool   `json:"ok"`
		Token    string `json:"token"`
		DeviceID string `json:"deviceId"`
	}{true, token, devID})
	frame, err := sess.Seal(body)
	if err == nil {
		err = pc.send(frame)
	}
	finish()
	if err != nil {
		// the device never got its token: take it off the allowlist; the world's record stays visible to the owner
		g.logf("relay pairing: the token for device %.8s could not be delivered: %v", pc.deviceHash, err)
		_, _ = g.Server.RevokeDevice(pc.deviceHash)
		if g.OnAllowChanged != nil {
			g.OnAllowChanged() // the relay hears the removal now, not at the next wake-up
		}
		g.closeConn(h, k)
		return err
	}
	return nil
}

// closeConn ends connection k here and at the relay.
func (g *PairGate) closeConn(h *NoiseHandler, k connRef) {
	if h == nil {
		return
	}
	h.ClosedGen(k.id, k.gen)
	if h.CloseConn != nil {
		h.CloseConn(k.id, k.gen)
	}
}

// PairLink builds the fragment of the pairing link for ticket (pair_...) and the relay origin, from this
// server's own public keys (world.RelayPairLinker). The ticket is the only secret in it; nothing is logged.
func (g *PairGate) PairLink(ticket, relayOrigin string) (string, error) {
	if g.Server == nil {
		return "", errors.New("relay: no server identity")
	}
	x, e := g.Server.PublicKeys()
	return relaycrypto.PairLinkFragment(x, e, ticket, relayOrigin)
}
