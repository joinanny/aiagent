package relayclient

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Slice relay-quota, host side of the client: the optional register message (entitlement token), the Worker's
// answers (bound, presence mode, quota numbers, refusal) and the per-host gate (docs/V6_RELAY_QUOTA.md).

func textsOf(c *fakeConn) []string {
	var out []string
	for _, f := range c.written() {
		if f.t == Text && string(f.b) != "ping" {
			out = append(out, string(f.b))
		}
	}
	return out
}

func waitTexts(t *testing.T, c *fakeConn, n int) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := textsOf(c); len(got) >= n {
			return got
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("wanted %d text messages, got %v", n, textsOf(c))
	return nil
}

func TestRegisterIsSentBeforeAllowWithTheToken(t *testing.T) {
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	c := newTestClient(t, d)
	var logs bytes.Buffer
	c.Logger = log.New(&logs, "", 0)
	c.Allow = []string{strings.Repeat("a", 64)}
	c.Register = true
	c.EntitlementFn = func() string { return "v1.secretpayload.secretsig" }
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	got := waitTexts(t, conn, 2)
	if got[0] != `{"op":"register","token":"v1.secretpayload.secretsig"}` || !strings.HasPrefix(got[1], `{"op":"allow"`) {
		t.Fatalf("order/content: %v", got)
	}
	if strings.Contains(logs.String(), "secretpayload") {
		t.Fatal("the token was logged")
	}
}

func TestRegisterWithoutATokenAndOffByDefault(t *testing.T) {
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	c := newTestClient(t, d)
	c.Register = true
	cancel, done := runBG(c)
	got := waitTexts(t, conn, 2)
	stop(t, cancel, done)
	if got[0] != `{"op":"register"}` {
		t.Fatalf("%v", got)
	}

	conn2 := newFakeConn()
	d2, _ := fakeDialer(conn2)
	c2 := newTestClient(t, d2) // Register false: byte for byte what it sent before
	cancel2, done2 := runBG(c2)
	defer stop(t, cancel2, done2)
	if got := waitTexts(t, conn2, 1); !strings.HasPrefix(got[0], `{"op":"allow"`) {
		t.Fatalf("%v", got)
	}
	for _, s := range textsOf(conn2) {
		if strings.Contains(s, "register") {
			t.Fatalf("register sent with Register off: %v", textsOf(conn2))
		}
	}
}

func TestStatusFollowsTheWorkersAnswers(t *testing.T) {
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	c := newTestClient(t, d)
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	waitTexts(t, conn, 1)
	if st := c.Status(); !st.Connected || st.Bound || st.MinutesToday != 0 {
		t.Fatalf("fresh session %+v", st)
	}
	if c.PresenceMode() != "off" {
		t.Fatalf("presence default %q", c.PresenceMode())
	}
	conn.in <- ctl(`{"op":"bound"}`)
	conn.in <- ctl(`{"op":"presence","mode":"long"}`)
	conn.in <- ctl(`{"op":"quota","minutes":12,"bytes":3456}`)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && c.Status().MinutesToday != 12 {
		time.Sleep(2 * time.Millisecond)
	}
	st := c.Status()
	if !st.Bound || st.MinutesToday != 12 || st.BytesThisMonth != 3456 || c.PresenceMode() != "long" {
		t.Fatalf("status %+v mode %q", st, c.PresenceMode())
	}
	// junk is ignored: wrong types, negative, fractions, an unknown mode, a repeated key
	for _, junk := range []string{
		`{"op":"quota","minutes":-1,"bytes":5}`, `{"op":"quota","minutes":1.5,"bytes":5}`, `{"op":"quota","minutes":"9","bytes":5}`,
		`{"op":"presence","mode":"always"}`, `{"op":"quota","minutes":99,"minutes":98,"bytes":1}`,
	} {
		conn.in <- ctl(junk)
	}
	conn.in <- ctl(`{"op":"quota","minutes":13,"bytes":4000}`) // a marker that is processed after the junk
	for time.Now().Before(deadline) && c.Status().MinutesToday != 13 {
		time.Sleep(2 * time.Millisecond)
	}
	if st := c.Status(); st.MinutesToday != 13 || st.BytesThisMonth != 4000 || c.PresenceMode() != "long" {
		t.Fatalf("junk changed the status: %+v %q", st, c.PresenceMode())
	}
}

