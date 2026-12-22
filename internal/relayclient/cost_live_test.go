package relayclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaycrypto"
	"github.com/joinanny/aiagent/internal/relaymux"
)

// Slice R3: what real HTTP-over-Noise traffic costs on the relay Worker, counted from the client side.
//
//	AIAGENT_RELAY_COST_URL=wss://<worker>.workers.dev AIAGENT_RELAY_COST_MINUTES=60 \
//	  go test -count=1 -timeout 4h -run TestCostLive -v ./internal/relayclient
//
// AIAGENT_RELAY_COST_URL=local runs the same harness against `wrangler dev --local` (dry run, no network).
// Skipped unless both variables are set, so it never runs in CI. Three phases of MINUTES each: (a) snapshot
// polling every 4 s, (b) one SSE stream with a keepalive every 20 s, (c) an idle connection with only
// keepalives. The service behind the bridge is a FIXED FAKE (a ~2 KB JSON snapshot and a synthetic event
// stream), served through the REAL Bridge, NoiseHandler, Noise IK and relaymux. Test payloads only; ephemeral
// keys. Counts are what this client sees; Cloudflare's dashboard numbers are NOT measured here.

// Cloudflare list prices, read 2026-12-15 (see docs/V6_RELAY_R3_NOTES.md for the pages).
const (
	priceWorkerReqPerM = 0.30  // Workers Standard: per million requests beyond 10M/month
	priceDOReqPerM     = 0.15  // Durable Objects: per million requests beyond 1M/month
	priceDOGBsPerM     = 12.50 // Durable Objects: per million GB-s beyond 400,000 GB-s/month
	doMemGB            = 0.125 // duration is billed for the full 128 MB
	wsIncomingRatio    = 20    // incoming WebSocket messages are billed 20:1
	rateLimitPerMin    = 20    // relay per-IP upgrade limit per 60 s
)

// socketStats counts one side's WebSocket traffic. in/out are from the Go side: out is what the Durable
// Object receives (billable as incoming), in is what it sends (free).
type socketStats struct {
	conns, binIn, binOut, txtIn, txtOut, bytesIn, bytesOut, pingOut atomic.Int64
}

type statSnap struct{ Conns, BinIn, BinOut, TxtIn, TxtOut, BytesIn, BytesOut, PingOut int64 }

func (s *socketStats) snap() statSnap {
	return statSnap{s.conns.Load(), s.binIn.Load(), s.binOut.Load(), s.txtIn.Load(), s.txtOut.Load(), s.bytesIn.Load(), s.bytesOut.Load(), s.pingOut.Load()}
}

func (a statSnap) sub(b statSnap) statSnap {
	return statSnap{a.Conns - b.Conns, a.BinIn - b.BinIn, a.BinOut - b.BinOut, a.TxtIn - b.TxtIn, a.TxtOut - b.TxtOut,
		a.BytesIn - b.BytesIn, a.BytesOut - b.BytesOut, a.PingOut - b.PingOut}
}

type countConn struct {
	Conn
	st *socketStats
}

func (c countConn) Read(ctx context.Context) (MsgType, []byte, error) {
	t, b, err := c.Conn.Read(ctx)
	if err == nil {
		c.st.bytesIn.Add(int64(len(b)))
		if t == Text {
			c.st.txtIn.Add(1)
		} else {
			c.st.binIn.Add(1)
		}
	}
	return t, b, err
}

func (c countConn) Write(ctx context.Context, t MsgType, b []byte) error {
	err := c.Conn.Write(ctx, t, b)
	if err == nil {
		c.st.bytesOut.Add(int64(len(b)))
		if t == Text {
			c.st.txtOut.Add(1)
			if string(b) == "ping" {
				c.st.pingOut.Add(1)
			}
		} else {
			c.st.binOut.Add(1)
		}
	}
	return err
}

// upgradeLimiter keeps this client under the relay's per-IP limit (20 upgrades per 60 s): a dial waits
// until fewer than 18 were made in the last 60 s. The server socket's own reconnects are noted but not held.
type upgradeLimiter struct {
	mu sync.Mutex
	at []time.Time
}

func (u *upgradeLimiter) note() {
	u.mu.Lock()
	u.at = append(u.at, time.Now())
	u.mu.Unlock()
}

