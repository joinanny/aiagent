package apijob

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Providers an API key can belong to.
const (
	ProviderAnthropic = "anthropic"
	ProviderOpenAI    = "openai"
	ProviderGoogle    = "google"
	ProviderDeepSeek  = "deepseek"
	ProviderOther     = "other"
)

// Providers lists them in the order the web shows them.
var Providers = []string{ProviderAnthropic, ProviderOpenAI, ProviderGoogle, ProviderDeepSeek, ProviderOther}

// ValidProvider reports whether p is one of Providers.
func ValidProvider(p string) bool {
	for _, x := range Providers {
		if x == p {
			return true
		}
	}
	return false
}

// HasRunner is whether jobs can run on a provider's key. Only Anthropic: the
// other CLIs have no documented read-only, budget-capped headless mode that
// keeps the key off the command line (docs/API_KEY_JOBS.md, "Providers").
func HasRunner(p string) bool { return p == ProviderAnthropic }

// ErrNoRunner is returned when a job asks for a provider that has no runner.
var ErrNoRunner = errors.New("this provider's key is stored, but no job runner exists for it yet (see docs/API_KEY_JOBS.md)")

const (
	MaxLabelRunes = 60
	MaxKeys       = 50
)

var (
	tokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	idRE    = regexp.MustCompile(`^[0-9a-f]{16}$`)

	ErrKeyNotFound = errors.New("no such key")
	errDuplicate   = errors.New("this key is already stored")
)

type shape struct {
	prefix   string
	min, max int
	token    bool // only [A-Za-z0-9_-] after the prefix
	name     string
}

var shapes = map[string]shape{
	ProviderAnthropic: {"sk-ant-", 60, 300, true, "an Anthropic API key"},
	ProviderOpenAI:    {"sk-", 40, 300, true, "an OpenAI API key"},
	ProviderGoogle:    {"AIza", 30, 100, true, "a Google API key"},
	ProviderDeepSeek:  {"sk-", 20, 200, true, "a DeepSeek API key"},
	ProviderOther:     {"", 16, 300, false, "an API key"},
}

// ValidateProviderKey checks the shape of a key for a provider. Its errors
// never carry the key.
func ValidateProviderKey(provider, k string) error {
	sh, ok := shapes[provider]
	if !ok {
		return errors.New("unknown provider")
	}
	switch {
	case sh.prefix != "" && !strings.HasPrefix(k, sh.prefix):
		return fmt.Errorf("not %s (it starts with %s)", sh.name, sh.prefix)
	case (provider == ProviderOpenAI || provider == ProviderDeepSeek) && strings.HasPrefix(k, "sk-ant-"):
		return fmt.Errorf("this looks like an Anthropic key, not %s", sh.name)
	case len(k) < sh.min || len(k) > sh.max:
		return fmt.Errorf("%s is %d to %d characters", sh.name, sh.min, sh.max)
	}
	if sh.token {
		if !tokenRE.MatchString(k) {
			return errors.New("the key has a space, a line break or another character a key never has")
		}
		return nil
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return errors.New("the key has a space, a line break or another character a key never has")
		}
	}
	return nil
}

// ValidateKey checks an Anthropic key (the v1.32.17 entry point).
func ValidateKey(k string) error { return ValidateProviderKey(ProviderAnthropic, k) }

// ValidateLabel trims and checks a free-text label (at most 60 characters, no
// control characters).
func ValidateLabel(l string) (string, error) {
	l = strings.TrimSpace(l)
	if utf8.RuneCountInString(l) > MaxLabelRunes {
		return "", fmt.Errorf("the label is at most %d characters", MaxLabelRunes)
	}
	for _, r := range l {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("the label has a control character")
		}
	}
	return l, nil
}

// KeyInfo is what the API and the web may show of a key: never the secret.
type KeyInfo struct {
	ID       string    `json:"id"`
	Provider string    `json:"provider"`
	Label    string    `json:"label"`
	Last4    string    `json:"last4"`
	AddedAt  time.Time `json:"addedAt"`
}

// index is keys/index.json: metadata only. The secret of entry ID is the file
// keys/ID (0600, the key and nothing else), which is also the file Claude
// Code's apiKeyHelper cats.
type index struct {
	Entries []KeyInfo         `json:"entries"`
	Active  map[string]string `json:"active"` // provider -> key id
}

