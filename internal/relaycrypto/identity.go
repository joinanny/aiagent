// Package relaycrypto is a PROTOTYPE of authenticated, end-to-end encrypted
// device pairing for the aiagent relay (Noise IKpsk2 to pair, Noise IK to
// reconnect). It exists for an external security review. It has NOT been
// independently reviewed, is not wired into the relay client, the HTTP API or
// any default code path, and must not carry real data.
// See docs/RELAY_E2EE_PROTOTYPE.md.
package relaycrypto

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/flynn/noise"
)

// IdentityFileName is the server identity file inside the state dir.
const IdentityFileName = "relay-identity.json"

const keyLen = 32

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// serverIDLabel domain-separates the serverId hash.
const serverIDLabel = "aiagent-server-id-v1\x00"

// ServerID is lowercase base32_nopad(SHA-256(serverIDLabel || x25519Pub ||
// ed25519Pub)) cut to 26 characters (130 bits). It commits to BOTH public
// keys: the device checks it against the X25519 key it pins for Noise, and
// the relay checks it against the Ed25519 key that answers its challenge, so
// nobody can present the victim's (public) X25519 key with their own Ed25519
// key under the victim's id. Both keys are fixed 32 bytes, so the plain
// concatenation is unambiguous.
func ServerID(x25519Pub, ed25519Pub []byte) string {
	h := sha256.New()
	h.Write([]byte(serverIDLabel))
	h.Write(x25519Pub)
	h.Write(ed25519Pub)
	return strings.ToLower(b32.EncodeToString(h.Sum(nil)))[:26]
}

// DeviceHash is lowercase hex SHA-256 of a device's X25519 public key.
func DeviceHash(x25519Pub []byte) string {
	sum := sha256.Sum256(x25519Pub)
	return hex.EncodeToString(sum[:])
}

// ServerIdentity is the server's static X25519 key (Noise) and Ed25519 key
// (relay challenge).
type ServerIdentity struct {
	dh   noise.DHKey
	sign ed25519.PrivateKey
}

// NewServerIdentity builds an identity from raw private material. Used for
// loading and for deterministic test vectors.
func NewServerIdentity(x25519Priv, ed25519Seed []byte) (*ServerIdentity, error) {
	dh, err := DeviceKeyFromPrivate(x25519Priv)
	if err != nil {
		return nil, err
	}
	if len(ed25519Seed) != ed25519.SeedSize {
		return nil, errors.New("relaycrypto: ed25519 seed must be 32 bytes")
	}
	return &ServerIdentity{dh: dh, sign: ed25519.NewKeyFromSeed(ed25519Seed)}, nil
}

// GenerateServerIdentity makes a fresh identity; rng nil means crypto/rand.
func GenerateServerIdentity(rng io.Reader) (*ServerIdentity, error) {
	if rng == nil {
		rng = rand.Reader
	}
	raw := make([]byte, 2*keyLen)
	defer clear(raw)
	if _, err := io.ReadFull(rng, raw); err != nil {
		return nil, fmt.Errorf("relaycrypto: %w", err)
	}
	return NewServerIdentity(raw[:keyLen], raw[keyLen:])
}

// StaticPublic returns a copy of the X25519 public key.
func (id *ServerIdentity) StaticPublic() []byte { return clone(id.dh.Public) }

// SigningPublic returns the Ed25519 public key.
func (id *ServerIdentity) SigningPublic() ed25519.PublicKey {
	return clone(id.sign.Public().(ed25519.PublicKey))
}

// ServerID is ServerID(StaticPublic(), SigningPublic()).
func (id *ServerIdentity) ServerID() string {
	return ServerID(id.dh.Public, id.sign.Public().(ed25519.PublicKey))
}

// DeviceKeyFromPrivate derives an X25519 key pair from a 32-byte private key.
func DeviceKeyFromPrivate(priv []byte) (noise.DHKey, error) {
	k, err := ecdh.X25519().NewPrivateKey(priv)
	if err != nil {
		return noise.DHKey{}, fmt.Errorf("relaycrypto: x25519 key: %w", err)
	}
	return noise.DHKey{Private: clone(priv), Public: k.PublicKey().Bytes()}, nil
}

// GenerateDeviceKey makes a device's static X25519 key; rng nil means
// crypto/rand. On a phone this key lives in Keychain/Keystore.
func GenerateDeviceKey(rng io.Reader) (noise.DHKey, error) {
	return noise.DH25519.GenerateKeypair(rng)
}

