package relayclient

import (
	"context"
	"net"
	"sync"

	"github.com/joinanny/aiagent/internal/relaymux"
	"github.com/joinanny/aiagent/internal/relaytls"
)

// TLSHandler is the relay v2 handler (docs/V6_RELAY_TLS_V2.md): every relayed connection is the byte stream of
// one TLS 1.3 session with a device. It terminates TLS on the host (the Worker never does), then either serves
// the mux through the HTTP bridge (an enrolled device) or runs the pairing conversation (a new one).
//
// It plugs into the same Client as NoiseHandler (Client.V2 selects the Worker's /v2/ route), so the queueing,
// the handshake deadline, the idle timeout and the generation rules of the client apply unchanged.
type TLSHandler struct {
	Server *relaytls.Server
	Bridge *Bridge
	// MuxLimits are the mux limits of every bridged session (zero: the plan's numbers).
	MuxLimits relaymux.Limits
	Logger    interface{ Printf(string, ...any) }
	// CloseConn ends the relay's socket for (id, gen) once its session is over (Client.CloseConn). May be nil.
	CloseConn func(id, gen uint32)

	mu    sync.Mutex
	conns map[connRef]*tlsConn
}

type tlsConn struct {
	pipe        *relaytls.Pipe
	cancel      context.CancelFunc
	established chan struct{}
	once        sync.Once
}

// tlsInbox is how many relayed payloads may wait for TLS to read them.
const tlsInbox = 256

// RequiresGeneration implements GenerationRequirer.
func (h *TLSHandler) RequiresGeneration() bool { return true }

// OpenGen implements AsyncOpener: the relay opened a connection; TLS starts on it.
func (h *TLSHandler) OpenGen(id, gen uint32, send func([]byte) error) {
	k := connRef{id, gen}
	ctx, cancel := context.WithCancel(context.Background())
	tc := &tlsConn{pipe: relaytls.NewPipe(send, tlsInbox), cancel: cancel, established: make(chan struct{})}
	h.mu.Lock()
	if h.conns == nil {
		h.conns = map[connRef]*tlsConn{}
	}
	if old := h.conns[k]; old != nil {
		old.cancel()
		old.pipe.Close()
	}
	h.conns[k] = tc
	h.mu.Unlock()
	go func() {
		err := h.Server.Handle(ctx, tc.pipe, func() { tc.once.Do(func() { close(tc.established) }) })
		if err != nil && h.Logger != nil {
			h.Logger.Printf("tls connection %d: %v", id, err) // errors carry no key, token or payload
		}
		h.forget(k, tc)
		// The session is over (refused, revoked, finished): the relay connection ends with it.
		if h.CloseConn != nil {
			h.CloseConn(id, gen)
		}
	}()
}

func (h *TLSHandler) forget(k connRef, tc *tlsConn) {
	h.mu.Lock()
	if h.conns[k] == tc {
		delete(h.conns, k)
	}
	h.mu.Unlock()
	tc.cancel()
	tc.pipe.Close()
}

// Serve implements Handler (generation 0 is refused by RequiresGeneration, so this only guards).
func (h *TLSHandler) Serve(connID uint32, payload []byte) ([]byte, error) {
	return h.ServeGen(connID, 0, payload)
}

// ServeGen feeds the relayed payload to TLS. There is never a direct reply: TLS answers through the sender.
func (h *TLSHandler) ServeGen(id, gen uint32, payload []byte) ([]byte, error) {
	h.mu.Lock()
	tc := h.conns[connRef{id, gen}]
	h.mu.Unlock()
	if tc == nil || !tc.pipe.Push(payload) {
		return nil, net.ErrClosed
	}
	return nil, nil
}

// Closed implements ConnCloser through ClosedGen.
func (h *TLSHandler) Closed(id uint32) { h.ClosedGen(id, 0) }

// ClosedGen ends the session of that generation only.
func (h *TLSHandler) ClosedGen(id, gen uint32) {
	k := connRef{id, gen}
	h.mu.Lock()
	tc := h.conns[k]
	h.mu.Unlock()
	if tc != nil {
		h.forget(k, tc)
	}
}

// Established implements HandshakeReporter: the TLS handshake finished and the device key was accepted.
func (h *TLSHandler) Established(id, gen uint32) bool {
	h.mu.Lock()
	tc := h.conns[connRef{id, gen}]
	h.mu.Unlock()
	if tc == nil {
		return false
	}
	select {
	case <-tc.established:
		return true
	default:
		return false
	}
}

// runtime is relaytls.Server.Runtime: the mux over the framed TLS stream, served by the HTTP bridge. The
// device hash handed to the bridge is the SPKI hash, the key of the device list and of the token binding.
func (h *TLSHandler) runtime(ctx context.Context, spki string, c net.Conn) {
	tr := relaytls.NewTransport(c)
	conn, err := relaymux.NewConn(relaymux.RoleServer, tr, relaytls.NullSealer{}, relaymux.Options{Limits: h.MuxLimits, Handler: h.Bridge.HandlerWith(spki, nil)})
	if err != nil {
		return
	}
	select {
	case <-conn.Done():
	case <-ctx.Done():
		conn.Close()
	}
}