func (s *Store) keysDir() string             { return filepath.Join(s.Dir, "keys") }
func (s *Store) secretPath(id string) string { return filepath.Join(s.keysDir(), id) }

func (s *Store) legacyKeyPath() string { return filepath.Join(s.Dir, "key") }

// withKeys runs fn on the index under an exclusive flock and writes it back
// when fn succeeds. It first migrates the v1.32.17 single key file.
func (s *Store) withKeys(fn func(*index) error) error {
	if err := os.MkdirAll(s.keysDir(), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(s.Dir, "keys.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	path := filepath.Join(s.keysDir(), "index.json")
	ix := index{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &ix)
	}
	if ix.Active == nil {
		ix.Active = map[string]string{}
	}
	dirty := s.migrateLegacy(&ix)
	if err := fn(&ix); err != nil {
		if dirty {
			_ = s.saveIndex(path, &ix)
		}
		return err
	}
	return s.saveIndex(path, &ix)
}

func (s *Store) saveIndex(path string, ix *index) error {
	sort.SliceStable(ix.Entries, func(i, j int) bool { return ix.Entries[i].AddedAt.Before(ix.Entries[j].AddedAt) })
	b, _ := json.Marshal(ix)
	return writeAtomic(path, b, 0o600)
}

// migrateLegacy moves the single key file of v1.32.17 into the list as the
// first, active Anthropic entry. The key is never printed. The old file is
// removed only after the new one is on disk.
func (s *Store) migrateLegacy(ix *index) bool {
	b, err := os.ReadFile(s.legacyKeyPath())
	if err != nil {
		return false
	}
	k := strings.TrimSpace(string(b))
	if ValidateKey(k) != nil {
		return false // left alone, not shown
	}
	id := newKeyID()
	if os.MkdirAll(s.keysDir(), 0o700) != nil || writeAtomic(s.secretPath(id), []byte(k), 0o600) != nil {
		return false
	}
	ix.Entries = append(ix.Entries, KeyInfo{ID: id, Provider: ProviderAnthropic, Label: "migrated", Last4: k[len(k)-4:], AddedAt: time.Now().UTC()})
	if ix.Active[ProviderAnthropic] == "" {
		ix.Active[ProviderAnthropic] = id
	}
	// Persist the index before the old file goes, so a crash loses nothing.
	if s.saveIndex(filepath.Join(s.keysDir(), "index.json"), ix) != nil {
		return false
	}
	_ = os.Remove(s.legacyKeyPath())
	return true
}

func newKeyID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func (ix *index) find(id string) int {
	for i, e := range ix.Entries {
		if e.ID == id {
			return i
		}
	}
	return -1
}

func (s *Store) readSecret(id string) string {
	if !idRE.MatchString(id) {
		return ""
	}
	b, err := os.ReadFile(s.secretPath(id))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// AddKey validates and stores a key and returns its entry. The first key of a
// provider becomes the active one.
func (s *Store) AddKey(provider, label, key string) (KeyInfo, error) {
	if !ValidProvider(provider) {
		return KeyInfo{}, errors.New("unknown provider")
	}
	if err := ValidateProviderKey(provider, key); err != nil {
		return KeyInfo{}, err
	}
	label, err := ValidateLabel(label)
	if err != nil {
		return KeyInfo{}, err
	}
	var out KeyInfo
	err = s.withKeys(func(ix *index) error {
		if len(ix.Entries) >= MaxKeys {
			return fmt.Errorf("at most %d keys can be stored", MaxKeys)
		}
		for _, e := range ix.Entries {
			if e.Provider == provider && s.readSecret(e.ID) == key {
				return errDuplicate
			}
		}
		id := newKeyID()
		if err := writeAtomic(s.secretPath(id), []byte(key), 0o600); err != nil {
			return errors.New("could not store the key")
		}
		out = KeyInfo{ID: id, Provider: provider, Label: label, Last4: key[len(key)-4:], AddedAt: time.Now().UTC()}
		ix.Entries = append(ix.Entries, out)
		if ix.Active[provider] == "" {
			ix.Active[provider] = id
		}
		return nil
	})
	return out, err
}

// RemoveKeyByID deletes an entry. If it was the active one of its provider the
// provider goes back to the login subscription: another key is never promoted
// silently, because that would change what is billed.
func (s *Store) RemoveKeyByID(id string) error {
	if !idRE.MatchString(id) {
		return ErrKeyNotFound
	}
	return s.withKeys(func(ix *index) error {
		i := ix.find(id)
		if i < 0 {
			return ErrKeyNotFound
		}
		e := ix.Entries[i]
		if err := os.Remove(s.secretPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("could not remove the key file")
		}
		ix.Entries = append(ix.Entries[:i], ix.Entries[i+1:]...)
		if ix.Active[e.Provider] == id {
			delete(ix.Active, e.Provider)
		}
		return nil
	})
}

// SetActive marks an entry as the one jobs of its provider use.
func (s *Store) SetActive(id string) error {
	if !idRE.MatchString(id) {
		return ErrKeyNotFound
	}
	return s.withKeys(func(ix *index) error {
		i := ix.find(id)
		if i < 0 {
			return ErrKeyNotFound
		}
		ix.Active[ix.Entries[i].Provider] = id
		return nil
	})
}

// Keys lists the entries (no secrets) and the active id per provider.
func (s *Store) Keys() ([]KeyInfo, map[string]string) {
	var es []KeyInfo
	act := map[string]string{}
	_ = s.withKeys(func(ix *index) error {
		es = append([]KeyInfo(nil), ix.Entries...)
		for k, v := range ix.Active {
			act[k] = v
		}
		return nil
	})
	return es, act
}

// pick resolves the key a job uses: the given id, or the active one of the
// provider. ok is false when there is none (the job uses the login).
func (s *Store) pick(provider, id string) (info KeyInfo, ok bool, err error) {
	es, act := s.Keys()
	if id == "" {
		id = act[provider]
	} else if !idRE.MatchString(id) {
		return KeyInfo{}, false, ErrKeyNotFound
	}
	if id == "" {
		return KeyInfo{}, false, nil
	}
	for _, e := range es {
		if e.ID == id {
			if e.Provider != provider {
				return KeyInfo{}, false, errors.New("that key belongs to another provider")
			}
			if s.readSecret(id) == "" {
				return KeyInfo{}, false, errors.New("the key file is missing")
			}
			return e, true, nil
		}
	}
	return KeyInfo{}, false, ErrKeyNotFound
}

// secrets returns every stored key value, for redaction.
func (s *Store) secrets() []string {
	es, _ := s.Keys()
	var out []string
	for _, e := range es {
		if k := s.readSecret(e.ID); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// KeyPath is the secret file of the active Anthropic key ("" when none).
func (s *Store) KeyPath() string {
	if e, ok, _ := s.pick(ProviderAnthropic, ""); ok {
		return s.secretPath(e.ID)
	}
	return ""
}

func (s *Store) key() string {
	if e, ok, _ := s.pick(ProviderAnthropic, ""); ok {
		return s.readSecret(e.ID)
	}
	return ""
}

// SetKey is the v1.32.17 call: it replaces the active Anthropic key with k.
func (s *Store) SetKey(k string) error {
	if err := ValidateKey(k); err != nil {
		return err
	}
	_, act := s.Keys()
	old := act[ProviderAnthropic]
	e, err := s.AddKey(ProviderAnthropic, "", k)
	if err != nil {
		if errors.Is(err, errDuplicate) {
			es, _ := s.Keys()
			for _, x := range es {
				if x.Provider == ProviderAnthropic && s.readSecret(x.ID) == k {
					return s.SetActive(x.ID)
				}
			}
		}
		return err
	}
	if err := s.SetActive(e.ID); err != nil {
		return err
	}
	if old != "" {
		_ = s.RemoveKeyByID(old)
	}
	return nil
}

// RemoveKey removes the active Anthropic key; with none it does nothing.
func (s *Store) RemoveKey() error {
	_, act := s.Keys()
	if id := act[ProviderAnthropic]; id != "" {
		return s.RemoveKeyByID(id)
	}
	return nil
}

// KeyStatus is whether an active Anthropic key is set and its last four characters.
func (s *Store) KeyStatus() (bool, string) {
	if e, ok, _ := s.pick(ProviderAnthropic, ""); ok {
		return true, e.Last4
	}
	return false, ""
}
