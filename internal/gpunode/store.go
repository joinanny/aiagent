// Package gpunode serves a GPU box to a small team over MCP: one admin token,
// one gpu_ token per user, and tools to see the node and (later) train and
// deploy within licence caps. See docs/GPUNODE.md.
package gpunode

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Role is what a token may do.
type Role string

const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"
)

// Identity is who presented a token.
type Identity struct {
	Role   Role
	UserID string
	Name   string
}

// User is one team member. Only the SHA-256 of the token is kept.
type User struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"createdAt"`
	RevokedAt time.Time `json:"revokedAt,omitzero"`
	Quota     Quota     `json:"quota,omitzero"`
}

// Quota is what the admin lets a user spend. A zero quota allows nothing, so
// a new user cannot train until the admin sets one. GPU minutes cover training
// and deploy wall time; VRAMMiB caps the sum a user holds at once; Images
// counts predictions through deploy endpoints.
type Quota struct {
	GPUMinutes int  `json:"gpuMinutes"`
	VRAMMiB    int  `json:"vramMiB"`
	Images     int  `json:"images"`
	Paused     bool `json:"paused,omitempty"`
}

// QuotaChange sets only the fields that are not nil.
type QuotaChange struct {
	GPUMinutes, VRAMMiB, Images *int
	Paused                      *bool
}

func (u User) active() bool { return u.RevokedAt.IsZero() }

type storeFile struct {
	AdminHash string `json:"adminHash,omitempty"`
	Users     []User `json:"users"`
}

// Store keeps the token hashes in one 0600 JSON file. The running server and
// the CLI share the file, so every call reads it again first (it is small).
type Store struct {
	path string
	mu   sync.Mutex
	st   storeFile
	raw  []byte // the bytes st was last read from or written as
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

// OpenStore loads path, or starts empty when it does not exist yet.
func OpenStore(path string) (*Store, error) {
	s := &Store{path: path}
	if err := s.refresh(); err != nil {
		return nil, err
	}
	return s, nil
}

// refresh rereads the file when another process changed it. Callers hold s.mu
// (or own s exclusively).
func (s *Store) refresh() error {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.st, s.raw = storeFile{}, nil
		return nil
	}
	if err != nil {
		return fmt.Errorf("open token store: %w", err)
	}
	if bytes.Equal(b, s.raw) {
		return nil
	}
	var st storeFile
	if err := json.Unmarshal(b, &st); err != nil {
		return fmt.Errorf("parse token store %s: %w", s.path, err)
	}
	s.st, s.raw = st, b
	return nil
}

func newSecret(prefix string) (token string, hash string, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", err
	}
	token = prefix + base64.RawURLEncoding.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:]), nil
}

func hashMatches(storedHex string, presented [32]byte) bool {
	want, err := hex.DecodeString(storedHex)
	return err == nil && len(want) == len(presented) && subtle.ConstantTimeCompare(want, presented[:]) == 1
}

// InitAdmin makes the admin token and returns it; it is shown once. It fails
// when an admin token already exists, so a typo cannot lock the owner out.
func (s *Store) InitAdmin() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return "", err
	}
	if s.st.AdminHash != "" {
		return "", errors.New("admin token already exists")
	}
	tok, h, err := newSecret("gpa_")
	if err != nil {
		return "", err
	}
	s.st.AdminHash = h
	if err := s.save(); err != nil {
		s.st.AdminHash = ""
		return "", err
	}
	return tok, nil
}

// RotateAdmin makes a new admin token, replacing the old one (if any) at
// once, and returns it; it is shown once. Users and quotas stay. A running
// server rereads the file on the next request, so the old token stops working
// there too.
func (s *Store) RotateAdmin() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return "", err
	}
	tok, h, err := newSecret("gpa_")
	if err != nil {
		return "", err
	}
	old := s.st.AdminHash
	s.st.AdminHash = h
	if err := s.save(); err != nil {
		s.st.AdminHash = old
		return "", err
	}
	return tok, nil
}

// AddUser makes a user token and returns it; it is shown once.
func (s *Store) AddUser(name string) (string, User, error) {
	if !nameRE.MatchString(name) {
		return "", User{}, fmt.Errorf("name %q: use 1-40 of a-z 0-9 . _ - starting with a letter or digit", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return "", User{}, err
	}
	for _, u := range s.st.Users {
		if u.active() && u.Name == name {
			return "", User{}, fmt.Errorf("user %q already exists", name)
		}
	}
	tok, h, err := newSecret("gpu_")
	if err != nil {
		return "", User{}, err
	}
	idb := make([]byte, 6)
	if _, err := rand.Read(idb); err != nil {
		return "", User{}, err
	}
	u := User{ID: "u-" + hex.EncodeToString(idb), Name: name, Hash: h, CreatedAt: time.Now().UTC()}
	s.st.Users = append(s.st.Users, u)
	if err := s.save(); err != nil {
		s.st.Users = s.st.Users[:len(s.st.Users)-1]
		return "", User{}, err
	}
	return tok, u, nil
}

// Revoke ends a user's token at once.
func (s *Store) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return err
	}
	for i := range s.st.Users {
		if s.st.Users[i].ID == id && s.st.Users[i].active() {
			s.st.Users[i].RevokedAt = time.Now().UTC()
			return s.save()
		}
	}
	return fmt.Errorf("no active user %q", id)
}

// Users lists every user, revoked ones included, without hashes.
func (s *Store) Users() []User {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refresh() // on a read error, list what was last known
	out := make([]User, 0, len(s.st.Users))
	for _, u := range s.st.Users {
		u.Hash = ""
		out = append(out, u)
	}
	return out
}

// Identify names the holder of a token; ok is false for an unknown or revoked token.
func (s *Store) Identify(presented string) (Identity, bool) {
	if presented == "" {
		return Identity{}, false
	}
	sum := sha256.Sum256([]byte(presented))
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return Identity{}, false // an unreadable store refuses everyone
	}
	if s.st.AdminHash != "" && hashMatches(s.st.AdminHash, sum) {
		return Identity{Role: RoleAdmin, Name: "admin"}, true
	}
	for _, u := range s.st.Users {
		if u.active() && hashMatches(u.Hash, sum) {
			return Identity{Role: RoleUser, UserID: u.ID, Name: u.Name}, true
		}
	}
	return Identity{}, false
}

// save writes the file atomically with mode 0600. Callers hold s.mu.
func (s *Store) save() error {
	b, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".tokens-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return err
	}
	s.raw = b
	return nil
}

// Quota returns an active user's quota. The admin's workspace is not
// limited by a quota; only the card's VRAM budget holds it.
func (s *Store) Quota(userID string) (Quota, bool) {
	if userID == AdminWorkspace {
		return Quota{GPUMinutes: math.MaxInt32, VRAMMiB: math.MaxInt32, Images: math.MaxInt32}, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refresh()
	for _, u := range s.st.Users {
		if u.ID == userID && u.active() {
			return u.Quota, true
		}
	}
	return Quota{}, false
}

// SetQuota changes an active user's quota, found by id or name, and returns the new one.
func (s *Store) SetQuota(idOrName string, c QuotaChange) (User, error) {
	for _, v := range []*int{c.GPUMinutes, c.VRAMMiB, c.Images} {
		if v != nil && *v < 0 {
			return User{}, errors.New("quota values must be 0 or more")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return User{}, err
	}
	for i := range s.st.Users {
		u := &s.st.Users[i]
		if !u.active() || (u.ID != idOrName && u.Name != idOrName) {
			continue
		}
		old := u.Quota
		if c.GPUMinutes != nil {
			u.Quota.GPUMinutes = *c.GPUMinutes
		}
		if c.VRAMMiB != nil {
			u.Quota.VRAMMiB = *c.VRAMMiB
		}
		if c.Images != nil {
			u.Quota.Images = *c.Images
		}
		if c.Paused != nil {
			u.Quota.Paused = *c.Paused
		}
		if err := s.save(); err != nil {
			u.Quota = old
			return User{}, err
		}
		out := *u
		out.Hash = ""
		return out, nil
	}
	return User{}, fmt.Errorf("no active user %q", idOrName)
}
