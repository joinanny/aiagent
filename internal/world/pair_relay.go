// internal/world/pair_relay.go
//
// Pairing over the relay (V6 relay slice A3). The relay pairs a phone with the same one-time ticket the QR
// carries, so a ticket stays a single-use secret whichever path uses it first:
//
//   - every ticket pair.go issues is offered to the relay (RelayPairing.OfferPairTicket); the relay uses
//     its 32 bytes as the Noise pre-shared key of the IKpsk2 handshake;
//   - when a phone's first handshake message arrives, the relay takes the ticket with TakePairTicket: the
//     same pairState.take as the HTTP redeem, one atomic step, so whichever path comes second finds nothing;
//   - the token is minted only after the owner has typed the phone's 6 digits into aiagent
//     (POST /connect/pair/confirm, admin only), by mintPaired, the code the HTTP redeem uses.
//
// Nothing here is reachable through the relay itself: the relay's route allowlist is GET /me, /snapshot
// and /events (gate G2), and the confirm route is not on a phone's or a user's route list.
package world

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/joinanny/aiagent/internal/audit"
	"rsc.io/qr"
)

// RelayPairing is the relay's side of pairing, set by cmd/aiagent when --relay-noise is on. nil: the relay
// is off, no ticket is offered and the confirm route does not exist.
type RelayPairing interface {
	// OfferPairTicket tells the relay that ticket (pair_<43 chars>) was issued and lives until expires. The
	// relay keeps at most one offer, the newest. The ticket is a secret: do not log it.
	OfferPairTicket(ticket string, expires time.Time)
	// ConfirmPairSAS is the owner typing the 6 digits the phone shows. It is one attempt; any failure is
	// one error.
	ConfirmPairSAS(sas string) error
	// WithdrawPairTicket tells the relay that the ticket with this id (hex SHA-256 of the ticket, as pair.go
	// names it) was redeemed over HTTP or cancelled, so the relay's pair window can close.
	WithdrawPairTicket(id string)
}

// RelayPairLinker is what a RelayPairing offers when it can also build the pairing link of the browser client
// (relayclient.PairGate does): the fragment for ticket and relay origin, built from the server's own keys.
type RelayPairLinker interface {
	PairLink(ticket, relayOrigin string) (fragment string, err error)
}

// addRelayLink adds relayLink (and its QR) to a ticket answer when the relay is on, knows its keys and has a
// valid relay origin (RelayTestOrigin, the one the CSP names). The link is the page's own address with the
// fragment, so the browser that opens it handles it; it carries the ticket, never a token. Any failure adds
// nothing: the phone's code is unaffected. With the relay off nothing is added and the answer is what it was.
func (s *Service) addRelayLink(out fiber.Map, origin, ticket string) bool {
	l, ok := s.RelayPairing.(RelayPairLinker)
	if !ok || s.RelayTestOrigin == "" {
		return false
	}
	o, err := ParsePushRelay(origin)
	if err != nil || o == "" {
		return false
	}
	frag, err := l.PairLink(ticket, s.RelayTestOrigin)
	if err != nil {
		return false
	}
	link := o + "/#" + frag
	img, err := qr.Encode(link, qr.M)
	if err != nil {
		return false
	}
	img.Scale = 4
	out["relayLink"] = link
	out["relayQr"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(img.PNG())
	return true
}

// canRelayLink says whether a pairing dialog can get a relay link at all: the relay is on, can build links and
// has a relay origin. Then the issue makes a second, relayOnly ticket for the link.
func (s *Service) canRelayLink() bool {
	_, ok := s.RelayPairing.(RelayPairLinker)
	return ok && s.RelayTestOrigin != ""
}

func (s *Service) withdrawRelay(id string) {
	if s.RelayPairing != nil {
		s.RelayPairing.WithdrawPairTicket(id)
	}
}

// PairedTokenValid says whether a device token minted for the relay still resolves to a device.
func (s *Service) PairedTokenValid(token string) bool {
	_, ok := s.Store.Identify(token)
	return ok
}

func (s *Service) offerRelay(ticket string, expires time.Time) {
	if s.RelayPairing != nil {
		s.RelayPairing.OfferPairTicket(ticket, expires)
	}
}

// TakePairTicket consumes ticket exactly as the HTTP redeem does (one atomic take, live ticket, page token
// still valid) and, if it won, returns the function that mints the phone's token. mint is called later,
// after the owner's confirmation, and re-checks that the page token still exists. Neither the ticket nor
// the page's token leave this package. The failure of any step is one answer: ok false.
func (s *Service) TakePairTicket(ticket string) (mint func(name, platform, model string) (deviceID, token string, err error), ok bool) {
	if !s.Store.Enabled() || !pairCodeRE.MatchString(ticket) {
		return nil, false
	}
	pageToken, _, ok := s.pair.take(ticket, s.pair.clock(), true)
	if !ok {
		return nil, false
	}
	sum := sha256.Sum256([]byte(pageToken))
	if _, ok := s.Store.IdentifyHash(sum); !ok {
		_ = s.auditPair("relay", "denied")
		return nil, false
	}
	return func(name, platform, model string) (string, string, error) {
		// a token revoked, reissued or turned off while the owner read the digits opens nothing
		page, ok := s.Store.IdentifyHash(sum)
		if !ok {
			_ = s.auditPair("relay", "denied")
			return "", "", ErrNotFound("รหัสจับคู่นี้ใช้ไม่ได้ ขอรหัสใหม่จากหน้าเว็บ")
		}
		d, tok, err := s.mintPaired(page, DeviceInfo{Name: name, Platform: platform, Model: model}, "relay")
		if err != nil {
			return "", "", err
		}
		return d.ID, tok, nil
	}, true
}

var pairSASRE = regexp.MustCompile(`^[0-9]{6}$`)

// handlePairConfirm is the owner's step: the 6 digits the phone shows. The answer never carries a token (it
// goes to the phone, inside the Noise session) and every refusal reads the same.
func (s *Service) handlePairConfirm(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if s.RelayPairing == nil {
		return hidden(c)
	}
	who := identity(c)
	if who.Role != RoleAdmin || who.DeviceID != "" {
		return s.fail(c, &APIError{403, "AIAGENT_FORBIDDEN", "ยืนยันการจับคู่ได้จากหน้าเว็บของแอดมินเท่านั้น"})
	}
	var body struct {
		SAS string `json:"sas"`
	}
	if json.Unmarshal(c.Body(), &body) != nil || !pairSASRE.MatchString(body.SAS) {
		return s.fail(c, ErrBadRequest(`expected {"sas": "<6 digits shown on the phone>"}`))
	}
	err := s.RelayPairing.ConfirmPairSAS(body.SAS)
	result := "ok"
	if err != nil {
		result = "denied"
	}
	// who tried to confirm and how it ended; never the digits (the mint writes its own line when it happens)
	if s.Auditor != nil {
		_ = s.Auditor.Write(audit.Record{Event: "result", RPC: "aiagent.pairConfirm", AdminSub: subject(c), Result: result})
	}
	if err != nil {
		return pairInvalid(c)
	}
	return c.JSON(okEnv(fiber.Map{}))
}
