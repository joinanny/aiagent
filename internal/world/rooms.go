// internal/world/rooms.go
//
// User rooms and Business Mode. Each room starts its initial Claude session
// with the admin's configured claudeNew default written to /run/aiagent-room/model
// (read by agent-loop.sh). Automatic weekly-usage model downgrade is gone:
// rooms are never restarted or switched on quota readings.
//
// When Business Mode is enabled for a given AI provider, users may manage their
// own login and choose their own model for that provider; otherwise only the
// admin can change models and only a short allowlist of slash commands may be
// typed into a user's agent.
package world

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gofiber/fiber/v3"
)

const (
	roomsFile     = "rooms.json"
	weeklyMinutes = 10080
)

// BusinessPolicy controls whether room users can sign into their own AI
// accounts and choose their own model per provider (Claude, Codex,
// Gemini/Antigravity). When disabled (overall or per provider), rooms fall
// back to the admin's shared account and default model.
type BusinessPolicy struct {
	Enabled bool `json:"enabled"`
	Claude  bool `json:"claude"`
	Codex   bool `json:"codex"`
	Agy     bool `json:"agy"`
}

// Allows reports whether Business Mode allows users to manage their own login
// and choose their own model for provider.
func (b BusinessPolicy) Allows(provider string) bool {
	if !b.Enabled {
		return false
	}
	switch provider {
	case "claude":
		return b.Claude
	case "codex":
		return b.Codex
	case "agy", "gemini":
		return b.Agy
	}
	return false
}

// RoomPolicy holds the admin's Business Mode settings for user rooms. Legacy
// weekly auto-downgrade fields in older rooms.json files are ignored on load.
type RoomPolicy struct {
	Business BusinessPolicy `json:"business"`
}

func (s *Service) loadRoomPolicy() RoomPolicy {
	var p RoomPolicy
	if b, err := os.ReadFile(filepath.Join(s.Store.dir, roomsFile)); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	return p
}

// businessForUser returns the active BusinessPolicy for a non-admin caller.
func (s *Service) businessForUser(_ Identity) BusinessPolicy {
	if p := s.loadRoomPolicy().Business; p.Enabled {
		return p
	}
	if s.Collector != nil && s.Collector.IsUserRoom {
		return roomBusiness()
	}
	return BusinessPolicy{}
}

func (s *Service) saveRoomPolicy(p RoomPolicy) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.Store.dir, roomsFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.Store.dir, roomsFile))
}

// weeklyUsage is the freshest actual 7-day reading of this service and the
// rooms, reported for visibility only (never used to switch models).
func (s *Service) weeklyUsage(ctx context.Context) (float64, bool) {
	var best *Quota
	consider := func(qs []Quota) {
		for i := range qs {
			q := &qs[i]
			if q.ProviderID != "anthropic" || q.WindowMinutes != weeklyMinutes || q.Confidence != "actual" || q.UsedPercent == nil || q.ObservedAt == nil {
				continue
			}
			if best == nil || q.ObservedAt.After(*best.ObservedAt) {
				best = q
			}
		}
	}
	consider(s.Collector.Snapshot(ctx).Quotas)
	for _, name := range s.roomNames() {
		consider(s.instance(ctx, name).quotas)
	}
	if best == nil {
		return 0, false
	}
	return *best.UsedPercent, true
}

func (s *Service) roomNames() []string {
	st, err := s.Store.Load()
	if err != nil {
		return nil
	}
	var out []string
	for _, u := range st.Users {
		if u.OSUser != "" && u.Hash != "" {
			out = append(out, u.OSUser)
		}
	}
	return out
}

func (o *OSUsers) modelPath() string    { return filepath.Join(o.ModelDir, "model") }
func (o *OSUsers) defaultsPath() string { return filepath.Join(o.ModelDir, "defaults.json") }
func (o *OSUsers) subagentModelPath() string {
	return filepath.Join(o.ModelDir, "subagent-model")
}
func (o *OSUsers) subagentCapPath() string {
	return filepath.Join(o.ModelDir, "subagent-cap")
}
func (o *OSUsers) compactWindowPath() string {
	return filepath.Join(o.ModelDir, "compact-window")
}
func (o *OSUsers) businessPath() string { return filepath.Join(o.ModelDir, "business.json") }
func (o *OSUsers) autoApprovePath() string {
	return filepath.Join(o.ModelDir, "autoapprove")
}

