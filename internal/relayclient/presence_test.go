package relayclient

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaycrypto"
	"github.com/joinanny/aiagent/internal/relaymux"
)

// Presence check (docs/V6_RELAY_QUOTA.md): the host asks "still here?" on the device's open /relay/presence
// stream, the device answers with GET /relay/presence/ack within 60 s, otherwise only that connection is closed
// and the device is told why. Tests run on a fake clock.

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	armed  int           // timers ever armed
	seen   int           // armed at the last waitNew
	last   time.Duration // the duration of the newest one
}
type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1_800_000_000, 0)} }

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ft := &fakeTimer{at: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, ft)
	c.armed++
	c.last = d
	return ft.ch
}

// Advance moves time forward in steps, firing each due timer in order and letting the woken goroutine run.
func (c *fakeClock) Advance(d time.Duration) {
	target := c.nowT().Add(d)
	for {
		c.mu.Lock()
		var next *fakeTimer
		for _, ft := range c.timers {
			if !ft.at.After(target) && (next == nil || ft.at.Before(next.at)) {
				next = ft
			}
		}
		if next == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		c.now = next.at
		out := c.timers[:0]
		for _, ft := range c.timers {
			if ft != next {
				out = append(out, ft)
			}
		}
		c.timers = out
		c.mu.Unlock()
		next.ch <- next.at
		time.Sleep(20 * time.Millisecond) // the woken goroutine runs and may arm the next timer
	}
}

func (c *fakeClock) nowT() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

// lastIn is the duration of the newest timer armed. A timer nobody waits for any more stays listed (a real
// one is dropped by the garbage collector), so the tests look at the newest.
func (c *fakeClock) lastIn() time.Duration { c.mu.Lock(); defer c.mu.Unlock(); return c.last }

// waitNew waits until the goroutine under test has armed a timer it had not armed at the last call.
func (c *fakeClock) waitNew(t *testing.T) {
	t.Helper()
	waitCond(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.armed > c.seen })
	c.mu.Lock()
	c.seen = c.armed
	c.mu.Unlock()
}

type presRig struct {
	*muxRig
	pc     *presenceConn
	clock  *fakeClock
	closed atomic.Int32
}

func newPresRig(t *testing.T, mode func() string, rnd func() float64) *presRig {
	t.Helper()
	b, _, st, _, _ := bridgeEnv(t)
	clock := newFakeClock()
	p := &Presence{Mode: mode, Clock: clock, Rand: rnd}
	pr := &presRig{clock: clock}
	pr.pc = p.newConn()
	id := mustID(t)
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	rig := newMuxRigWith(t, b, srv, id, pr.pc)
	pr.muxRig = rig
	go pr.pc.run(rig.server.Done(), func() { pr.closed.Add(1); rig.server.Close() })
	return pr
}

// openPresence opens the device's presence stream and returns a channel of the SSE events it receives.
func (pr *presRig) openPresence(t *testing.T) <-chan string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	st, err := pr.client.Open(ctx, req("GET", "/relay/presence", ""), true)
	if err != nil {
		t.Fatal(err)
	}
	h, err := st.Header(ctx)
	if err != nil || !strings.Contains(string(h), `"status":200`) {
		t.Fatalf("presence stream: %s %v", h, err)
	}
	out := make(chan string, 16)
	go func() {
		var buf []byte
		one := make([]byte, 512)
		for {
			n, err := st.Read(one)
			buf = append(buf, one[:n]...)
			for {
				i := strings.Index(string(buf), "\n\n")
				if i < 0 {
					break
				}
				out <- string(buf[:i])
				buf = buf[i+2:]
			}
			if err != nil {
				close(out)
				return
			}
		}
	}()
	return out
}

