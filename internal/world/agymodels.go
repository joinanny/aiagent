// internal/world/agymodels.go
//
// The model choice the web offers for Antigravity (agy). The ids come from
// the CLI itself (`agy models`: id and label per line), read on the server,
// never from the browser, and never blocking a request.
package world

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"
)

var agyModelRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

const (
	agyModelsTTL     = 10 * time.Minute
	agyModelsTimeout = 8 * time.Second
	// a request with nothing cached waits this long for the first answer
	agyModelsColdWait = time.Second
)

// agyModelCache is usable as a zero value.
type agyModelCache struct {
	mu      sync.Mutex
	list    []CodexModel
	at      time.Time
	loading chan struct{}
}

// parseAgyModels reads `agy models` output: the first word of a line is the
// id, the rest its label. Lines whose id is not a plain model id are dropped
// (headers, notes, anything odd).
func parseAgyModels(out []byte) []CodexModel {
	list := []CodexModel{}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] == "id" || !agyModelRE.MatchString(f[0]) || seen[f[0]] {
			continue
		}
		seen[f[0]] = true
		label := strings.Trim(strings.TrimSpace(strings.Join(f[1:], " ")), `"`)
		list = append(list, CodexModel{f[0], firstNonEmpty(truncateRunes(label, 80), f[0])})
		if len(list) >= 64 {
			break
		}
	}
	return list
}

// AgyModels is the cached model list of the agy CLI, [] when it is missing,
// signed out or offline. A stale list is served while a refresh runs in the
// background; only the very first call waits, and only briefly.
func (c *Collector) AgyModels() []CodexModel {
	m := &c.agyModels
	m.mu.Lock()
	fresh := !m.at.IsZero() && time.Since(m.at) < agyModelsTTL
	if !fresh && m.loading == nil {
		done := make(chan struct{})
		m.loading = done
		go func() {
			list := c.readAgyModels()
			m.mu.Lock()
			m.list, m.at, m.loading = list, time.Now(), nil
			m.mu.Unlock()
			close(done)
		}()
	}
	loading, cold := m.loading, m.at.IsZero()
	m.mu.Unlock()
	if cold && loading != nil {
		select {
		case <-loading:
		case <-time.After(agyModelsColdWait):
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]CodexModel{}, m.list...)
}

func (c *Collector) readAgyModels() []CodexModel {
	bin := agyBin()
	if bin == "" {
		return []CodexModel{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), agyModelsTimeout)
	defer cancel()
	out, err := c.Runner.Run(ctx, bin, "models")
	if err != nil {
		return []CodexModel{}
	}
	return parseAgyModels(out)
}
