// internal/world/pair.go
//
// Pairing codes: how the phone app gets a token without the token ever being
// drawn on the screen.
//
//	POST /aiagent/api/connect/pair         token — {origin} → {id, code, expiresAt, qr}
//	POST /aiagent/api/connect/pair/cancel  token — {id} ends that one code
//	(redeeming a code gives the phone its own token with the page's scope)
//	POST /aiagent/pair              no token — {code: "pair_…", name?, platform?, model?} → {token}
//
// The page asks for a code; the QR holds only a one-time ticket and this
// server's address:
//
//	aiagent://pair?c=pair_<43 base64url chars>&u=<https origin>
//
// The app sends the ticket back to /aiagent/pair and gets the token the page
// was using. A ticket works once and for ten minutes, so a photo of the QR is
// worth nothing once the phone has used it or the time is up.
//
// The server keeps only token hashes, so the token to hand over is the one
// the page presented, held in memory beside sha256(ticket) and nowhere else:
// never on disk, never in the audit log (issuing changes nothing that lasts,
// the same reasoning as connect.go). The table is small and capped; a restart
// empties it and the page simply asks again.
package world

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/hotkhwan/aiagent/internal/audit"
	"rsc.io/qr"
)

const (
	pairTTL           = 10 * time.Minute
	pairMaxTickets    = 50
	pairMaxPerToken   = 5
	pairMaxFailures   = 10
	pairFailureWindow = time.Minute
	pairPrefix        = "pair_"
)

var (
	pairCodeRE = regexp.MustCompile(`^pair_[A-Za-z0-9_-]{43}$`)
	pairIDRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type pairTicket struct {
	token   string
	expires time.Time
	// relayOnly marks the ticket inside a relay pairing link: only the relay's pairing path (the owner types the
	// 6 digits) may take it. The HTTP redeem treats it as unknown, so a leaked link never opens a token alone.
	relayOnly bool
	// peer is the other ticket of the same dialog (phone ticket <-> relay ticket); both end together.
	peer    [32]byte
	hasPeer bool
}

// pairState is the live tickets and the failed redeems per address.
type pairState struct {
	mu      sync.Mutex
	tickets map[[32]byte]pairTicket
	fails   map[string][]time.Time
	now     func() time.Time // nil is time.Now; tests move it
}

func (p *pairState) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// issue stores a new ticket for token and returns it with its id (the hex
// SHA-256 of the ticket: it names the code to cancel and opens nothing).
// Several codes of one token live side by side, so two browsers signed in
// with the same token each pair their own phone; a token holds at most
// pairMaxPerToken, and its oldest goes first.
func (p *pairState) issue(token string, now time.Time) (string, string, time.Time, error) {
	t, id, _, _, exp, err := p.issueN(token, now, false)
	return t, id, exp, err
}

// issueWithRelay stores the phone ticket and, beside it, a second ticket for the relay pairing link (relayOnly,
// ended together with the first). It returns the phone ticket and its id, then the relay ticket and its id.
func (p *pairState) issueWithRelay(token string, now time.Time) (string, string, string, string, time.Time, error) {
	return p.issueN(token, now, true)
}

func newPairTicket() (string, [32]byte, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", [32]byte{}, err
	}
	ticket := pairPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	return ticket, sha256.Sum256([]byte(ticket)), nil
}

func (p *pairState) issueN(token string, now time.Time, withRelay bool) (ticket, id, rticket, rid string, expires time.Time, err error) {
	ticket, sum, err := newPairTicket()
	if err != nil {
		return
	}
	var rsum [32]byte
	if withRelay {
		if rticket, rsum, err = newPairTicket(); err != nil {
			return
		}
	}
	expires = now.Add(pairTTL)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tickets == nil {
		p.tickets = map[[32]byte]pairTicket{}
	}
	mine := 0
	for k, v := range p.tickets {
		if !now.Before(v.expires) {
			delete(p.tickets, k)
		} else if v.token == token && !v.relayOnly {
			mine++
		}
	}
	for ; mine >= pairMaxPerToken; mine-- {
		p.dropOldest(func(v pairTicket) bool { return v.token == token && !v.relayOnly })
	}
	need := 1
	if withRelay {
		need = 2
	}
	for len(p.tickets) > 0 && len(p.tickets)+need > pairMaxTickets {
		p.dropOldest(func(pairTicket) bool { return true })
	}
	t := pairTicket{token: token, expires: expires}
	if withRelay {
		t.peer, t.hasPeer = rsum, true
		p.tickets[rsum] = pairTicket{token: token, expires: expires, relayOnly: true, peer: sum, hasPeer: true}
		rid = hex.EncodeToString(rsum[:])
	}
	p.tickets[sum] = t
	return ticket, hex.EncodeToString(sum[:]), rticket, rid, expires, nil
}