func (pr *presRig) ack(t *testing.T) int {
	t.Helper()
	r, err := pr.call(t, req("GET", "/relay/presence/ack", ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	return r.Status
}

func expectEvent(t *testing.T, ch <-chan string, name string) string {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok || !strings.HasPrefix(ev, "event: "+name+"\n") {
			t.Fatalf("event %q (open %v), want %s", ev, ok, name)
		}
		return ev
	case <-time.After(3 * time.Second):
		t.Fatalf("no %s event", name)
	}
	return ""
}

func expectNoEvent(t *testing.T, ch <-chan string) {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if ok {
			t.Fatalf("unexpected event %q", ev)
		}
	case <-time.After(150 * time.Millisecond):
	}
}

func always(m string) func() string { return func() string { return m } }

func TestPresenceStarterAsksEveryTenMinutesAndAnAckKeepsTheConnection(t *testing.T) {
	pr := newPresRig(t, always("starter"), func() float64 { return 0.5 })
	ev := pr.openPresence(t)
	pr.clock.waitNew(t)
	if d := pr.clock.lastIn(); d != 10*time.Minute {
		t.Fatalf("first ask in %s, want 10m", d)
	}
	for round := 0; round < 3; round++ {
		pr.clock.Advance(10 * time.Minute)
		expectEvent(t, ev, "presence")
		pr.clock.waitNew(t)
		if d := pr.clock.lastIn(); d != 60*time.Second {
			t.Fatalf("answer window %s, want 60s", d)
		}
		if st := pr.ack(t); st != 204 {
			t.Fatalf("ack status %d", st)
		}
		pr.clock.waitNew(t)
		pr.clock.Advance(59 * time.Second) // the old window's timer is gone: nothing expires
		expectNoEvent(t, ev)
	}
	if pr.closed.Load() != 0 {
		t.Fatal("closed although every ask was answered")
	}
}

func TestPresenceNoAnswerIn60sTellsTheDeviceAndClosesOnlyThatConnection(t *testing.T) {
	pr := newPresRig(t, always("starter"), func() float64 { return 0.5 })
	other := newPresRig(t, always("starter"), func() float64 { return 0.5 })
	ev := pr.openPresence(t)
	ev2 := other.openPresence(t)
	pr.clock.waitNew(t)
	pr.clock.Advance(10 * time.Minute)
	expectEvent(t, ev, "presence")
	pr.clock.waitNew(t)
	pr.clock.Advance(59 * time.Second)
	expectNoEvent(t, ev)
	if pr.closed.Load() != 0 {
		t.Fatal("closed before 60 s")
	}
	pr.clock.Advance(time.Second)
	e := expectEvent(t, ev, "presence-timeout")
	if !strings.Contains(e, `"reason":"presence_timeout"`) {
		t.Fatalf("reason missing: %q", e)
	}
	pr.clock.waitNew(t) // the grace that lets the notice leave before the close
	pr.clock.Advance(presenceFlushGrace)
	waitCond(t, func() bool { return pr.closed.Load() == 1 })
	if other.closed.Load() != 0 {
		t.Fatal("another connection was closed")
	}
	expectNoEvent(t, ev2)
}

func TestPresenceAckWithoutAnAskDoesNotCount(t *testing.T) {
	pr := newPresRig(t, always("starter"), func() float64 { return 0.5 })
	ev := pr.openPresence(t)
	pr.clock.waitNew(t)
	if st := pr.ack(t); st != 204 { // early: answered, ignored
		t.Fatalf("early ack %d", st)
	}
	pr.clock.Advance(10 * time.Minute)
	expectEvent(t, ev, "presence")
	pr.clock.waitNew(t)
	pr.clock.Advance(60 * time.Second)
	expectEvent(t, ev, "presence-timeout")
}

