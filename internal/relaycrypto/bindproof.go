package relaycrypto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

// Host ownership proof for the push Worker's POST /v1/host/bind (aiagentMobile
// relay/src/bindproof.ts). Binding a paid subscription to a serverId must be
// done by whoever holds the server's Ed25519 key, not by anyone who knows the
// (public) serverId. The proof is one Ed25519 signature over
//
//	"aiagent-bind-v1\x00" || serverId (26 ASCII bytes)
//	  || SHA-256(store ":" sid) (32 bytes)
//	  || issuedAt (uint64 big-endian, ms since the Unix epoch)
//	  || nonce (16 bytes)
//
// store is "apple" or "google"; sid is the Apple originalTransactionId or the
// lower-case hex SHA-256 of the Google purchase token (the same id the Worker
// stores). The Worker re-derives the serverId from the two public keys sent
// with the proof (ServerID), so the keys cannot be swapped.
//
// NOT wired into the server or the app yet: nothing calls this outside tests.

const (
	bindProofLabel = "aiagent-bind-v1\x00"
	// BindNonceLen is the proof nonce size in bytes.
	BindNonceLen = 16
)

// BindProof is the JSON object the phone sends to the Worker as "hostProof".
// Keys, nonce and signature are unpadded base64url.
type BindProof struct {
	X25519   string `json:"x25519"`
	Ed25519  string `json:"ed25519"`
	IssuedAt int64  `json:"issuedAt"`
	Nonce    string `json:"nonce"`
	Sig      string `json:"sig"`
}

func bindSubject(store, sid string) ([32]byte, error) {
	if store != "apple" && store != "google" {
		return [32]byte{}, errors.New("relaycrypto: bind proof store must be apple or google")
	}
	if sid == "" {
		return [32]byte{}, errors.New("relaycrypto: bind proof needs a subscription id")
	}
	return sha256.Sum256([]byte(store + ":" + sid)), nil
}

// BindProofMessage is the exact byte string that is signed.
func BindProofMessage(serverID, store, sid string, issuedAtMs int64, nonce []byte) ([]byte, error) {
	if len(serverID) != 26 {
		return nil, errors.New("relaycrypto: bind proof serverId must be 26 characters")
	}
	if len(nonce) != BindNonceLen {
		return nil, errors.New("relaycrypto: bind proof nonce must be 16 bytes")
	}
	if issuedAtMs < 0 {
		return nil, errors.New("relaycrypto: bind proof time is negative")
	}
	subject, err := bindSubject(store, sid)
	if err != nil {
		return nil, err
	}
	m := make([]byte, 0, len(bindProofLabel)+26+32+8+BindNonceLen)
	m = append(m, bindProofLabel...)
	m = append(m, serverID...)
	m = append(m, subject[:]...)
	m = binary.BigEndian.AppendUint64(m, uint64(issuedAtMs))
	return append(m, nonce...), nil
}

// SignBindProof signs the bind message with the server's Ed25519 key.
func (id *ServerIdentity) SignBindProof(store, sid string, issuedAtMs int64, nonce []byte) (BindProof, error) {
	msg, err := BindProofMessage(id.ServerID(), store, sid, issuedAtMs, nonce)
	if err != nil {
		return BindProof{}, err
	}
	enc := base64.RawURLEncoding
	return BindProof{
		X25519:   enc.EncodeToString(id.dh.Public),
		Ed25519:  enc.EncodeToString(id.sign.Public().(ed25519.PublicKey)),
		IssuedAt: issuedAtMs,
		Nonce:    enc.EncodeToString(nonce),
		Sig:      enc.EncodeToString(ed25519.Sign(id.sign, msg)),
	}, nil
}

// NewBindProof signs for now with a fresh random nonce; rng nil means crypto/rand.
func (id *ServerIdentity) NewBindProof(store, sid string, now time.Time, rng io.Reader) (BindProof, error) {
	if rng == nil {
		rng = rand.Reader
	}
	nonce := make([]byte, BindNonceLen)
	if _, err := io.ReadFull(rng, nonce); err != nil {
		return BindProof{}, fmt.Errorf("relaycrypto: %w", err)
	}
	return id.SignBindProof(store, sid, now.UnixMilli(), nonce)
}

// VerifyBindProof is the Go twin of the Worker's check: the keys must hash to
// serverID and the signature must verify. It does not check freshness or
// replay; the Worker does.
func VerifyBindProof(serverID, store, sid string, p BindProof) error {
	enc := base64.RawURLEncoding.Strict()
	x, err1 := enc.DecodeString(p.X25519)
	e, err2 := enc.DecodeString(p.Ed25519)
	n, err3 := enc.DecodeString(p.Nonce)
	s, err4 := enc.DecodeString(p.Sig)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || len(x) != keyLen || len(e) != ed25519.PublicKeySize {
		return errors.New("relaycrypto: bind proof is malformed")
	}
	if ServerID(x, e) != serverID {
		return ErrServerIDMismatch
	}
	msg, err := BindProofMessage(serverID, store, sid, p.IssuedAt, n)
	if err != nil {
		return err
	}
	if !ed25519.Verify(e, msg, s) {
		return errors.New("relaycrypto: bad bind proof signature")
	}
	return nil
}
