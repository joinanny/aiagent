package relaycrypto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tokenHashOf(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func testDevicePub(t *testing.T) (pub []byte, hash string) {
	t.Helper()
	k, err := GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return k.Public, DeviceHash(k.Public)
}

func rec(pub []byte, id, tok string) DeviceRecord {
	return DeviceRecord{PublicKey: hex.EncodeToString(pub), DeviceID: id, Name: "Phone " + id, TokenHash: tokenHashOf(tok)}
}

func TestDeviceStoreFileIsPrivateVersionedAndHoldsNoToken(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pub, hash := testDevicePub(t)
	const token = "TOKEN-SECRET-d00dfeed"
	if err := st.Put(hash, rec(pub, "aabbccddeeff", token)); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, DeviceStoreFile)
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), `"version": 1`) && !strings.Contains(string(raw), `"version":1`) {
		t.Fatalf("no version in %s", raw)
	}
	if strings.Contains(string(raw), token) {
		t.Fatal("the device token itself is in the file")
	}
	if !strings.Contains(string(raw), tokenHashOf(token)) {
		t.Fatal("the token hash is not in the file")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != DeviceStoreFile {
			t.Fatalf("leftover file %q after an atomic write", e.Name())
		}
	}
}

func TestDeviceStorePersistsAcrossOpenAndKeepsRevokedEntries(t *testing.T) {
	dir := t.TempDir()
	st, _ := OpenDeviceStore(dir)
	pub1, h1 := testDevicePub(t)
	pub2, h2 := testDevicePub(t)
	_ = st.Put(h1, rec(pub1, "111111111111", "tok1"))
	_ = st.Put(h2, rec(pub2, "222222222222", "tok2"))
	if _, err := st.Revoke(h2); err != nil {
		t.Fatal(err)
	}
	st2, err := OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := st2.ActiveHashes(); len(got) != 1 || got[0] != h1 {
		t.Fatalf("active = %v, want only %s", got, h1)
	}
	r2, ok := st2.Get(h2)
	if !ok || r2.RevokedAt.IsZero() || !r2.RelayPending {
		t.Fatalf("revoked entry lost or not pending for the relay: %+v ok=%v", r2, ok)
	}
	if got := st2.PendingRelayRemovals(); len(got) != 1 || got[0] != h2 {
		t.Fatalf("pending = %v", got)
	}
	if err := st2.MarkRelayRemoved(h2); err != nil {
		t.Fatal(err)
	}
	st3, _ := OpenDeviceStore(dir)
	if len(st3.PendingRelayRemovals()) != 0 {
		t.Fatal("pending removal survived MarkRelayRemoved")
	}
	if r, _ := st3.Get(h2); r.RevokedAt.IsZero() {
		t.Fatal("the revoked entry was forgotten after the relay confirmed")
	}
}

func TestDeviceStoreRefusesDamagedFilesAndNeverRewritesThem(t *testing.T) {
	pub, hash := testDevicePub(t)
	good := func() []byte {
		dir := t.TempDir()
		st, _ := OpenDeviceStore(dir)
		_ = st.Put(hash, rec(pub, "aabbccddeeff", "t"))
		b, _ := os.ReadFile(filepath.Join(dir, DeviceStoreFile))
		return b
	}()
	cases := map[string][]byte{
		"truncated":             good[:len(good)/2],
		"not json":              []byte("hello"),
		"empty":                 {},
		"trailing data":         append(append([]byte{}, good...), []byte(`{"x":1}`)...),
		"unknown version":       []byte(strings.Replace(string(good), `"version": 1`, `"version": 2`, 1)),
		"unknown field":         []byte(strings.Replace(string(good), `"name"`, `"nome"`, 1)),
		"hash not matching key": []byte(strings.Replace(string(good), hash, strings.Repeat("0", 64), 1)),
		"bad token hash":        []byte(strings.Replace(string(good), tokenHashOf("t"), "zz", 1)),
		"huge":                  []byte(strings.Repeat(" ", maxDeviceStoreBytes+1)),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, DeviceStoreFile)
			if err := os.WriteFile(p, content, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenDeviceStore(dir); err == nil {
				t.Fatal("a damaged file was accepted")
			}
			after, _ := os.ReadFile(p)
			if string(after) != string(content) {
				t.Fatal("OpenDeviceStore rewrote a file it could not read")
			}
		})
	}
	t.Run("readable by others", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, DeviceStoreFile)
		_ = os.WriteFile(p, good, 0o644)
		if _, err := OpenDeviceStore(dir); err == nil {
			t.Fatal("a world-readable file was accepted")
		}
	})
	t.Run("a symlink", func(t *testing.T) {
		dir := t.TempDir()
		real := filepath.Join(t.TempDir(), "x.json")
		_ = os.WriteFile(real, good, 0o600)
		if err := os.Symlink(real, filepath.Join(dir, DeviceStoreFile)); err != nil {
			t.Skip(err)
		}
		if _, err := OpenDeviceStore(dir); err == nil {
			t.Fatal("a symlink was followed")
		}
	})
}

