package relaytls

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// DevicesFile is the device list's file in the state directory (0600). It holds the SPKI hash of each
// enrolled phone and the hash of its device token, never a token or a private key.
const DevicesFile = "relay-tls-devices.json"

const (
	maxDevices  = 64
	maxNameRune = 64
	storeVer    = 1
	touchEvery  = time.Minute
)

var (
	hashRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	deviceIDRe = regexp.MustCompile(`^[0-9a-z_-]{0,64}$`)
)

// ErrTokenBinding is the one answer for every way a token can fail to belong to the session's device.
var ErrTokenBinding = errors.New("relaytls: token is not bound to this device")

// Device is one enrolled phone. The map key is the lowercase hex SHA-256 of its certificate's SPKI.
type Device struct {
	DeviceID     string    `json:"deviceId"` // id of the device token record in internal/world
	Name         string    `json:"name"`
	TokenHash    string    `json:"tokenHash"` // hex SHA-256 of the device token
	CreatedAt    time.Time `json:"createdAt"`
	LastSeen     time.Time `json:"lastSeen"`
	RevokedAt    time.Time `json:"revokedAt,omitzero"`
	RelayPending bool      `json:"relayPending,omitempty"` // set at revoke, cleared when the relay confirmed the removal
}

type devicesFile struct {
	Version int               `json:"version"`
	Devices map[string]Device `json:"devices"`
}

// DeviceStore is the persisted list of enrolled devices. It is safe for concurrent use. A device that is not
// active here cannot complete a runtime handshake (gate S3) and its token is bound to nothing (S9).
type DeviceStore struct {
	path string
	now  func() time.Time

	mu   sync.Mutex
	m    map[string]Device
	last map[string]time.Time
}

// OpenDeviceStore reads <dir>/relay-tls-devices.json, creating an empty list. A file readable by others is
// refused.
func OpenDeviceStore(dir string) (*DeviceStore, error) {
	s := &DeviceStore{path: filepath.Join(dir, DevicesFile), now: time.Now, m: map[string]Device{}, last: map[string]time.Time{}}
	st, err := os.Stat(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("relaytls: device store: %w", err)
	case st.Mode().Perm()&0o077 != 0:
		return nil, fmt.Errorf("relaytls: %s is readable by others; chmod 600 it", s.path)
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return nil, fmt.Errorf("relaytls: device store: %w", err)
	}
	var f devicesFile
	if err := json.Unmarshal(b, &f); err != nil || f.Version != storeVer {
		return nil, errors.New("relaytls: device store is not a version 1 file")
	}
	for h, d := range f.Devices {
		if err := validate(h, d); err != nil {
			return nil, fmt.Errorf("relaytls: device store: %w", err)
		}
	}
	if f.Devices != nil {
		s.m = f.Devices
	}
	return s, nil
}

func validate(hash string, d Device) error {
	if !hashRe.MatchString(hash) {
		return errors.New("device hash is not 64 lowercase hex characters")
	}
	if !hashRe.MatchString(d.TokenHash) {
		return errors.New("token hash is not 64 lowercase hex characters")
	}
	if !deviceIDRe.MatchString(d.DeviceID) {
		return errors.New("device id has a bad shape")
	}
	if !utf8.ValidString(d.Name) || utf8.RuneCountInString(d.Name) > maxNameRune {
		return errors.New("device name is too long or not UTF-8")
	}
	for _, c := range d.Name {
		if unicode.IsControl(c) {
			return errors.New("device name has a control character")
		}
	}
	return nil
}

func (s *DeviceStore) writeLocked(m map[string]Device) error {
	data, err := json.MarshalIndent(devicesFile{Version: storeVer, Devices: m}, "", "  ")
	if err != nil {
		return err
	}
	return writeFile0600(s.path, data)
}

