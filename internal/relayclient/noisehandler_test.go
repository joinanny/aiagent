package relayclient

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// handlerRig drives NoiseHandler directly (no relay, no sockets): the same
// payloads the Worker would carry.
type handlerRig struct {
	h   *NoiseHandler
	dev *relaycrypto.Device
	srv *relaycrypto.Server
	id  *relaycrypto.ServerIdentity
}

const testToken = "t1-test-token-4f9c1b"

func newHandlerRig(t *testing.T) *handlerRig {
	t.Helper()
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := relaycrypto.NewServer(id, relaycrypto.Options{})
	key, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.AllowDevice(key.Public); err != nil {
		t.Fatal(err)
	}
	dev, err := relaycrypto.NewDevice(key, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return &handlerRig{h: &NoiseHandler{Server: srv, Token: testToken}, dev: dev, srv: srv, id: id}
}

func (r *handlerRig) open(t *testing.T, conn uint32) (*relaycrypto.Session, []byte) {
	t.Helper()
	rc, m1, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	m2, err := r.h.Serve(conn, m1)
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	s, err := rc.Finish(m2)
	if err != nil {
		t.Fatal(err)
	}
	return s, m1
}

func (r *handlerRig) call(t *testing.T, conn uint32, s *relaycrypto.Session, req FrameRequest) (FrameResponse, error) {
	t.Helper()
	b, _ := json.Marshal(req)
	f, _ := s.Seal(b)
	out, err := r.h.Serve(conn, f)
	if err != nil {
		return FrameResponse{}, err
	}
	pt, err := s.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	var resp FrameResponse
	if err := json.Unmarshal(pt, &resp); err != nil {
		t.Fatal(err)
	}
	return resp, nil
}

func TestNoiseHandlerRequests(t *testing.T) {
	good := map[string]string{"X-Aiagent-Token": testToken}
	cases := []struct {
		name   string
		req    FrameRequest
		status int
		body   string
	}{
		{"right token", FrameRequest{"GET", "/snapshot", good}, 200, TestSnapshotBody},
		{"header name is case-insensitive", FrameRequest{"GET", "/snapshot", map[string]string{"x-aiagent-token": testToken}}, 200, TestSnapshotBody},
		{"wrong token", FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": "nope"}}, 401, ""},
		{"no token", FrameRequest{"GET", "/snapshot", nil}, 401, ""},
		{"empty token", FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": ""}}, 401, ""},
		{"prefix of token", FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": testToken[:5]}}, 401, ""},
		{"POST is 405", FrameRequest{"POST", "/snapshot", good}, 405, ""},
		{"other path is 404", FrameRequest{"GET", "/sessions", good}, 404, ""},
		{"other path wrong method is 404", FrameRequest{"DELETE", "/etc/passwd", good}, 404, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newHandlerRig(t)
			s, _ := r.open(t, 1)
			resp, err := r.call(t, 1, s, c.req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Status != c.status || string(resp.Body) != c.body {
				t.Fatalf("got %d %q, want %d %q", resp.Status, resp.Body, c.status, c.body)
			}
		})
	}
}

func TestNoiseHandlerEmptyConfiguredTokenNeverMatches(t *testing.T) {
	r := newHandlerRig(t)
	r.h.Token = ""
	s, _ := r.open(t, 1)
	resp, _ := r.call(t, 1, s, FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": ""}})
	if resp.Status != 401 {
		t.Fatalf("status %d, want 401 when no token is configured", resp.Status)
	}
}

func TestNoiseHandlerReplayedM1IsRefused(t *testing.T) {
	r := newHandlerRig(t)
	_, m1 := r.open(t, 1)
	if out, err := r.h.Serve(2, m1); err == nil || out != nil {
		t.Fatalf("replayed message 1 on a new connection must fail with no reply, got %v %v", out, err)
	}
}

func TestNoiseHandlerClosedForgetsTheSession(t *testing.T) {
	r := newHandlerRig(t)
	s, _ := r.open(t, 1)
	r.h.Closed(1)
	b, _ := json.Marshal(FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": testToken}})
	f, _ := s.Seal(b)
	if out, err := r.h.Serve(1, f); err == nil || out != nil {
		t.Fatal("a frame on a closed connection must not be answered")
	}
}

func TestNoiseHandlerTamperedFrameClosesSession(t *testing.T) {
	r := newHandlerRig(t)
	s, _ := r.open(t, 1)
	b, _ := json.Marshal(FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": testToken}})
	f, _ := s.Seal(b)
	f[len(f)/2] ^= 0x01
	if out, err := r.h.Serve(1, f); err == nil || out != nil {
		t.Fatal("tampered frame must fail")
	}
	// the session is gone: even an honest next frame is not answered
	f2, _ := s.Seal(b)
	if out, err := r.h.Serve(1, f2); err == nil || out != nil {
		t.Fatal("session must stay closed after a failed frame")
	}
}

func TestNoiseHandlerOversizeFrameCloses(t *testing.T) {
	r := newHandlerRig(t)
	r.open(t, 1)
	over := make([]byte, MaxFrame)
	_, _ = rand.Read(over) // not zeros: it must be refused for its size, not for failing authentication
	if out, err := r.h.Serve(1, over); !errors.Is(err, relaycrypto.ErrFrameTooLarge) || out != nil {
		t.Fatalf("a 64 KiB frame is over the Noise limit: got %v", err)
	}
	if r.h.conns[connRef{1, 0}] != nil {
		t.Fatal("the session must be gone after an oversize frame")
	}
}

func TestNoiseHandlerRequestJSONIsCapped(t *testing.T) {
	r := newHandlerRig(t)
	s, _ := r.open(t, 1)
	big := FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": testToken, "X-Pad": strings.Repeat("a", maxRequestJSON)}}
	resp, err := r.call(t, 1, s, big)
	if err != nil || resp.Status != 400 {
		t.Fatalf("an over-cap request with the right token: %d %v, want 400", resp.Status, err)
	}
}

func TestNoiseHandlerUnknownDeviceGetsNothing(t *testing.T) {
	r := newHandlerRig(t)
	key, _ := relaycrypto.GenerateDeviceKey(nil)
	// same server pins, different device key that was never provisioned
	other, err := relaycrypto.NewDevice(key, r.id.ServerID(), r.id.StaticPublic(), r.id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, m1, _ := other.StartReconnect()
	if out, err := r.h.Serve(1, m1); err == nil || out != nil {
		t.Fatal("device not on the allowlist must get no reply")
	}
}
