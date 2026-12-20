// internal/world/origin_counts.go
//
// How many commands each session was sent, split by who sent them: a person
// (human) or the PM agent (pm). Counters only, never the text of a message.
//
// The file is written behind the send path, like the usage ledger, so a send
// never waits for the disk, and a corrupt file starts the count empty.
package world

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	originCountsFile = "origin-counts.json"
	// originCountsDays is how long a session with no new commands is kept.
	originCountsDays = 90

	// The two origins a counted command can have. An empty origin is never
	// counted (a message the server cannot attribute to a person or the PM).
	originHuman = "human"
	originPM    = "pm"
)

// originNow is the clock the retention rule reads. Tests replace it.
var originNow = time.Now

// CommandCounts is the Session field: commands sent to one session by a
// person and by the PM. It is omitted from the JSON when both are zero.
type CommandCounts struct {
	Human int `json:"human"`
	PM    int `json:"pm"`
}

// originEntry is one session's counters on disk.
type originEntry struct {
	Human   int       `json:"human"`
	PM      int       `json:"pm"`
	Updated time.Time `json:"updated"`
}

// originCounts keeps the counters in memory and writes them behind the send
// path. Writes are coalesced: one writer goroutine at a time, always saving the
// latest state. A nil *originCounts counts nothing and reads as zero.
type originCounts struct {
	path string

	mu      sync.Mutex
	cond    *sync.Cond
	entries map[string]originEntry
	// offset is how far the dispatch log has been read (dispatch_log.go): a cheap
	// way to avoid re-reading. lastT is the newest dispatch time counted: the
	// guarantee that no line is counted twice, even after the log is truncated
	// or the offset is lost. Both are saved with the counts.
	offset int64
	lastT  int64
	dirty  bool
	saving bool
}

// originFile is origin-counts.json: the counts and the dispatch log position.
type originFile struct {
	Sessions       map[string]originEntry `json:"sessions"`
	DispatchOffset int64                  `json:"dispatchOffset"`
	DispatchLastT  int64                  `json:"dispatchLastT"`
}

// dispatchMark returns how far the dispatch log has been read and the newest
// dispatch time counted.
func (c *originCounts) dispatchMark() (offset, lastT int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.offset, c.lastT
}

// setDispatchMark moves the dispatch log position and saves it with the counts.
func (c *originCounts) setDispatchMark(offset, lastT int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offset == offset && c.lastT == lastT {
		return
	}
	c.offset, c.lastT = offset, lastT
	c.markDirtyLocked()
}

// markDirtyLocked asks the writer to save, starting it if it is idle. The caller
// holds c.mu.
func (c *originCounts) markDirtyLocked() {
	c.dirty = true
	if !c.saving {
		c.saving = true
		go c.saveLoop()
	}
}

func newOriginCounts(stateDir string) *originCounts {
	c := &originCounts{path: filepath.Join(stateDir, originCountsFile), entries: map[string]originEntry{}}
	c.cond = sync.NewCond(&c.mu)
	c.load()
	return c
}

// load reads the file. A missing or corrupt file means an empty count.
func (c *originCounts) load() {
	b, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var f originFile
	if err := json.Unmarshal(b, &f); err != nil {
		log.Printf("origin counts: %s is corrupt, starting empty: %v", c.path, err)
		return
	}
	c.offset, c.lastT = f.DispatchOffset, f.DispatchLastT
	for id, e := range f.Sessions {
		if e.Human >= 0 && e.PM >= 0 {
			c.entries[id] = e
		}
	}
	c.pruneLocked(originNow())
}

// pruneLocked drops sessions with no command for originCountsDays. The caller
// holds c.mu.
func (c *originCounts) pruneLocked(now time.Time) {
	cutoff := now.Add(-originCountsDays * 24 * time.Hour)
	for id, e := range c.entries {
		if e.Updated.Before(cutoff) {
			delete(c.entries, id)
		}
	}
}

// Add counts one command sent to session id by origin. Unknown origins and
// empty ids are ignored. The write happens later, in the background.
func (c *originCounts) Add(id, origin string) {
	if c == nil || id == "" || (origin != originHuman && origin != originPM) {
		return
	}
	// The id may be fiber's c.Params("id"), a string over the request buffer
	// that the next request overwrites. A map key must own its bytes.
	id = strings.Clone(id)
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[id]
	if origin == originHuman {
		e.Human++
	} else {
		e.PM++
	}
	e.Updated = originNow().UTC()
	c.entries[id] = e
	c.markDirtyLocked()
}

// Get returns the human and PM counts for one session.
func (c *originCounts) Get(id string) (human, pm int) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[id]
	return e.Human, e.PM
}

// wait blocks until no write is in progress. Tests use it before the temp
// directory goes away.
func (c *originCounts) wait() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.saving {
		c.cond.Wait()
	}
}

// saveLoop writes while there is something new to write. The disk I/O happens
// outside c.mu, so Add never waits for it.
func (c *originCounts) saveLoop() {
	for {
		c.mu.Lock()
		if !c.dirty {
			c.saving = false
			c.cond.Broadcast()
			c.mu.Unlock()
			return
		}
		c.dirty = false
		c.pruneLocked(originNow())
		b, err := marshalOriginFile(originFile{Sessions: c.entries, DispatchOffset: c.offset, DispatchLastT: c.lastT})
		c.mu.Unlock()
		if err == nil {
			err = writeAtomicFile(c.path, b)
		}
		if err != nil {
			log.Printf("origin counts: write: %v", err)
		}
	}
}

// originMarshal encodes origin-counts.json. Tests replace it.
var originMarshal = func(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }

// marshalOriginFile encodes the file and turns a panic in the encoder into an
// error: a save runs on its own goroutine, where a panic would end the whole
// service, and the counts are not worth that.
func marshalOriginFile(f originFile) (b []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			b, err = nil, fmt.Errorf("encode panicked: %v", r)
		}
	}()
	return originMarshal(f)
}

// writeAtomicFile replaces the file through a temp file in the same directory,
// so a crash leaves either the old or the new content, never half. It is 0600.
func writeAtomicFile(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("state dir: %w", err)
	}
	var rb [6]byte
	_, _ = rand.Read(rb[:])
	tmp := filepath.Join(dir, "tmp-"+hex.EncodeToString(rb[:])+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("temp file: %w", err)
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace origin counts: %w", err)
	}
	return nil
}

// originCounter returns the collector's counter, opened on first use from the
// state dir. It is nil when the collector has no state dir (counting is off).
func (c *Collector) originCounter() *originCounts {
	c.originsOnce.Do(func() {
		if c.StateDir != "" {
			c.origins = newOriginCounts(c.StateDir)
		}
	})
	return c.origins
}

// countOrigin counts one successful command and drops the cached snapshot, so
// the next sessions list shows the new number at once.
func (c *Collector) countOrigin(id, origin string) {
	if c.originCounter() == nil {
		return
	}
	c.origins.Add(id, origin)
	c.invalidate()
}

// commandCounts is the Session.Commands value for one session, nil when no
// command was counted.
func (c *Collector) commandCounts(id string) *CommandCounts {
	h, p := c.originCounter().Get(id)
	if h == 0 && p == 0 {
		return nil
	}
	return &CommandCounts{Human: h, PM: p}
}
