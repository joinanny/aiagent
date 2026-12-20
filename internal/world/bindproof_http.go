// internal/world/bindproof_http.go
//
// POST /aiagent/api/relay/bind-proof: the host signs the ownership proof the push Worker's POST /v1/host/bind
// asks for (relaycrypto/bindproof.go, aiagentMobile relay/docs/BIND_PROOF.md), with the server's own relay
// identity (the one --relay-noise loads; no second key exists). Admin only (the web token or an admin's
// paired phone, owner decision 2026-12-16: that phone already holds admin power over this host), direct HTTP only:
//
//   - a user token, or a user's paired phone, never gets here (userRoutes does not list it), and the handler
//     checks the role again;
//   - it is a mutation of what the Worker will accept, so it is never on the relay allowlist (gate G2); the
//     bridge also marks every request it makes (ViaRelayHeader) and the handler refuses a marked one;
//   - with the relay identity absent (--relay-noise off) it answers 503.
//
// The private key never leaves relaycrypto: this file only sees the finished proof.
package world

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/hotkhwan/aiagent/internal/audit"
	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// ViaRelayHeader is set by the relay bridge (relayclient) on every in-process request it makes. Clients cannot
// send it through the relay (the bridge keeps only the token and Accept headers). A direct HTTP caller that
// sets it only gets refused. The same string is in relayclient; a test there pins them together.
const ViaRelayHeader = "X-Aiagent-Via-Relay"

// BindProofSigner is the relay identity as the world sees it: it can sign, nothing else.
type BindProofSigner interface {
	NewBindProof(store, sid string, now time.Time, rng io.Reader) (relaycrypto.BindProof, error)
}

const (
	bindProofBurst   = 5
	bindProofWindow  = time.Minute
	bindProofMaxBody = 256
)

var (
	appleSIDRE  = regexp.MustCompile(`^[0-9]{1,20}$`)
	googleSIDRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// allowBindProof counts one proof against who's bindProofBurst in bindProofWindow.
func (s *Service) allowBindProof(who Identity, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bindHits == nil {
		s.bindHits = map[string][]time.Time{}
	}
	k := userKey(who)
	var kept []time.Time
	for _, t := range s.bindHits[k] {
		if now.Sub(t) < bindProofWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= bindProofBurst {
		s.bindHits[k] = kept
		return false
	}
	s.bindHits[k] = append(kept, now)
	return true
}

func (s *Service) handleBindProof(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	who := identity(c)
	if c.Get(ViaRelayHeader) != "" {
		return s.fail(c, &APIError{403, "AIAGENT_FORBIDDEN", "bind proof is not available over the relay"})
	}
	if who.Role != RoleAdmin {
		return s.fail(c, &APIError{403, "AIAGENT_FORBIDDEN", "ขอ bind proof ได้เฉพาะแอดมิน (หน้าเว็บหรือโทรศัพท์ของแอดมิน)"})
	}
	if s.RelayBindSigner == nil {
		return s.fail(c, &APIError{503, "AIAGENT_RELAY_OFF", "relay identity is not configured: start the server with --relay-noise"})
	}
	raw := c.Body()
	if len(raw) > bindProofMaxBody {
		return s.fail(c, &APIError{413, "AIAGENT_TOO_LARGE", "body too large"})
	}
	var body struct {
		Store string `json:"store"`
		SID   string `json:"sid"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.More() ||
		!((body.Store == "apple" && appleSIDRE.MatchString(body.SID)) || (body.Store == "google" && googleSIDRE.MatchString(body.SID))) {
		return s.fail(c, ErrBadRequest(`expected {"store":"apple"|"google","sid":"<originalTransactionId digits | lowercase sha256 hex of the purchase token>"}`))
	}
	now := time.Now()
	if s.bindNow != nil {
		now = s.bindNow()
	}
	if !s.allowBindProof(who, now) {
		return s.fail(c, &APIError{429, "AIAGENT_SLOW_DOWN", "bind proof: 5 a minute at most; try again shortly"})
	}
	proof, err := s.RelayBindSigner.NewBindProof(body.Store, body.SID, now, s.bindRand)
	result := "ok"
	if err != nil {
		result = "error"
	}
	// who asked and how it ended; never the subscription id or the proof
	if s.Auditor != nil {
		_ = s.Auditor.Write(audit.Record{Event: "result", RPC: "aiagent.bindProof", AdminSub: subject(c), ParamsHash: paramsHash(body.Store), Result: result})
	}
	if err != nil {
		return s.fail(c, &APIError{500, "AIAGENT_BIND_PROOF_FAILED", "could not sign the proof"})
	}
	return c.JSON(okEnv(proof))
}
