package relaytls

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// MaxUnfinished caps TLS handshakes in flight at once, so a flood of relayed connections cannot cost the host
// a handshake each (gate S12).
const MaxUnfinished = 8

var (
	errTooManyHandshakes = errors.New("relaytls: too many unfinished handshakes")
	errNotAllowed        = errors.New("relaytls: device is neither enrolled nor pairing")
)

// Server runs the TLS side of relay v2 for connections the relay client hands over. It knows nothing about
// the relay's framing: it is given a Pipe per relayed connection.
type Server struct {
	Host    *Host
	Devices *DeviceStore
	// Pairing, when set, lets a device that is not enrolled redeem a ticket while a ticket is open. nil: no
	// device can pair.
	Pairing *Pairing
	Now     func() time.Time
	// Runtime serves an enrolled device. spki is the lowercase hex SPKI hash (the relay's deviceHash and the
	// key of the device list). c is the TLS connection; Runtime returns when the session ends.
	Runtime func(ctx context.Context, spki string, c net.Conn)
	// HandshakeTimeout bounds the TLS handshake (default 10 s).
	HandshakeTimeout time.Duration

	unfinished atomic.Int32
	mu         sync.Mutex
	live       map[string]map[*Pipe]struct{}
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) admit(spki [32]byte) bool {
	return s.Devices.Active(spki) || (s.Pairing != nil && s.Pairing.Open())
}

// TLSConfig is the server configuration of every connection.
func (s *Server) TLSConfig() *tls.Config {
	return ServerConfig(s.Host.Leaf, s.admit, s.now)
}

// Handle runs one relayed connection to its end: handshake, then the device's session (enrolled) or the
// pairing conversation (a new device while a ticket is open). It closes p. established is called once, right
// after the handshake verified the device, for the relay client's handshake deadline.
func (s *Server) Handle(ctx context.Context, p *Pipe, established func()) error {
	defer p.Close()
	if s.unfinished.Add(1) > MaxUnfinished {
		s.unfinished.Add(-1)
		return errTooManyHandshakes
	}
	counted := true
	uncount := func() {
		if counted {
			counted = false
			s.unfinished.Add(-1)
		}
	}
	defer uncount()

	to := s.HandshakeTimeout
	if to <= 0 {
		to = PairHandshake
	}
	tc := tls.Server(p, s.TLSConfig())
	hctx, cancel := context.WithTimeout(ctx, to)
	err := tc.HandshakeContext(hctx)
	cancel()
	if err != nil {
		return err
	}
	cs := tc.ConnectionState()
	if cs.Version != tls.VersionTLS13 || len(cs.PeerCertificates) != 1 {
		return errBadDeviceCert
	}
	spki, err := SPKIHash(cs.PeerCertificates[0].Raw)
	if err != nil {
		return errBadDeviceCert
	}
	hexSPKI := hex.EncodeToString(spki[:])
	uncount()
	if established != nil {
		established()
	}
	// Cut the connection when the context ends (the relay closed it, or the host stops).
	stop := context.AfterFunc(ctx, func() { p.Close() })
	defer stop()

	if s.Devices.Active(spki) {
		s.track(hexSPKI, p, true)
		defer s.track(hexSPKI, p, false)
		if !s.Devices.Active(spki) { // revoked between the check and the registration
			return errNotAllowed
		}
		s.Devices.Touch(hexSPKI)
		if s.Runtime == nil {
			return errNotAllowed
		}
		s.Runtime(ctx, hexSPKI, tc)
		return nil
	}
	if s.Pairing != nil && s.Pairing.Open() {
		// A pairing session may only redeem a ticket; it gets the app nowhere.
		_ = tc.SetReadDeadline(s.now().Add(PairHandshake))
		pctx, pcancel := context.WithCancel(ctx)
		defer pcancel()
		err := s.Pairing.redeem(pctx, NewTransport(tcWithDeadline{tc}), cs, spki)
		if err == nil {
			graceClose(tc)
		}
		return err
	}
	return errNotAllowed
}

// PairGrace is how long the host waits, after it wrote the pairing reply, for the phone to close its side before
// it cuts the connection. Over the relay the reply is still in flight when it is written; cutting at once can
// drop it, and the phone would never learn the token of a device that is already enrolled.
const PairGrace = 2 * time.Second

// graceClose sends close_notify and then reads until the phone closes or PairGrace passes.
func graceClose(tc *tls.Conn) {
	_ = tc.CloseWrite()
	_ = tc.SetReadDeadline(time.Now().Add(PairGrace))
	_, _ = io.Copy(io.Discard, tc)
}

// tcWithDeadline clears the read deadline once the ticket message has been read, so the wait for the owner is
// bounded by PairConfirmWait only.
type tcWithDeadline struct{ *tls.Conn }

func (c tcWithDeadline) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err == nil {
		_ = c.Conn.SetReadDeadline(time.Time{})
	}
	return n, err
}

func (s *Server) track(spki string, p *Pipe, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live == nil {
		s.live = map[string]map[*Pipe]struct{}{}
	}
	if add {
		if s.live[spki] == nil {
			s.live[spki] = map[*Pipe]struct{}{}
		}
		s.live[spki][p] = struct{}{}
		return
	}
	delete(s.live[spki], p)
	if len(s.live[spki]) == 0 {
		delete(s.live, spki)
	}
}

// CloseDevice ends every live session of the device (revocation, gate S4). It returns how many it closed.
func (s *Server) CloseDevice(spki string) int {
	s.mu.Lock()
	var ps []*Pipe
	for p := range s.live[spki] {
		ps = append(ps, p)
	}
	s.mu.Unlock()
	for _, p := range ps {
		p.Close()
	}
	return len(ps)
}
