package relayclient

import (
	"context"
	"encoding/json"
	"time"

	"github.com/joinanny/aiagent/internal/relaycrypto"
)

// TokenBinder is the device list as the bridge uses it: whether a token belongs to a device. The Noise device
// list (*relaycrypto.DeviceStore) and the TLS one (*relaytls.DeviceStore) both implement it.
type TokenBinder interface {
	CheckBinding(deviceHash, token string) error
}

// RelayRevocations is the persisted list of revoked devices the relay has not yet confirmed removing.
// *relaycrypto.DeviceStore implements it, so the list survives a restart.
type RelayRevocations interface {
	PendingRelayRemovals() []string
	MarkRelayRemoved(deviceHash string) error
}

const (
	retryMin = time.Second
	retryMax = 30 * time.Second
)

// NotifyDevicesChanged makes the live relay session send the current allow list and every pending
// removal now, instead of at the next reconnect. Safe to call at any time and from any goroutine; it
// never blocks. With no live session the next one sends them anyway.
func (c *Client) NotifyDevicesChanged() {
	c.defaults()
	select {
	case c.wake <- struct{}{}:
	default: // one wake-up already waits
	}
}

// CloseConn closes one relayed connection (id, gen) at the relay and drops its state, as the handler's own
// failure would. A generation that is not the connection's current one does nothing, so a late call can
// never end a newer connection that reused the id. With no live relay session there is nothing to close.
func (c *Client) CloseConn(id, gen uint32) {
	s := c.cur.Load()
	if s == nil {
		return
	}
	s.mu.Lock()
	cs := s.conns[id]
	s.mu.Unlock()
	if cs == nil || cs.gen != gen {
		return
	}
	s.dropConn(id, cs, true)
}

// maxPairWindow keeps the window we ask for under the Worker's own limit: relay/src/proto.ts refuses (drops)
// a pair message whose `until` is more than 600 s ahead of the Worker's clock. 540 s leaves 60 s for a clock
// that runs ahead on our side; with more skew than that the Worker ignores the message and the window stays
// closed (the pairing then fails closed, never open). The window can end up to 60 s before the ticket does.
const maxPairWindow = 540 * time.Second

// SetPairWindow tells the relay that a pairing ticket is open until the given time (a zero time, or one in
// the past, closes the window). While it is open the relay admits a device socket that is not on the allow
// list; it closes when the server says so, when its expiry passes, and when this server's socket ends, so
// the value is sent again at every reconnect while it is still in the future (docs/adr/0003). It only stores
// the value and wakes the session's single window writer, which always sends the latest value: it never
// blocks on the socket and an open can never overtake a later close. Safe from any goroutine.
func (c *Client) SetPairWindow(until time.Time) {
	c.defaults()
	var u int64
	if !until.IsZero() {
		limit := c.Now().Add(maxPairWindow)
		if until.After(limit) {
			until = limit
		}
		if until.After(c.Now()) {
			u = until.Unix()
		}
	}
	c.pairEnd.Store(u)
	select {
	case c.pairWake <- struct{}{}:
	default: // one wake-up already waits; the writer reads the latest value
	}
}

// pairLoop is the only writer of the pair window after the first message of a session.
func (s *session) pairLoop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.c.pairWake:
			if s.sendPair(true) != nil {
				s.cancel()
				return
			}
		case <-s.ctx.Done():
			return
		}
	}
}

// sendPair writes the current pair window to the relay: open until pairEnd, or closed (until 0). At a
// reconnect (always false) nothing is sent for a closed window, which is the Worker's default.
func (s *session) sendPair(always bool) error {
	u := s.c.pairEnd.Load()
	if u != 0 && u <= s.c.Now().Unix() {
		s.c.pairEnd.CompareAndSwap(u, 0)
		u = 0
	}
	if u == 0 && !always {
		return nil
	}
	b, _ := json.Marshal(struct {
		Op    string `json:"op"`
		Until int64  `json:"until"`
	}{"pair", u})
	return s.write(Text, b)
}

// allowList is what the relay is told it may admit: AllowFn if set (else Allow), without anything whose
// removal is still pending, so a stale list can never put a revoked device back. At most MaxDevices valid
// hashes, no repeats.
func (c *Client) allowList() []string {
	devs := c.Allow
	if c.AllowFn != nil {
		devs = c.AllowFn()
	}
	skip := map[string]bool{}
	if c.Revocations != nil {
		for _, h := range c.Revocations.PendingRelayRemovals() {
			skip[h] = true
		}
	}
	out := []string{}
	for _, h := range devs {
		if !hex64Re.MatchString(h) || skip[h] || len(out) >= MaxDevices {
			continue
		}
		skip[h] = true // also drops repeats
		out = append(out, h)
	}
	return out
}

