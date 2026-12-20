// internal/world/capabilities.go
//
// What a session can really do (ADR 0002): a small set of words derived from
// its CLI, adjusted by the admin per room. delegate's `needs` is checked
// against it, so work is not handed to a session that cannot do it.
package world

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
)

const capabilitiesFile = "capabilities.json"

// Capability words.
const (
	CapShell    = "shell"    // runs commands
	CapFiles    = "files"    // reads and writes its workspace
	CapVision   = "vision"   // reads reference pictures
	CapImage    = "image"    // makes pictures
	CapHandback = "handback" // can hand files back through the exchange
)

var validCaps = map[string]bool{CapShell: true, CapFiles: true, CapVision: true, CapImage: true, CapHandback: true}

// mainRoom names the main service's own room in capabilities.json.
const mainRoom = "main"

type capOverride struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

var capMu sync.Mutex

// baseCaps is what the CLI kind gives. Unknown kinds get nothing: unknown is
// not assumed to work.
func baseCaps(runtime string) []string {
	switch runtime {
	case "claudeCode":
		return []string{CapFiles, CapHandback, CapShell, CapVision}
	case "codexCli":
		return []string{CapFiles, CapHandback, CapImage, CapShell, CapVision}
	case "agyCli":
		return []string{CapFiles, CapHandback, CapShell, CapVision}
	}
	return []string{}
}

func (s *Service) capOverrides() map[string]capOverride {
	m := map[string]capOverride{}
	b, err := os.ReadFile(filepath.Join(s.Store.dir, capabilitiesFile))
	if err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func applyCaps(base []string, o capOverride) []string {
	set := map[string]bool{}
	for _, c := range base {
		set[c] = true
	}
	for _, c := range o.Add {
		if validCaps[c] {
			set[c] = true
		}
	}
	for _, c := range o.Remove {
		delete(set, c)
	}
	out := make([]string, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// roomOf names the room a session runs in, as capabilities.json keys it.
func (s *Service) roomOf(ss *Session) string {
	if ss.Owner == "" || ss.Owner == s.ownRoom() {
		return mainRoom
	}
	return ss.Owner
}

// capsFor are the capabilities of one session.
func (s *Service) capsFor(ss *Session, ov map[string]capOverride) []string {
	return applyCaps(baseCaps(ss.RuntimeType), ov[s.roomOf(ss)])
}

// spawnRuntime maps delegate's new_session agent to a runtime type ("" if
// the agent is not one aiagent opens).
func spawnRuntime(agent string) string {
	p, _ := normalizeSpawnProvider(agent)
	return map[string]string{"claude": "claudeCode", "codex": "codexCli", "agy": "agyCli"}[p]
}

// missingCaps are the needs a session lacks.
func missingCaps(have, needs []string) []string {
	h := map[string]bool{}
	for _, c := range have {
		h[c] = true
	}
	var miss []string
	for _, n := range needs {
		if !h[n] {
			miss = append(miss, n)
		}
	}
	return miss
}

// cleanNeeds validates the words; an unknown word is refused, not ignored.
func cleanNeeds(needs []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, n := range needs {
		n = strings.ToLower(strings.TrimSpace(n))
		if !validCaps[n] {
			return nil, ErrBadRequest("needs: " + n + " is not a capability (shell, files, vision, image, handback)")
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}

// pickByNeeds picks the first peer that is live, can take work and has every
// need; else says why none does.
func (s *Service) pickByNeeds(peers []Session, needs []string) (*Session, error) {
	ov := s.capOverrides()
	var reasons []string
	for i := range peers {
		ss := &peers[i]
		miss := missingCaps(s.capsFor(ss, ov), needs)
		switch {
		case len(miss) > 0:
			reasons = append(reasons, fmt.Sprintf("%s lacks %s", sessionLabel(ss), strings.Join(miss, ", ")))
		case !ss.reachable() && !ss.Resumable:
			reasons = append(reasons, sessionLabel(ss)+" cannot take a message now")
		case !ss.Live:
			reasons = append(reasons, sessionLabel(ss)+" is not running")
		default:
			return ss, nil
		}
	}
	msg := "no session can do " + strings.Join(needs, "+")
	if len(reasons) > 0 {
		msg += ": " + strings.Join(reasons, "; ")
	} else {
		msg += ": there is no other session; use new_session"
	}
	return nil, ErrConflict(msg)
}

// handleRoomCapabilities: POST /rooms/:room/capabilities {"add","remove"}
// (admin only; any other route set is not in userRoutes). Replaces the
// room's override; an empty body clears it.
func (s *Service) handleRoomCapabilities(c fiber.Ctx) error {
	room := strings.Clone(c.Params("room"))
	var b capOverride
	if err := c.Bind().Body(&b); err != nil {
		return s.fail(c, ErrBadRequest(`expected {"add": [...], "remove": [...]}`))
	}
	if room != mainRoom && !osUserRE.MatchString(room) {
		return s.fail(c, ErrBadRequest("room is main or an OS user name"))
	}
	for _, w := range append(append([]string{}, b.Add...), b.Remove...) {
		if !validCaps[w] {
			return s.fail(c, ErrBadRequest(w+" is not a capability (shell, files, vision, image, handback)"))
		}
	}
	return s.mutate(c, "aiagent.roomCapabilities", []string{room, strings.Join(b.Add, ","), strings.Join(b.Remove, ",")}, func() (any, error) {
		capMu.Lock()
		defer capMu.Unlock()
		m := s.capOverrides()
		if len(b.Add) == 0 && len(b.Remove) == 0 {
			delete(m, room)
		} else {
			m[room] = b
		}
		data, _ := json.MarshalIndent(m, "", "  ")
		if err := writeFileAtomic(filepath.Join(s.Store.dir, capabilitiesFile), data, 0o600); err != nil {
			return nil, err
		}
		return fiber.Map{"room": room, "override": m[room]}, nil
	})
}
