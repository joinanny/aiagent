// internal/aiagent/state.go
//
// AI Agent World is off by default: switched on with `aiagent enable` and
// off again with `aiagent disable`, on this host only. The switch is a small 0600 state file
// that the running webinit re-reads on change, so toggling needs no restart.
//
// Enabling mints a dedicated access token. Only its SHA-256 is stored; the
// plaintext is shown exactly once to the operator who enabled the feature.
// Disabling removes the hash, so a leaked token dies with the switch.
package world

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const stateFileName = "state.json"

// State is the persisted switch. TokenHash is hex(sha256(token)); the token
// itself is never written anywhere.
type State struct {
	Enabled   bool      `json:"enabled"`
	TokenHash string    `json:"tokenHash,omitempty"`
	ChangedAt time.Time `json:"changedAt"`
	ChangedBy string    `json:"changedBy,omitempty"`
	// Users are the tokens an admin made on the web (roles.go). Rotating the
	// admin token keeps them; disabling forgets them.
	Users []UserToken `json:"users,omitempty"`
	// Devices are paired phones (devices.go). Rotating the admin token ends
	// the admin's; replacing or removing a user's token ends that room's.
	Devices []DeviceToken `json:"devices,omitempty"`
}

// Store reads/writes the switch file. Reads are cached by mtime+size so the
// HTTP gate can consult it on every request cheaply.
type Store struct {
	dir string
	// AdminRoom reports whether a room has the admin duty; its user token
	// is then identified as an admin (roles.go withDuty). Nil: no rooms.
	AdminRoom func(osUser string) bool
	// OnDevicesRevoked, when set, is called with the ids of the device tokens a successful RevokeDevice,
	// RevokeUser, ReissueUser, admin-token rotation (Enable) or Disable removed (the phone and the browsers it signed in), after the state is written and the store's lock
	// is released. The relay layer (internal/relayclient DeviceRevoker) uses it to end the relay device
	// bound to each. It must not block for long; a panic in it is the caller's.
	OnDevicesRevoked func(deviceIDs []string)

	mu      sync.Mutex
	cached  State
	modTime time.Time
	size    int64
	loaded  bool
	// known is the device list this process last saw (read from the file or written by it); knownOK says it
	// is set. A reload that finds a device gone which this process did not itself remove was a write by
	// another process (the CLI: rotate-token, disable), and tells OnDevicesRevoked (R7-L1).
	known   []DeviceToken
	knownOK bool
}

// NewStore returns a store rooted at dir (DefaultStateDir() when empty).
func NewStore(dir string) *Store {
	if dir == "" {
		dir = DefaultStateDir()
	}
	return &Store{dir: dir}
}

func (s *Store) path() string { return filepath.Join(s.dir, stateFileName) }

// Load returns the current switch state. A missing file means disabled.
func (s *Store) Load() (State, error) {
	st, gone, err := s.load()
	// outside s.mu, as for every other notification
	s.notifyDevicesRevoked(gone)
	return st, err
}

// load is Load's body; gone are the device ids a reload found removed by another process.
func (s *Store) load() (State, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fi, err := os.Stat(s.path())
	if errors.Is(err, os.ErrNotExist) {
		gone := s.goneLocked(nil)
		s.cached, s.loaded = State{}, true
		s.modTime, s.size = time.Time{}, 0
		return State{}, gone, nil
	}
	if err != nil {
		return State{}, nil, err
	}
	if s.loaded && fi.ModTime().Equal(s.modTime) && fi.Size() == s.size {
		return s.cached, nil, nil
	}
	b, err := os.ReadFile(s.path())
	if err != nil {
		return State{}, nil, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		// A corrupt switch file fails CLOSED (feature off), never open.
		return State{}, nil, fmt.Errorf("aiagent state: %w", err)
	}
	gone := s.goneLocked(st.Devices)
	s.cached, s.loaded, s.modTime, s.size = st, true, fi.ModTime(), fi.Size()
	return st, gone, nil
}

// goneLocked records now as the known device list and returns the ids that were known and are not in now.
func (s *Store) goneLocked(now []DeviceToken) []string {
	var gone []string
	if s.knownOK {
		gone = devicesGone(s.known, now)
	}
	s.known, s.knownOK = append([]DeviceToken(nil), now...), true
	return gone
}

// Enabled reports whether the feature is on; any read error counts as off.
func (s *Store) Enabled() bool {
	st, err := s.Load()
	return err == nil && st.Enabled && st.TokenHash != ""
}

// VerifyToken checks a presented admin token in constant time. It is false
// whenever the feature is off.
func (s *Store) VerifyToken(presented string) bool {
	id, ok := s.Identify(presented)
	return ok && id.Role == RoleAdmin
}

// Enable switches the feature on and mints a fresh token (returned once).
// Re-enabling an already-enabled box rotates the token.
func (s *Store) Enable(by string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	prev, _ := s.Load()
	sum := sha256.Sum256([]byte(token))
	// a new admin token also ends the phones the old one could have paired,
	// and the user tokens those phones made (devicegate.go)
	st := State{Users: prev.Users, Devices: prev.Devices, Enabled: true, TokenHash: hex.EncodeToString(sum[:]), ChangedAt: time.Now().UTC(), ChangedBy: by}
	adminPhones := map[string]bool{}
	for _, d := range prev.Devices {
		if d.UserID == "" {
			adminPhones[d.ID] = true
		}
	}
	if err := endTokensOf(&st, adminPhones); err != nil {
		return "", err
	}
	st.Devices = devicesWithout(st.Devices, "")
	if err := s.write(st); err != nil {
		return "", err
	}
	s.notifyDevicesRevoked(devicesGone(prev.Devices, st.Devices))
	return token, nil
}

// Disable switches the feature off and forgets the token hash.
func (s *Store) Disable(by string) error {
	prev, _ := s.Load()
	if err := s.write(State{Enabled: false, ChangedAt: time.Now().UTC(), ChangedBy: by}); err != nil {
		return err
	}
	s.notifyDevicesRevoked(devicesGone(prev.Devices, nil))
	return nil
}

func (s *Store) write(st State) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("aiagent state dir: %w", err)
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), s.path()); err != nil {
		return err
	}
	s.mu.Lock()
	s.loaded = false
	// This process wrote the list and tells the hook itself; a reload must not announce it again.
	s.known, s.knownOK = append([]DeviceToken(nil), st.Devices...), true
	s.mu.Unlock()
	return nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("aiagent token: %w", err)
	}
	return "kaw_" + base64.RawURLEncoding.EncodeToString(b), nil
}
