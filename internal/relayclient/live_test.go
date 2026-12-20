package relayclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// LIVE smoke test of the V6 relay Noise path against a DEPLOYED preview Worker.
//
//	AIAGENT_RELAY_LIVE_URL=wss://<worker>.workers.dev go test -race -run TestLive -v ./internal/relayclient
//
// Skipped unless the variable is set, so it never runs in CI. Test payloads only; every key is ephemeral
// (in memory or a temp dir); the Worker is only reached through its public WebSocket endpoints. The whole
// run opens about 11 rate-limited connections (the Worker allows 20 per IP per 60 s) and never loops on
// connect: a 429 is waited out once (Retry-After) and then the test fails with what it saw.
// Observations are printed as "LIVE| ..." lines for docs/V6_RELAY_LIVE_TEST.md.

const liveToken = "live-smoke-token-0123"

var liveCodeRe = regexp.MustCompile(`got (\d{3})`)

// liveRun counts what the run costs.
type liveRun struct {
	t     *testing.T
	base  string // wss://host
	conns atomic.Int32
}

func (l *liveRun) logf(format string, args ...any) {
	l.t.Helper()
	l.t.Logf("LIVE| "+format, args...)
}

func (l *liveRun) httpBase() string { return "https" + strings.TrimPrefix(l.base, "wss") }

// status pulls the HTTP status out of a failed WebSocket dial.
func status(err error, resp *http.Response) int {
	if resp != nil {
		return resp.StatusCode
	}
	if m := liveCodeRe.FindStringSubmatch(fmt.Sprint(err)); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// dialRaw opens a WebSocket and reports what the edge answered (status, selected subprotocol, header names).
// It counts one connection, except for answers the Worker gives before its rate limiter (404/426).
func (l *liveRun) dialRaw(path string, protos []string, h http.Header) (*websocket.Conn, int, http.Header, error) {
	l.conns.Add(1)
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	c, resp, err := websocket.Dial(ctx, l.base+path, &websocket.DialOptions{HTTPClient: hc, Subprotocols: protos, HTTPHeader: h})
	var hdr http.Header
	if resp != nil {
		hdr = resp.Header
	}
	return c, status(err, resp), hdr, err
}

func headerNames(h http.Header) string {
	var n []string
	for k := range h {
		n = append(n, k)
	}
	sort.Strings(n)
	return strings.Join(n, ",")
}

// dialDeviceLive is DialDevice with one patient retry on 429 and on a relay allow list that has not
// arrived yet (403), spaced 2 s. attempts bounds the total; it never spins.
func (l *liveRun) dialDeviceLive(sid string, dev *relaycrypto.Device, rec *recorder, attempts int) (*testDevice, time.Duration, error) {
	var err error
	for i := 0; i < attempts; i++ {
		l.conns.Add(1)
		began := time.Now()
		var d *testDevice
		d, err = dialDevice(l.base, sid, dev, rec)
		if err == nil {
			return d, time.Since(began), nil
		}
		code := status(err, nil)
		l.logf("device dial attempt %d: HTTP %d (%v)", i+1, code, err)
		switch code {
		case 429:
			l.logf("rate limited: waiting 61 s (Retry-After is 60)")
			time.Sleep(61 * time.Second)
		case 403, 404, 0:
			time.Sleep(2 * time.Second)
		default:
			return nil, 0, err
		}
	}
	return nil, 0, err
}

// closeOf waits for the connection to end and returns the close error text (status code and reason).
func closeOf(d *testDevice, wait time.Duration) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	bin := 0
	for {
		t, _, err := d.conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return "", bin, errors.New("connection still open after the wait")
			}
			return err.Error(), bin, nil
		}
		if t == Binary {
			bin++
		}
	}
}

func pct(sorted []time.Duration, p float64) time.Duration {
	return sorted[int(float64(len(sorted)-1)*p+0.5)]
}

