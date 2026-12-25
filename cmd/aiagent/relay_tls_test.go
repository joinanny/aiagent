package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/relayclient"
	"github.com/joinanny/aiagent/internal/world"
)

// Gate S14: relay v2 is off unless asked for, and off means nothing changes.
func TestRelayTLSIsOffUnlessAskedFor(t *testing.T) {
	for _, c := range []struct {
		flag bool
		env  string
		want bool
	}{{false, "", false}, {false, "0", false}, {false, "true", false}, {false, " 1", false}, {false, "1", true}, {true, "", true}} {
		if got := relayTLSOn(c.flag, c.env); got != c.want {
			t.Errorf("relayTLSOn(%v, %q) = %v, want %v", c.flag, c.env, got, c.want)
		}
	}
}

func TestTLSFlagOffOpensNoConnectionAndWritesNoCA(t *testing.T) {
	url, hits := relaySpy(t)
	dir := t.TempDir()
	store := world.NewStore(dir)
	rt, err := startRelayTLS(context.Background(), fiber.New(), store, false, false, relayclient.Options{URL: url, StateDir: dir})
	if err != nil || rt != nil {
		t.Fatalf("%v %v", rt, err)
	}
	time.Sleep(200 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("flag off made %d relay connection(s)", hits.Load())
	}
	if store.OnDevicesRevoked != nil {
		t.Fatal("flag off installed a revoke hook")
	}
	if _, err := os.Stat(dir + "/relay-tls"); err == nil {
		t.Fatal("flag off created a host CA")
	}
}

func TestTLSWiringJoinsPairingAndChainsRevoke(t *testing.T) {
	url, _ := relaySpy(t)
	dir, err := os.MkdirTemp("", "tlswire")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { time.Sleep(200 * time.Millisecond); _ = os.RemoveAll(dir) })
	store := world.NewStore(dir)
	svc := world.NewService(store, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	called := 0
	store.OnDevicesRevoked = func([]string) { called++ }
	rt, err := startRelayTLS(ctx, fiber.New(), store, true, true, relayclient.Options{URL: url, StateDir: dir})
	if err != nil || rt == nil {
		t.Fatalf("%v %v", rt, err)
	}
	store.OnDevicesRevoked([]string{"nobody"})
	if called != 1 {
		t.Fatal("the v1 revoke hook was replaced instead of chained")
	}
	wireTLS(rt, nil, svc, url)
	if svc.RelayPairing == nil || rt.Pairing.Backend == nil || rt.Pairing.OnWindow == nil || svc.RelayServerID != rt.ServerID() {
		t.Fatal("v2 pairing is not wired")
	}
	if _, ok := svc.RelayPairing.(world.RelayPairLinker); !ok {
		t.Fatal("v2 only: the pairing must offer links")
	}
}

type fanSpy struct{ offered, confirmed, waiting bool }

func (f *fanSpy) OfferPairTicket(string, time.Time) { f.offered = true }
func (f *fanSpy) ConfirmPairSAS(string) error       { f.confirmed = true; return nil }
func (f *fanSpy) WithdrawPairTicket(string)         {}
func (f *fanSpy) Waiting() bool                     { return f.waiting }

func TestPairFanGivesTheDigitsToExactlyOneRelay(t *testing.T) {
	v1 := &relayclient.PairGate{}
	spy := &fanSpy{}
	p := pairFan{noise: v1, tls: spy}
	p.OfferPairTicket("pair_x", time.Now())
	if !spy.offered {
		t.Fatal("the ticket was not offered to v2")
	}
	// nothing waiting in v2: the digits go to v1 only (v1 has nothing waiting either, so it errors)
	if err := p.ConfirmPairSAS("123456"); err == nil || spy.confirmed {
		t.Fatalf("v2 was asked with nothing waiting: %v", err)
	}
	spy.waiting = true
	if err := p.ConfirmPairSAS("123456"); err != nil || !spy.confirmed {
		t.Fatalf("v2 waiting but not asked: %v", err)
	}
}