func (u *upgradeLimiter) wait(ctx context.Context) error {
	for {
		u.mu.Lock()
		cut := time.Now().Add(-61 * time.Second)
		for len(u.at) > 0 && u.at[0].Before(cut) {
			u.at = u.at[1:]
		}
		n := len(u.at)
		u.mu.Unlock()
		if n < rateLimitPerMin-2 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// costCfg: the intervals of the real clients (4 s polling, 20 s keepalive); the local test shrinks them.
type costCfg struct {
	poll, sseKeepalive, devPing time.Duration
	connIdle                    time.Duration // server's ConnIdleTimeout; 0 = product default (5 min)
	token                       string
}

// the fixed fake service: a deterministic ~2 KB snapshot, and a synthetic event stream
var costSnapshot = `{"test":true,"relay":"cost-r3","sessions":[` + strings.TrimSuffix(strings.Repeat(`{"id":"s-0000","state":"idle","title":"test-only"},`, 40), ",") + `]}`

func costApp(_ context.Context, r Request) (Response, error) {
	if r.Path != "/aiagent/api/snapshot" {
		return Response{Status: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return Response{Status: 200, Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}, "Cache-Control": {"no-store"}},
		Body: io.NopCloser(strings.NewReader(costSnapshot))}, nil
}

type costStreamBody struct {
	*io.PipeReader
	stop chan struct{}
	once sync.Once
}

func (b *costStreamBody) Close() error {
	b.once.Do(func() { close(b.stop) })
	return b.PipeReader.Close()
}

// costStream is the fake GET /events: a hello frame, then ": keepalive" every keepalive.
func costStream(keepalive time.Duration) AppFunc {
	return func(_ context.Context, _ Request) (Response, error) {
		pr, pw := io.Pipe()
		body := &costStreamBody{PipeReader: pr, stop: make(chan struct{})}
		go func() {
			defer pw.Close()
			if _, err := pw.Write([]byte("event: hello\ndata: {\"test\":true}\n\n")); err != nil {
				return
			}
			tk := time.NewTicker(keepalive)
			defer tk.Stop()
			for {
				select {
				case <-body.stop:
					return
				case <-tk.C:
					if _, err := pw.Write([]byte(": keepalive\n\n")); err != nil {
						return
					}
				}
			}
		}()
		return Response{Status: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "Cache-Control": {"no-store"}}, Body: body}, nil
	}
}

type costPhase struct {
	name       string
	wall       time.Duration
	srv, dev   statSnap
	requests   int // polls answered / streams opened / pings answered
	reconnects int // device re-dials after the connection ended before the phase did
	failures   int
	events     int // SSE frames seen (hello + keepalives) / pongs
	p50        time.Duration
}

type costRig struct {
	t      *testing.T
	base   string
	sid    string
	dev    *relaycrypto.Device
	cfg    costCfg
	srvSt  socketStats
	devSt  socketStats
	lim    upgradeLimiter
	phases []costPhase
}

func (r *costRig) logf(format string, a ...any) { r.t.Helper(); r.t.Logf("COST| "+format, a...) }

// deviceLoop keeps one device connected for the phase: dial, Noise IK, run session until it ends; if the
// phase is not over it counts a reconnect and dials again (paced by the upgrade limiter).
func (r *costRig) deviceLoop(ctx context.Context, p *costPhase, session func(ctx context.Context, d *testDevice) error) {
	first := true
	for ctx.Err() == nil {
		if err := r.lim.wait(ctx); err != nil {
			return
		}
		r.lim.note()
		r.devSt.conns.Add(1)
		dctx, cancel := context.WithTimeout(ctx, deviceTimeout)
		c, err := DialDevice(dctx, r.base, r.sid, r.dev.Hash())
		cancel()
		if err != nil {
			p.failures++
			r.logf("%s: device dial failed: %v", p.name, err)
			wait := 3 * time.Second
			if status(err, nil) == 429 {
				wait = 61 * time.Second
			}
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
			continue
		}
		if !first {
			p.reconnects++
		}
		first = false
		d := &testDevice{conn: countConn{c, &r.devSt}, dev: r.dev}
		if err := d.handshake(); err != nil {
			p.failures++
			r.logf("%s: handshake failed: %v", p.name, err)
			d.close()
			time.Sleep(2 * time.Second)
			continue
		}
		if err := session(ctx, d); err != nil && ctx.Err() == nil {
			r.logf("%s: session ended early: %v", p.name, err)
		}
		d.close()
		if ctx.Err() == nil {
			time.Sleep(2 * time.Second)
		}
	}
}

func (r *costRig) pollSession(p *costPhase, rtts *[]time.Duration) func(context.Context, *testDevice) error {
	return func(ctx context.Context, d *testDevice) error {
		mc, err := relaymux.NewConn(relaymux.RoleClient, wsTransport{d.conn}, d.sess, relaymux.Options{})
		if err != nil {
			return err
		}
		defer mc.Close()
		tk := time.NewTicker(r.cfg.poll)
		defer tk.Stop()
		for {
			began := time.Now()
			rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			st, err := mc.Open(rctx, req("GET", "/snapshot", r.cfg.token), true)
			var status int
			if err == nil {
				var h []byte
				if h, err = st.Header(rctx); err == nil {
					status = headerStatus(h)
					_, err = io.Copy(io.Discard, st)
				}
			}
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				p.failures++
				return err
			}
			if status != 200 {
				p.failures++
			} else {
				p.requests++
				*rtts = append(*rtts, time.Since(began))
			}
			select {
			case <-ctx.Done():
				return nil
			case <-mc.Done():
				return io.EOF
			case <-tk.C:
			}
		}
	}
}

