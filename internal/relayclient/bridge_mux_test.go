package relayclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/relaymux"
)

// pipeT is one end of an in-memory message pipe (one message = one WebSocket payload).
type pipeT struct {
	in, out chan []byte
	done    chan struct{}
	peer    chan struct{}
	once    sync.Once
}

func newPipe() (*pipeT, *pipeT) {
	x, y := make(chan []byte, 512), make(chan []byte, 512)
	a := &pipeT{in: y, out: x, done: make(chan struct{})}
	b := &pipeT{in: x, out: y, done: make(chan struct{})}
	a.peer, b.peer = b.done, a.done
	return a, b
}

func (p *pipeT) Send(m []byte) error {
	select {
	case p.out <- append([]byte(nil), m...):
		return nil
	case <-p.done:
	case <-p.peer:
	}
	return io.ErrClosedPipe
}

func (p *pipeT) Recv() ([]byte, error) {
	select {
	case m := <-p.in:
		return m, nil
	case <-p.done:
	case <-p.peer:
		select {
		case m := <-p.in:
			return m, nil
		default:
		}
	}
	return nil, io.EOF
}

func (p *pipeT) Close() error { p.once.Do(func() { close(p.done) }); return nil }

// muxRig: a real Noise IK session between a device and the server, a bridge handler on the server Conn and
// a client Conn for the device.
type muxRig struct {
	client *relaymux.Conn
	server *relaymux.Conn
	srv    *relaycrypto.Server
	hash   string
}

func newMuxRig(t *testing.T, b *Bridge, st *relaycrypto.DeviceStore, tok string) *muxRig {
	t.Helper()
	return newMuxRigLimits(t, b, st, tok, relaymux.Limits{})
}

// newMuxRigLimits is newMuxRig with both ends running the same (lowered) limits.
func newMuxRigLimits(t *testing.T, b *Bridge, st *relaycrypto.DeviceStore, tok string, lim relaymux.Limits) *muxRig {
	t.Helper()
	id := mustID(t)
	srv := relaycrypto.NewServer(id, relaycrypto.Options{Store: st})
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	hash, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: "cccccccccccc", Name: "rig", TokenHash: sha(tok)})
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
	c, err := relaymux.NewConn(relaymux.RoleClient, ta, dsess, relaymux.Options{Limits: lim})
	if err != nil {
		t.Fatal(err)
	}
	s, err := relaymux.NewConn(relaymux.RoleServer, tb, ssess, relaymux.Options{Limits: lim, Handler: b.Handler(ssess.DeviceHash())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Close()
		s.Close()
		<-c.Done()
		<-s.Done()
	})
	return &muxRig{client: c, server: s, srv: srv, hash: hash}
}

type muxResp struct {
	Status  int
	Headers map[string]string
	Body    []byte
}

// call sends one request over the mux and reads the whole answer.
func (r *muxRig) call(t *testing.T, reqJSON []byte, body []byte) (muxResp, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := r.client.Open(ctx, reqJSON, len(body) == 0)
	if err != nil {
		return muxResp{}, err
	}
	if len(body) > 0 {
		if _, err := st.Write(body); err != nil {
			return muxResp{}, err
		}
		if err := st.CloseWrite(); err != nil {
			return muxResp{}, err
		}
	}
	h, err := st.Header(ctx)
	if err != nil {
		return muxResp{}, err
	}
	var hdr struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
	}
	if err := json.Unmarshal(h, &hdr); err != nil {
		return muxResp{}, err
	}
	b, err := io.ReadAll(st)
	return muxResp{hdr.Status, hdr.Headers, b}, err
}

// Behaviour 4: the response goes back over the stream as HEADERS (status, filtered headers) then DATA,
// across flow-control windows, and an answer from the app is carried unchanged.
func TestBridgeOverMuxCarriesStatusHeadersAndLargeBody(t *testing.T) {
	b, app, st, _, _ := bridgeEnv(t)
	big := bytes.Repeat([]byte(`{"line":"snapshot"}`+"\n"), 30000) // ~600 KB: well past stream and connection windows
	app.resp = func(Request) Response {
		return Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"a=b"}}, Body: io.NopCloser(bytes.NewReader(big))}
	}
	rig := newMuxRig(t, b, st, tokA)
	got, err := rig.call(t, req("GET", "/snapshot", tokA), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != 200 || got.Headers["content-type"] != "application/json" || len(got.Headers) != 1 {
		t.Fatalf("status %d headers %v", got.Status, got.Headers)
	}
	if !bytes.Equal(got.Body, big) {
		t.Fatalf("body %d bytes, want %d", len(got.Body), len(big))
	}
	// an empty body ends with the HEADERS frame itself
	app.resp = func(Request) Response {
		return Response{Status: 204, Header: http.Header{}, Body: http.NoBody}
	}
	got, err = rig.call(t, req("GET", "/me", tokA), nil)
	if err != nil || got.Status != 204 || len(got.Body) != 0 {
		t.Fatalf("empty body: %+v %v", got, err)
	}
}

// Behaviour 5: a request body on a GET is refused over the mux too, and the stream's refusal is an answer.
func TestBridgeOverMuxRefusesBodyAndBadRoute(t *testing.T) {
	b, app, st, _, _ := bridgeEnv(t)
	rig := newMuxRig(t, b, st, tokA)
	got, err := rig.call(t, req("GET", "/me", tokA), []byte("hello"))
	if err != nil || got.Status != 400 || code(string(got.Body)) != CodeBadRequest {
		t.Fatalf("body on GET: %+v %v", got, err)
	}
	got, err = rig.call(t, req("POST", "/me", tokA), nil)
	if err != nil || got.Status != 404 || code(string(got.Body)) != CodeRoute {
		t.Fatalf("route: %+v %v", got, err)
	}
	if app.count() != 0 {
		t.Fatalf("handler reached %d times", app.count())
	}
	// the session survives refusals
	if got, err = rig.call(t, req("GET", "/me", tokA), nil); err != nil || got.Status != 200 {
		t.Fatalf("after refusals: %+v %v", got, err)
	}
}

// Behaviour 6: 32 parallel requests over one session (at most 8 open at once, the mux's limit), under -race,
// and nothing is left running afterwards.
func TestBridgeParallelRequestsOneSessionNoLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	func() {
		b, app, st, _, _ := bridgeEnv(t)
		body := bytes.Repeat([]byte("x"), 100_000)
		app.resp = func(r Request) Response {
			return Response{Status: 200, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(bytes.NewReader(body))}
		}
		rig := newMuxRig(t, b, st, tokA)
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		errs := make(chan error, 32)
		for i := 0; i < 32; i++ {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				got, err := rig.call(t, req("GET", "/snapshot", tokA), nil)
				if err == nil && (got.Status != 200 || !bytes.Equal(got.Body, body)) {
					err = errors.New("wrong answer")
				}
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		if app.count() != 32 {
			t.Fatalf("handler calls %d", app.count())
		}
		rig.client.Close()
		rig.server.Close()
		<-rig.client.Done()
		<-rig.server.Done()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before+2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+2 {
		buf := make([]byte, 1<<16)
		t.Fatalf("goroutines %d -> %d\n%s", before, n, strings.TrimSpace(string(buf[:runtime.Stack(buf, true)])))
	}
}
