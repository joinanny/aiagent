package relaytls

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sync"
	"time"
)

// Pairing over v2. The phone connects with a fresh device key, the TLS handshake proves it holds that key and
// the host proves it holds the QR-pinned CA. The phone then sends the ticket INSIDE the verified session. Both
// sides derive the SAS from the TLS exporter and the ticket; the owner types the phone's six digits into the
// host. Only then is the device key enrolled and a device token minted.
//
// Known delta against Noise IKpsk2 (accepted by the owner, docs/V6_RELAY_TLS_V2.md section 8): the ticket is
// not mixed into the key schedule, because crypto/tls has no external PSK. An attacker who holds the host's
// CA key AND sits in the relay during the window could complete the handshake as the host; the SAS exposes
// that (its session has a different exporter) only if the owner checks it.

var ticketRE = regexp.MustCompile(`^pair_[A-Za-z0-9_-]{43}$`)

// Tunables, vars so tests can shorten them.
var (
	// PairHandshake bounds the TLS handshake plus the ticket message of a pairing connection.
	PairHandshake = 10 * time.Second
	// PairConfirmWait is how long a redeemed ticket waits for the owner's six digits.
	PairConfirmWait = 3 * time.Minute
)

var (
	errPairNoOffer = errors.New("relaytls: no ticket is open")
	errPairBusy    = errors.New("relaytls: a pairing is already in flight")
	errPairNothing = errors.New("relaytls: nothing is waiting for the owner")
	errPairSAS     = errors.New("relaytls: confirmation failed")
)

// Backend is the world's side of a pairing ticket (the same interface relayclient.PairBackend names).
type Backend interface {
	// TakePairTicket consumes ticket once, the same atomic step as the HTTP redeem. mint runs after the
	// owner's confirmation.
	TakePairTicket(ticket string) (mint func(name, platform, model string) (deviceID, token string, err error), ok bool)
}

type offer struct {
	id      string // hex SHA-256 of the ticket string, as the world names it
	hash    [32]byte
	expires time.Time
}

type awaiting struct {
	sas  string
	done chan error // buffered 1: the owner's single attempt
}

// Pairing is the ticket book and the owner-confirmation point of v2 pairing. It implements the
// world.RelayPairing methods (OfferPairTicket, ConfirmPairSAS, WithdrawPairTicket) and PairLink.
type Pairing struct {
	Backend Backend
	Host    *Host
	Devices *DeviceStore
	Now     func() time.Time
	// OnWindow is told when the relay's pair window must open (until) or close (zero time).
	OnWindow func(until time.Time)
	// OnAllowChanged is told that the allow list changed.
	OnAllowChanged func()
	Logger         interface{ Printf(string, ...any) }

	mu      sync.Mutex
	offers  map[string]offer
	pending *awaiting
}

func (g *Pairing) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Pairing) logf(f string, a ...any) {
	if g.Logger != nil {
		g.Logger.Printf(f, a...)
	}
}

// OfferPairTicket records a ticket the world issued. Several may be open; each lives until its own expiry.
// A malformed ticket is ignored. Only the SHA-256 is kept, never the ticket.
func (g *Pairing) OfferPairTicket(ticket string, expires time.Time) {
	if !ticketRE.MatchString(ticket) || !g.now().Before(expires) {
		return
	}
	sum := sha256.Sum256([]byte(ticket))
	g.mu.Lock()
	if g.offers == nil {
		g.offers = map[string]offer{}
	}
	g.pruneLocked()
	id := hex.EncodeToString(sum[:])
	g.offers[id] = offer{id: id, hash: sum, expires: expires}
	until := g.windowLocked()
	g.mu.Unlock()
	if g.OnWindow != nil {
		g.OnWindow(until)
	}
}

// WithdrawPairTicket forgets the ticket with this id (redeemed over HTTP or cancelled).
func (g *Pairing) WithdrawPairTicket(id string) {
	g.mu.Lock()
	delete(g.offers, id)
	until := g.windowLocked()
	g.mu.Unlock()
	if g.OnWindow != nil {
		g.OnWindow(until)
	}
}

func (g *Pairing) pruneLocked() {
	now := g.now()
	for id, o := range g.offers {
		if !now.Before(o.expires) {
			delete(g.offers, id)
		}
	}
}

// windowLocked is the latest expiry of any open offer, zero when none.
func (g *Pairing) windowLocked() time.Time {
	g.pruneLocked()
	var until time.Time
	for _, o := range g.offers {
		if o.expires.After(until) {
			until = o.expires
		}
	}
	return until
}

// Open reports whether a ticket is open, i.e. whether an unknown device key may complete a handshake.
func (g *Pairing) Open() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.windowLocked().IsZero()
}

