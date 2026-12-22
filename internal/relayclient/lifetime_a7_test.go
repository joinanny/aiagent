package relayclient

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaycrypto"
	"github.com/joinanny/aiagent/internal/relaymux"
)

// devConn is one relayed connection of a test device to a NoiseHandler, driven as the relay client would.
type devConn struct {
	h      *NoiseHandler
	id, gn uint32
	in     chan []byte
	done   chan struct{}
	once   sync.Once
}

func (d *devConn) Send(m []byte) error {
	select {
	case <-d.done:
		return io.ErrClosedPipe
	default:
	}
	_, err := d.h.ServeGen(d.id, d.gn, m)
	return err
}

// Recv delivers what the server sent before the relay closed the socket, as a WebSocket does (frames in
// order, then the close): the server's closing ERROR must not lose a race with the close.
func (d *devConn) Recv() ([]byte, error) {
	select {
	case m := <-d.in:
		return m, nil
	case <-d.done:
		select {
		case m := <-d.in:
			return m, nil
		default:
			return nil, io.EOF
		}
	}
}

func (d *devConn) Close() error { d.once.Do(func() { close(d.done) }); return nil }

// connectDev opens connection (id, gen), runs a fresh IK handshake and returns the device's mux.
func connectDev(t *testing.T, h *NoiseHandler, dev *relaycrypto.Device, id, gen uint32, closed map[[2]uint32]*devConn, mu *sync.Mutex, lim relaymux.Limits) *relaymux.Conn {
	t.Helper()
	d := &devConn{h: h, id: id, gn: gen, in: make(chan []byte, 256), done: make(chan struct{})}
	mu.Lock()
	closed[[2]uint32{id, gen}] = d
	mu.Unlock()
	h.OpenGen(id, gen, func(p []byte) error {
		select {
		case d.in <- append([]byte(nil), p...):
			return nil
		case <-d.done:
			return io.ErrClosedPipe
		}
	})
	dr, m1, err := dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	m2, err := h.ServeGen(id, gen, m1)
	if err != nil {
		t.Fatalf("handshake on (%d,%d): %v", id, gen, err)
	}
	ds, err := dr.Finish(m2)
	if err != nil {
		t.Fatal(err)
	}
	c, err := relaymux.NewConn(relaymux.RoleClient, d, ds, relaymux.Options{Limits: lim})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); h.ClosedGen(id, gen); <-c.Done() })
	return c
}

func getOn(c *relaymux.Conn, tok string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := c.Open(ctx, req("GET", "/me", tok), true)
	if err != nil {
		return 0, err
	}
	h, err := st.Header(ctx)
	if err != nil {
		return 0, err
	}
	if _, err := io.ReadAll(st); err != nil {
		return 0, err
	}
	return statusOf(h), nil
}

// A7: a session that reaches its lifetime (here a lowered frame limit) ends with E_LIMIT on both sides and the
// relay connection is closed; the device then reconnects with a fresh IK handshake and is served again. The
// counters belong to the session: the new one starts from zero, and nothing the device sends on the old one
// could have reset them.
func TestLifetimeEndThenFreshHandshake(t *testing.T) {
	b, _, st, _, _ := bridgeEnv(t)
	id := mustID(t)
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	if _, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: "ffffffffffff", Name: "life", TokenHash: sha(tokA)}); err != nil {
		t.Fatal(err)
	}
	dev, err := relaycrypto.NewDevice(k, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	lim := relaymux.Limits{MaxSessionFrames: 12}
	h := &NoiseHandler{Server: srv, Bridge: b, MuxLimits: lim}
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

	c1 := connectDev(t, h, dev, 3, 1, conns, &mu, lim)
	served := 0
	var lastErr error
	for i := 0; i < 20 && lastErr == nil; i++ {
		var s int
		if s, lastErr = getOn(c1, tokA); lastErr == nil {
			if s != 200 {
				t.Fatalf("request %d: %d", i, s)
			}
			served++
		}
	}
	if served == 0 || served >= 20 {
		t.Fatalf("served %d requests on a session limited to 12 frames per direction", served)
	}
	select {
	case <-c1.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the device's session did not end")
	}
	if code, ok := relaymux.CodeOf(c1.Err()); !ok || code != relaymux.CodeLimit {
		t.Fatalf("device session ended with %v, want E_LIMIT", c1.Err())
	}
	waitUntil(t, "the relay connection to be closed", 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(relayClosed) > 0 && relayClosed[0] == [2]uint32{3, 1}
	})
	if h.Established(3, 1) {
		t.Fatal("the ended session is still installed")
	}
	if _, err := getOn(c1, tokA); !errors.Is(err, relaymux.ErrConnClosed) {
		t.Fatalf("old session after the end: %v", err)
	}

	// a fresh handshake on a new connection: served again, from a fresh budget
	c2 := connectDev(t, h, dev, 5, 2, conns, &mu, lim)
	if s, err := getOn(c2, tokA); err != nil || s != 200 {
		t.Fatalf("after reconnect: %d %v", s, err)
	}
}
