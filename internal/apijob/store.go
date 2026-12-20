// Package apijob runs one-shot, read-only research and review jobs as
// `claude -p`, billed to an Anthropic API key the admin sets in the web, or to
// the login subscription when no key is set. See docs/API_KEY_JOBS.md.
//
// The key is stored in <state dir>/api-jobs/key (0600 in a 0700 directory) and
// reaches Claude Code only through apiKeyHelper. It is never in an argv, the
// environment, a settings file, an error string, a log, a ledger or a result.
package apijob

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	HardMaxJobUSD   = 25.0
	HardMaxDailyUSD = 100.0
	HardMaxParallel = 4
	DefaultTimeout  = 20 * time.Minute
	MaxTimeout      = 60 * time.Minute
	MaxPromptBytes  = 200 << 10
)

var (
	models = map[string]bool{"opus": true, "sonnet": true, "haiku": true}

	ErrDailyCap = errors.New("the daily cap for API-key jobs is used up")
	ErrBusy     = errors.New("too many research jobs are running; try again when one has finished")
)

// ValidModel reports whether m is one of opus, sonnet, haiku.
func ValidModel(m string) bool { return models[m] }

// Config is what the admin sets.
type Config struct {
	PerJobUSD     float64 `json:"perJobUsd"`
	DailyCapUSD   float64 `json:"dailyCapUsd"`
	MaxConcurrent int     `json:"maxConcurrent"`
	Model         string  `json:"model"`
}

func defaultConfig() Config {
	return Config{PerJobUSD: 5, DailyCapUSD: 20, MaxConcurrent: 2, Model: "opus"}
}

func (c Config) validate() error {
	switch {
	case c.PerJobUSD <= 0 || c.PerJobUSD > HardMaxJobUSD:
		return fmt.Errorf("per-job budget must be above 0 and at most %g USD", HardMaxJobUSD)
	case c.DailyCapUSD <= 0 || c.DailyCapUSD > HardMaxDailyUSD:
		return fmt.Errorf("daily cap must be above 0 and at most %g USD", HardMaxDailyUSD)
	case c.MaxConcurrent < 1 || c.MaxConcurrent > HardMaxParallel:
		return fmt.Errorf("concurrent jobs must be 1 to %d", HardMaxParallel)
	case !models[c.Model]:
		return errors.New("model must be opus, sonnet or haiku")
	}
	return nil
}

// Store is the api-jobs directory inside the service's state directory.
type Store struct {
	Dir string // <state dir>/api-jobs
}

// Open returns the store of stateDir. With create it makes the directory
// (0700); without, a missing store is an error: this service does not run
// research jobs (a room's instance never has one).
func Open(stateDir string, create bool) (*Store, error) {
	d := filepath.Join(stateDir, "api-jobs")
	if create {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	} else if st, err := os.Stat(d); err != nil || !st.IsDir() {
		return nil, errors.New("research jobs are not enabled here: only the admin service's own sessions can run them (docs/API_KEY_JOBS.md)")
	}
	return &Store{Dir: d}, nil
}

// StateDir is the directory the store lives in.
func (s *Store) StateDir() string { return filepath.Dir(s.Dir) }

// Config reads the settings, with defaults for what is missing or invalid.
func (s *Store) Config() Config {
	c := defaultConfig()
	if b, err := os.ReadFile(filepath.Join(s.Dir, "config.json")); err == nil {
		var got Config
		if json.Unmarshal(b, &got) == nil && got.validate() == nil {
			c = got
		}
	}
	return c
}

// SetConfig validates and stores the settings.
func (s *Store) SetConfig(c Config) error {
	if err := c.validate(); err != nil {
		return err
	}
	b, _ := json.Marshal(c)
	return writeAtomic(filepath.Join(s.Dir, "config.json"), b, 0o600)
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// ResolveDir returns dir with symlinks resolved, when it is a directory inside
// root (also resolved). Both must be absolute; root may not be "/".
func ResolveDir(root, dir string) (string, error) {
	r, err := resolveRoot(root)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("the folder must be an absolute path")
	}
	d, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errors.New("the folder does not exist")
	}
	rel, err := filepath.Rel(r, d)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("the folder is outside the workspace")
	}
	if st, err := os.Stat(d); err != nil || !st.IsDir() {
		return "", errors.New("not a folder")
	}
	return d, nil
}

func resolveRoot(root string) (string, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) == string(filepath.Separator) {
		return "", errors.New("the workspace must be an absolute path other than /")
	}
	r, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errors.New("the workspace does not exist")
	}
	if strings.ContainsAny(r, ",\n\r'") {
		return "", errors.New("the workspace path has a character jobs cannot use")
	}
	return r, nil
}

func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
