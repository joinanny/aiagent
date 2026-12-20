package relaycrypto

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

// pairWith runs the device side and the server's AcceptPairingWith with an explicit secret and expiry
// (slice A3: the secret is the world's pairing ticket), up to a verified confirm frame.
func pairWith(t *testing.T, srv *Server, secret []byte, exp time.Time) (*Device, *DevicePairing, *ServerPairing, *Session, string) {
	t.Helper()
	dev := newTestDevice(t, PairingTicket{ServerID: srv.id.ServerID(), ServerPublic: srv.id.StaticPublic(), ServerSigningPublic: srv.id.SigningPublic()})
	dp, msg1, err := dev.StartPairing(secret)
	if err != nil {
		t.Fatal(err)
	}
	msg2, sp, err := srv.AcceptPairingWith(msg1, secret, exp)
	if err != nil {
		t.Fatalf("AcceptPairingWith: %v", err)
	}
	devSess, sas, confirm, err := dp.Finish(msg2)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := sp.Complete(confirm); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	return dev, dp, sp, devSess, sas
}

// newBoundServer is a test server with a device store, as A3 needs.
func newBoundServer(t *testing.T) (*Server, *fakeClock) {
	t.Helper()
	srv, clk := newTestServer(t)
	st, err := OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv.store = st
	return srv, clk
}

func TestAcceptPairingWithUsesTheGivenSecretAndExpiry(t *testing.T) {
	srv, clk := newBoundServer(t)
	secret := bytes.Repeat([]byte{7}, 32)
	dev, _, sp, devSess, sas := pairWith(t, srv, secret, clk.Now().Add(time.Minute))
	var minted DeviceBinding
	sess, err := srv.ConfirmBound(sp.DeviceHash(), sas, func() (DeviceBinding, error) {
		minted = DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "relay", TokenHash: tokenHashOf("tok")}
		return minted, nil
	}, func(DeviceBinding) { t.Fatal("unbind called on success") })
	if err != nil {
		t.Fatalf("ConfirmBound: %v", err)
	}
	exchange(t, sess, devSess, "hello")
	if !srv.IsAllowed(dev.Hash()) {
		t.Fatal("device is not on the allowlist after a confirmed pairing")
	}
}

func TestAcceptPairingWithRefusesAWrongSecretAtConfirm(t *testing.T) {
	srv, clk := newBoundServer(t)
	dev := newTestDevice(t, PairingTicket{ServerID: srv.id.ServerID(), ServerPublic: srv.id.StaticPublic(), ServerSigningPublic: srv.id.SigningPublic()})
	dp, msg1, _ := dev.StartPairing(bytes.Repeat([]byte{1}, 32))
	msg2, sp, err := srv.AcceptPairingWith(msg1, bytes.Repeat([]byte{2}, 32), clk.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := dp.Finish(msg2); err == nil {
		// a device with the wrong P cannot even finish; if it somehow did, Complete must fail
		t.Fatal("device with the wrong secret finished the handshake")
	}
	_ = sp
}

func TestConfirmBoundSASMismatchMintsNothing(t *testing.T) {
	srv, clk := newBoundServer(t)
	dev, _, sp, _, sas := pairWith(t, srv, bytes.Repeat([]byte{9}, 32), clk.Now().Add(time.Minute))
	wrong := "000000"
	if sas == wrong {
		wrong = "000001"
	}
	_, err := srv.ConfirmBound(sp.DeviceHash(), wrong, func() (DeviceBinding, error) {
		t.Fatal("a token was minted for a wrong SAS")
		return DeviceBinding{}, nil
	}, nil)
	if !errors.Is(err, ErrSASMismatch) {
		t.Fatalf("err = %v, want ErrSASMismatch", err)
	}
	if srv.IsAllowed(dev.Hash()) {
		t.Fatal("device allowed after a SAS mismatch")
	}
	// one attempt only: the right SAS now finds nothing pending
	if _, err := srv.ConfirmBound(sp.DeviceHash(), sas, func() (DeviceBinding, error) { return DeviceBinding{}, nil }, nil); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("second attempt err = %v, want ErrUnknownDevice", err)
	}
}