// dropTicket forgets one ticket (and its peer) without any check; the issuing handler uses it when the second
// ticket turned out not to be needed.
func (p *pairState) dropTicket(ticket string) {
	sum := sha256.Sum256([]byte(ticket))
	p.mu.Lock()
	defer p.mu.Unlock()
	if v, ok := p.tickets[sum]; ok {
		delete(p.tickets, sum)
		if v.hasPeer {
			if w, ok := p.tickets[v.peer]; ok {
				w.hasPeer = false
				p.tickets[v.peer] = w
			}
		}
	}
}

// dropOldest removes the oldest ticket that match accepts. Every ticket lives
// as long, so the one that ends first is the oldest. p.mu is held.
func (p *pairState) dropOldest(match func(pairTicket) bool) {
	var oldest [32]byte
	var at time.Time
	for k, v := range p.tickets {
		if match(v) && (at.IsZero() || v.expires.Before(at)) {
			oldest, at = k, v.expires
		}
	}
	if v, ok := p.tickets[oldest]; ok && v.hasPeer {
		delete(p.tickets, v.peer) // the two tickets of a dialog end together
	}
	delete(p.tickets, oldest)
}

// cancel ends the code named id, only if token asked for it: a caller
// ends its own dialog's code, never another browser's or another token's.
// The dialog's relay ticket ends with it; peerID is that ticket's id (hex), so the relay can forget it, even if
// the relay ticket was taken already.
func (p *pairState) cancel(token string, id [32]byte) (removed bool, peerID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.tickets[id]
	if !ok || subtle.ConstantTimeCompare([]byte(v.token), []byte(token)) != 1 {
		return false, ""
	}
	delete(p.tickets, id)
	if v.hasPeer {
		delete(p.tickets, v.peer)
		peerID = hex.EncodeToString(v.peer[:])
	}
	return true, peerID
}

// take removes the ticket and returns its token if it was still live. The
// lookup and the delete are one step, so two redeems never both win. viaRelay
// says who asks: the relay's pairing path may take any ticket, the HTTP redeem
// never a relayOnly one (it answers exactly as for an unknown ticket, and
// leaves the ticket alone, so a guess cannot burn the link's ticket). Taking a
// phone ticket over HTTP ends the dialog's relay ticket too; peerID names it.
func (p *pairState) take(ticket string, now time.Time, viaRelay bool) (token, peerID string, ok bool) {
	sum := sha256.Sum256([]byte(ticket))
	p.mu.Lock()
	defer p.mu.Unlock()
	v, found := p.tickets[sum]
	if !found || (v.relayOnly && !viaRelay) {
		return "", "", false
	}
	delete(p.tickets, sum)
	if v.hasPeer && !viaRelay {
		delete(p.tickets, v.peer)
		peerID = hex.EncodeToString(v.peer[:])
	}
	if !now.Before(v.expires) {
		return "", "", false
	}
	return v.token, peerID, true
}

func (p *pairState) limited(ip string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.fails[ip][:0]
	for _, t := range p.fails[ip] {
		if now.Sub(t) < pairFailureWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(p.fails, ip)
	} else {
		p.fails[ip] = kept
	}
	return len(kept) >= pairMaxFailures
}

func (p *pairState) failed(ip string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fails == nil {
		p.fails = map[string][]time.Time{}
	}
	p.fails[ip] = append(p.fails[ip], now)
	evictOldest(p.fails, maxFailureKeys)
}

func pairCode(origin, ticket string) (string, error) {
	o, err := ParsePushRelay(origin) // an https origin (loopback http)
	if err != nil || o == "" {
		return "", ErrBadRequest("origin must be the https address of this server")
	}
	q := url.Values{}
	q.Set("c", ticket)
	q.Set("u", o)
	return "aiagent://pair?" + q.Encode(), nil // keys sorted: c, then u
}

