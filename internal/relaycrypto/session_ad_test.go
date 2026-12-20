package relaycrypto

import (
	"errors"
	"testing"
)

func adPair(t *testing.T) (*Session, *Session) {
	t.Helper()
	srv, _ := newTestServer(t)
	ps := pairAndConfirm(t, srv)
	d, s, err := reconnect(t, srv, ps.dev)
	if err != nil {
		t.Fatal(err)
	}
	return d, s
}

var dataAD = []byte{0x01, 0x10} // ver || DATA, plan 4.1

func TestSealADBindsAssociatedData(t *testing.T) {
	tests := []struct {
		name    string
		sealAD  []byte
		openAD  []byte
		wantErr bool
	}{
		{"same ad opens", dataAD, dataAD, false},
		{"empty both opens (Seal/Open compatibility)", nil, nil, false},
		{"wrong frame type", dataAD, []byte{0x01, 0x03}, true},
		{"wrong version", dataAD, []byte{0x02, 0x10}, true},
		{"ad sealed, none supplied", dataAD, nil, true},
		{"none sealed, ad supplied", nil, dataAD, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dev, srv := adPair(t)
			ct, err := dev.SealAD(tt.sealAD, []byte("hello"))
			if err != nil {
				t.Fatal(err)
			}
			pt, err := srv.OpenAD(tt.openAD, ct)
			if tt.wantErr {
				if !errors.Is(err, ErrFrameAuth) {
					t.Fatalf("got %v, want ErrFrameAuth", err)
				}
				// fail closed: the session is dead even for a good frame
				if _, err := srv.OpenAD(dataAD, ct); !errors.Is(err, ErrSessionClosed) {
					t.Fatalf("session must be closed after a bad ad, got %v", err)
				}
				return
			}
			if err != nil || string(pt) != "hello" {
				t.Fatalf("got %q, %v", pt, err)
			}
		})
	}
}

func TestSealIsSealADWithEmptyAD(t *testing.T) {
	dev, srv := adPair(t)
	ct, err := dev.Seal([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.OpenAD(nil, ct); err != nil {
		t.Fatal(err)
	}
}