func headerStatus(h []byte) int {
	s := string(h)
	i := strings.Index(s, `"status":`)
	if i < 0 {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimRight(strings.SplitN(s[i+9:], ",", 2)[0], "} "))
	return n
}

func (r *costRig) sseSession(p *costPhase) func(context.Context, *testDevice) error {
	return func(ctx context.Context, d *testDevice) error {
		mc, err := relaymux.NewConn(relaymux.RoleClient, wsTransport{d.conn}, d.sess, relaymux.Options{})
		if err != nil {
			return err
		}
		defer mc.Close()
		st, err := mc.Open(ctx, req("GET", "/events", r.cfg.token), true)
		if err != nil {
			return err
		}
		hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		h, err := st.Header(hctx)
		cancel()
		if err != nil {
			return err
		}
		if s := headerStatus(h); s != 200 {
			p.failures++
			return fmt.Errorf("events status %d", s)
		}
		p.requests++
		go func() { <-ctx.Done(); _ = st.Cancel() }()
		buf := make([]byte, 4096)
		for {
			n, err := st.Read(buf)
			p.events += strings.Count(string(buf[:n]), "\n\n")
			if err != nil {
				return err
			}
		}
	}
}

func (r *costRig) idleSession(p *costPhase) func(context.Context, *testDevice) error {
	return func(ctx context.Context, d *testDevice) error {
		gone := make(chan error, 1)
		go func() {
			for {
				t, b, err := d.conn.Read(ctx)
				if err != nil {
					gone <- err
					return
				}
				if t == Text && string(b) == "pong" {
					p.events++
				}
			}
		}()
		tk := time.NewTicker(r.cfg.devPing)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case err := <-gone:
				return err
			case <-tk.C:
				wctx, cancel := context.WithTimeout(ctx, writeTimeout)
				err := d.conn.Write(wctx, Text, []byte("ping"))
				cancel()
				if err != nil {
					return err
				}
				p.requests++
			}
		}
	}
}

func (r *costRig) runPhase(name string, dur time.Duration, mk func(p *costPhase, rtts *[]time.Duration) func(context.Context, *testDevice) error) {
	p := &costPhase{name: name}
	var rtts []time.Duration
	s0, d0 := r.srvSt.snap(), r.devSt.snap()
	began := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), dur)
	r.deviceLoop(ctx, p, mk(p, &rtts))
	cancel()
	p.wall = time.Since(began)
	p.srv, p.dev = r.srvSt.snap().sub(s0), r.devSt.snap().sub(d0)
	if len(rtts) > 0 {
		sort.Slice(rtts, func(i, j int) bool { return rtts[i] < rtts[j] })
		p.p50 = pct(rtts, .5)
	}
	r.phases = append(r.phases, *p)
	r.logf("phase %s done: wall=%s requests=%d reconnects=%d failures=%d", name, p.wall.Round(time.Second), p.requests, p.reconnects, p.failures)
	time.Sleep(1500 * time.Millisecond) // let the sockets drain before the next phase starts counting
}

