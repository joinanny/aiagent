package relayclient

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// onceRand runs fn on the first Read after it is set, then reads real randomness.
type onceRand struct{ fn func() }

func (r *onceRand) Read(p []byte) (int, error) {
	if f := r.fn; f != nil {
		r.fn = nil
		f()
	}
	return rand.Read(p)
}

// R6 G-07: the revoke lands after AcceptReconnect returned and before the handler installs the session.
// The server's own ephemeral-key read (Options.Rand) takes h.mu, so the handshake parks at its second
// lock after AcceptReconnect has finished; Server.RevokeDevice (not h.RevokeDevice, which needs h.mu)
// then finds no handler session. Only the IsAllowed recheck in handshake stops msg2 and the install.
// The 100 ms wait only lets the parked goroutine finish AcceptReconnect; if it were short the revoke
// would just come earlier and the test would be weaker, never wrong.
func TestHandshakeRechecksTheAllowlistBeforeInstallingTheSession(t *testing.T) {
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := relaycrypto.OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hook := &onceRand{}
	h := &NoiseHandler{Server: relaycrypto.NewServer(id, relaycrypto.Options{Store: st, Rand: hook}), Token: "unused"}
	a := pairedDevice(t, h, id, "aaaaaaaaaaaa", "tok-a")
	_, m1, err := a.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	held := make(chan struct{})
	hook.fn = func() { h.mu.Lock(); close(held) }
	type res struct {
		m2  []byte
		err error
	}
	out := make(chan res, 1)
	go func() {
		m2, err := h.ServeGen(5, 7, m1)
		out <- res{m2, err}
	}()
	<-held
	time.Sleep(100 * time.Millisecond) // AcceptReconnect finishes; the goroutine waits on h.mu
	if _, err := h.Server.RevokeDevice(a.Hash()); err != nil {
		t.Fatal(err)
	}
	h.mu.Unlock()
	r := <-out
	if r.err == nil {
		t.Fatal("the handshake of a device revoked meanwhile answered msg2")
	}
	if n := h.connCount(); n != 0 {
		t.Fatalf("handler holds %d conn(s) of a revoked device", n)
	}
}

// R6: RevokeDevice must forget the ended sessions, not only close them (a leak of closed sessions per
// revoke otherwise).
func TestRevokeDeviceDropsTheEndedSessionsFromTheHandler(t *testing.T) {
	h, id, _ := newStoreRig(t)
	a := pairedDevice(t, h, id, "aaaaaaaaaaaa", "tok-a")
	b := pairedDevice(t, h, id, "bbbbbbbbbbbb", "tok-b")
	if _, err := handshakeOn(t, h, a, 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := handshakeOn(t, h, a, 2, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := handshakeOn(t, h, b, 3, 30); err != nil {
		t.Fatal(err)
	}
	if n := h.connCount(); n != 3 {
		t.Fatalf("setup: %d conns", n)
	}
	if _, err := h.RevokeDevice(a.Hash()); err != nil {
		t.Fatal(err)
	}
	if n := h.connCount(); n != 1 {
		t.Fatalf("after the revoke the handler holds %d conns, want only b's", n)
	}
}