func (s *Service) handleConnectPair(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	var body struct {
		Origin string `json:"origin"`
	}
	if err := json.Unmarshal(c.Body(), &body); err != nil {
		return s.fail(c, ErrBadRequest(`expected {"origin": "https://…"}`))
	}
	if _, err := pairCode(body.Origin, pairPrefix); err != nil {
		return s.fail(c, err)
	}
	// a phone pairs no further phones: a stolen one could otherwise mint
	// tokens that outlive its own revoke (devices.go)
	if identity(c).DeviceID != "" {
		return s.fail(c, &APIError{403, "AIAGENT_FORBIDDEN", "จับคู่อุปกรณ์ใหม่ได้จากหน้าเว็บเท่านั้น"})
	}
	// the header points into a reused buffer; the ticket outlives the request
	token := strings.Clone(c.Get(TokenHeader))
	// only an admin page can confirm the 6 digits, so only an admin page gets (and offers) a relay ticket
	admin := identity(c).Role == RoleAdmin
	var (
		ticket, id, rticket string
		expires             time.Time
		err                 error
	)
	if admin && s.canRelayLink() {
		ticket, id, rticket, _, expires, err = s.pair.issueWithRelay(token, s.pair.clock())
	} else {
		ticket, id, expires, err = s.pair.issue(token, s.pair.clock())
	}
	if err != nil {
		return s.fail(c, err)
	}
	code, err := pairCode(body.Origin, ticket)
	if err != nil {
		return s.fail(c, err)
	}
	img, err := qr.Encode(code, qr.M)
	if err != nil {
		return s.fail(c, err)
	}
	img.Scale = 6
	out := fiber.Map{
		"id":        id,
		"code":      code,
		"expiresAt": expires.UTC().Format(time.RFC3339),
		"qr":        "data:image/png;base64," + base64.StdEncoding.EncodeToString(img.PNG()),
	}
	switch {
	case rticket != "" && s.addRelayLink(out, body.Origin, rticket):
		// the relay is offered the link's own ticket (relayOnly); the phone's ticket stays HTTP and QR only
		s.offerRelay(rticket, expires)
	case rticket != "":
		s.pair.dropTicket(rticket) // no link could be made: the answer is the phone's, as before
		s.offerRelay(ticket, expires)
	case admin:
		s.offerRelay(ticket, expires) // a relay with no link support (or no relay origin): as slice A3
	}
	return c.JSON(okEnv(out))
}

// handleConnectPairCancel ends the code a dialog showed when it closes, so a
// code left on a screen or in a photo does not stay a key for ten minutes.
// The body names the code by the id the issue answered with; a code of
// another token is left alone, with the same answer.
func (s *Service) handleConnectPairCancel(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	var body struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(c.Body(), &body) != nil || !pairIDRE.MatchString(body.ID) {
		return s.fail(c, ErrBadRequest(`expected {"id": "<the code's id>"}`))
	}
	var id [32]byte
	if _, err := hex.Decode(id[:], []byte(body.ID)); err != nil {
		return s.fail(c, ErrBadRequest(`expected {"id": "<the code's id>"}`))
	}
	if removed, peer := s.pair.cancel(c.Get(TokenHeader), id); removed {
		s.withdrawRelay(body.ID)
		if peer != "" {
			s.withdrawRelay(peer)
		}
	}
	return c.JSON(okEnv(fiber.Map{}))
}

// pairInvalid is the one answer to every redeem that fails, so a caller
// learns nothing about why.
func pairInvalid(c fiber.Ctx) error {
	return c.Status(fiber.StatusNotFound).JSON(failEnv("AIAGENT_PAIR_INVALID", "รหัสจับคู่นี้ใช้ไม่ได้ ขอรหัสใหม่จากหน้าเว็บ"))
}

func (s *Service) handlePairRedeem(c fiber.Ctx) error {
	if !s.Store.Enabled() {
		return hidden(c)
	}
	c.Set("Cache-Control", "no-store")
	c.Set("X-Content-Type-Options", "nosniff")
	now := s.pair.clock()
	ip := clientAddr(c)
	// a live code is always taken, as a valid token is in the gate: the
	// address is one anyone on this machine can name. Only misses count.
	miss := func() error {
		if s.pair.limited(ip, now) {
			return c.Status(fiber.StatusTooManyRequests).JSON(failEnv("AIAGENT_LOCKED", "ลองรหัสผิดหลายครั้งเกินไป รอสักครู่แล้วลองใหม่"))
		}
		s.pair.failed(ip, now)
		return pairInvalid(c)
	}
	var body struct {
		Code string `json:"code"`
		// Name, Platform and Model label the phone in the device list; all
		// optional, free text, cleaned by AddDevice.
		Name     string `json:"name"`
		Platform string `json:"platform"`
		Model    string `json:"model"`
	}
	if json.Unmarshal(c.Body(), &body) != nil || !pairCodeRE.MatchString(body.Code) {
		return miss()
	}
	token, peer, ok := s.pair.take(body.Code, now, false)
	if ok {
		sum := sha256.Sum256([]byte(body.Code))
		s.withdrawRelay(hex.EncodeToString(sum[:])) // the ticket is spent here: the relay's window goes with it
		if peer != "" {
			s.withdrawRelay(peer)
		}
	}
	var page Identity
	if ok {
		// a token revoked or reissued since the code was made opens nothing
		page, ok = s.Store.IdentifyHash(sha256.Sum256([]byte(token)))
	}
	if !ok {
		_ = s.auditPair(ip, "denied")
		return miss()
	}
	// the phone gets a token of its own with the page's scope, never the
	// page's token: a lost phone is then one revoke (devices.go)
	_, phone, err := s.mintPaired(page, DeviceInfo{Name: body.Name, Platform: body.Platform, Model: body.Model}, ip)
	if errors.Is(err, errPairAudit) {
		return c.Status(fiber.StatusInternalServerError).JSON(failEnv("AIAGENT_AUDIT_FAILED", "audit log unavailable — action not performed"))
	}
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(fiber.Map{"token": phone}))
}

