package relayclient

import (
	"context"
	"errors"
	"log"
	"path/filepath"

	"github.com/joinanny/aiagent/internal/relaytls"
)

// TLSRuntime is a running relay v2 client (flag --relay-tls): the host identity, the device list, the
// TLS handler and the relay client on the Worker's /v2/ route. It lives next to the Noise runtime, never
// instead of it, so v1 devices keep working while v2 rolls out.
type TLSRuntime struct {
	Host    *relaytls.Host
	Devices *relaytls.DeviceStore
	Server  *relaytls.Server
	Handler *TLSHandler
	Client  *Client
	Pairing *relaytls.Pairing
}

// Status is the relay client's status (the same shape as the Noise one).
func (r *TLSRuntime) Status() Status { return r.Client.Status() }

// ServerID is the relay v2 room: derived from the host CA's pin, never chosen.
func (r *TLSRuntime) ServerID() string { return r.Host.ServerID() }

// DevicesRevoked is for world.Store.OnDevicesRevoked: it revokes the v2 devices bound to the given world
// device ids, ends their live sessions and tells the relay to drop them (gate S4).
func (r *TLSRuntime) DevicesRevoked(ids []string) {
	changed := false
	for _, id := range ids {
		for _, h := range r.Devices.ByDeviceID(id) {
			if ok, err := r.Devices.Revoke(h); err != nil {
				r.Client.Logger.Printf("tls revoke: %v", err)
			} else if ok {
				changed = true
			}
			r.Server.CloseDevice(h)
		}
	}
	if changed {
		r.Client.NotifyDevicesChanged()
	}
}

// StartTLS validates the options, then runs the v2 relay client in its own goroutine until ctx is done, with a
// handler that serves the mux through the bridge. Like StartNoise it returns without waiting for the relay.
// o.ServerID must be empty (the id is derived from the host CA) and o.Echo is refused.
func StartTLS(ctx context.Context, o Options, app AppFunc) (*TLSRuntime, error) {
	if o.URL == "" {
		return nil, errors.New("relay: --relay-tls needs --relay-url")
	}
	if o.Echo {
		return nil, errors.New("relay: --relay-tls and --relay-echo are different modes")
	}
	if o.ServerID != "" {
		return nil, errors.New("relay: --relay-server-id does not apply to --relay-tls (the id comes from the host CA)")
	}
	if err := ValidateURL(o.URL); err != nil {
		return nil, err
	}
	if o.StateDir == "" {
		return nil, errors.New("relay: no state directory for the host CA")
	}
	if app == nil {
		return nil, errors.New("relay: no app to bridge to")
	}
	if err := validateAllow(o.Allow); err != nil {
		return nil, err
	}
	if o.Logger == nil {
		o.Logger = newLogger(log.Writer())
	}
	host, err := relaytls.LoadOrCreateHost(o.StateDir, nil)
	if err != nil {
		return nil, err
	}
	devs, err := relaytls.OpenDeviceStore(o.StateDir)
	if err != nil {
		return nil, err
	}
	pg := &relaytls.Pairing{Host: host, Devices: devs, Logger: o.Logger}
	srv := &relaytls.Server{Host: host, Devices: devs, Pairing: pg}
	h := &TLSHandler{Server: srv, Bridge: &Bridge{App: app, Stream: o.Stream, Store: devs, Logger: o.Logger}, Logger: o.Logger}
	srv.Runtime = h.runtime
	c := &Client{
		URL: o.URL, ServerID: host.ServerID(), V2: true,
		// its own key file, so the Worker's trust-on-first-use key of the v2 room is independent of v1's
		KeyPath: filepath.Join(o.StateDir, relaytls.DirName+"-server.key"),
		Handler: h, AllowFn: devs.ActiveHashes, Revocations: devs, Logger: o.Logger,
		HandshakeTimeout: o.HandshakeTimeout, ConnIdleTimeout: o.ConnIdleTimeout,
		Register: true, Gate: o.Gate,
		EntitlementFn: func() string { return ReadEntitlementToken(filepath.Join(o.StateDir, EntitlementFileNameV2)) },
	}
	h.CloseConn = c.CloseConn
	pg.OnWindow, pg.OnAllowChanged = c.SetPairWindow, c.NotifyDevicesChanged
	rt := &TLSRuntime{Host: host, Devices: devs, Server: srv, Handler: h, Client: c, Pairing: pg}
	go func() {
		if err := c.Run(ctx); err != nil && ctx.Err() == nil {
			o.Logger.Printf("tls stopped: %v", err)
		}
	}()
	return rt, nil
}