// ---- cost arithmetic (pure, tested without a network) ----

type costProj struct {
	Upgrades, IncomingLow, IncomingHigh float64 // per day
	DOReqLow, DOReqHigh, WorkerReq      float64 // per day
	GBsUpper                            float64 // per day, if the object never hibernates
	MonthUSDLow, MonthUSDHigh           float64 // list price, per server, 30 days, no included allowance
}

// projectCost scales a measured phase to 24 h of the same traffic. Incoming WebSocket messages into the
// Durable Object are what the Go side wrote (both sockets). The low figure leaves out the "ping" texts (the
// Worker answers them with an auto response; whether Cloudflare bills them is not verified), the high one
// counts them. An upgrade is one Worker request and one DO request.
func projectCost(srv, dev statSnap, wall time.Duration) costProj {
	k := 86400 / wall.Seconds()
	// the first device upgrade of a phase and the server's first socket are one-off per session (+2 per day);
	// only the re-dials after that scale with time
	rec := float64(srv.Conns) + float64(max(dev.Conns-1, 0))
	up := rec*k + 2
	all := float64(srv.BinOut+srv.TxtOut+dev.BinOut+dev.TxtOut) * k
	pings := float64(srv.PingOut+dev.PingOut) * k
	p := costProj{Upgrades: up, IncomingHigh: all, IncomingLow: all - pings, WorkerReq: up, GBsUpper: doMemGB * 86400}
	p.DOReqLow = up + p.IncomingLow/wsIncomingRatio
	p.DOReqHigh = up + p.IncomingHigh/wsIncomingRatio
	usd := func(do float64) float64 {
		return (p.WorkerReq*priceWorkerReqPerM+do*priceDOReqPerM+p.GBsUpper*priceDOGBsPerM)*30/1e6 - p.GBsUpper*priceDOGBsPerM*30/1e6
	}
	p.MonthUSDLow, p.MonthUSDHigh = usd(p.DOReqLow), usd(p.DOReqHigh)
	return p
}

func TestCostProjection(t *testing.T) {
	// 1 hour: 1 server re-dial + 1 device upgrade, 900 messages written to the DO of which 120 pings -> x24 per day
	srv := statSnap{Conns: 1, BinOut: 450, TxtOut: 120, PingOut: 120}
	dev := statSnap{Conns: 1, BinOut: 330}
	p := projectCost(srv, dev, time.Hour)
	if p.Upgrades != 26 || p.IncomingHigh != 900*24 || p.IncomingLow != 780*24 {
		t.Fatalf("scaling: %+v", p)
	}
	if want := 26 + 780*24/20.0; p.DOReqLow != want {
		t.Fatalf("DO requests low = %v, want %v", p.DOReqLow, want)
	}
	if p.DOReqHigh <= p.DOReqLow || p.MonthUSDHigh <= p.MonthUSDLow || p.GBsUpper != 10800 {
		t.Fatalf("bounds: %+v", p)
	}
	// 20:1 -> 100 incoming messages are 5 requests
	q := projectCost(statSnap{BinOut: 100}, statSnap{}, 24*time.Hour)
	if q.DOReqHigh-q.Upgrades != 5 {
		t.Fatalf("100 messages = %v requests, want 5", q.DOReqHigh-q.Upgrades)
	}
}

