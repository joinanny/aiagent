package main

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/relayclient"
	"github.com/joinanny/aiagent/internal/world"
)

// relayTLSOn reports whether relay v2 (native TLS) is switched on: the --relay-tls flag, or AIAGENT_RELAY_TLS=1.
// Off by default, and independent of --relay-noise: v1 keeps running exactly as it did.
func relayTLSOn(flagValue bool, env string) bool { return flagValue || env == "1" }

// startRelayTLS starts the v2 relay client. With v2 off it does nothing (nil runtime), so a host that never
// asks for it behaves byte for byte as before. noiseRunning says the Noise runtime already watches the state
// file and owns the revoke hook; v2 then chains onto the hook instead of replacing it.
func startRelayTLS(ctx context.Context, app *fiber.App, store *world.Store, noiseRunning, on bool, o relayclient.Options) (*relayclient.TLSRuntime, error) {
	if !on {
		return nil, nil
	}
	o.Stream = relayclient.FiberStream(app, "localhost")
	rt, err := relayclient.StartTLS(ctx, o, relayclient.FiberApp(app, "localhost"))
	if err != nil {
		return nil, err
	}
	prev := store.OnDevicesRevoked
	store.OnDevicesRevoked = func(ids []string) {
		if prev != nil {
			prev(ids)
		}
		rt.DevicesRevoked(ids)
	}
	if !noiseRunning {
		_, _ = store.Load() // the baseline device list, so a later external removal is seen as one
		go watchState(ctx, store, stateWatchEvery)
	}
	return rt, nil
}

// wireTLS joins relay v2 to the world service. The tickets the service issues are offered to v2 as well as to
// v1 (one ticket, one redemption either way: the world's atomic take), and the owner's six digits go to
// whichever pairing is waiting. With v1 also on, the pairing link stays the v1 link until the owner decides how
// v2 links are handed out (docs/V6_RELAY_TLS_V2.md section 13); with only v2 on, the link is the v2 link.
func wireTLS(rt *relayclient.TLSRuntime, noise *relayclient.NoiseRuntime, svc *world.Service, relayURL string) {
	if rt == nil || svc == nil {
		return
	}
	rt.Pairing.Backend = svc
	if noise != nil {
		svc.RelayPairing = pairFan{noise: noise.Pairing, tls: rt.Pairing}
		return
	}
	svc.RelayPairing = rt.Pairing
	svc.RelayTestOrigin = relayOriginOf(relayURL)
	svc.RelayLink = tlsLink{rt}
	svc.RelayServerID = rt.ServerID()
}

type tlsLink struct{ rt *relayclient.TLSRuntime }

func (a tlsLink) Status() world.RelayLinkStatus { return toLinkStatus(a.rt.Status()) }

// pairFan offers every ticket to both relays and gives the owner's digits to whichever one is waiting.
type pairFan struct {
	noise *relayclient.PairGate
	tls   interface {
		OfferPairTicket(string, time.Time)
		ConfirmPairSAS(string) error
		WithdrawPairTicket(string)
		Waiting() bool
	}
}

func (p pairFan) OfferPairTicket(ticket string, expires time.Time) {
	p.noise.OfferPairTicket(ticket, expires)
	p.tls.OfferPairTicket(ticket, expires)
}

func (p pairFan) WithdrawPairTicket(id string) {
	p.noise.WithdrawPairTicket(id)
	p.tls.WithdrawPairTicket(id)
}

// ConfirmPairSAS gives the digits to v2 when a v2 pairing is waiting for the owner, otherwise to v1. A wrong
// code is one attempt wherever it lands, so it must never be tried on both.
func (p pairFan) ConfirmPairSAS(sas string) error {
	if p.tls.Waiting() {
		return p.tls.ConfirmPairSAS(sas)
	}
	return p.noise.ConfirmPairSAS(sas)
}

// PairLink is the v1 link (world.RelayPairLinker).
func (p pairFan) PairLink(ticket, origin string) (string, error) {
	return p.noise.PairLink(ticket, origin)
}