func TestLive(t *testing.T) {
	url := os.Getenv("AIAGENT_RELAY_LIVE_URL")
	if url == "" {
		t.Skip("set AIAGENT_RELAY_LIVE_URL=wss://<deployed relay Worker> to run the live relay smoke test (never runs in CI)")
	}
	if err := ValidateURL(url); err != nil || !strings.HasPrefix(url, "wss://") {
		t.Fatalf("AIAGENT_RELAY_LIVE_URL must be a wss:// base URL: %v", err)
	}
	l := &liveRun{t: t, base: strings.TrimRight(url, "/")}

	// ephemeral server: identity, device store in a temp dir, one bound test device
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	sid := id.ServerID()
	st, err := relaycrypto.OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	h := &NoiseHandler{Server: srv, Token: liveToken}
	kA, _ := relaycrypto.GenerateDeviceKey(nil)
	if _, err := srv.AllowBoundDevice(kA.Public, relaycrypto.DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "Live A", TokenHash: tokenHashHex(liveToken + "aaaaaaaaaaaa")}); err != nil {
		t.Fatal(err)
	}
	devA, err := relaycrypto.NewDevice(kA, sid, id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// device B knows the server but is NOT in the allowlist (neither relay nor Noise)
	kB, _ := relaycrypto.GenerateDeviceKey(nil)
	devB, _ := relaycrypto.NewDevice(kB, sid, id.StaticPublic(), id.SigningPublic(), nil)

	// where the Worker is: a non-upgrade GET is answered before the rate limiter (426) and carries cf-ray
	if resp, err := http.Get(l.httpBase() + "/v0/device/" + sid); err == nil {
		resp.Body.Close()
		ray := resp.Header.Get("Cf-Ray")
		colo := ray[strings.LastIndex(ray, "-")+1:]
		l.logf("plain GET /v0/device/<sid>: HTTP %d, cf-ray colo=%q, header names: %s", resp.StatusCode, colo, headerNames(resp.Header))
	} else {
		t.Fatalf("Worker unreachable: %v", err)
	}

	// a) the server client, outbound WSS, recording its raw socket
	srec := &recorder{}
	c := &Client{
		URL: l.base, ServerID: sid, KeyPath: filepath.Join(t.TempDir(), "relay-server.key"),
		Handler: h, AllowFn: st.ActiveHashes, Revocations: st, Dial: recordingDial(srec),
	}
	c.Logger = newLogger(testLogWriter{t})
	h.CloseConn = c.CloseConn
	l.conns.Add(1) // the server socket
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	shutdown := func() {
		cancel()
		<-done
	}
	defer func() {
		shutdown()
		l.logf("clean shutdown: server socket closed (dials=%d); the Durable Object for serverId %s stays until Cloudflare evicts it (cannot be deleted without credentials)", srec.dialCount(), sid)
	}()
	waitUntil(t, "server allow message sent", 20*time.Second, func() bool { return srec.contains(`"op":"allow"`) })
	time.Sleep(1500 * time.Millisecond) // let the Worker process the allow

	drec := &recorder{}
	var live *testDevice
	var hs time.Duration

	t.Run("b: IK through the live Worker, right and wrong token", func(t *testing.T) {
		d, dialTime, err := l.dialDeviceLive(sid, devA, drec, 4)
		if err != nil {
			t.Fatalf("device never connected: %v", err)
		}
		live = d
		l.logf("device WebSocket upgrade (TLS+HTTP): %s; subprotocol marker accepted by DialDevice", dialTime.Round(time.Millisecond))
		began := time.Now()
		if err := d.handshake(); err != nil {
			t.Fatalf("handshake: %v", err)
		}
		hs = time.Since(began)
		l.logf("Noise IK handshake (M1 out, M2 in): %s", hs.Round(time.Millisecond))
		r, err := d.send(snapshotReq(liveToken))
		if err != nil || r.Status != 200 || r.Body != TestSnapshotBody {
			t.Fatalf("right token: %+v, %v", r, err)
		}
		l.logf("right token: status=%d body=%s", r.Status, r.Body)
		if r, err := d.send(snapshotReq("wrong-token")); err != nil || r.Status != 401 {
			t.Fatalf("wrong token: %+v, %v", r, err)
		}
		l.logf("wrong token: status=401")
	})
	if live == nil {
		t.Fatal("no live session; the remaining checks need it")
	}
	defer live.close()

	t.Run("e: latency of 20 sequential requests", func(t *testing.T) {
		var rtt []time.Duration
		for i := 0; i < 20; i++ {
			began := time.Now()
			r, err := live.send(snapshotReq(liveToken))
			if err != nil || r.Status != 200 {
				t.Fatalf("request %d: %+v, %v", i, r, err)
			}
			rtt = append(rtt, time.Since(began))
		}
		sort.Slice(rtt, func(i, j int) bool { return rtt[i] < rtt[j] })
		l.logf("request round trip over 20 requests: min=%s p50=%s p95=%s max=%s; handshake=%s",
			rtt[0].Round(time.Millisecond), pct(rtt, .5).Round(time.Millisecond), pct(rtt, .95).Round(time.Millisecond), rtt[19].Round(time.Millisecond), hs.Round(time.Millisecond))
	})

	t.Run("c: nothing readable on the relay hop", func(t *testing.T) {
		if !srec.contains(`"op":"allow"`) || drec.size() == 0 {
			t.Fatal("capture is empty: the check below would prove nothing")
		}
		for name, rec := range map[string]*recorder{"server socket": srec, "device socket": drec} {
			if err := rec.onlyKnownControl(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			for _, secret := range []string{liveToken, "wrong-token", "noise-t1", `"test":true`, "/snapshot", "X-Aiagent-Token", "GET", `"status"`} {
				if rec.contains(secret) {
					t.Errorf("%s capture contains plaintext %q", name, secret)
				}
			}
		}
		l.logf("no token, path, method or JSON body in %d bytes seen on the server socket and %d on the device socket", srec.size(), drec.size())
	})

	t.Run("c: legacy ?device= query is refused", func(t *testing.T) {
		_, code, hdr, err := l.dialRaw("/v0/device/"+sid+"?device="+devA.Hash(), nil, nil)
		l.conns.Add(-1) // answered by the Worker before its rate limiter
		l.logf("legacy ?device=<hash>: HTTP %d (header names: %s)", code, headerNames(hdr))
		if err == nil || code != 404 {
			t.Fatalf("legacy query: err=%v code=%d, want 404", err, code)
		}
	})

	t.Run("c: device not in the allowlist is refused", func(t *testing.T) {
		c, code, hdr, err := l.dialRaw("/v0/device/"+sid, []string{DeviceMarker, "aiagent.device." + devB.Hash()}, nil)
		if c != nil {
			c.CloseNow()
		}
		l.logf("device B (not allowlisted): HTTP %d (header names: %s)", code, headerNames(hdr))
		if err == nil {
			t.Fatal("the relay admitted a device that is not on its allowlist")
		}
		if code != 403 {
			t.Errorf("status %d, expected 403", code)
		}
	})

	t.Run("c: wrong server key fails the handshake", func(t *testing.T) {
		other, _ := relaycrypto.GenerateServerIdentity(nil)
		// device A's key, pinned to another server: the relay admits it (A is allowlisted), the server cannot open M1
		wrong, _ := relaycrypto.NewDevice(kA, other.ServerID(), other.StaticPublic(), other.SigningPublic(), nil)
		_, outBefore := srec.counts()
		d, _, err := l.dialDeviceLive(sid, wrong, nil, 1)
		if err != nil {
			t.Fatalf("relay should admit the allowlisted hash: %v", err)
		}
		defer d.close()
		if err := d.handshake(); err == nil {
			t.Fatal("handshake completed with a wrongly pinned server key")
		}
		if _, out := srec.counts(); out != outBefore {
			t.Fatalf("server answered a wrongly pinned device (%d binary frames)", out-outBefore)
		}
		l.logf("wrong pinned server key: upgrade admitted, handshake failed, 0 server frames")
	})

	t.Run("c: replayed M1 creates no second session", func(t *testing.T) {
		_, outBefore := srec.counts()
		atk, _, err := l.dialDeviceLive(sid, devA, nil, 1)
		if err != nil {
			t.Fatal(err)
		}
		defer atk.close()
		if err := atk.writeBinary(live.m1); err != nil {
			t.Fatal(err)
		}
		reason, bin, err := closeOf(atk, 5*time.Second)
		if err != nil || bin != 0 {
			t.Fatalf("replayed M1: err=%v binary frames=%d", err, bin)
		}
		_ = live.writeBinary(live.m1) // and on the established connection
		reason2, bin2, err := closeOf(live, 5*time.Second)
		if err != nil || bin2 != 0 {
			t.Fatalf("replayed M1 on the live connection: err=%v frames=%d", err, bin2)
		}
		if _, out := srec.counts(); out != outBefore {
			t.Fatalf("server wrote %d frames after replays", out-outBefore)
		}
		l.logf("replayed M1, new connection closed: %q; live connection closed: %q; server frames written: 0", reason, reason2)
		// the live session is gone now: the revoke check uses a fresh one
		live = nil
	})

	t.Run("d: revoke closes the session and the next IK is refused", func(t *testing.T) {
		d, _, err := l.dialDeviceLive(sid, devA, drec, 3)
		if err != nil {
			t.Fatalf("reconnect: %v", err)
		}
		defer d.close()
		if err := d.handshake(); err != nil {
			t.Fatalf("handshake: %v", err)
		}
		if r, err := d.send(snapshotReq(liveToken)); err != nil || r.Status != 200 {
			t.Fatalf("before revoke: %+v, %v", r, err)
		}
		revoker := &DeviceRevoker{Store: st, Handler: h, Notify: c.NotifyDevicesChanged}
		began := time.Now()
		revoker.DevicesRevoked([]string{"aaaaaaaaaaaa"})
		reason, bin, err := closeOf(d, 10*time.Second)
		if err != nil || bin != 0 {
			t.Fatalf("live session after revoke: err=%v frames=%d", err, bin)
		}
		l.logf("revoke: live session closed after %s, close=%q", time.Since(began).Round(time.Millisecond), reason)
		// reconnect at once: the relay may still admit the socket, but the server must not answer
		x, code, _, derr := l.dialRaw("/v0/device/"+sid, []string{DeviceMarker, "aiagent.device." + devA.Hash()}, nil)
		if derr == nil {
			td := &testDevice{conn: wsConn{x}, dev: devA}
			herr := td.handshake()
			td.close()
			l.logf("immediate reconnect after revoke: relay admitted (HTTP %d), handshake error: %v", code, herr)
			if herr == nil {
				t.Fatal("revoked device completed a handshake")
			}
		} else {
			l.logf("immediate reconnect after revoke: refused by the relay, HTTP %d", code)
		}
		waitUntil(t, "relay to confirm the deny", 30*time.Second, func() bool { return len(st.PendingRelayRemovals()) == 0 })
		l.logf("relay confirmed deny after %s", time.Since(began).Round(time.Millisecond))
		y, code, _, derr := l.dialRaw("/v0/device/"+sid, []string{DeviceMarker, "aiagent.device." + devA.Hash()}, nil)
		if y != nil {
			y.CloseNow()
		}
		l.logf("reconnect after the relay confirmed: HTTP %d", code)
		if derr == nil {
			t.Fatal("the relay admitted a revoked device after confirming its removal")
		}
	})

	// WebSocket message counts for the cost estimate (server socket carries everything for this serverId).
	sin, sout := srec.counts()
	srec.mu.Lock()
	ntext := len(srec.texts)
	srec.mu.Unlock()
	l.logf("cost: rate-limited upgrades=%d; server socket binary in=%d out=%d, text control messages (both directions)=%d",
		l.conns.Load(), sin, sout, ntext)

	t.Run("probe: Worker revision (R5 strict control decoding)", func(t *testing.T) {
		l.probeStrictControl()
	})
}

type testLogWriter struct{ t *testing.T }

func (w testLogWriter) Write(p []byte) (int, error) {
	w.t.Log("client: " + strings.TrimSpace(string(p)))
	return len(p), nil
}

// probeStrictControl tells an older Worker from one with round 5 (R5-2): a control message that repeats a
// known key is dropped whole by the current Worker, applied (last key wins) by an older one. It uses its own
// throwaway serverId with a raw server socket: allow [B] twice-keyed, try B (strict: 403), then a valid allow,
// try B (control: must now be admitted).
func (l *liveRun) probeStrictControl() {
	t := l.t
	id, _ := relaycrypto.GenerateServerIdentity(nil)
	sid := id.ServerID()
	key, err := LoadOrCreateKey(filepath.Join(t.TempDir(), "probe.key"))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	hb := relaycrypto.DeviceHash(k.Public)
	sc, code, _, err := l.dialRaw("/v0/server/"+sid, nil, http.Header{"X-Relay-Server-Key": {key}})
	if err != nil {
		t.Fatalf("probe server socket: HTTP %d: %v", code, err)
	}
	defer sc.CloseNow()
	send := func(s string) {
		ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
		defer cancel()
		if err := sc.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	try := func() int {
		time.Sleep(1500 * time.Millisecond)
		c, code, _, err := l.dialRaw("/v0/device/"+sid, []string{DeviceMarker, "aiagent.device." + hb}, nil)
		if c != nil {
			c.CloseNow()
		}
		_ = err
		return code
	}
	send(`{"op":"allow","devices":["` + hb + `"],"devices":["` + hb + `"]}`)
	dup := try()
	send(`{"op":"allow","devices":["` + hb + `"]}`)
	ok := try()
	l.logf("probe R5-2: duplicate-key allow then device dial -> HTTP %d; valid allow then dial -> HTTP %d", dup, ok)
	switch {
	case ok != 101:
		t.Errorf("control: a valid allow did not admit the device (HTTP %d): probe inconclusive", ok)
	case dup == 403:
		l.logf("Worker has round 5 strict control decoding (duplicate-key message dropped)")
	case dup == 101:
		t.Errorf("the deployed Worker applied a duplicate-key control message: it predates round 5 (R5-2)")
	}
}
