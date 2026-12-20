package relayclient

import (
	"context"
	"errors"
	"log"
	"path/filepath"

	"github.com/joinanny/aiagent/internal/relaycrypto"
)

// NoiseRuntime is a running Noise relay client (slice A5, flag --relay-noise): the identity, the persisted
// device allowlist, the handler that serves the mux through the bridge, and the relay client.
type NoiseRuntime struct {
	Store   *relaycrypto.DeviceStore
	Server  *relaycrypto.Server
	Handler *NoiseHandler
	Client  *Client
	// Pairing is the pairing gate of slice A3. cmd/aiagent joins it to the world (Backend, and the world's
	// RelayPairing); until then it refuses every pairing.
	Pairing *PairGate
	revoker *DeviceRevoker
	id      *relaycrypto.ServerIdentity
}

// Status is the relay client's status for GET /relay/status (quota.go).
func (r *NoiseRuntime) Status() Status { return r.Client.Status() }

// ServerID is the id the relay room is named by: derived from the identity's keys, never chosen.
func (r *NoiseRuntime) ServerID() string { return r.id.ServerID() }

// BindSigner is the relay identity as a signer of host bind proofs (world.BindProofSigner). It exposes no key.
func (r *NoiseRuntime) BindSigner() *relaycrypto.ServerIdentity { return r.id }

// DevicesRevoked is for world.Store.OnDevicesRevoked: it revokes the relay devices bound to the given world
// device ids (live sessions end, the relay is told).
func (r *NoiseRuntime) DevicesRevoked(ids []string) { r.revoker.DevicesRevoked(ids) }

// StartNoise validates the options, then runs the relay client in its own goroutine until ctx is done, with
// a NoiseHandler whose Bridge calls app in-process. It returns without waiting for the relay, so an
// unreachable relay can never delay or stop local serving. Nothing is written to the state dir unless the
// options are valid. o.ServerID may be empty; if set it must be the identity's own id. Echo is refused:
// the two handlers are different modes.
func StartNoise(ctx context.Context, o Options, app AppFunc) (*NoiseRuntime, error) {
	if o.URL == "" {
		return nil, errors.New("relay: --relay-noise needs --relay-url")
	}
	if o.Echo {
		return nil, errors.New("relay: --relay-noise and --relay-echo are different modes")
	}
	if err := ValidateURL(o.URL); err != nil {
		return nil, err
	}
	if o.StateDir == "" {
		return nil, errors.New("relay: no state directory for the server key")
	}
	if app == nil {
		return nil, errors.New("relay: no app to bridge to")
	}
	if o.ServerID != "" {
		if err := ValidateServerID(o.ServerID); err != nil {
			return nil, err
		}
	}
	if err := validateAllow(o.Allow); err != nil {
		return nil, err
	}
	if o.Logger == nil {
		o.Logger = newLogger(log.Writer())
	}
	id, err := relaycrypto.LoadOrCreateServerIdentity(o.StateDir)
	if err != nil {
		return nil, err
	}
	if o.ServerID != "" && o.ServerID != id.ServerID() {
		return nil, errors.New("relay: --relay-server-id is not this server's identity id; leave it empty with --relay-noise")
	}
	st, err := relaycrypto.OpenDeviceStore(o.StateDir)
	if err != nil {
		return nil, err
	}
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	pg := &PairGate{Server: srv, Logger: o.Logger}
	h := &NoiseHandler{Server: srv, Pairing: pg, Bridge: &Bridge{App: app, Stream: o.Stream, Store: st, Logger: o.Logger}}
	c := &Client{
		URL: o.URL, ServerID: id.ServerID(), KeyPath: filepath.Join(o.StateDir, KeyFileName),
		Handler: h, AllowFn: st.ActiveHashes, Revocations: st, Logger: o.Logger,
		HandshakeTimeout: o.HandshakeTimeout, ConnIdleTimeout: o.ConnIdleTimeout,
		// quota.go: the entitlement token (a file in the state dir, never logged), the per-host switch, and the
		// presence schedule the Worker chooses
		Register: true, Gate: o.Gate,
		EntitlementFn: func() string { return ReadEntitlementToken(filepath.Join(o.StateDir, EntitlementFileName)) },
	}
	h.Presence = &Presence{Mode: c.PresenceMode}
	h.CloseConn = c.CloseConn
	pg.OnWindow, pg.OnAllowChanged = c.SetPairWindow, c.NotifyDevicesChanged
	rt := &NoiseRuntime{Store: st, Server: srv, Handler: h, Client: c, Pairing: pg, id: id,
		revoker: &DeviceRevoker{Store: st, Handler: h, Notify: c.NotifyDevicesChanged, Logger: o.Logger}}
	go func() {
		if err := c.Run(ctx); err != nil && ctx.Err() == nil {
			o.Logger.Printf("stopped: %v", err)
		}
	}()
	return rt, nil
}
