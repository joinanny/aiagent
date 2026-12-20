package relaycrypto

import (
	"crypto/rand"
	"errors"
	"testing"
)

// failingWrites makes the store's disk fail for the first n writes.
func failingWrites(s *DeviceStore, n int) *int {
	calls := 0
	real := s.writeFile
	s.writeFile = func(data []byte) error {
		calls++
		if calls <= n {
			return errors.New("injected: disk full")
		}
		return real(data)
	}
	return &calls
}

// R6 G-01: a revoke whose write failed is written by the retry, so a restart does not re-admit the device.
func TestRevokeRetryAfterFailedWriteIsPersistedAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	id, _ := GenerateServerIdentity(nil)
	srv, st := newStoreServer(t, dir, id)
	d := deviceFor(t, id)
	if _, err := srv.AllowBoundDevice(d.static.Public, DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "P", TokenHash: tokenHashOf("t")}); err != nil {
		t.Fatal(err)
	}
	failingWrites(st, 1)
	if _, err := srv.RevokeDevice(d.Hash()); err == nil {
		t.Fatal("expected the write error")
	}
	// fail closed in this process, and the relay removal is still pending
	if err := ik(t, srv, d); err == nil {
		t.Fatal("device admitted after a failed revoke write")
	}
	if got := st.PendingRelayRemovals(); len(got) != 1 || got[0] != d.Hash() {
		t.Fatalf("pending removals = %v", got)
	}
	if _, err := srv.RevokeDevice(d.Hash()); err != nil { // the disk is back; the documented retry
		t.Fatalf("retry: %v", err)
	}
	st2, err := OpenDeviceStore(dir) // restart
	if err != nil {
		t.Fatal(err)
	}
	r, ok := st2.Get(d.Hash())
	if !ok || r.RevokedAt.IsZero() || !r.RelayPending {
		t.Fatalf("after restart the device is %+v (known=%v): a revoked device would be re-admitted", r, ok)
	}
}

// R6 G-05: same for the relay-removed mark: a failed write is retried, not forgotten.
func TestMarkRelayRemovedRetryAfterFailedWriteIsPersisted(t *testing.T) {
	dir := t.TempDir()
	id, _ := GenerateServerIdentity(nil)
	srv, st := newStoreServer(t, dir, id)
	d := deviceFor(t, id)
	_, _ = srv.AllowBoundDevice(d.static.Public, DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "P", TokenHash: tokenHashOf("t")})
	if _, err := srv.RevokeDevice(d.Hash()); err != nil {
		t.Fatal(err)
	}
	failingWrites(st, 1)
	if err := st.MarkRelayRemoved(d.Hash()); err == nil {
		t.Fatal("expected the write error")
	}
	if err := st.MarkRelayRemoved(d.Hash()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	st2, _ := OpenDeviceStore(dir)
	if r, _ := st2.Get(d.Hash()); r.RelayPending {
		t.Fatal("the retry never wrote: the file still says the relay has to be told")
	}
}

type hookRand struct{ fn func() }

func (h *hookRand) Read(p []byte) (int, error) {
	if h.fn != nil {
		f := h.fn
		h.fn = nil
		f()
	}
	return rand.Read(p)
}

// R6 G-07: deterministic revoke between the first allowlist check and the last one in AcceptReconnect
// (the server's own ephemeral-key read is the seam). Without the final recheck the session of a revoked
// device is tracked after the revoke has already scanned for live sessions.
func TestAcceptReconnectRechecksTheAllowlistAfterTheHandshake(t *testing.T) {
	st, err := OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := GenerateServerIdentity(nil)
	hr := &hookRand{}
	srv := NewServer(id, Options{Store: st, Rand: hr})
	d := deviceFor(t, id)
	if _, err := srv.AllowBoundDevice(d.static.Public, DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "P", TokenHash: tokenHashOf("t")}); err != nil {
		t.Fatal(err)
	}
	_, m1, err := d.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	hr.fn = func() { _, _ = srv.RevokeDevice(d.Hash()) }
	_, sess, err := srv.AcceptReconnect(m1)
	if hr.fn != nil {
		t.Fatal("seam not reached: Rand is not read inside AcceptReconnect")
	}
	if err == nil {
		t.Fatalf("AcceptReconnect returned a session (%v) of a device revoked during the handshake", sess != nil)
	}
	if !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("err = %v, want ErrNotAllowed", err)
	}
}
