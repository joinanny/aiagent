package relayclient

import (
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flynn/noise"

	"github.com/joinanny/aiagent/internal/relaycrypto"
	"github.com/joinanny/aiagent/internal/relaymux"
)

// wireRig drives a NoiseHandler with a Bridge exactly as the relay client would (ServeGen for every payload
// from the device, the sender given at OpenGen for everything the server sends), with a device side that
// speaks real Noise and the mux.
type wireRig struct {
	h      *NoiseHandler
	app    *fakeApp
	srv    *relaycrypto.Server
	hash   string
	client *relaymux.Conn
	mu     sync.Mutex
	closed [][2]uint32
	id, gn uint32
	tr     *devTransport
	sid    *relaycrypto.ServerIdentity
	dk     noise.DHKey
}

// devTransport is the device's end: Send goes to the handler, Recv comes from what the handler sent.
type devTransport struct {
	rig  *wireRig
	in   chan []byte
	done chan struct{}
	once sync.Once
}

func (d *devTransport) Send(m []byte) error {
	select {
	case <-d.done:
		return io.ErrClosedPipe
	default:
	}
	_, err := d.rig.h.ServeGen(d.rig.id, d.rig.gn, m)
	return err
}

func (d *devTransport) Recv() ([]byte, error) {
	select {
	case m := <-d.in:
		return m, nil
	case <-d.done:
		return nil, io.EOF
	}
}

func (d *devTransport) Close() error { d.once.Do(func() { close(d.done) }); return nil }

func newWireRig(t *testing.T) *wireRig {
	t.Helper()
	b, app, st, _, _ := bridgeEnv(t)
	id := mustID(t)
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	hash, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: "dddddddddddd", Name: "wire", TokenHash: sha(tokA)})
	if err != nil {
		t.Fatal(err)
	}
	r := &wireRig{app: app, srv: srv, hash: hash, id: 5, gn: 8}
	r.h = &NoiseHandler{Server: srv, Bridge: b}
	r.h.CloseConn = func(id, gen uint32) {
		r.mu.Lock()
		r.closed = append(r.closed, [2]uint32{id, gen})
		r.mu.Unlock()
		r.tr.Close()
	} // the relay closes the device socket
	r.sid, r.dk = id, k
	r.connect(t)
	return r
}

// connect opens a Noise session and a mux client for the rig's device on its handler (a new generation each
// time: a reconnect on a new relay socket). The earlier client of the rig, if any, is left to the caller.
func (r *wireRig) connect(t *testing.T) {
	t.Helper()
	r.gn++
	tr := &devTransport{rig: r, in: make(chan []byte, 256), done: make(chan struct{})}
	r.tr = tr
	gn := r.gn
	r.h.OpenGen(r.id, gn, func(p []byte) error {
		select {
		case tr.in <- append([]byte(nil), p...):
			return nil
		case <-tr.done:
			return io.ErrClosedPipe
		}
	})
	dev, err := relaycrypto.NewDevice(r.dk, r.sid.ServerID(), r.sid.StaticPublic(), r.sid.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	dr, m1, _ := dev.StartReconnect()
	m2, err := r.h.ServeGen(r.id, gn, m1)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := dr.Finish(m2)
	if err != nil {
		t.Fatal(err)
	}
	client, err := relaymux.NewConn(relaymux.RoleClient, tr, ds, relaymux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r.client = client
	t.Cleanup(func() { client.Close(); r.h.ClosedGen(r.id, gn); <-client.Done() })
}

func (r *wireRig) get(t *testing.T, path, tok string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := r.client.Open(ctx, req("GET", path, tok), true)
	if err != nil {
		return -1, err.Error()
	}
	h, err := st.Header(ctx)
	if err != nil {
		return -1, err.Error()
	}
	body, _ := io.ReadAll(st)
	return statusOf(h), string(body)
}

func statusOf(h []byte) int {
	var v struct {
		Status int `json:"status"`
	}
	_ = jsonUnmarshal(h, &v)
	return v.Status
}

// Behaviour 7: NoiseHandler with a Bridge serves the mux after the handshake; a request reaches the app
// through the real Noise session, and revoking the device ends the session and closes the relay connection.
func TestNoiseHandlerWithBridgeServesMuxAndRevokeEndsIt(t *testing.T) {
	r := newWireRig(t)
	if s, body := r.get(t, "/me", tokA); s != 200 || body != `{"ok":true}` {
		t.Fatalf("first request: %d %q", s, body)
	}
	if s, body := r.get(t, "/me", tokB); s != 403 || code(body) != CodeDeviceMismatch {
		t.Fatalf("other token: %d %q", s, body)
	}
	if known, err := r.h.RevokeDevice(r.hash); !known || err != nil {
		t.Fatalf("revoke: %v %v", known, err)
	}
	if s, body := r.get(t, "/me", tokA); s == 200 {
		t.Fatalf("revoked device still served: %d %q", s, body)
	}
	select {
	case <-r.client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("device mux session did not end after revoke")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.closed) == 0 || r.closed[0] != [2]uint32{5, 9} {
		t.Fatalf("CloseConn calls: %v", r.closed)
	}
}

// A revoke that lands while the app is still answering: the answer is never delivered, because the session
// it would be sealed with is already closed (binding TOCTOU: the check ran before the revoke, the send after).
func TestRevokeWhileRequestInFlightDeliversNothing(t *testing.T) {
	r := newWireRig(t)
	entered, release := make(chan struct{}), make(chan struct{})
	r.app.resp = func(Request) Response {
		close(entered)
		<-release
		return Response{Status: 200, Header: nil, Body: io.NopCloser(strings.NewReader(`{"secret":"snapshot"}`))}
	}
	res := make(chan string, 1)
	go func() { s, b := r.get(t, "/snapshot", tokA); res <- strconv.Itoa(s) + b }()
	<-entered
	if _, err := r.h.RevokeDevice(r.hash); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case got := <-res:
		if strings.Contains(got, "secret") || strings.HasPrefix(got, "200") {
			t.Fatalf("revoked device received %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("request never ended")
	}
}