func TestPresenceLongScheduleIsRandomBetween90And120Minutes(t *testing.T) {
	for _, tc := range []struct {
		r    float64
		want time.Duration
	}{{0, 90 * time.Minute}, {0.5, 105 * time.Minute}, {0.999999, 120*time.Minute - 18*time.Millisecond}} {
		pr := newPresRig(t, always("long"), func() float64 { return tc.r })
		pr.clock.waitNew(t)
		got := pr.clock.lastIn()
		if got < 90*time.Minute || got > 120*time.Minute || (tc.r < 0.99 && got != tc.want) {
			t.Fatalf("rand %v: %s, want %s", tc.r, got, tc.want)
		}
	}
}

func TestPresenceOffNeverAsksAndPicksUpAModeChangeWithoutAskingAtOnce(t *testing.T) {
	var mode atomic.Value
	mode.Store("off")
	pr := newPresRig(t, func() string { return mode.Load().(string) }, func() float64 { return 0.5 })
	ev := pr.openPresence(t)
	pr.clock.waitNew(t)
	pr.clock.Advance(5 * time.Hour)
	expectNoEvent(t, ev)
	mode.Store("starter")
	pr.clock.waitNew(t)
	pr.clock.Advance(presenceRecheck) // the recheck tick only re-reads the mode
	expectNoEvent(t, ev)
	pr.clock.waitNew(t)
	if d := pr.clock.lastIn(); d != 10*time.Minute {
		t.Fatalf("after the switch the first ask is in %s, want 10m", d)
	}
	pr.clock.Advance(10 * time.Minute)
	expectEvent(t, ev, "presence")
}

func TestPresenceWithNoStreamOpenAsksNobodyAndKeepsTheConnection(t *testing.T) {
	pr := newPresRig(t, always("starter"), func() float64 { return 0.5 })
	pr.clock.waitNew(t)
	pr.clock.Advance(10 * time.Minute)
	pr.clock.waitNew(t)
	if d := pr.clock.lastIn(); d != 10*time.Minute { // nothing was asked: no 60 s window, the next cycle
		t.Fatalf("next in %s", d)
	}
	pr.clock.Advance(2 * time.Hour)
	if pr.closed.Load() != 0 {
		t.Fatal("a device that never opened the stream was closed")
	}
}

func TestPresenceRoutesAreNotThereWithoutPresence(t *testing.T) {
	b, _, st, _, _ := bridgeEnv(t)
	rig := newMuxRig(t, b, st, tokA)
	for _, p := range []string{"/relay/presence", "/relay/presence/ack"} {
		got, err := rig.call(t, req("GET", p, ""), nil)
		if err != nil || got.Status != 404 {
			t.Fatalf("%s: %+v %v", p, got, err)
		}
	}

}

// newMuxRigWith is newMuxRig for a bridge handler that also serves the presence routes of pc.
func newMuxRigWith(t *testing.T, b *Bridge, srv *relaycrypto.Server, id *relaycrypto.ServerIdentity, pc *presenceConn) *muxRig {
	t.Helper()
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	hash, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: "cccccccccccc", Name: "rig", TokenHash: sha(tokA)})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := relaycrypto.NewDevice(k, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	dr, m1, _ := dev.StartReconnect()
	m2, ssess, err := srv.AcceptReconnect(m1)
	if err != nil {
		t.Fatal(err)
	}
	dsess, err := dr.Finish(m2)
	if err != nil {
		t.Fatal(err)
	}
	ta, tb := newPipe()
	c, err := relaymux.NewConn(relaymux.RoleClient, ta, dsess, relaymux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	s, err := relaymux.NewConn(relaymux.RoleServer, tb, ssess, relaymux.Options{Handler: b.HandlerWith(ssess.DeviceHash(), pc)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); s.Close(); <-c.Done(); <-s.Done() })
	return &muxRig{client: c, server: s, srv: srv, hash: hash}
}