type identityFile struct {
	Version       int    `json:"version"`
	X25519Private string `json:"x25519Private"`
	Ed25519Seed   string `json:"ed25519Seed"`
}

// LoadOrCreateServerIdentity loads dir/relay-identity.json or creates it.
// Creation writes a 0600 temp file in dir, fsyncs it, and hard-links it into
// place, so a reader never sees a partial file and two racing starts cannot
// overwrite each other (the loser loads the winner's key). A file readable
// or writable by group/other is refused, not repaired.
func LoadOrCreateServerIdentity(dir string) (*ServerIdentity, error) {
	if dir == "" {
		return nil, errors.New("relaycrypto: no state dir")
	}
	path := filepath.Join(dir, IdentityFileName)
	id, err := loadIdentity(path)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		return id, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("relaycrypto: %w", err)
	}
	raw := make([]byte, 2*keyLen)
	defer clear(raw)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("relaycrypto: %w", err)
	}
	data, err := json.Marshal(identityFile{
		Version:       1,
		X25519Private: hex.EncodeToString(raw[:keyLen]),
		Ed25519Seed:   hex.EncodeToString(raw[keyLen:]),
	})
	if err != nil {
		return nil, err
	}
	defer clear(data)
	if err := writeExclusive(dir, path, data); err != nil {
		if errors.Is(err, os.ErrExist) {
			return loadIdentity(path)
		}
		return nil, err
	}
	return loadIdentity(path)
}

func writeExclusive(dir, path string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".relay-identity-*")
	if err != nil {
		return fmt.Errorf("relaycrypto: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("relaycrypto: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("relaycrypto: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("relaycrypto: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("relaycrypto: %w", err)
	}
	if err := os.Link(name, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

func loadIdentity(path string) (*ServerIdentity, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("relaycrypto: identity is not a regular file")
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("relaycrypto: identity file mode %v is too open, want 0600", st.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	var f identityFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("relaycrypto: identity file: %w", err)
	}
	if f.Version != 1 {
		return nil, fmt.Errorf("relaycrypto: identity file version %d", f.Version)
	}
	x, err1 := hex.DecodeString(f.X25519Private)
	e, err2 := hex.DecodeString(f.Ed25519Seed)
	defer clear(x)
	defer clear(e)
	if err1 != nil || err2 != nil || len(x) != keyLen || len(e) != keyLen {
		return nil, errors.New("relaycrypto: identity file is malformed")
	}
	return NewServerIdentity(x, e)
}

// relayChallengeLabel separates relay-challenge signatures from any other use
// of the Ed25519 key.
const relayChallengeLabel = "aiagent-relay-challenge-v1\x00"

func relayChallengeMessage(serverID string, x25519Pub, edPub, challenge []byte) []byte {
	m := []byte(relayChallengeLabel)
	m = append(m, serverID...)
	m = append(m, x25519Pub...)
	m = append(m, edPub...)
	return append(m, challenge...)
}

// SignRelayChallenge answers the relay's challenge (spec 41 §5).
func (id *ServerIdentity) SignRelayChallenge(challenge []byte) []byte {
	return ed25519.Sign(id.sign, relayChallengeMessage(id.ServerID(), id.dh.Public, id.SigningPublic(), challenge))
}

// VerifyRelayChallenge is what the relay runs: serverID must be derived from
// both x25519Pub and edPub, and sig must verify under edPub. Because the id
// commits to edPub, a squatter cannot swap in its own Ed25519 key. (The relay
// still does not learn that the signer holds the X25519 private key; it does
// not need to, since only that holder can complete Noise with devices.)
func VerifyRelayChallenge(serverID string, x25519Pub []byte, edPub ed25519.PublicKey, challenge, sig []byte) error {
	if len(x25519Pub) != keyLen || len(edPub) != ed25519.PublicKeySize {
		return errors.New("relaycrypto: bad key length")
	}
	if ServerID(x25519Pub, edPub) != serverID {
		return ErrServerIDMismatch
	}
	if !ed25519.Verify(edPub, relayChallengeMessage(serverID, x25519Pub, edPub, challenge), sig) {
		return errors.New("relaycrypto: bad challenge signature")
	}
	return nil
}

func clone(b []byte) []byte { return append([]byte(nil), b...) }
