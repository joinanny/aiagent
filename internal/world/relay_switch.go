package world

import (
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
)

// The per-host "use the relay" switch (docs/V6_RELAY_QUOTA.md). A self-host that does not use our relay is
// free and unlimited, so the host chooses, and the default is NOT. The switch is Policy.UseRelay; cmd/aiagent
// hands RelayEnabled to the relay client as its gate, so --relay-noise dials only while it is on.
//
// Both routes are admin only (a user token and a user's paired phone get 403 from the route gate) and refuse a
// request the relay bridge marked (ViaRelayHeader): the switch is never changed from, or read over, the relay.
// There is no screen for it yet; it is an API and policy.json setting, like the other admin switches.

// RelayLinkStatus is what the relay client reports about itself. Numbers and flags only: no tier, no token,
// no key. Refused is a short fixed reason from the Worker ("entitlement required", ...), empty when none.
type RelayLinkStatus struct {
	Connected      bool   `json:"connected"`
	Bound          bool   `json:"bound"`
	Refused        string `json:"refused,omitempty"`
	MinutesToday   uint64 `json:"minutesToday"`
	BytesThisMonth uint64 `json:"bytesThisMonth"`
}

// RelayLink is the running relay client as the service sees it (nil: --relay-noise is not on).
type RelayLink interface {
	Status() RelayLinkStatus
}

// RelayEnabled reports the switch. Read at every call, so an edit of policy.json is seen without a restart.
func (s *Service) RelayEnabled() bool { return s.LoadPolicy().UseRelay }

// SetUseRelay stores the switch.
func (s *Service) SetUseRelay(on bool) (Policy, error) {
	policyMu.Lock()
	defer policyMu.Unlock()
	p := s.LoadPolicy()
	now := time.Now().UTC()
	p.UseRelay, p.ChangedAt = on, &now
	return p, s.savePolicy(p)
}

// relayAdminOnly answers 403 itself and returns true when the caller may not use the switch.
func (s *Service) relayAdminOnly(c fiber.Ctx) (denied bool, err error) {
	c.Set("Cache-Control", "no-store")
	if c.Get(ViaRelayHeader) != "" {
		return true, s.fail(c, &APIError{403, "AIAGENT_FORBIDDEN", "the relay switch is not available over the relay"})
	}
	if identity(c).Role != RoleAdmin {
		return true, s.fail(c, &APIError{403, "AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"})
	}
	return false, nil
}

func (s *Service) handleRelayEnable(c fiber.Ctx) error {
	if denied, err := s.relayAdminOnly(c); denied {
		return err
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.Bind().Body(&body); err != nil || body.Enabled == nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", `expected {"enabled": true|false}`))
	}
	on := *body.Enabled
	return s.mutate(c, "aiagent.relayEnable", []string{fmt.Sprint(on)}, func() (any, error) {
		p, err := s.SetUseRelay(on)
		return fiber.Map{"enabled": p.UseRelay}, err
	})
}

func (s *Service) handleRelayStatus(c fiber.Ctx) error {
	if denied, err := s.relayAdminOnly(c); denied {
		return err
	}
	out := fiber.Map{"enabled": s.RelayEnabled(), "available": s.RelayLink != nil}
	st := RelayLinkStatus{}
	if s.RelayLink != nil {
		st = s.RelayLink.Status()
	}
	out["connected"], out["bound"] = st.Connected, st.Bound
	out["minutesToday"], out["bytesThisMonth"] = st.MinutesToday, st.BytesThisMonth
	if st.Refused != "" {
		out["refused"] = st.Refused
	}
	return c.JSON(okEnv(out))
}