func TestRefusalIsShownOnlyFromAFixedSetAndEndsWithTheSession(t *testing.T) {
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	c := newTestClient(t, d)
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	waitTexts(t, conn, 1)
	conn.in <- ctl(`{"op":"refused","reason":"entitlement required"}`)
	waitCond(t, func() bool { return c.Status().Refused == "entitlement required" })
	conn.in <- ctl(`{"op":"refused","reason":"<script>x</script> with a secret"}`)
	waitCond(t, func() bool { return c.Status().Refused == "refused" })
	conn.Close() // the Worker closes the socket after refusing: not connected, the reason stays
	waitCond(t, func() bool { return !c.Status().Connected })
	if c.Status().Refused == "" {
		t.Fatal("the refusal reason was dropped when the session ended")
	}
}

func waitCond(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestGateKeepsTheClientOffUntilItIsOn(t *testing.T) {
	conn := newFakeConn()
	d, _ := fakeDialer(conn)
	var dials atomic.Int32
	c := newTestClient(t, func(ctx context.Context, u string, h http.Header) (Conn, error) {
		dials.Add(1)
		return d(ctx, u, h)
	})
	var on atomic.Bool
	tick := make(chan struct{})
	c.Gate = on.Load
	c.GateSleep = func(ctx context.Context, _ time.Duration) error {
		select {
		case <-tick:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	for i := 0; i < 3; i++ {
		tick <- struct{}{}
	}
	if dials.Load() != 0 {
		t.Fatal("dialed while the switch was off")
	}
	on.Store(true)
	tick <- struct{}{}
	waitCond(t, func() bool { return dials.Load() == 1 })
	waitTexts(t, conn, 1)
	// switched off while connected: the session ends and nothing dials again
	on.Store(false)
	tick <- struct{}{}
	waitCond(t, conn.isClosed)
	waitCond(t, func() bool { return !c.Status().Connected })
	if dials.Load() != 1 {
		t.Fatalf("dials %d", dials.Load())
	}
}

func TestEntitlementFileIsReadAndChecked(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, EntitlementFileName)
	if got := ReadEntitlementToken(p); got != "" {
		t.Fatalf("missing file: %q", got)
	}
	good := "v1.eyJhIjoxfQ.c2ln-_x"
	if err := os.WriteFile(p, []byte(" "+good+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadEntitlementToken(p); got != good {
		t.Fatalf("got %q", got)
	}
	for _, bad := range []string{"v1.a b.c", "v1.a\nv1.b.c", strings.Repeat("a", 1100), "ที่.อะไร.ไม่รู้"} {
		_ = os.WriteFile(p, []byte(bad), 0o600)
		if got := ReadEntitlementToken(p); got != "" {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// A host that runs v1 and v2 has two relay ids and a token names one of them: v2 reads its own file and never the
// v1 one (docs/V6_RELAY_TLS_V2.md section 13, item 6).
func TestTLSPresentsItsOwnEntitlementFile(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); time.Sleep(300 * time.Millisecond) }) // the client goroutine leaves the state dir
	rt, err := StartTLS(ctx, Options{URL: "ws://127.0.0.1:1", StateDir: dir}, func(context.Context, Request) (Response, error) { return Response{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	v1, v2 := "v1.eyJhIjoxfQ.djE", "v1.eyJhIjoyfQ.djI"
	if got := rt.Client.EntitlementFn(); got != "" {
		t.Fatalf("no file yet, got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, EntitlementFileName), []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := rt.Client.EntitlementFn(); got != "" {
		t.Fatalf("the v1 token must not be presented for the v2 id, got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, EntitlementFileNameV2), []byte(v2), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := rt.Client.EntitlementFn(); got != v2 {
		t.Fatalf("got %q want the v2 token", got)
	}
}
