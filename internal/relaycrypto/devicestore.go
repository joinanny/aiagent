package relaycrypto

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// DeviceStoreFile is the allowlist's file in the state directory.
const DeviceStoreFile = "relay-devices.json"

const (
	deviceStoreVersion  = 1
	maxDeviceStoreBytes = 1 << 20
	maxStoreDevices     = 1000
	maxDeviceNameRunes  = 80
	// touchEvery bounds how often lastSeen is written: a reconnect storm must not become a write storm.
	touchEvery = time.Minute
)

var (
	hexHashRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	deviceIDRe = regexp.MustCompile(`^[0-9a-z_-]{0,64}$`)

	// ErrTokenBinding is returned when a token does not belong to the device of the session: another
	// device's token, the root admin token, an unknown or revoked device, or no token at all. One error
	// for all of them, so the answer says nothing about which part was wrong.
	ErrTokenBinding = errors.New("relaycrypto: token is not bound to this device")
)

// DeviceRecord is one paired phone as the relay layer knows it. It holds the hash of the device token it
// was paired with, never the token. The key of the store is the deviceHash.
type DeviceRecord struct {
	PublicKey string    `json:"publicKey"` // hex X25519 static key; IK needs it, DeviceHash(key) must equal the map key
	DeviceID  string    `json:"deviceId"`  // the id of the device token record in internal/world
	Name      string    `json:"name"`
	TokenHash string    `json:"tokenHash"` // hex SHA-256 of the device token (world's DeviceToken.Hash)
	CreatedAt time.Time `json:"createdAt"`
	LastSeen  time.Time `json:"lastSeen"`
	RevokedAt time.Time `json:"revokedAt,omitzero"`
	// RelayPending is set at revoke and cleared when the relay has confirmed the removal; a restart
	// with it set must tell the relay again.
	RelayPending bool `json:"relayPending,omitempty"`
}

type deviceFile struct {
	Version int                     `json:"version"`
	Devices map[string]DeviceRecord `json:"devices"`
}

// DeviceStore is the persisted allowlist: a versioned JSON file in the state directory (0600, replaced
// atomically). A file it cannot read is an error, never an empty list, and is never rewritten.
type DeviceStore struct {
	path string
	now  func() time.Time
	// writeFile replaces the file with data atomically; a seam so tests can make the disk fail.
	writeFile func(data []byte) error

	mu sync.Mutex
	m  map[string]DeviceRecord
	// dirty: memory is ahead of the file because a write failed. The next Revoke or MarkRelayRemoved
	// (the documented retry) rewrites even if its own change is already in memory.
	dirty bool
}

// flushLocked writes s.m and tracks whether the file is behind memory.
func (s *DeviceStore) flushLocked() error {
	err := s.writeLocked(s.m)
	s.dirty = err != nil
	return err
}