// Put enrolls (or re-enrolls, fresh and active) the device with the given SPKI hash.
func (s *DeviceStore) Put(spki string, d Device) error {
	if err := validate(spki, d); err != nil {
		return fmt.Errorf("relaytls: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[spki]; !ok && len(s.m) >= maxDevices {
		return errors.New("relaytls: device store is full")
	}
	now := s.now().UTC()
	d.CreatedAt, d.LastSeen, d.RevokedAt, d.RelayPending = now, now, time.Time{}, false
	next := make(map[string]Device, len(s.m)+1)
	for k, v := range s.m {
		next[k] = v
	}
	next[spki] = d
	if err := s.writeLocked(next); err != nil {
		return err
	}
	s.m = next
	return nil
}

// Active reports whether spki is an enrolled, not revoked device.
func (s *DeviceStore) Active(spki [32]byte) bool {
	h := hex.EncodeToString(spki[:])
	s.mu.Lock()
	d, ok := s.m[h]
	s.mu.Unlock()
	return ok && d.RevokedAt.IsZero()
}

// Get returns a copy of the entry, revoked or not.
func (s *DeviceStore) Get(spki string) (Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.m[spki]
	return d, ok
}

// ActiveHashes lists the devices that are not revoked, sorted: the allow list sent to the relay.
func (s *DeviceStore) ActiveHashes() []string {
	return s.hashes(func(d Device) bool { return d.RevokedAt.IsZero() })
}

// ByDeviceID lists the device hashes (active or not) paired with the world device id.
func (s *DeviceStore) ByDeviceID(id string) []string {
	return s.hashes(func(d Device) bool { return d.DeviceID == id })
}

// PendingRelayRemovals lists revoked devices the relay has not confirmed removing.
func (s *DeviceStore) PendingRelayRemovals() []string {
	return s.hashes(func(d Device) bool { return d.RelayPending })
}

func (s *DeviceStore) hashes(keep func(Device) bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for h, d := range s.m {
		if keep(d) {
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

// Revoke marks the device revoked and relay-pending. It reports whether the device was active.
func (s *DeviceStore) Revoke(spki string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.m[spki]
	if !ok || !d.RevokedAt.IsZero() {
		return false, nil
	}
	d.RevokedAt, d.RelayPending = s.now().UTC(), true
	next := make(map[string]Device, len(s.m))
	for k, v := range s.m {
		next[k] = v
	}
	next[spki] = d
	if err := s.writeLocked(next); err != nil {
		return false, err
	}
	s.m = next
	return true, nil
}

// MarkRelayRemoved clears the relay-pending mark once the relay answered denied.
func (s *DeviceStore) MarkRelayRemoved(spki string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.m[spki]
	if !ok || !d.RelayPending {
		return nil
	}
	d.RelayPending = false
	next := make(map[string]Device, len(s.m))
	for k, v := range s.m {
		next[k] = v
	}
	next[spki] = d
	if err := s.writeLocked(next); err != nil {
		return err
	}
	s.m = next
	return nil
}

// Touch records a sighting, writing at most once a minute per device.
func (s *DeviceStore) Touch(spki string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.m[spki]
	now := s.now().UTC()
	if !ok || now.Sub(s.last[spki]) < touchEvery {
		return
	}
	s.last[spki] = now
	d.LastSeen = now
	next := make(map[string]Device, len(s.m))
	for k, v := range s.m {
		next[k] = v
	}
	next[spki] = d
	if s.writeLocked(next) == nil {
		s.m = next
	}
}

// CheckBinding is nil only if spki is an active device and the SHA-256 of token equals the token hash it was
// paired with. The root token, another device's token, an empty token and a revoked or unknown device all
// give ErrTokenBinding. The comparison is constant time.
func (s *DeviceStore) CheckBinding(spki, token string) error {
	s.mu.Lock()
	d, ok := s.m[spki]
	s.mu.Unlock()
	sum := sha256.Sum256([]byte(token))
	match := subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(d.TokenHash))
	if !ok || !d.RevokedAt.IsZero() || token == "" || match != 1 {
		return ErrTokenBinding
	}
	return nil
}