// take finds the open offer for ticket (every offer is compared, so time does not say which matched) and
// closes it.
func (g *Pairing) take(ticket string) bool {
	sum := sha256.Sum256([]byte(ticket))
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pruneLocked()
	found := ""
	for id, o := range g.offers {
		if subtle.ConstantTimeCompare(o.hash[:], sum[:]) == 1 {
			found = id
		}
	}
	if found == "" {
		return false
	}
	delete(g.offers, found)
	return true
}

type pairRequest struct {
	Op       string `json:"op"`
	Ticket   string `json:"ticket"`
	Name     string `json:"name,omitempty"`
	Platform string `json:"platform,omitempty"`
	Model    string `json:"model,omitempty"`
}

type pairReply struct {
	OK       bool   `json:"ok"`
	Token    string `json:"token,omitempty"`
	DeviceID string `json:"deviceId,omitempty"`
}

// redeem runs the pairing conversation on an established TLS session whose device key is not enrolled. It
// returns the enrolled SPKI hash on success. Whatever happens, the ticket is used up once it was read.
func (g *Pairing) redeem(ctx context.Context, tr *Transport, cs tls.ConnectionState, spki [32]byte) error {
	if g.Backend == nil || g.Devices == nil {
		return errPairNoOffer
	}
	raw, err := tr.Recv()
	if err != nil {
		return err
	}
	var req pairRequest
	if len(raw) > 4096 || json.Unmarshal(raw, &req) != nil || req.Op != "redeem" || !ticketRE.MatchString(req.Ticket) {
		return errPairSAS
	}
	// One pairing at a time. The slot is taken before the ticket, so a second phone cannot burn a ticket
	// it can never finish.
	aw := &awaiting{done: make(chan error, 1)}
	g.mu.Lock()
	if g.pending != nil {
		g.mu.Unlock()
		return errPairBusy
	}
	g.pending = aw
	g.mu.Unlock()
	release := func() {
		g.mu.Lock()
		if g.pending == aw {
			g.pending = nil
		}
		g.mu.Unlock()
	}
	defer release()

	if !g.take(req.Ticket) {
		return errPairNoOffer
	}
	mint, ok := g.Backend.TakePairTicket(req.Ticket)
	if !ok || mint == nil {
		return errPairNoOffer
	}
	sas, err := SAS(cs, []byte(req.Ticket))
	if err != nil {
		return err
	}
	g.mu.Lock()
	aw.sas = sas
	g.mu.Unlock()

	wctx, cancel := context.WithTimeout(ctx, PairConfirmWait)
	defer cancel()
	select {
	case err := <-aw.done:
		if err != nil {
			return err
		}
	case <-wctx.Done():
		return wctx.Err()
	}
	id, token, err := mint(req.Name, req.Platform, req.Model)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(spki[:])
	if err := g.Devices.Put(hash, Device{DeviceID: id, Name: req.Name, TokenHash: hex.EncodeToString(sum[:])}); err != nil {
		return err
	}
	if g.OnAllowChanged != nil {
		g.OnAllowChanged()
	}
	if g.OnWindow != nil {
		g.mu.Lock()
		until := g.windowLocked()
		g.mu.Unlock()
		g.OnWindow(until)
	}
	b, _ := json.Marshal(pairReply{OK: true, Token: token, DeviceID: id})
	return tr.Send(b)
}

// Waiting reports whether a redeemed ticket waits for the owner's digits.
func (g *Pairing) Waiting() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pending != nil && g.pending.sas != ""
}

// ConfirmPairSAS is the owner typing the six digits the phone shows. It is one attempt: a wrong code ends
// that pairing for good. Every failure is the same error.
func (g *Pairing) ConfirmPairSAS(code string) error {
	g.mu.Lock()
	aw := g.pending
	sas := ""
	if aw != nil {
		sas = aw.sas
	}
	if aw == nil || sas == "" {
		g.mu.Unlock()
		return errPairNothing
	}
	g.pending = nil // one attempt, win or lose
	g.mu.Unlock()
	if len(code) != len(sas) || subtle.ConstantTimeCompare([]byte(code), []byte(sas)) != 1 {
		aw.done <- errPairSAS
		return errPairSAS
	}
	aw.done <- nil
	return nil
}

// PairLink builds the fragment of the v2 pairing link: version, serverId, the host CA certificate (the trust
// anchor; its SPKI hash is the pin and the serverId derives from it), the ticket and the relay origin. The
// ticket is the only secret in it.
//
//	v=2&s=<serverId>&c=<base64url CA DER>&t=<pair_ ticket>&r=<relay origin>
func (g *Pairing) PairLink(ticket, relayOrigin string) (string, error) {
	if g.Host == nil {
		return "", errors.New("relaytls: no host identity")
	}
	if !ticketRE.MatchString(ticket) {
		return "", errors.New("relaytls: bad ticket")
	}
	return "v=2&s=" + g.Host.ServerID() + "&c=" + base64.RawURLEncoding.EncodeToString(g.Host.CA.Cert.Raw) +
		"&t=" + ticket + "&r=" + relayOrigin, nil
}