func (r *costRig) report(minutes float64) {
	r.logf("---- R3 cost harness result (client-side counts; NOT Cloudflare dashboard numbers) ----")
	r.logf("worker=%s serverId=%s minutes/phase=%g poll=%s keepalive(sse)=%s device ping=%s server conn idle timeout=%s",
		r.base, r.sid, minutes, r.cfg.poll, r.cfg.sseKeepalive, r.cfg.devPing, idleLabel(r.cfg.connIdle))
	r.logf("%-8s %7s | %5s %5s %5s | %-17s %-17s | %-17s %-17s | %-13s %-13s", "phase", "wall", "srvWS", "devUp", "recon",
		"srv bin out/in", "srv txt out/in", "dev bin out/in", "dev txt out/in", "bytes srv o/i", "bytes dev o/i")
	for _, p := range r.phases {
		r.logf("%-8s %7s | %5d %5d %5d | %-17s %-17s | %-17s %-17s | %-13s %-13s", p.name, p.wall.Round(time.Second), p.srv.Conns, p.dev.Conns, p.reconnects,
			fmt.Sprintf("%d/%d", p.srv.BinOut, p.srv.BinIn), fmt.Sprintf("%d/%d", p.srv.TxtOut, p.srv.TxtIn),
			fmt.Sprintf("%d/%d", p.dev.BinOut, p.dev.BinIn), fmt.Sprintf("%d/%d", p.dev.TxtOut, p.dev.TxtIn),
			fmt.Sprintf("%d/%d", p.srv.BytesOut, p.srv.BytesIn), fmt.Sprintf("%d/%d", p.dev.BytesOut, p.dev.BytesIn))
	}
	for _, p := range r.phases {
		r.logf("%-8s requests=%d failures=%d events/pongs seen=%d p50 rtt=%s upgrades(server+device)=%d (limit %d per 60 s per IP)",
			p.name, p.requests, p.failures, p.events, p.p50.Round(time.Millisecond), p.srv.Conns+p.dev.Conns, rateLimitPerMin)
	}
	r.logf("---- projection: this phase's traffic continued for 24 h, per active server (list price, 30 days) ----")
	r.logf("%-8s %12s %14s %14s %14s %12s %12s", "phase", "upgrades/day", "WS in/day low", "WS in/day high", "DO req/day lo", "DO req/day hi", "USD/month lo-hi (excl. duration)")
	for _, p := range r.phases {
		pr := projectCost(p.srv, p.dev, p.wall)
		r.logf("%-8s %12.0f %14.0f %14.0f %14.0f %12.0f %12s", p.name, pr.Upgrades, pr.IncomingLow, pr.IncomingHigh, pr.DOReqLow, pr.DOReqHigh,
			fmt.Sprintf("%.3f-%.3f", pr.MonthUSDLow, pr.MonthUSDHigh))
	}
	pr := projectCost(statSnap{}, statSnap{}, time.Hour)
	r.logf("duration upper bound if the object never hibernates: %.0f GB-s/day = %.0f GB-s/month (128 MB x 86400 s) = $%.2f/month at list, before the 400,000 GB-s/month included; whether it hibernates between keepalives is NOT measured",
		pr.GBsUpper, pr.GBsUpper*30, pr.GBsUpper*30/1e6*priceDOGBsPerM)
	r.logf("assumptions: prices from developers.cloudflare.com read 2026-12-15 (Workers $%.2f/M requests, DO $%.2f/M requests, 20:1 incoming WS, $%.2f/M GB-s); an upgrade = 1 Worker request + 1 DO request, 2 one-off upgrades per day (server socket, device) plus every measured re-dial scaled; "+
		"outgoing messages free; 'low' excludes the text \"ping\" messages (auto-response, billing unverified), 'high' includes them; the account allowances (10M Worker req, 1M DO req, 400k GB-s per month) are shared by all servers and NOT subtracted; short runs scale start-up costs (upgrade, handshake) by a large factor",
		priceWorkerReqPerM, priceDOReqPerM, priceDOGBsPerM)
	r.logf("NOT MEASURED: Cloudflare dashboard numbers (DO duration GB-s, billed requests, rows read/written, stored data), real phones, hibernation on the live Worker")
}

func idleLabel(d time.Duration) string {
	if d <= 0 {
		return "5m0s (product default)"
	}
	return d.String()
}