// The presence check is wired into the handler: a connection that completes its handshake gets a presenceConn
// when the handler has a Presence, an unanswered ask closes it at the relay (CloseConn) and ends its session,
// and a handler without Presence serves no presence route.
func TestPresenceIsWiredIntoTheNoiseHandler(t *testing.T) {
	b, _, st, _, _ := bridgeEnv(t)
	id := mustID(t)
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	if _, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: "ffffffffffff", Name: "pres", TokenHash: sha(tokA)}); err != nil {
		t.Fatal(err)
	}
	dev, err := relaycrypto.NewDevice(k, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock()
	h := &NoiseHandler{Server: srv, Bridge: b, Presence: &Presence{Mode: always("starter"), Clock: clock, Rand: func() float64 { return 0.5 }}}
	var mu sync.Mutex
	conns := map[[2]uint32]*devConn{}
	var relayClosed [][2]uint32
	h.CloseConn = func(id, gen uint32) {
		mu.Lock()
		relayClosed = append(relayClosed, [2]uint32{id, gen})
		d := conns[[2]uint32{id, gen}]
		mu.Unlock()
		if d != nil {
			d.Close()
		}
	}
	c := connectDev(t, h, dev, 7, 1, conns, &mu, relaymux.Limits{})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream, err := c.Open(ctx, req("GET", "/relay/presence", ""), true)
	if err != nil {
		t.Fatal(err)
	}
	if hd, err := stream.Header(ctx); err != nil || statusOf(hd) != 200 {
		t.Fatalf("presence stream: %s %v", hd, err)
	}
	clock.waitNew(t)
	clock.Advance(10 * time.Minute)
	buf := make([]byte, 256)
	n, _ := stream.Read(buf)
	if !strings.HasPrefix(string(buf[:n]), "event: presence\n") {
		t.Fatalf("ask: %q", buf[:n])
	}
	clock.waitNew(t)
	clock.Advance(presenceAckWait)
	clock.waitNew(t)
	clock.Advance(presenceFlushGrace)
	waitUntil(t, "the unanswered connection to be closed at the relay", 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(relayClosed) == 1 && relayClosed[0] == [2]uint32{7, 1}
	})
	if h.Established(7, 1) {
		t.Fatal("the session is still installed after the presence timeout")
	}

	// a handler without Presence: the routes do not exist
	h2 := &NoiseHandler{Server: srv, Bridge: b}
	c2 := connectDev(t, h2, dev, 9, 2, map[[2]uint32]*devConn{}, &sync.Mutex{}, relaymux.Limits{})
	st2, err := c2.Open(ctx, req("GET", "/relay/presence", ""), true)
	if err != nil {
		t.Fatal(err)
	}
	if hd, err := st2.Header(ctx); err != nil || statusOf(hd) != 404 {
		t.Fatalf("without Presence: %s %v", hd, err)
	}
}

// StartNoise hands the quota pieces to the client: register on, the token file of the state dir, the gate and
// the presence schedule the Worker chooses.
func TestStartNoiseWiresRegisterGateAndPresence(t *testing.T) {
	dir, err := os.MkdirTemp("", "startnoise") // the client goroutine may still be writing its key when the test ends
	if err != nil {
		t.Fatal(err)
	}
	defer func() { time.Sleep(100 * time.Millisecond); os.RemoveAll(dir) }()
	if err := os.WriteFile(filepath.Join(dir, EntitlementFileName), []byte("v1.aaa.bbb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var on atomic.Bool
	rt, err := StartNoise(ctx, Options{URL: "ws://127.0.0.1:1", StateDir: dir, Gate: on.Load}, noApp)
	if err != nil {
		t.Fatal(err)
	}
	if !rt.Client.Register || rt.Client.EntitlementFn() != "v1.aaa.bbb" || rt.Client.Gate == nil || rt.Client.Gate() {
		t.Fatal("register, token file or gate not wired")
	}
	if rt.Handler.Presence == nil || rt.Handler.Presence.Mode() != "off" {
		t.Fatal("presence not wired (default off until the Worker says)")
	}
	if rt.Status().Connected {
		t.Fatal("connected with the switch off")
	}
}
