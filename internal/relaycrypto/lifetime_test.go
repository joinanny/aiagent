package relaycrypto

import (
	"errors"
	"testing"
	"time"
)

// A7 backstop (plan 4.5): whatever sits on top, a Session refuses to seal or open past its lifetime. The mux
// ends the session first, with ERROR E_LIMIT, at the plan's numbers; the backstop sits a little above them so
// that closing ERROR can still be sealed. The limits are not settable outside this package.
func TestSessionBackstopIsAbovePlanNumbers(t *testing.T) {
	d := defaultSessionLimits
	if d.frames != 1<<20+16 || d.bytes != 512<<20+1<<20 || d.age != 24*time.Hour+time.Minute {
		t.Fatalf("backstop %+v", d)
	}
}

func lowered(p pairedState, l sessionLimits) {
	for _, s := range []*Session{p.devSess, p.srvSess} { // from zero: pairing already sent a confirm frame
		s.lim, s.sent, s.received = l, 0, 0
		s.bytes.Store(0)
	}
}

func TestSessionBackstopFrames(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	lowered(p, sessionLimits{frames: 3, bytes: 1 << 30, age: time.Hour})
	var last []byte
	for i := 0; i < 3; i++ {
		ct, err := p.devSess.Seal([]byte("x"))
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if _, err := p.srvSess.Open(ct); err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		last = ct
	}
	if _, err := p.devSess.Seal([]byte("x")); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("4th seal: %v", err)
	}
	if _, err := p.devSess.Seal([]byte("x")); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("the expired session is not closed: %v", err)
	}
	// receive side: the 4th frame is refused before it is decrypted, and the session closes
	if _, err := p.srvSess.Open(last); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("4th open: %v", err)
	}
	if _, err := p.srvSess.Open(last); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("after expiry: %v", err)
	}
}

func TestSessionBackstopBytesCountBothDirections(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	// each frame of 10 plaintext bytes is 26 ciphertext bytes; a session limit of 60 holds two, in any direction
	lowered(p, sessionLimits{frames: 100, bytes: 60, age: time.Hour})
	ct, err := p.devSess.Seal(make([]byte, 10))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.srvSess.Open(ct); err != nil {
		t.Fatal(err)
	}
	ct, err = p.srvSess.Seal(make([]byte, 10))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.devSess.Open(ct); err != nil {
		t.Fatal(err)
	}
	if _, err := p.srvSess.Seal(make([]byte, 10)); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("third frame: %v", err)
	}
	if _, err := p.devSess.Seal(make([]byte, 10)); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("third frame, other side: %v", err)
	}
}

func TestSessionBackstopAge(t *testing.T) {
	srv, _ := newTestServer(t)
	p := pairAndConfirm(t, srv)
	now := time.Now()
	lowered(p, sessionLimits{frames: 100, bytes: 1 << 30, age: time.Minute})
	for _, s := range []*Session{p.devSess, p.srvSess} {
		s.now = func() time.Time { return now }
	}
	ct, err := p.devSess.Seal([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute + time.Second)
	if _, err := p.srvSess.Open(ct); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("open after the age limit: %v", err)
	}
	if _, err := p.devSess.Seal([]byte("x")); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("seal after the age limit: %v", err)
	}
}