// roomFilesMu serializes the writes to /run/aiagent-room; each file goes
// through writeFileAtomic, which makes its own temp file.
var roomFilesMu sync.Mutex

func (s *Service) writeRoomModel(model string, defs ModelDefaults) {
	if s.OSUsers == nil || s.OSUsers.ModelDir == "" {
		return
	}
	if !modelIDRE.MatchString(model) {
		model = DefaultClaudeNewModel
	}
	roomFilesMu.Lock()
	defer roomFilesMu.Unlock()
	if err := writeFileAtomic(s.OSUsers.modelPath(), []byte(model+"\n"), 0o644); err != nil {
		log.Printf("room model: %v", err)
	}
	pol := s.LoadPolicy()
	// The small tier is what every room's Claude Code uses for its sub-agents
	// (CLAUDE_CODE_SUBAGENT_MODEL, set by packaging/agent-loop.sh at each
	// start). A call that names a model overrides it; this is the default.
	small := pol.Tiers.ClaudeSmall
	if !modelIDRE.MatchString(small) {
		small = DefaultClaudeSmallModel
	}
	if err := writeFileAtomic(s.OSUsers.subagentModelPath(), []byte(small+"\n"), 0o644); err != nil {
		log.Printf("room subagent model: %v", err)
	}
	// The cap ("" = off) goes next to it; the launcher then forces it on every
	// sub-agent. Always written, so turning the cap off empties the file.
	capModel := ""
	if modelIDRE.MatchString(pol.Tiers.ClaudeSubagentCap) {
		capModel = pol.Tiers.ClaudeSubagentCap
	}
	if err := writeFileAtomic(s.OSUsers.subagentCapPath(), []byte(capModel+"\n"), 0o644); err != nil {
		log.Printf("room subagent cap: %v", err)
	}
	// The context cap, the same way: empty = off.
	window := ""
	if compactWindowOK(pol.Tiers.ClaudeCompactWindow) {
		window = strconv.Itoa(pol.Tiers.ClaudeCompactWindow)
	}
	if err := writeFileAtomic(s.OSUsers.compactWindowPath(), []byte(window+"\n"), 0o644); err != nil {
		log.Printf("room context cap: %v", err)
	}
	if raw, err := json.Marshal(roomDefaults{ModelDefaults: defs, Tiers: &pol.Tiers, DeleteMergedBranches: pol.DeleteMergedBranches}); err != nil {
		log.Printf("room defaults: %v", err)
	} else if err := writeFileAtomic(s.OSUsers.defaultsPath(), append(raw, '\n'), 0o644); err != nil {
		log.Printf("room defaults: %v", err)
	}
}

func (s *Service) writeBusinessFile(b BusinessPolicy) {
	if s.OSUsers == nil || s.OSUsers.ModelDir == "" {
		return
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return
	}
	roomFilesMu.Lock()
	defer roomFilesMu.Unlock()
	if err := writeFileAtomic(s.OSUsers.businessPath(), append(raw, '\n'), 0o644); err != nil {
		log.Printf("room business: %v", err)
	}
}

// writeRoomAutoApprove publishes the admin's autoApproveStart switch to the
// launchers that start an agent outside spawnArgvForRole (packaging/agent-loop.sh
// for a room's Claude, packaging/agent-box.sh for Codex and Antigravity): "1" or
// "0". They read it at each start; a running session keeps its mode.
func (s *Service) writeRoomAutoApprove(on bool) {
	if s.OSUsers == nil || s.OSUsers.ModelDir == "" {
		return
	}
	v := "0\n"
	if on {
		v = "1\n"
	}
	roomFilesMu.Lock()
	defer roomFilesMu.Unlock()
	if err := writeFileAtomic(s.OSUsers.autoApprovePath(), []byte(v), 0o644); err != nil {
		log.Printf("room autoapprove: %v", err)
	}
}