func TestDeviceStoreIgnoresLeftoverTempFileAndFailedWriteChangesNothing(t *testing.T) {
	dir := t.TempDir()
	st, _ := OpenDeviceStore(dir)
	pub, hash := testDevicePub(t)
	_ = st.Put(hash, rec(pub, "aabbccddeeff", "t"))
	// a crash between create and rename leaves a partial temp file behind
	if err := os.WriteFile(filepath.Join(dir, ".relay-devices-crash.tmp"), []byte(`{"version":1,"dev`), 0o600); err != nil {
		t.Fatal(err)
	}
	st2, err := OpenDeviceStore(dir)
	if err != nil {
		t.Fatalf("a leftover temp file broke the load: %v", err)
	}
	if len(st2.ActiveHashes()) != 1 {
		t.Fatal("entry lost")
	}
	// a write that cannot happen (read-only directory) must not change what Put reports as stored
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	pub2, h2 := testDevicePub(t)
	if err := st2.Put(h2, rec(pub2, "bbbbbbbbbbbb", "t2")); err == nil {
		t.Fatal("Put succeeded although it could not be written")
	}
	if _, ok := st2.Get(h2); ok {
		t.Fatal("a device whose write failed is in memory")
	}
	if _, err := OpenDeviceStore(dir); err != nil {
		t.Fatalf("the old file is damaged after a failed write: %v", err)
	}
}