func runCost(t *testing.T, base string, minutes float64, cfg costCfg) *costRig {
	t.Helper()
	cfg.token = "cost-r3-token-0123456789abcdef"
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := relaycrypto.OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	const devID = "cccccccccccc"
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	if _, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: devID, Name: "Cost R3", TokenHash: tokenHashHex(cfg.token)}); err != nil {
		t.Fatal(err)
	}
	dev, err := relaycrypto.NewDevice(k, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &costRig{t: t, base: strings.TrimRight(base, "/"), sid: id.ServerID(), dev: dev, cfg: cfg}
	h := &NoiseHandler{Server: srv, Bridge: &Bridge{App: costApp, Stream: costStream(cfg.sseKeepalive), Store: st}}
	c := &Client{
		URL: r.base, ServerID: r.sid, KeyPath: filepath.Join(t.TempDir(), "relay-server.key"),
		Handler: h, AllowFn: st.ActiveHashes, Revocations: st, ConnIdleTimeout: cfg.connIdle,
		Logger: newLogger(testLogWriter{t}),
		Dial: func(ctx context.Context, url string, hd http.Header) (Conn, error) {
			r.srvSt.conns.Add(1)
			r.lim.note()
			cn, err := dialWebSocket(ctx, url, hd)
			if err != nil {
				return nil, err
			}
			return countConn{cn, &r.srvSt}, nil
		},
	}
	h.CloseConn = c.CloseConn
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitUntil(t, "the server socket to announce the allowlist", 30*time.Second, func() bool { return r.srvSt.txtOut.Load() >= 1 })
	time.Sleep(2 * time.Second) // let the Worker process the allow

	dur := time.Duration(minutes * float64(time.Minute))
	r.logf("start: worker=%s serverId=%s, %g minutes per phase", r.base, r.sid, minutes)
	r.runPhase("poll", dur, func(p *costPhase, rtts *[]time.Duration) func(context.Context, *testDevice) error {
		return r.pollSession(p, rtts)
	})
	r.runPhase("sse", dur, func(p *costPhase, _ *[]time.Duration) func(context.Context, *testDevice) error {
		return r.sseSession(p)
	})
	r.runPhase("idle", dur, func(p *costPhase, _ *[]time.Duration) func(context.Context, *testDevice) error {
		return r.idleSession(p)
	})
	r.report(minutes)
	return r
}

func costEnv(t *testing.T) (string, float64) {
	u, m := os.Getenv("AIAGENT_RELAY_COST_URL"), os.Getenv("AIAGENT_RELAY_COST_MINUTES")
	if u == "" || m == "" {
		t.Skip("set AIAGENT_RELAY_COST_URL=wss://<worker> (or local) and AIAGENT_RELAY_COST_MINUTES=<minutes per phase> to run the R3 cost harness (never runs in CI)")
	}
	min, err := strconv.ParseFloat(m, 64)
	if err != nil || min <= 0 || min > 240 {
		t.Fatalf("AIAGENT_RELAY_COST_MINUTES must be a number of minutes in (0, 240]: %q", m)
	}
	return u, min
}

// TestCostLive runs the three phases against a deployed preview Worker (or `local`, the dry run).
func TestCostLive(t *testing.T) {
	url, minutes := costEnv(t)
	if url == "local" {
		url = startWorker(t)
	} else if err := ValidateURL(url); err != nil || !strings.HasPrefix(url, "wss://") {
		t.Fatalf("AIAGENT_RELAY_COST_URL must be wss://<worker> or local: %v", err)
	}
	cfg := costCfg{poll: 4 * time.Second, sseKeepalive: 20 * time.Second, devPing: 20 * time.Second}
	if v := os.Getenv("AIAGENT_RELAY_COST_CONN_IDLE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatalf("AIAGENT_RELAY_COST_CONN_IDLE: %v", err)
		}
		cfg.connIdle = d
	}
	runCost(t, url, minutes, cfg)
}

// TestCostHarnessLocal proves the harness against the local Worker with shrunk intervals (about 25 s). It
// needs wrangler like the other Worker tests (skips without it; AIAGENT_REQUIRE_WRANGLER=1 makes that a failure).
func TestCostHarnessLocal(t *testing.T) {
	base := startWorker(t)
	r := runCost(t, base, 0.1, costCfg{poll: time.Second, sseKeepalive: 2 * time.Second, devPing: 2 * time.Second})
	if len(r.phases) != 3 {
		t.Fatalf("phases: %d", len(r.phases))
	}
	for _, p := range r.phases {
		if p.failures != 0 || p.requests == 0 || p.srv.BinOut+p.srv.TxtOut == 0 || p.dev.BinOut+p.dev.TxtOut == 0 {
			t.Errorf("phase %s: %+v", p.name, p)
		}
	}
	if r.phases[0].requests < 3 || r.phases[1].events < 2 || r.phases[2].events < 1 {
		t.Errorf("too little traffic: poll=%d sse events=%d pongs=%d", r.phases[0].requests, r.phases[1].events, r.phases[2].events)
	}
}
