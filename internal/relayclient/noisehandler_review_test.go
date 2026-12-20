package relayclient

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flynn/noise"
	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// Pause only the first responder's ephemeral-key generation. Other handshakes
// may proceed, making lifecycle races deterministic rather than timing based.
type reviewGateRand struct {
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (g *reviewGateRand) Read(p []byte) (int, error) {
	if g.calls.Add(1) == 1 {
		close(g.entered)
		<-g.release
	}
	return rand.Read(p)
}
func reviewGatedRig(t *testing.T) (*handlerRig, *reviewGateRand) {
	t.Helper()
	r := newHandlerRig(t)
	g := &reviewGateRand{entered: make(chan struct{}), release: make(chan struct{})}
	r.srv = relaycrypto.NewServer(r.id, relaycrypto.Options{Rand: g})
	// newHandlerRig deliberately hides the private key; provision a new device.
	k, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.srv.AllowDevice(k.Public); err != nil {
		t.Fatal(err)
	}
	r.dev, err = relaycrypto.NewDevice(k, r.id.ServerID(), r.id.StaticPublic(), r.id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.h.Server = r.srv
	return r, g
}

func TestCloseDuringHandshakeNeverKeepsSession(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		name := "closed"
		if reuse {
			name = "reused"
		}
		t.Run(name, func(t *testing.T) {
			r, g := reviewGatedRig(t)
			_, m1, err := r.dev.StartReconnect()
			if err != nil {
				t.Fatal(err)
			}
			type result struct {
				out []byte
				err error
			}
			done := make(chan result, 1)
			var once sync.Once
			release := func() { once.Do(func() { close(g.release) }) }
			defer release()
			go func() { out, err := r.h.Serve(7, m1); done <- result{out, err} }()
			select {
			case <-g.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("handshake did not reach barrier")
			}
			r.h.Closed(7)
			var replacement *relaycrypto.Session
			if reuse {
				r.open(t, 7)
				replacement = r.h.conns[connRef{7, 0}]
			}
			release()
			var got result
			select {
			case got = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("handshake did not finish")
			}
			defer r.srv.Revoke(r.dev.Hash())
			if got.err == nil || len(got.out) != 0 {
				t.Errorf("closed handshake returned %d-byte reply, err=%v", len(got.out), got.err)
			}
			if r.h.conns[connRef{7, 0}] != replacement {
				t.Error("late handshake resurrected/overwrote connection state")
			}
			if replacement != nil {
				if _, err := replacement.Seal([]byte("probe")); err != nil {
					t.Errorf("replacement session damaged: %v", err)
				}
			}
		})
	}
}

func TestDuplicateTokenHeadersFailClosed(t *testing.T) {
	h := &NoiseHandler{Token: testToken}
	// Exact duplicate JSON keys are lost by unmarshalling into a map.
	raw := []byte(`{"method":"GET","path":"/snapshot","headers":{"X-Aiagent-Token":"wrong","X-Aiagent-Token":"` + testToken + `"}}`)
	if got := h.respond(raw).Status; got != 400 && got != 401 {
		t.Errorf("duplicate JSON header accepted: status=%d", got)
	}
	// Differently cased keys coexist, so map iteration chooses the credential.
	b, err := json.Marshal(FrameRequest{"GET", "/snapshot", map[string]string{"X-Aiagent-Token": testToken, "x-aiagent-token": "wrong"}})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[int]int{}
	for i := 0; i < 256; i++ {
		counts[h.respond(b).Status]++
	}
	if counts[200] != 0 {
		t.Errorf("ambiguous case-folded headers accepted; status counts=%v", counts)
	}
}

func TestReplayMemorySurvivesJunkFlood(t *testing.T) {
	r, g := reviewGatedRig(t)
	close(g.release)
	dev, m1 := r.open(t, 1)
	defer r.h.Closed(1)
	before := g.calls.Load()
	if out, err := r.h.Serve(2, m1); err == nil || out != nil {
		t.Fatal("cached replay answered")
	}
	if g.calls.Load() != before || r.h.conns[connRef{2, 0}] != nil {
		t.Fatal("cached replay generated an ephemeral key or session")
	}
	// Four-byte invalid first messages must not occupy the replay memory.
	for i := 0; i < maxSeenM1; i++ {
		b := make([]byte, 4)
		binary.BigEndian.PutUint32(b, uint32(i))
		if out, err := r.h.Serve(uint32(i+10), b); err == nil || out != nil {
			t.Fatal("invalid M1 answered")
		}
	}
	if len(r.h.seen) != 1 {
		t.Fatalf("junk first messages must not occupy the replay memory, size=%d", len(r.h.seen))
	}
	if out, err := r.h.Serve(2, m1); err == nil || out != nil {
		t.Fatalf("replayed M1 answered after junk flood: reply length=%d", len(out))
	}
	if g.calls.Load() != before {
		t.Fatal("replayed M1 generated an ephemeral key after junk flood")
	}
	_ = dev
}

func TestLifecycleReflectionFailureCloseAndReuse(t *testing.T) {
	r := newHandlerRig(t)
	if out, err := r.h.Serve(99, []byte(`{"method":"GET","path":"/snapshot"}`)); err == nil || out != nil {
		t.Fatal("plaintext request answered before handshake")
	}
	s, _ := r.open(t, 1)
	b, _ := json.Marshal(snapshotReq(testToken))
	frame, err := s.Seal(b)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := r.h.Serve(1, frame)
	if err != nil {
		t.Fatal(err)
	}
	server := r.h.conns[connRef{1, 0}]
	if out, err := r.h.Serve(1, reply); err == nil || out != nil {
		t.Fatal("server reply reflected successfully")
	}
	good, err := s.Seal(b)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := r.h.Serve(1, good); err == nil || out != nil {
		t.Fatal("good frame answered after failure")
	}
	if _, err := server.Seal(b); !errors.Is(err, relaycrypto.ErrSessionClosed) {
		t.Fatalf("seal after close: %v", err)
	}
	fresh, _ := r.open(t, 1)
	if resp, err := r.call(t, 1, fresh, snapshotReq(testToken)); err != nil || resp.Status != 200 {
		t.Fatalf("fresh handshake on reused ID: status=%d err=%v", resp.Status, err)
	}
	r.h.Closed(1)
}

func TestLifecycleAllowDeviceCopiesAndRevoke(t *testing.T) {
	r := newHandlerRig(t)
	for _, n := range []int{0, 1, 31, 33, 64} {
		if _, err := r.srv.AllowDevice(make([]byte, n)); err == nil {
			t.Errorf("accepted key length %d", n)
		}
	}
	k, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pub := append([]byte(nil), k.Public...)
	dh, err := r.srv.AllowDevice(pub)
	if err != nil {
		t.Fatal(err)
	}
	for i := range pub {
		pub[i] ^= 0xff
	}
	r.dev, err = relaycrypto.NewDevice(k, r.id.ServerID(), r.id.StaticPublic(), r.id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.open(t, 1)
	server := r.h.conns[connRef{1, 0}]
	if !r.srv.Revoke(dh) {
		t.Fatal("device missing")
	}
	if _, err := server.Seal(nil); !errors.Is(err, relaycrypto.ErrSessionClosed) {
		t.Fatalf("live session after revoke: %v", err)
	}
	_, m1, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := r.h.Serve(2, m1); !errors.Is(err, relaycrypto.ErrNotAllowed) || out != nil {
		t.Fatalf("reconnect after revoke: %v", err)
	}
	r.h.Closed(1)
}

func TestLifecycleConcurrentDuplicateFrame(t *testing.T) {
	r := newHandlerRig(t)
	s, _ := r.open(t, 1)
	b, _ := json.Marshal(snapshotReq(testToken))
	f, err := s.Seal(b)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan bool, 2)
	for i := 0; i < 2; i++ {
		go func() { <-start; out, err := r.h.Serve(1, f); results <- err == nil && len(out) > 0 }()
	}
	close(start)
	successes := 0
	for i := 0; i < 2; i++ {
		if <-results {
			successes++
		}
	}
	if successes > 1 {
		t.Fatal("same nonce accepted twice")
	}
	if r.h.conns[connRef{1, 0}] != nil {
		t.Fatal("duplicate did not close connection")
	}
}

// An old worker returning an error must not drop the replacement generation.
type reviewBlockedHandler struct{ entered, release chan struct{} }

func (h *reviewBlockedHandler) Serve(uint32, []byte) ([]byte, error) {
	close(h.entered)
	<-h.release
	return nil, errors.New("old connection failed")
}
func TestOldWorkerCannotDropReusedID(t *testing.T) {
	h := &reviewBlockedHandler{make(chan struct{}), make(chan struct{})}
	c := &Client{Handler: h}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{c: c, conn: newFakeConn(), ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	s.open(7, 0)
	s.dispatch(7, []byte("old"))
	select {
	case <-h.entered:
	case <-time.After(5 * time.Second):
		close(h.release)
		t.Fatal("worker did not start")
	}
	s.open(7, 0)
	s.mu.Lock()
	replacement := s.conns[7]
	s.mu.Unlock()
	// Stop the replacement worker so Wait joins both generations.
	replacement.cancel()
	close(h.release)
	s.wg.Wait()
	s.mu.Lock()
	current := s.conns[7]
	s.mu.Unlock()
	if current != replacement {
		t.Fatal("old worker's error dropped the replacement connId")
	}
	s.drop(7, false)
}

func TestLifecycleWrongPrologueRejected(t *testing.T) {
	r := newHandlerRig(t)
	k, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.srv.AllowDevice(k.Public); err != nil {
		t.Fatal(err)
	}
	for _, prologue := range [][]byte{nil, relaycrypto.Prologue("wrong-server-id"), []byte("aiagent-relay-v2\x00" + r.id.ServerID())} {
		hs, err := noise.NewHandshakeState(noise.Config{
			CipherSuite: noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
			Pattern:     noise.HandshakeIK, Initiator: true, StaticKeypair: k, PeerStatic: r.id.StaticPublic(), Prologue: prologue,
		})
		if err != nil {
			t.Fatal(err)
		}
		m1, _, _, err := hs.WriteMessage(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := r.h.Serve(1, m1); err == nil || out != nil {
			t.Fatal("wrong prologue answered")
		}
	}
}

func TestLifecycleTokenRoutingOrder(t *testing.T) {
	h := &NoiseHandler{Token: testToken}
	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", "/missing", 404}, {"POST", "/snapshot", 405}, {"GET", "/snapshot", 401}} {
		b, _ := json.Marshal(FrameRequest{tc.method, tc.path, nil})
		if got := h.respond(b).Status; got != tc.want {
			t.Errorf("%s %s without token: %d, want %d", tc.method, tc.path, got, tc.want)
		}
	}
}