func TestDeviceStoreValidatesRecords(t *testing.T) {
	st, _ := OpenDeviceStore(t.TempDir())
	pub, hash := testDevicePub(t)
	other, _ := testDevicePub(t)
	good := rec(pub, "aabbccddeeff", "t")
	bad := map[string]struct {
		hash string
		r    DeviceRecord
	}{
		"hash does not match the key": {hash, rec(other, "aabbccddeeff", "t")},
		"short key":                   {hash, DeviceRecord{PublicKey: "ab", TokenHash: good.TokenHash}},
		"no token hash":               {hash, DeviceRecord{PublicKey: good.PublicKey, DeviceID: "aabbccddeeff"}},
		"token hash not hex":          {hash, DeviceRecord{PublicKey: good.PublicKey, TokenHash: strings.Repeat("g", 64)}},
		"bad hash":                    {"xyz", good},
	}
	for name, c := range bad {
		if err := st.Put(c.hash, c.r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := st.Put(hash, good); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceStoreRePairingReplacesARevokedEntry(t *testing.T) {
	st, _ := OpenDeviceStore(t.TempDir())
	pub, hash := testDevicePub(t)
	_ = st.Put(hash, rec(pub, "aaaaaaaaaaaa", "old"))
	_, _ = st.Revoke(hash)
	if err := st.Put(hash, rec(pub, "bbbbbbbbbbbb", "new")); err != nil {
		t.Fatal(err)
	}
	r, _ := st.Get(hash)
	if !r.RevokedAt.IsZero() || r.RelayPending || r.DeviceID != "bbbbbbbbbbbb" {
		t.Fatalf("not a fresh entry: %+v", r)
	}
	if err := st.CheckBinding(hash, "old"); err == nil {
		t.Fatal("the old token still binds")
	}
	if err := st.CheckBinding(hash, "new"); err != nil {
		t.Fatalf("new token: %v", err)
	}
}

func TestDeviceStoreCheckBinding(t *testing.T) {
	st, _ := OpenDeviceStore(t.TempDir())
	pubA, hA := testDevicePub(t)
	pubB, hB := testDevicePub(t)
	_ = st.Put(hA, rec(pubA, "aaaaaaaaaaaa", "token-a"))
	_ = st.Put(hB, rec(pubB, "bbbbbbbbbbbb", "token-b"))
	if err := st.CheckBinding(hA, "token-a"); err != nil {
		t.Fatalf("own token: %v", err)
	}
	for name, c := range map[string]struct{ h, tok string }{
		"another device's token": {hA, "token-b"},
		"the root admin token":   {hA, "root-admin-token"},
		"empty token":            {hA, ""},
		"unknown device":         {strings.Repeat("0", 64), "token-a"},
	} {
		if err := st.CheckBinding(c.h, c.tok); !errors.Is(err, ErrTokenBinding) {
			t.Errorf("%s: got %v, want ErrTokenBinding", name, err)
		}
	}
	_, _ = st.Revoke(hA)
	if err := st.CheckBinding(hA, "token-a"); !errors.Is(err, ErrTokenBinding) {
		t.Fatalf("revoked device's own token: got %v", err)
	}
}

func TestDeviceStoreTouchThrottlesWrites(t *testing.T) {
	st, _ := OpenDeviceStore(t.TempDir())
	clk := &fakeClock{t: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	st.now = clk.Now
	pub, hash := testDevicePub(t)
	_ = st.Put(hash, rec(pub, "aaaaaaaaaaaa", "t"))
	first, _ := st.Get(hash)
	clk.t = clk.t.Add(5 * time.Second)
	st.Touch(hash)
	if r, _ := st.Get(hash); !r.LastSeen.Equal(first.LastSeen) {
		t.Fatal("lastSeen moved inside the throttle window")
	}
	clk.t = clk.t.Add(2 * time.Minute)
	st.Touch(hash)
	if r, _ := st.Get(hash); !r.LastSeen.After(first.LastSeen) {
		t.Fatal("lastSeen did not move after the window")
	}
}

// --- Server with a store ----------------------------------------------------

func newStoreServer(t *testing.T, dir string, id *ServerIdentity) (*Server, *DeviceStore) {
	t.Helper()
	st, err := OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return NewServer(id, Options{Store: st}), st
}

func deviceFor(t *testing.T, id *ServerIdentity) *Device {
	t.Helper()
	k, _ := GenerateDeviceKey(nil)
	d, err := NewDevice(k, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func ik(t *testing.T, srv *Server, d *Device) error {
	t.Helper()
	rc, m1, err := d.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	m2, sess, err := srv.AcceptReconnect(m1)
	if err != nil {
		return err
	}
	if _, err := rc.Finish(m2); err != nil {
		t.Fatal(err)
	}
	sess.Close()
	return nil
}

// A4 restart test: a paired device reconnects after a restart, a revoked one does not.
func TestAllowlistSurvivesRestartPairedConnectsRevokedDoesNot(t *testing.T) {
	dir := t.TempDir()
	id, _ := GenerateServerIdentity(nil)
	srv1, _ := newStoreServer(t, dir, id)
	paired, revoked := deviceFor(t, id), deviceFor(t, id)
	if _, err := srv1.AllowBoundDevice(paired.static.Public, DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "Paired", TokenHash: tokenHashOf("tp")}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv1.AllowBoundDevice(revoked.static.Public, DeviceBinding{DeviceID: "bbbbbbbbbbbb", Name: "Gone", TokenHash: tokenHashOf("tr")}); err != nil {
		t.Fatal(err)
	}
	if err := ik(t, srv1, paired); err != nil {
		t.Fatalf("before restart: %v", err)
	}
	if known, err := srv1.RevokeDevice(revoked.Hash()); !known || err != nil {
		t.Fatalf("RevokeDevice = %v, %v", known, err)
	}

	// restart: a new Server from the same state dir
	srv2, _ := newStoreServer(t, dir, id)
	if err := ik(t, srv2, paired); err != nil {
		t.Fatalf("paired device after restart: %v", err)
	}
	if err := ik(t, srv2, revoked); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("revoked device after restart: got %v, want ErrNotAllowed", err)
	}
	if !srv2.IsAllowed(paired.Hash()) || srv2.IsAllowed(revoked.Hash()) {
		t.Fatal("IsAllowed disagrees after restart")
	}
}

func TestAllowDeviceWithoutBindingIsRefusedWhenAStoreIsSet(t *testing.T) {
	id, _ := GenerateServerIdentity(nil)
	srv, _ := newStoreServer(t, t.TempDir(), id)
	d := deviceFor(t, id)
	if _, err := srv.AllowDevice(d.static.Public); err == nil {
		t.Fatal("an unbound device was allowed on a server with a store: it would vanish at restart")
	}
	// without a store the T1 behaviour is unchanged
	plain := NewServer(id, Options{})
	if _, err := plain.AllowDevice(d.static.Public); err != nil {
		t.Fatal(err)
	}
}

func TestRevokeDeviceClosesLiveSessionsAndPersists(t *testing.T) {
	dir := t.TempDir()
	id, _ := GenerateServerIdentity(nil)
	srv, st := newStoreServer(t, dir, id)
	d := deviceFor(t, id)
	_, _ = srv.AllowBoundDevice(d.static.Public, DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "P", TokenHash: tokenHashOf("t")})
	rc, m1, _ := d.StartReconnect()
	m2, sess, err := srv.AcceptReconnect(m1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rc.Finish(m2); err != nil {
		t.Fatal(err)
	}
	if known, err := srv.RevokeDevice(d.Hash()); !known || err != nil {
		t.Fatalf("RevokeDevice = %v, %v", known, err)
	}
	if _, err := sess.Seal([]byte("x")); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("live session after revoke: %v", err)
	}
	if r, _ := st.Get(d.Hash()); r.RevokedAt.IsZero() || !r.RelayPending {
		t.Fatalf("store not updated: %+v", r)
	}
	if known, _ := srv.RevokeDevice(d.Hash()); known {
		t.Fatal("revoking twice reported a known device")
	}
}

// Revoke is memory-first: if the file cannot be written the device is still refused in this process.
func TestRevokeIsEffectiveEvenWhenThePersistFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	id, _ := GenerateServerIdentity(nil)
	srv, _ := newStoreServer(t, dir, id)
	d := deviceFor(t, id)
	_, _ = srv.AllowBoundDevice(d.static.Public, DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "P", TokenHash: tokenHashOf("t")})
	_ = os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	known, err := srv.RevokeDevice(d.Hash())
	if !known || err == nil {
		t.Fatalf("RevokeDevice = %v, %v; want known and an error", known, err)
	}
	if err := ik(t, srv, d); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("IK after a failed persist: %v", err)
	}
}

// A handshake that is in flight when the revoke lands must not yield a session.
func TestRevokeDuringHandshakeYieldsNoSession(t *testing.T) {
	id, _ := GenerateServerIdentity(nil)
	srv, _ := newStoreServer(t, t.TempDir(), id)
	for i := 0; i < 200; i++ {
		d := deviceFor(t, id)
		_, _ = srv.AllowBoundDevice(d.static.Public, DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "P", TokenHash: tokenHashOf("t")})
		_, m1, _ := d.StartReconnect()
		done := make(chan struct{})
		var sess *Session
		go func() {
			_, sess, _ = srv.AcceptReconnect(m1)
			close(done)
		}()
		_, _ = srv.RevokeDevice(d.Hash())
		<-done
		if sess != nil {
			if _, err := sess.Seal([]byte("x")); err == nil {
				t.Fatal("a session that survived the revoke is usable")
			}
		}
	}
}

func TestAcceptReconnectRecordsLastSeen(t *testing.T) {
	dir := t.TempDir()
	id, _ := GenerateServerIdentity(nil)
	srv, st := newStoreServer(t, dir, id)
	d := deviceFor(t, id)
	_, _ = srv.AllowBoundDevice(d.static.Public, DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "P", TokenHash: tokenHashOf("t")})
	before, _ := st.Get(d.Hash())
	st.now = func() time.Time { return before.LastSeen.Add(time.Hour) }
	if err := ik(t, srv, d); err != nil {
		t.Fatal(err)
	}
	if r, _ := st.Get(d.Hash()); !r.LastSeen.After(before.LastSeen) {
		t.Fatal("lastSeen not recorded")
	}
}
