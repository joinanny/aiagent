package main

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/relayclient"
	"github.com/joinanny/aiagent/internal/world"
)

// relayNoiseOn reports whether the Noise relay is switched on: the --relay-noise flag, or AIAGENT_RELAY_NOISE=1.
// Off by default; any other value of the variable is off.
func relayNoiseOn(flagValue bool, env string) bool { return flagValue || env == "1" }

// startRelay starts the relay client. With noise off it is the relay v0 start, byte for byte what serve did
// before slice A5. With noise on (gate G1: test payloads only) the client serves the mux through the HTTP
// bridge into app (GET /events as a stream, slice A6), and a revoked world device ends its relay device.
// The runtime is nil with noise off.
func startRelay(ctx context.Context, app *fiber.App, store *world.Store, noise bool, o relayclient.Options) (*relayclient.NoiseRuntime, error) {
	if !noise {
		return nil, relayclient.Start(ctx, o)
	}
	o.Stream = relayclient.FiberStream(app, "localhost")
	rt, err := relayclient.StartNoise(ctx, o, relayclient.FiberApp(app, "localhost"))
	if err != nil {
		return nil, err
	}
	store.OnDevicesRevoked = rt.DevicesRevoked
	_, _ = store.Load() // the baseline device list, so a later external removal is seen as one
	go watchState(ctx, store, stateWatchEvery)
	return rt, nil
}

// stateWatchEvery is how often the running service re-reads the switch file when the relay is on, so a
// `aiagent rotate-token|enable|disable` run from the CLI (a different process, no hook of its own) ends the
// relay devices it removed without waiting for the next HTTP request (R7-L1). Load is a stat unless the file
// changed.
var stateWatchEvery = 2 * time.Second

// watchState calls store.Load every `every` until ctx is done. Load tells OnDevicesRevoked about devices that
// another process removed.
func watchState(ctx context.Context, store *world.Store, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_, _ = store.Load()
		}
	}
}

// wirePairing joins pairing over the relay (slice A3) to the world service: the tickets the service issues
// are offered to the relay, the relay takes them and mints tokens through the service, and the owner's
// digits come in on POST /connect/pair/confirm. With noise off (rt nil) nothing is joined, so the service
// has no relay pairing and the confirm route answers 404.
func wirePairing(rt *relayclient.NoiseRuntime, svc *world.Service) {
	if rt == nil || svc == nil {
		return
	}
	rt.Pairing.Backend = svc
	svc.RelayPairing = rt.Pairing
}

// relayTestOrigin is the origin the page's "Relay (test)" client may connect to: the relay URL's host (and port)
// with the scheme made a WebSocket one. Only wss:// is accepted; ws:// only to a loopback host (the local test
// Worker). The host must be a plain DNS name, IPv4 or bracketed IPv6 literal and the port 1..65535, so no
// wildcard, ';', ',', quote, whitespace or credentials can reach the CSP. Anything else gives "": the CSP
// stays as it was. Empty also when the relay noise path is off.
func relayTestOrigin(rt *relayclient.NoiseRuntime, relayURL string) string {
	if rt == nil {
		return ""
	}
	return relayOriginOf(relayURL)
}

// relayOriginOf is the checked origin of a relay URL (see relayTestOrigin); "" when it is not acceptable.
func relayOriginOf(relayURL string) string {
	u, err := url.Parse(relayURL)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname()) // one spelling: the page's CSP and the pairing link name the same origin
	if !relayHostRE.MatchString(host) {
		return ""
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return ""
		}
	}
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	var scheme string
	switch u.Scheme {
	case "wss", "https":
		scheme = "wss"
	case "ws", "http":
		if !loopback {
			return ""
		}
		scheme = "ws"
	default:
		return ""
	}
	h := host
	if strings.Contains(host, ":") {
		h = "[" + host + "]"
	}
	if p := u.Port(); p != "" {
		h += ":" + p
	}
	return scheme + "://" + h
}

// relayHostRE: letters, digits, dots and hyphens (a DNS name or an IPv4 literal), or an IPv6 literal's hex and colons.
var relayHostRE = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?|[0-9A-Fa-f:]+)$`)

// relayLinkOf is the running relay client as GET /relay/status sees it; nil when --relay-noise is off.
func relayLinkOf(rt *relayclient.NoiseRuntime) world.RelayLink {
	if rt == nil {
		return nil
	}
	return linkAdapter{rt}
}

type linkAdapter struct{ rt *relayclient.NoiseRuntime }

func (a linkAdapter) Status() world.RelayLinkStatus { return toLinkStatus(a.rt.Status()) }

func toLinkStatus(s relayclient.Status) world.RelayLinkStatus {
	return world.RelayLinkStatus{Connected: s.Connected, Bound: s.Bound, Refused: s.Refused, MinutesToday: s.MinutesToday, BytesThisMonth: s.BytesThisMonth}
}