func (s *session) sendAllow() error {
	b, _ := json.Marshal(struct {
		Op      string   `json:"op"`
		Devices []string `json:"devices"`
	}{"allow", s.c.allowList()})
	return s.write(Text, b)
}

// sendDenies tells the relay to drop every device whose removal is not confirmed yet. It returns how many it sent.
func (s *session) sendDenies() (int, error) {
	if s.c.Revocations == nil {
		return 0, nil
	}
	pend := s.c.Revocations.PendingRelayRemovals()
	for _, h := range pend {
		b, _ := json.Marshal(struct {
			Op     string `json:"op"`
			Device string `json:"device"`
		}{"deny", h})
		if err := s.write(Text, b); err != nil {
			return 0, err
		}
	}
	return len(pend), nil
}

// revokeLoop keeps telling the relay about revoked devices until it confirms each one: a retry with
// exponential backoff (1 s up to 30 s) while any is pending, a wait for NotifyDevicesChanged when none is.
// It is the only sender after the first allow, so an allow list is always followed by the denies that
// were pending when it was built (a deny that races a stale allow is sent again, never lost).
func (s *session) revokeLoop() {
	defer s.wg.Done()
	delay := retryMin
	for {
		n, err := s.sendDenies()
		if err != nil {
			s.cancel()
			return
		}
		if n == 0 {
			delay = retryMin
			select {
			case <-s.c.wake:
				if s.sendAllow() != nil {
					s.cancel()
					return
				}
			case <-s.ctx.Done():
				return
			}
			continue
		}
		tctx, tcancel := context.WithCancel(s.ctx)
		slept := make(chan error, 1)
		go func(d time.Duration) { slept <- s.c.RetrySleep(tctx, d) }(delay)
		select {
		case <-s.c.wake:
			tcancel()
			<-slept
			delay = retryMin
			if s.sendAllow() != nil {
				s.cancel()
				return
			}
		case err := <-slept:
			tcancel()
			if err != nil && s.ctx.Err() != nil {
				return
			}
			if delay *= 2; delay > retryMax {
				delay = retryMax
			}
		case <-s.ctx.Done():
			tcancel()
			<-slept
			return
		}
	}
}

// denied handles the relay's confirmation that a device is out of its allow list.
func (s *session) denied(device string) {
	if s.c.Revocations == nil || !hex64Re.MatchString(device) {
		return
	}
	if err := s.c.Revocations.MarkRelayRemoved(device); err != nil {
		s.c.Logger.Printf("could not record the relay's confirmation: %v", err)
	}
}

// Error codes of the relay path (docs/V6_RELAY_PHASE1.md 4.4 and 4.5).
const (
	// CodeDeviceMismatch: the request's token is not the token of the device behind the Noise session.
	CodeDeviceMismatch = "AIAGENT_RELAY_DEVICE_MISMATCH"
)

// BindingError is what a request is answered with when its token is not the session device's own.
type BindingError struct {
	Status int
	Code   string
}

// CheckTokenBinding is the token-to-device check for a request inside a Noise session: the token must be
// the one the session's device (deviceHash, from Session.DeviceHash) was paired with. The root admin
// token, another device's token, no token and a revoked or unknown device are all refused with the same
// 403 AIAGENT_RELAY_DEVICE_MISMATCH. It can only deny; the normal token checks still run after it. A5 calls
// it before the request reaches the HTTP handlers; nothing calls it yet.
func CheckTokenBinding(st TokenBinder, deviceHash, token string) *BindingError {
	if ds, ok := st.(*relaycrypto.DeviceStore); (ok && ds == nil) || st == nil || st.CheckBinding(deviceHash, token) != nil {
		return &BindingError{Status: 403, Code: CodeDeviceMismatch}
	}
	return nil
}

// DeviceRevoker is the target of the revoke hook of internal/world: given the ids of device tokens that
// were just revoked, it revokes the relay devices paired with them. Not wired into cmd/aiagent yet (A5).
type DeviceRevoker struct {
	Store   *relaycrypto.DeviceStore
	Handler *NoiseHandler
	// Notify tells the relay client to push the removal now (Client.NotifyDevicesChanged). May be nil.
	Notify func()
	Logger interface{ Printf(string, ...any) }
}

// DevicesRevoked revokes every relay device bound to one of the world device ids. It never panics and
// logs nothing secret (only a short hash prefix).
func (r *DeviceRevoker) DevicesRevoked(deviceIDs []string) {
	for _, id := range deviceIDs {
		for _, h := range r.Store.ByDeviceID(id) {
			if _, err := r.Handler.RevokeDevice(h); err != nil && r.Logger != nil {
				r.Logger.Printf("relay device %.8s revoked in memory, but the store could not be written: %v", h, err)
			}
		}
	}
	if r.Notify != nil {
		r.Notify()
	}
}