func TestConfirmBoundExpiredWindowIsRefused(t *testing.T) {
	srv, clk := newBoundServer(t)
	_, _, sp, _, sas := pairWith(t, srv, bytes.Repeat([]byte{3}, 32), clk.Now().Add(time.Minute))
	clk.Advance(2 * time.Minute)
	_, err := srv.ConfirmBound(sp.DeviceHash(), sas, func() (DeviceBinding, error) {
		t.Fatal("a token was minted after the window expired")
		return DeviceBinding{}, nil
	}, nil)
	if !errors.Is(err, ErrPairingExpired) {
		t.Fatalf("err = %v, want ErrPairingExpired", err)
	}
}

func TestAcceptPairingWithExpiredIsRefused(t *testing.T) {
	srv, clk := newBoundServer(t)
	dev := newTestDevice(t, PairingTicket{ServerID: srv.id.ServerID(), ServerPublic: srv.id.StaticPublic(), ServerSigningPublic: srv.id.SigningPublic()})
	_, msg1, _ := dev.StartPairing(bytes.Repeat([]byte{4}, 32))
	if _, _, err := srv.AcceptPairingWith(msg1, bytes.Repeat([]byte{4}, 32), clk.Now().Add(-time.Second)); !errors.Is(err, ErrNoPairing) {
		t.Fatalf("err = %v, want ErrNoPairing", err)
	}
}

func TestConfirmBoundBindErrorLeavesNoDevice(t *testing.T) {
	srv, clk := newBoundServer(t)
	dev, _, sp, _, sas := pairWith(t, srv, bytes.Repeat([]byte{5}, 32), clk.Now().Add(time.Minute))
	boom := errors.New("mint failed")
	if _, err := srv.ConfirmBound(sp.DeviceHash(), sas, func() (DeviceBinding, error) { return DeviceBinding{}, boom }, nil); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the mint error", err)
	}
	if srv.IsAllowed(dev.Hash()) {
		t.Fatal("device allowed although the token could not be minted")
	}
}

func TestConfirmBoundStoreFailureUnbindsAndDoesNotAllow(t *testing.T) {
	srv, clk := newBoundServer(t)
	dev, _, sp, _, sas := pairWith(t, srv, bytes.Repeat([]byte{6}, 32), clk.Now().Add(time.Minute))
	var undone bool
	// an invalid binding (bad token hash) makes the store refuse the record
	_, err := srv.ConfirmBound(sp.DeviceHash(), sas, func() (DeviceBinding, error) {
		return DeviceBinding{DeviceID: "aaaaaaaaaaaa", Name: "x", TokenHash: "not-a-hash"}, nil
	}, func(DeviceBinding) { undone = true })
	if err == nil {
		t.Fatal("a record the store refused was accepted")
	}
	if !undone {
		t.Fatal("the minted token was not handed back to unbind after the store failed")
	}
	if srv.IsAllowed(dev.Hash()) {
		t.Fatal("device allowed although it was not persisted")
	}
}

func TestConfirmBoundPersistsTheBinding(t *testing.T) {
	srv, clk := newBoundServer(t)
	st := srv.store
	dev, _, sp, _, sas := pairWith(t, srv, bytes.Repeat([]byte{8}, 32), clk.Now().Add(time.Minute))
	th := tokenHashOf("device-token")
	if _, err := srv.ConfirmBound(sp.DeviceHash(), sas, func() (DeviceBinding, error) {
		return DeviceBinding{DeviceID: "bbbbbbbbbbbb", Name: "Phone", TokenHash: th}, nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.CheckBinding(dev.Hash(), "device-token"); err != nil {
		t.Fatalf("binding not stored: %v", err)
	}
	if err := st.CheckBinding(dev.Hash(), "another-token"); err == nil {
		t.Fatal("another token passed the binding")
	}
}

func TestDropPendingKeepsAnAllowedDevice(t *testing.T) {
	srv, clk := newBoundServer(t)
	dev, _, sp, _, _ := pairWith(t, srv, bytes.Repeat([]byte{10}, 32), clk.Now().Add(time.Minute))
	srv.allow[dev.Hash()] = dev.static.Public // as if it was paired earlier
	srv.DropPending(sp.DeviceHash())
	if !srv.IsAllowed(dev.Hash()) {
		t.Fatal("DropPending revoked an allowlisted device")
	}
	if _, err := srv.ConfirmBound(sp.DeviceHash(), "000000", func() (DeviceBinding, error) { return DeviceBinding{}, nil }, nil); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("pending still there after DropPending: %v", err)
	}
}