func (s *Service) restartRoomsForBusiness(ctx context.Context) {
	o := s.OSUsers
	if o == nil || o.Runner == nil {
		return
	}
	for _, name := range s.roomNames() {
		uctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		out, err := o.Runner.Run(uctx, "systemctl", "restart", "aiagent-user-tmux@"+name+".service")
		cancel()
		if err != nil {
			log.Printf("room %s business restart: %s", name, truncateRunes(string(out), 200))
		}
	}
}

func (o *OSUsers) currentModel() (string, time.Time) {
	b, err := os.ReadFile(o.modelPath())
	if err != nil {
		return "", time.Time{}
	}
	fi, err := os.Stat(o.modelPath())
	if err != nil {
		return "", time.Time{}
	}
	return strings.TrimSpace(string(b)), fi.ModTime()
}

// StartRooms publishes the default room model and Business Mode files and
// starts the room helper loops. It never switches running rooms on quota usage.
func (s *Service) StartRooms(ctx context.Context) {
	if s.OSUsers == nil {
		return
	}
	pol := s.LoadPolicy()
	defs := pol.Defaults
	s.writeRoomModel(defs.ClaudeNew, defs)
	s.writeRoomAutoApprove(pol.AutoApproveStart)
	s.writeBusinessFile(s.loadRoomPolicy().Business)
	if err := s.publishOwnAccounts(s.ownAccountRooms()); err != nil {
		log.Printf("room own accounts: %v", err)
	}
	s.StartQuotaFeed(ctx)
	s.StartRoomCaptures(ctx)
	s.StartAdminList(ctx)
	s.StartRootClaudeKeeper(ctx)
}

// userCommands are the slash commands a user may type into their agent. The
// CLI completes and fuzzy-matches what is typed, so this is an allowlist: a
// list of forbidden ones would be walked around with "/mod".
var userCommands = map[string]bool{"/compact": true, "/clear": true, "/context": true, "/usage": true, "/rename": true}

// userText decides whether a user's message may reach their agent. It is
// applied in the gate (usertext.go) to every route that types a user's text
// into an agent, with or without --os-users.
func userText(msg string) bool {
	// what a terminal draws as nothing (spaces, controls, format characters,
	// a lone combining mark) is not a word before the command
	msg = strings.TrimLeftFunc(msg, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.M, r)
	})
	// "!" opens the CLI's shell mode, which runs a command with no agent in
	// between; "&" sends the work to a cloud session. Their full-width forms
	// are refused too: nothing a user needs starts with them.
	if strings.HasPrefix(msg, "!") || strings.HasPrefix(msg, "&") || strings.HasPrefix(msg, "！") || strings.HasPrefix(msg, "＆") || strings.HasPrefix(msg, "／") {
		return false
	}
	if !strings.HasPrefix(msg, "/") {
		return true
	}
	// Anything else that starts with "/" may be read as a command, a path
	// such as /home/x/file included (the CLI completes what is typed): only
	// the allowlist passes. A path goes after a word ("read /home/x/file");
	// the web's attachment lines always start with a label.
	word, _, _ := strings.Cut(msg, "\n")
	word = strings.Fields(word)[0]
	return userCommands[word]
}

func (s *Service) handleRooms(c fiber.Ctx) error {
	if s.OSUsers == nil {
		return hidden(c)
	}
	model, _ := s.OSUsers.currentModel()
	if model == "" {
		model = s.LoadPolicy().Defaults.ClaudeNew
	}
	m := fiber.Map{"policy": s.loadRoomPolicy(), "model": model}
	if w, ok := s.weeklyUsage(c.Context()); ok {
		m["weekly"] = w
	}
	return c.JSON(okEnv(m))
}

func (s *Service) handleSetRooms(c fiber.Ctx) error {
	if s.OSUsers == nil {
		return hidden(c)
	}
	var p RoomPolicy
	if err := c.Bind().Body(&p); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	prev := s.loadRoomPolicy()
	return s.mutate(c, "aiagent.roomPolicy", []string{}, func() (any, error) {
		if err := s.saveRoomPolicy(p); err != nil {
			return nil, err
		}
		s.writeBusinessFile(p.Business)
		if prev.Business.Allows("claude") != p.Business.Allows("claude") {
			s.kickRoomEnv() // rooms inherit root's Claude or not (roomclaude.go)
			go s.restartRoomsForBusiness(context.Background())
		}
		return fiber.Map{"policy": p}, nil
	})
}