// errPairAudit is the audit log refusing a redeem's line: no line, no token.
var errPairAudit = errors.New("world: pairing audit unavailable")

// mintPaired is the one place a pairing ticket turns into a phone token, for the HTTP redeem and for the
// relay (pair_relay.go): the page's scope, the shared-mode refusal, the audit line written before the token
// exists, and AddDevice. from says where the redeem came from (a client address, or "relay").
func (s *Service) mintPaired(page Identity, info DeviceInfo, from string) (DeviceToken, string, error) {
	// a user's phone is a new user identity: refused in shared mode
	if page.Role == RoleUser && s.sharedRefusesUsers() {
		return DeviceToken{}, "", errSharedMode()
	}
	// on record before the token leaves: no audit line, no token
	if err := s.auditPair(from, "ok"); err != nil {
		return DeviceToken{}, "", errPairAudit
	}
	info.PairedFrom = from
	return s.Store.AddDevice(page, info)
}

// auditPair records a redeem by where it came from, never the code or token.
func (s *Service) auditPair(ip, result string) error {
	if s.Auditor == nil {
		return nil
	}
	return s.Auditor.Write(audit.Record{Event: "result", RPC: "aiagent.pairRedeem", AdminSub: "aiagent-pair@" + ip, Result: result})
}

// handleTokenPair issues a pairing code for a user token the admin holds:
// the one it was just shown by create or reissue. The admin proves it holds
// the token by sending it back; the phone that scans the code then gets a
// device token in that user's scope, never the user token itself. Admin only
// (not in userRoutes), audited, and the token is never echoed or logged.
func (s *Service) handleTokenPair(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	id := strings.Clone(c.Params("id"))
	var body struct {
		Token  string `json:"token"`
		Origin string `json:"origin"`
	}
	if err := json.Unmarshal(c.Body(), &body); err != nil {
		return s.fail(c, ErrBadRequest(`expected {"token": "kaw_…", "origin": "https://…"}`))
	}
	if _, err := pairCode(body.Origin, pairPrefix); err != nil {
		return s.fail(c, err)
	}
	who, ok := s.Store.IdentifyHash(sha256.Sum256([]byte(body.Token)))
	if !ok || who.UserID == "" || who.DeviceID != "" || who.UserID != id {
		return s.fail(c, ErrNotFound("ไม่พบ token นี้"))
	}
	// a phone for a user is a new user identity: refused in shared mode
	if s.sharedRefusesUsers() {
		return s.fail(c, errSharedMode())
	}
	if s.Auditor != nil {
		if err := s.Auditor.Write(audit.Record{Event: "result", RPC: "aiagent.tokenPair", AdminSub: subject(c), ParamsHash: paramsHash(id), Result: "ok"}); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(failEnv("AIAGENT_AUDIT_FAILED", "เขียนบันทึก audit ไม่ได้ จึงไม่ได้ทำคำสั่งนี้"))
		}
	}
	ticket, ticketID, expires, err := s.pair.issue(strings.Clone(body.Token), s.pair.clock())
	if err != nil {
		return s.fail(c, err)
	}
	code, err := pairCode(body.Origin, ticket)
	if err != nil {
		return s.fail(c, err)
	}
	// no relay offer here: the relay's offer belongs to the admin's own pairing dialog; this ticket is for HTTP
	img, err := qr.Encode(code, qr.M)
	if err != nil {
		return s.fail(c, err)
	}
	img.Scale = 6
	return c.JSON(okEnv(fiber.Map{
		"id":        ticketID,
		"code":      code,
		"expiresAt": expires.UTC().Format(time.RFC3339),
		"qr":        "data:image/png;base64," + base64.StdEncoding.EncodeToString(img.PNG()),
	}))
}
