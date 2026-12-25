package relayclient

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Relay quota, host side (docs/V6_RELAY_QUOTA.md): the optional entitlement token the host presents when it
// registers, what the Worker says back (bound, presence schedule, quota numbers, a refusal), and the per-host
// gate ("use the relay": default off). The host never verifies a token and never learns the tier: the Worker
// does the checking and tells the host only which presence schedule to run.

// EntitlementFileName is the token's file in the state directory. It is written by whatever receives the token
// from the push Worker (not built yet); the host only reads it, and never logs it.
const EntitlementFileName = "relay-entitlement.token"

// EntitlementFileNameV2 is the same for the v2 (native TLS) relay. A host that runs v1 and v2 has two relay server
// ids, and a token names exactly one of them (the Worker compares the token's sid with the room's id), so each
// runtime reads its own file. v2 never falls back to the v1 file: a token for the wrong id would only be refused
// as "entitlement wrong server". The v2 id is derived from the host CA (relaytls.ServerIDFromPin); whatever issues
// the token must issue it for that id.
const EntitlementFileNameV2 = "relay-tls-entitlement.token"

// gatePoll is how often the gate is looked at: while it is off (before dialing) and while connected (to end the
// session when it is switched off).
const gatePoll = 2 * time.Second

var entitlementRE = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ReadEntitlementToken returns the token in path, or "" when the file is missing or its content is not a
// token-shaped string (so a half-written file or junk is never sent to the relay).
func ReadEntitlementToken(path string) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 2048 {
		return ""
	}
	t := strings.TrimSpace(string(b))
	if len(t) > 1024 || !entitlementRE.MatchString(t) {
		return ""
	}
	return t
}

// Status is the relay client's view of itself, for GET /relay/status. Numbers and flags only: no tier, no
// token. Refused is one of a fixed set of reasons the Worker gives when it turns this server away.
type Status struct {
	Connected      bool
	Bound          bool
	Refused        string
	MinutesToday   uint64
	BytesThisMonth uint64
}

type statusBox struct {
	mu       sync.Mutex
	st       Status
	presence string
}

var refusalReasons = map[string]bool{
	"entitlement required": true, "entitlement invalid": true, "entitlement expired": true, "entitlement wrong server": true,
}

// Status returns the current status.
func (c *Client) Status() Status {
	c.sb.mu.Lock()
	defer c.sb.mu.Unlock()
	return c.sb.st
}

// PresenceMode is the schedule the Worker asked for: "off" (default), "starter" or "long".
func (c *Client) PresenceMode() string {
	c.sb.mu.Lock()
	defer c.sb.mu.Unlock()
	if c.sb.presence == "" {
		return "off"
	}
	return c.sb.presence
}

func (c *Client) setStatus(f func(*Status)) {
	c.sb.mu.Lock()
	f(&c.sb.st)
	c.sb.mu.Unlock()
}

// quotaControl applies one of the Worker's quota answers; it reports whether m was one (handled).
func (s *session) quotaControl(m controlMsg) bool {
	switch m.Op {
	case "bound":
		s.c.setStatus(func(st *Status) { st.Bound = true })
	case "presence":
		if m.Mode == "off" || m.Mode == "starter" || m.Mode == "long" {
			s.c.sb.mu.Lock()
			s.c.sb.presence = m.Mode
			s.c.sb.mu.Unlock()
		}
	case "quota":
		min, e1 := strconv.ParseUint(string(m.Minutes), 10, 53)
		by, e2 := strconv.ParseUint(string(m.Bytes), 10, 53)
		if e1 == nil && e2 == nil {
			s.c.setStatus(func(st *Status) { st.MinutesToday, st.BytesThisMonth = min, by })
		}
	case "refused":
		r := "refused"
		if refusalReasons[m.Reason] {
			r = m.Reason
		}
		s.c.setStatus(func(st *Status) { st.Refused, st.Bound = r, false })
	default:
		return false
	}
	return true
}

// sendRegister is the first message of a session when Register is on: the entitlement token if the host has
// one, else a bare register (the Worker then tells the presence schedule for a host without a token).
func (s *session) sendRegister() error {
	msg := struct {
		Op    string `json:"op"`
		Token string `json:"token,omitempty"`
	}{Op: "register"}
	if s.c.EntitlementFn != nil {
		msg.Token = s.c.EntitlementFn()
	}
	b, _ := json.Marshal(msg)
	return s.write(Text, b)
}

func (c *Client) gateOpen() bool { return c.Gate == nil || c.Gate() }

// waitGate blocks until the gate is open (or ctx ends).
func (c *Client) waitGate(ctx context.Context) error {
	for !c.gateOpen() {
		if err := c.GateSleep(ctx, gatePoll); err != nil {
			return err
		}
	}
	return nil
}

// gateLoop ends the session when the switch is turned off while connected.
func (s *session) gateLoop() {
	defer s.wg.Done()
	for {
		if err := s.c.GateSleep(s.ctx, gatePoll); err != nil {
			return
		}
		if !s.c.gateOpen() {
			s.c.Logger.Printf("the relay switch was turned off; disconnecting")
			s.conn.Close()
			s.cancel()
			return
		}
	}
}