// OpenDeviceStore reads dir/relay-devices.json; a missing file is an empty store. A symlink, a file
// readable by group or other, one over 1 MiB, malformed, of another version, with an unknown field or
// trailing data, or with an entry whose hash does not match its key is refused.
func OpenDeviceStore(dir string) (*DeviceStore, error) {
	if dir == "" {
		return nil, errors.New("relaycrypto: no state dir for the device store")
	}
	s := &DeviceStore{path: filepath.Join(dir, DeviceStoreFile), now: time.Now, m: map[string]DeviceRecord{}}
	s.writeFile = s.replaceFile
	fi, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("relaycrypto: device store: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("relaycrypto: device store is not a regular file")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("relaycrypto: device store %s is accessible by others; chmod 600 it", s.path)
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, fmt.Errorf("relaycrypto: device store: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxDeviceStoreBytes+1))
	if err != nil {
		return nil, fmt.Errorf("relaycrypto: device store: %w", err)
	}
	if len(raw) > maxDeviceStoreBytes {
		return nil, errors.New("relaycrypto: device store is too large")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var df deviceFile
	if err := dec.Decode(&df); err != nil {
		return nil, fmt.Errorf("relaycrypto: device store is damaged: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("relaycrypto: device store has data after the document")
	}
	if df.Version != deviceStoreVersion {
		return nil, fmt.Errorf("relaycrypto: device store version %d is not supported", df.Version)
	}
	if len(df.Devices) > maxStoreDevices {
		return nil, errors.New("relaycrypto: device store has too many devices")
	}
	for h, r := range df.Devices {
		if err := validateRecord(h, r); err != nil {
			return nil, fmt.Errorf("relaycrypto: device store entry %.8s: %w", h, err)
		}
		s.m[h] = r
	}
	return s, nil
}

func validateRecord(hash string, r DeviceRecord) error {
	if !hexHashRe.MatchString(hash) {
		return errors.New("device hash is not 64 lowercase hex characters")
	}
	pub, err := hex.DecodeString(r.PublicKey)
	if err != nil || len(pub) != keyLen {
		return errors.New("public key is not 32 bytes of hex")
	}
	if DeviceHash(pub) != hash {
		return errors.New("device hash does not match the public key")
	}
	if !hexHashRe.MatchString(r.TokenHash) {
		return errors.New("token hash is not 64 lowercase hex characters")
	}
	if !deviceIDRe.MatchString(r.DeviceID) {
		return errors.New("device id has a bad shape")
	}
	if !utf8.ValidString(r.Name) || utf8.RuneCountInString(r.Name) > maxDeviceNameRunes {
		return errors.New("device name is too long or not UTF-8")
	}
	for _, c := range r.Name {
		if unicode.IsControl(c) {
			return errors.New("device name has a control character")
		}
	}
	return nil
}

// writeLocked replaces the file with the given state: temp file in the same directory (0600), fsync,
// rename, fsync the directory. A crash leaves the old file or the new one, plus at most a temp file
// (ignored on load).
func (s *DeviceStore) writeLocked(m map[string]DeviceRecord) error {
	data, err := json.MarshalIndent(deviceFile{Version: deviceStoreVersion, Devices: m}, "", "  ")
	if err != nil {
		return err
	}
	return s.writeFile(data)
}

// replaceFile is the default writeFile: temp file, fsync, rename, fsync the directory.
func (s *DeviceStore) replaceFile(data []byte) error {
	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, ".relay-devices-*")
	if err != nil {
		return fmt.Errorf("relaycrypto: device store: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name) // a no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("relaycrypto: device store: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("relaycrypto: device store: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("relaycrypto: device store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("relaycrypto: device store: %w", err)
	}
	if err := os.Rename(name, s.path); err != nil {
		return fmt.Errorf("relaycrypto: device store: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// Put adds or replaces the entry of deviceHash as a fresh active one (a revoked device that pairs again
// starts clean). The entry is in memory only if it was written.
func (s *DeviceStore) Put(deviceHash string, r DeviceRecord) error {
	if err := validateRecord(deviceHash, r); err != nil {
		return fmt.Errorf("relaycrypto: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.m[deviceHash]; !exists && len(s.m) >= maxStoreDevices {
		return errors.New("relaycrypto: device store is full")
	}
	now := s.now().UTC()
	r.CreatedAt, r.LastSeen, r.RevokedAt, r.RelayPending = now, now, time.Time{}, false
	next := make(map[string]DeviceRecord, len(s.m)+1)
	for k, v := range s.m {
		next[k] = v
	}
	next[deviceHash] = r
	if err := s.writeLocked(next); err != nil {
		return err
	}
	s.m = next
	s.dirty = false // next held all of memory and is now on disk
	return nil
}

// Get returns a copy of the entry, revoked or not.
func (s *DeviceStore) Get(deviceHash string) (DeviceRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[deviceHash]
	return r, ok
}

// ActiveHashes lists the devices that are not revoked, sorted.
func (s *DeviceStore) ActiveHashes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hashesLocked(func(r DeviceRecord) bool { return r.RevokedAt.IsZero() })
}

func (s *DeviceStore) hashesLocked(keep func(DeviceRecord) bool) []string {
	out := []string{}
	for h, r := range s.m {
		if keep(r) {
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

// ByDeviceID lists the active devices paired with the given world device id.
func (s *DeviceStore) ByDeviceID(id string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hashesLocked(func(r DeviceRecord) bool { return r.RevokedAt.IsZero() && r.DeviceID == id && id != "" })
}

// Revoke marks the entry revoked and pending for the relay. It is applied in memory first: if the file
// cannot be written the device stays revoked (denied) in this process and the error says the file is
// stale; the store remembers that, so the retry rewrites the file instead of reporting "unknown". Reports whether an active entry existed.
func (s *DeviceStore) Revoke(deviceHash string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[deviceHash]
	if !ok {
		return false, nil
	}
	if !r.RevokedAt.IsZero() {
		if s.dirty { // a retry after a failed write: the file still lists the device as active
			return false, s.flushLocked()
		}
		return false, nil
	}
	r.RevokedAt, r.RelayPending = s.now().UTC(), true
	s.m[deviceHash] = r
	return true, s.flushLocked()
}

// PendingRelayRemovals lists revoked devices the relay has not confirmed removing, sorted.
func (s *DeviceStore) PendingRelayRemovals() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hashesLocked(func(r DeviceRecord) bool { return r.RelayPending })
}

// MarkRelayRemoved records that the relay confirmed the removal. Unknown or already clear is not an error.
func (s *DeviceStore) MarkRelayRemoved(deviceHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[deviceHash]
	if !ok {
		return nil
	}
	if !r.RelayPending {
		if s.dirty {
			return s.flushLocked()
		}
		return nil
	}
	r.RelayPending = false
	s.m[deviceHash] = r
	return s.flushLocked()
}

// Touch records that the device was seen, at most once per touchEvery. Best effort: a write error is
// dropped, lastSeen is information only.
func (s *DeviceStore) Touch(deviceHash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[deviceHash]
	now := s.now().UTC()
	if !ok || !r.RevokedAt.IsZero() || now.Sub(r.LastSeen) < touchEvery {
		return
	}
	r.LastSeen = now
	s.m[deviceHash] = r
	_ = s.flushLocked()
}

// CheckBinding is the token-to-device binding: nil only if deviceHash is an active device and the SHA-256
// of token equals the token hash it was paired with. The root admin token, another device's token, an
// empty token and a revoked or unknown device all give ErrTokenBinding. The comparison is constant time.
func (s *DeviceStore) CheckBinding(deviceHash, token string) error {
	s.mu.Lock()
	r, ok := s.m[deviceHash]
	s.mu.Unlock()
	sum := sha256.Sum256([]byte(token))
	got := []byte(hex.EncodeToString(sum[:]))
	want := []byte(r.TokenHash)
	match := subtle.ConstantTimeCompare(got, want) // 0 when the lengths differ (no record)
	if !ok || !r.RevokedAt.IsZero() || token == "" || match != 1 {
		return ErrTokenBinding
	}
	return nil
}

// activeKeys returns the public keys of active devices, keyed by deviceHash, for the Server's in-memory allowlist.
func (s *DeviceStore) activeKeys() map[string][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]byte{}
	for h, r := range s.m {
		if r.RevokedAt.IsZero() {
			pub, _ := hex.DecodeString(r.PublicKey) // validated on load and on Put
			out[h] = pub
		}
	}
	return out
}
