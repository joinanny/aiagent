// internal/world/userrules.go
//
// Rules per user token (docs/adr/0001-admin-duty-accounts.md, v1.29.0): what
// a room user may do when opening sessions (enforced here, in the main
// service's gate, before anything reaches the room), and a rules text the
// room's agents read (published for room-share.py). Users cannot change their
// own: they send a change request, which an admin approves or rejects.
//
// Only role "user" is held to rules. Admins, admin-duty accounts included,
// set them; the root admin's own token ("self") never has any.
package world

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

const (
	userRulesFile = "user-rules.json"
	// roomShareUnit writes the rooms' rules files (packaging/room-share.py).
	roomShareUnit = "aiagent-room-share.service"
	// creatorHeader and maxSessionsHeader are set by the main service on a
	// new session it forwards to a room; a room trusts them because only the
	// main service holds the room's token. Browsers' own headers are never
	// passed on (OSUsers.do builds a new request).
	creatorHeader     = "X-Aiagent-Creator"
	maxSessionsHeader = "X-Aiagent-Max-Sessions"

	maxRulesText      = 8000
	maxRulesList      = 50
	maxRuleTopics     = 10
	maxTopicName      = 40
	maxRequestText    = 2000
	maxPendingPerUser = 5
	maxRequestsKept   = 200
)

// Rules is one user token's scope and rules text. The zero value is not the
// default: use defaultRules (a user may open sessions).
type Rules struct {
	AllowNewSessions bool     `json:"allowNewSessions"`
	Workspaces       []string `json:"workspaces"`
	Providers        []string `json:"providers"`
	Models           []string `json:"models"`
	MaxSessions      int      `json:"maxSessions"`
	Text             string   `json:"text"`
	// Topics split the rules text into named sections (v1.31.0); their text
	// counts toward the same maxRulesText as Text.
	Topics    []RuleTopic `json:"topics"`
	UpdatedAt string      `json:"updatedAt,omitempty"`
	UpdatedBy string      `json:"updatedBy,omitempty"`
}

// RuleTopic is one named section of a room's rules: name is [a-z0-9-], 1..40.
type RuleTopic struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

func defaultRules() Rules {
	return Rules{AllowNewSessions: true, Workspaces: []string{}, Providers: []string{}, Models: []string{}, Topics: []RuleTopic{}}
}

// isDefault: nothing restricted and no text.
func (r Rules) isDefault() bool {
	return r.AllowNewSessions && len(r.Workspaces) == 0 && len(r.Providers) == 0 && len(r.Models) == 0 && r.MaxSessions == 0 && r.Text == "" && len(r.Topics) == 0
}

// RuleRequest is a user's request to change their rules.
type RuleRequest struct {
	ID        string `json:"id"`
	TokenID   string `json:"tokenId"`
	Name      string `json:"name"`
	Room      string `json:"room,omitempty"`
	Message   string `json:"message"`
	Status    string `json:"status"` // pending | approved | rejected
	Note      string `json:"note,omitempty"`
	CreatedAt string `json:"createdAt"`
	DecidedAt string `json:"decidedAt,omitempty"`
	DecidedBy string `json:"decidedBy,omitempty"`
}

type rulesFile struct {
	Rules    map[string]Rules `json:"rules"`
	Requests []RuleRequest    `json:"requests"`
	// Remotes: each room's remote workspaces, by room (remotews.go); a file
	// of v1.32.8 holds one object per room, read as a list of one
	Remotes map[string]remoteList `json:"remoteWorkspaces,omitempty"`
}

var (
	rulesMu         sync.Mutex
	ruleTopicRE     = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	rulesWorkspace  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	ruleRequestIDRE = regexp.MustCompile(`^rq-[0-9a-f]{12}$`)
)

func (s *Service) rulesPath() string { return filepath.Join(s.Store.dir, userRulesFile) }

func (s *Service) loadRulesFile() (rulesFile, error) {
	f := rulesFile{Rules: map[string]Rules{}}
	b, err := os.ReadFile(s.rulesPath())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if f.Rules == nil {
		f.Rules = map[string]Rules{}
	}
	return f, err
}

func (s *Service) saveRulesFile(f rulesFile) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.rulesPath() + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.rulesPath())
}

// rulesFor is a user token's rules; a token with none has the default. A
// file that cannot be read fails closed: no new sessions.
func (s *Service) rulesFor(tokenID string) Rules {
	rulesMu.Lock()
	defer rulesMu.Unlock()
	f, err := s.loadRulesFile()
	if err != nil {
		r := defaultRules()
		r.AllowNewSessions = false
		return r
	}
	if r, ok := f.Rules[tokenID]; ok {
		if r.Topics == nil {
			r.Topics = []RuleTopic{}
		}
		return r
	}
	return defaultRules()
}

// clean validates rules an admin sent and puts them in their stored form.
func (r Rules) clean() (Rules, error) {
	out := Rules{AllowNewSessions: r.AllowNewSessions, MaxSessions: r.MaxSessions}
	if r.MaxSessions < 0 || r.MaxSessions > maxManagedSessions {
		return Rules{}, ErrBadRequest("จำนวน session สูงสุดต้องอยู่ระหว่าง 0 (ไม่จำกัด) ถึง " + strconv.Itoa(maxManagedSessions))
	}
	list := func(in []string, norm func(string) (string, bool), what string) ([]string, error) {
		if len(in) > maxRulesList {
			return nil, ErrBadRequest(what + " ได้ไม่เกิน " + strconv.Itoa(maxRulesList) + " รายการ")
		}
		seen := map[string]bool{}
		out := []string{}
		for _, v := range in {
			n, ok := norm(strings.TrimSpace(v))
			if !ok {
				return nil, ErrBadRequest(what + " ไม่ถูกต้อง: " + truncateRunes(v, 40))
			}
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
		sort.Strings(out)
		return out, nil
	}
	var err error
	if out.Workspaces, err = list(r.Workspaces, func(v string) (string, bool) { return v, rulesWorkspace.MatchString(v) }, "workspace"); err != nil {
		return Rules{}, err
	}
	if out.Providers, err = list(r.Providers, normalizeSpawnProvider, "CLI"); err != nil {
		return Rules{}, err
	}
	if out.Models, err = list(r.Models, func(v string) (string, bool) { return v, modelIDRE.MatchString(v) }, "model"); err != nil {
		return Rules{}, err
	}
	out.Topics = []RuleTopic{}
	if !utf8.ValidString(r.Text) {
		return Rules{}, ErrBadRequest("กฎต้องเป็น UTF-8 ที่ถูกต้อง")
	}
	total := utf8.RuneCountInString(r.Text)
	if len(r.Topics) > maxRuleTopics {
		return Rules{}, ErrBadRequest("หัวข้อกฎได้ไม่เกิน " + strconv.Itoa(maxRuleTopics) + " หัวข้อ")
	}
	seenTopic := map[string]bool{}
	for _, t := range r.Topics {
		if !ruleTopicRE.MatchString(t.Name) || seenTopic[t.Name] {
			return Rules{}, ErrBadRequest("ชื่อหัวข้อกฎต้องเป็น a-z 0-9 - ไม่เกิน " + strconv.Itoa(maxTopicName) + " ตัว และไม่ซ้ำ: " + truncateRunes(t.Name, 40))
		}
		seenTopic[t.Name] = true
		total += utf8.RuneCountInString(t.Text)
		if strings.TrimSpace(t.Text) == "" {
			return Rules{}, ErrBadRequest("หัวข้อกฎ " + t.Name + " ต้องมีข้อความ")
		}
		txt, err := cleanProse(t.Text)
		if err != nil {
			return Rules{}, err
		}
		out.Topics = append(out.Topics, RuleTopic{Name: t.Name, Text: txt})
	}
	if total > maxRulesText {
		return Rules{}, ErrBadRequest("กฎยาวได้ไม่เกิน " + strconv.Itoa(maxRulesText) + " ตัวอักษร")
	}
	if strings.TrimSpace(r.Text) != "" {
		if out.Text, err = cleanProse(r.Text); err != nil {
			return Rules{}, err
		}
	}
	return out, nil
}

func rulesRefusal(code, msg string) error { return &APIError{fiber.StatusForbidden, code, msg} }

// allowSession decides a new session against the rules. An empty list
// allows everything of its kind; a restricted kind must be named.
func (r Rules) allowSession(workspace, provider, model string) error {
	return r.allowSessionIn(false, workspace, provider, model)
}

// allowSessionIn: remote is a session on the room's remote workspace, which
// the admin set himself: the list of local workspaces does not apply to it.
func (r Rules) allowSessionIn(remote bool, workspace, provider, model string) error {
	if !r.AllowNewSessions {
		return rulesRefusal("AIAGENT_RULES_NO_NEW_SESSIONS", "admin ไม่ได้อนุญาตให้เปิด session ใหม่ (ดูกฎของฉัน)")
	}
	if !remote && len(r.Workspaces) > 0 && !inList(r.Workspaces, strings.TrimSpace(workspace)) {
		return rulesRefusal("AIAGENT_RULES_WORKSPACE", "เปิด session ได้เฉพาะ workspace: "+strings.Join(r.Workspaces, ", "))
	}
	if len(r.Providers) > 0 {
		p, ok := normalizeSpawnProvider(provider)
		if !ok || !inList(r.Providers, p) {
			return rulesRefusal("AIAGENT_RULES_PROVIDER", "ใช้ได้เฉพาะ CLI: "+strings.Join(r.Providers, ", "))
		}
	}
	return r.allowModel(model)
}

func (r Rules) allowModel(model string) error {
	if len(r.Models) > 0 && !inList(r.Models, strings.TrimSpace(model)) {
		return rulesRefusal("AIAGENT_RULES_MODEL", "ใช้ได้เฉพาะ model: "+strings.Join(r.Models, ", "))
	}
	return nil
}

func inList(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

var sessionModelRouteRE = regexp.MustCompile(`^/sessions/[A-Za-z0-9-]+/model$`)

// userRulesGate holds a user's request to their rules before it is answered
// or forwarded to their room. It reads only the fields it decides on.
func (s *Service) userRulesGate(c fiber.Ctx, who Identity) error {
	if who.Role != RoleUser || c.Method() != fiber.MethodPost {
		return nil
	}
	path := strings.TrimPrefix(c.Path(), apiPrefix)
	if path != "/sessions" && path != "/codex/model" && !sessionModelRouteRE.MatchString(path) {
		return nil
	}
	var body struct {
		Workspace     string `json:"workspace"`
		WorkspaceType string `json:"workspaceType"`
		Provider      string `json:"provider"`
		Model         string `json:"model"`
	}
	if json.Unmarshal(c.Body(), &body) != nil {
		return ErrBadRequest("ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง")
	}
	r := s.rulesFor(who.UserID)
	if path == "/sessions" {
		return r.allowSessionIn(body.WorkspaceType == "remote", body.Workspace, body.Provider, body.Model)
	}
	return r.allowModel(body.Model)
}

// creatorOf names who opens a session: role and name, as the room is told.
func creatorOf(who Identity) (role, name string) {
	switch {
	case who.Role == RoleUser:
		return "user", who.Name
	case who.RoomAdmin():
		return "duty", who.Name
	}
	return "admin", "admin"
}

func creatorHeaderValue(who Identity) string {
	role, name := creatorOf(who)
	return role + ":" + url.QueryEscape(name)
}

// parseCreator reads creatorHeader; anything malformed is no creator.
func parseCreator(v string) (role, name string) {
	role, enc, ok := strings.Cut(v, ":")
	if !ok || (role != "user" && role != "duty" && role != "admin") {
		return "", ""
	}
	name, err := url.QueryUnescape(enc)
	if err != nil || !userNameRE.MatchString(name) {
		return "", ""
	}
	return role, name
}

// newSessionHeaders are what the main service adds to a new session it
// forwards to a room.
func (s *Service) newSessionHeaders(who Identity) map[string]string {
	h := map[string]string{creatorHeader: creatorHeaderValue(who)}
	if who.Role == RoleUser {
		if n := s.rulesFor(who.UserID).MaxSessions; n > 0 {
			h[maxSessionsHeader] = strconv.Itoa(n)
		}
	}
	return h
}

// ---- publishing the rules text for room-share.py ----

func (s *Service) roomRulesDir() string {
	if s.OSUsers == nil || s.Duties == nil || s.Duties.Path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.Duties.Path), "room-rules")
}

// roomRulesText is what a room's agents are given: the admin's text and the
// scope the server enforces, so the agent knows it too.
func roomRulesText(r Rules) string {
	var b strings.Builder
	if r.Text != "" {
		b.WriteString(r.Text + "\n\n")
	}
	for _, t := range r.Topics {
		b.WriteString("## " + t.Name + "\n\n" + t.Text + "\n\n")
	}
	b.WriteString("Enforced by aiagent for this room:\n")
	yesNo := map[bool]string{true: "yes", false: "no"}
	b.WriteString("- may open new sessions: " + yesNo[r.AllowNewSessions] + "\n")
	any := func(xs []string) string {
		if len(xs) == 0 {
			return "any"
		}
		return strings.Join(xs, ", ")
	}
	b.WriteString("- workspaces: " + any(r.Workspaces) + "\n")
	b.WriteString("- CLIs: " + any(r.Providers) + "\n")
	b.WriteString("- models: " + any(r.Models) + "\n")
	if r.MaxSessions > 0 {
		b.WriteString("- at most " + strconv.Itoa(r.MaxSessions) + " sessions opened from the web at once\n")
	}
	return b.String()
}

// publishRoomRules writes /etc/aiagent/room-rules/<room>.md (root, 0600) or
// removes it for default rules, then starts room-share.py to hand it to the
// room read-only. changed: the room's text is new or gone, so room-share.py
// rewrites the room's file and agent-loop.sh restarts the room's main
// session on it (watch_rules); the same text again changes nothing.
func (s *Service) publishRoomRules(room string, r Rules) (changed bool, err error) {
	dir := s.roomRulesDir()
	if dir == "" || !osUserRE.MatchString(room) {
		return false, nil
	}
	p := filepath.Join(dir, room+".md")
	old, rerr := os.ReadFile(p)
	if r.isDefault() {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		changed = rerr == nil
	} else {
		text := roomRulesText(r)
		changed = rerr != nil || string(old) != text
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return false, err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return false, err
		}
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
			return false, err
		}
		if err := os.Rename(tmp, p); err != nil {
			return false, err
		}
	}
	if s.OSUsers.Runner != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = s.OSUsers.Runner.Run(ctx, "systemctl", "start", "--no-block", roomShareUnit)
	}
	return changed, nil
}

// ---- routes ----

// tokenByID finds a user token; "self" (the root admin) never has rules.
func (s *Service) tokenByID(id string) (UserToken, error) {
	if id == "self" {
		return UserToken{}, &APIError{fiber.StatusForbidden, "AIAGENT_ROOT_ONLY", "token ของ admin หลักไม่มีกฎ และไม่มีใครตั้งให้ได้"}
	}
	st, err := s.Store.Load()
	if err != nil {
		return UserToken{}, err
	}
	for _, u := range st.Users {
		if u.ID == id && u.Hash != "" {
			return u, nil
		}
	}
	return UserToken{}, ErrNotFound("ไม่พบ token นี้")
}

func (s *Service) handleTokenRules(c fiber.Ctx) error {
	u, err := s.tokenByID(c.Params("id"))
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(fiber.Map{"id": u.ID, "name": u.Name, "room": u.OSUser, "rules": s.rulesFor(u.ID)}))
}

// setRules stores and publishes a token's rules; the caller holds no lock.
// restart: the room's text changed, so its main session restarts on it.
func (s *Service) setRules(u UserToken, r Rules, by string) (_ Rules, restart bool, err error) {
	r, err = r.clean()
	if err != nil {
		return Rules{}, false, err
	}
	r.UpdatedAt, r.UpdatedBy = time.Now().UTC().Format(time.RFC3339), by
	rulesMu.Lock()
	f, err := s.loadRulesFile()
	if err == nil {
		f.Rules[u.ID] = r
		err = s.saveRulesFile(f)
	}
	rulesMu.Unlock()
	if err != nil {
		return Rules{}, false, err
	}
	restart, err = s.publishRoomRules(u.OSUser, r)
	return r, restart, err
}

func topicsAudit(ts []RuleTopic) string {
	var b strings.Builder
	for _, t := range ts {
		b.WriteString(t.Name + ":" + t.Text + "\x1f")
	}
	return b.String()
}

func actorName(who Identity) string {
	_, name := creatorOf(who)
	return name
}

func (s *Service) handleSetTokenRules(c fiber.Ctx) error {
	id := strings.Clone(c.Params("id"))
	var body Rules
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	who := identity(c)
	return s.mutate(c, "aiagent.rulesSet", []string{id, body.Text, topicsAudit(body.Topics), strings.Join(body.Workspaces, ","), strings.Join(body.Providers, ","), strings.Join(body.Models, ",")}, func() (any, error) {
		u, err := s.tokenByID(id)
		if err != nil {
			return nil, err
		}
		r, restart, err := s.setRules(u, body, actorName(who))
		if err != nil {
			return nil, err
		}
		return fiber.Map{"id": u.ID, "rules": r, "roomRestart": restart}, nil
	})
}

// handleMyRules is a user's read-only view: their rules and their requests.
func (s *Service) handleMyRules(c fiber.Ctx) error {
	who := identity(c)
	if who.UserID == "" {
		return c.JSON(okEnv(fiber.Map{"rules": nil, "requests": []RuleRequest{}, "admin": true}))
	}
	rulesMu.Lock()
	f, err := s.loadRulesFile()
	rulesMu.Unlock()
	if err != nil {
		return s.fail(c, err)
	}
	mine := []RuleRequest{}
	for i := len(f.Requests) - 1; i >= 0; i-- {
		if f.Requests[i].TokenID == who.UserID {
			mine = append(mine, f.Requests[i])
		}
	}
	return c.JSON(okEnv(fiber.Map{"rules": s.rulesFor(who.UserID), "requests": mine}))
}

func (s *Service) handleRuleRequestCreate(c fiber.Ctx) error {
	var body struct {
		Message string `json:"message"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	who := identity(c)
	return s.mutate(c, "aiagent.rulesRequest", []string{body.Message}, func() (any, error) {
		if who.UserID == "" {
			return nil, ErrConflict("token ของ admin หลักไม่มีกฎให้ขอเปลี่ยน")
		}
		if strings.TrimSpace(body.Message) == "" {
			return nil, ErrBadRequest("เขียนว่าอยากให้เปลี่ยนอะไร")
		}
		if utf8.RuneCountInString(body.Message) > maxRequestText {
			return nil, ErrBadRequest("คำขอยาวได้ไม่เกิน " + strconv.Itoa(maxRequestText) + " ตัวอักษร")
		}
		msg, err := cleanProse(body.Message)
		if err != nil {
			return nil, err
		}
		var rnd [6]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		rulesMu.Lock()
		defer rulesMu.Unlock()
		f, err := s.loadRulesFile()
		if err != nil {
			return nil, err
		}
		pending := 0
		for _, r := range f.Requests {
			if r.TokenID == who.UserID && r.Status == "pending" {
				pending++
			}
		}
		if pending >= maxPendingPerUser {
			return nil, &APIError{fiber.StatusTooManyRequests, "AIAGENT_RULES_TOO_MANY_REQUESTS", "มีคำขอรอ admin อยู่ " + strconv.Itoa(pending) + " รายการแล้ว รอให้ตอบก่อน"}
		}
		rq := RuleRequest{ID: "rq-" + hex.EncodeToString(rnd[:]), TokenID: who.UserID, Name: who.Name, Room: who.OSUser,
			Message: msg, Status: "pending", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
		f.Requests = append(f.Requests, rq)
		f.Requests = pruneRequests(f.Requests)
		return fiber.Map{"request": rq}, s.saveRulesFile(f)
	})
}

// pruneRequests keeps at most maxRequestsKept, dropping the oldest decided.
func pruneRequests(rs []RuleRequest) []RuleRequest {
	for len(rs) > maxRequestsKept {
		i := 0
		for i < len(rs) && rs[i].Status == "pending" {
			i++
		}
		if i == len(rs) {
			i = 0
		}
		rs = append(rs[:i:i], rs[i+1:]...)
	}
	return rs
}

// ruleRequestsNow is every kept request; none when the file cannot be read.
func (s *Service) ruleRequestsNow() []RuleRequest {
	rulesMu.Lock()
	defer rulesMu.Unlock()
	f, err := s.loadRulesFile()
	if err != nil {
		return nil
	}
	return f.Requests
}

// pendingRuleRequests is the admins' badge count.
func (s *Service) pendingRuleRequests() int {
	rulesMu.Lock()
	defer rulesMu.Unlock()
	f, err := s.loadRulesFile()
	if err != nil {
		return 0
	}
	n := 0
	for _, r := range f.Requests {
		if r.Status == "pending" {
			n++
		}
	}
	return n
}

func (s *Service) handleRuleRequests(c fiber.Ctx) error {
	rulesMu.Lock()
	f, err := s.loadRulesFile()
	rulesMu.Unlock()
	if err != nil {
		return s.fail(c, err)
	}
	out := make([]RuleRequest, 0, len(f.Requests))
	for i := len(f.Requests) - 1; i >= 0; i-- {
		out = append(out, f.Requests[i])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Status == "pending" && out[j].Status != "pending" })
	return c.JSON(okEnv(fiber.Map{"requests": out, "pending": s.pendingRuleRequests()}))
}

// handleRuleDecision approves (applying rules, when sent) or rejects a request.
func (s *Service) handleRuleDecision(approve bool) fiber.Handler {
	rpc := "aiagent.rulesReject"
	if approve {
		rpc = "aiagent.rulesApprove"
	}
	return func(c fiber.Ctx) error {
		id := strings.Clone(c.Params("id"))
		var body struct {
			Note  string `json:"note"`
			Rules *Rules `json:"rules"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
		}
		who := identity(c)
		return s.mutate(c, rpc, []string{id, body.Note}, func() (any, error) {
			if !ruleRequestIDRE.MatchString(id) {
				return nil, ErrNotFound("ไม่พบคำขอนี้")
			}
			if utf8.RuneCountInString(body.Note) > maxRequestText {
				return nil, ErrBadRequest("หมายเหตุยาวได้ไม่เกิน " + strconv.Itoa(maxRequestText) + " ตัวอักษร")
			}
			note := ""
			if strings.TrimSpace(body.Note) != "" {
				var err error
				if note, err = cleanProse(body.Note); err != nil {
					return nil, err
				}
			}
			rulesMu.Lock()
			f, err := s.loadRulesFile()
			rulesMu.Unlock()
			if err != nil {
				return nil, err
			}
			idx := -1
			for i, r := range f.Requests {
				if r.ID == id {
					idx = i
				}
			}
			if idx < 0 {
				return nil, ErrNotFound("ไม่พบคำขอนี้")
			}
			if f.Requests[idx].Status != "pending" {
				return nil, ErrConflict("คำขอนี้ตอบไปแล้ว")
			}
			var applied *Rules
			restart := false
			if approve && body.Rules != nil {
				u, err := s.tokenByID(f.Requests[idx].TokenID)
				if err != nil {
					return nil, err
				}
				r, changed, err := s.setRules(u, *body.Rules, actorName(who))
				if err != nil {
					return nil, err
				}
				applied, restart = &r, changed
			}
			rulesMu.Lock()
			defer rulesMu.Unlock()
			if f, err = s.loadRulesFile(); err != nil {
				return nil, err
			}
			for i := range f.Requests {
				if f.Requests[i].ID != id {
					continue
				}
				if f.Requests[i].Status != "pending" {
					return nil, ErrConflict("คำขอนี้ตอบไปแล้ว")
				}
				f.Requests[i].Status = map[bool]string{true: "approved", false: "rejected"}[approve]
				f.Requests[i].Note = note
				f.Requests[i].DecidedAt = time.Now().UTC().Format(time.RFC3339)
				f.Requests[i].DecidedBy = actorName(who)
				out := fiber.Map{"request": f.Requests[i], "roomRestart": restart}
				if applied != nil {
					out["rules"] = *applied
				}
				return out, s.saveRulesFile(f)
			}
			return nil, ErrNotFound("ไม่พบคำขอนี้")
		})
	}
}

// dropRules forgets a revoked token's rules and its room's published text.
func (s *Service) dropRules(u UserToken) {
	rulesMu.Lock()
	f, err := s.loadRulesFile()
	if err == nil {
		if _, ok := f.Rules[u.ID]; ok {
			delete(f.Rules, u.ID)
			_ = s.saveRulesFile(f)
		}
	}
	rulesMu.Unlock()
	_, _ = s.publishRoomRules(u.OSUser, defaultRules())
}

func (s *Service) mountRules(api fiber.Router) {
	api.Get("/tokens/:id/rules", s.handleTokenRules)
	api.Post("/tokens/:id/rules", s.handleSetTokenRules)
	api.Get("/rules/mine", s.handleMyRules)
	api.Post("/rules/requests", s.handleRuleRequestCreate)
	api.Get("/rules/requests", s.handleRuleRequests)
	api.Post("/rules/requests/:id/approve", s.handleRuleDecision(true))
	api.Post("/rules/requests/:id/reject", s.handleRuleDecision(false))
}

// ---- inside a room: handing the rules to the CLIs it opens ----

// DefaultRoomRulesDir is where room-share.py puts each room's rules file:
// root-owned, 0640, group the room's own, so the room reads it and cannot
// change, rename or remove it.
const DefaultRoomRulesDir = "/usr/local/share/aiagent/room/rules"

// roomRulesFile is this room's rules file, or "" outside a room or when the
// admin gave it none.
func (c *Collector) roomRulesFile() string {
	if !c.IsUserRoom || !osUserRE.MatchString(c.RoomName) {
		return ""
	}
	dir := c.RoomRulesDir
	if dir == "" {
		dir = DefaultRoomRulesDir
	}
	p := filepath.Join(dir, c.RoomName+".md")
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return p
}

// roomRulesText is the rules file's text, for a CLI that takes it inline.
func (c *Collector) roomRulesText() string {
	p := c.roomRulesFile()
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil || !utf8.Valid(b) {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// maxRoomInstructions caps what a room's Codex is given inline: it travels
// in argv, and every byte is paid for on every turn.
const maxRoomInstructions = 12 << 10

// roomAgentsFile is what room-share.py shares with every room's Codex and
// Antigravity: the skills index, then the base rules the room's Claude gets
// (ROOM/AGENTS.md, root-owned, world-readable). "" outside a room.
func (c *Collector) roomAgentsFile() string {
	if !c.IsUserRoom || !osUserRE.MatchString(c.RoomName) {
		return ""
	}
	dir := c.RoomRulesDir
	if dir == "" {
		dir = DefaultRoomRulesDir
	}
	return filepath.Join(filepath.Dir(dir), "AGENTS.md")
}

// roomInstructions is what a room's Codex gets as developer instructions:
// the room's rules first and whole, then the shared text. Past the cap the
// shared text is cut at its end (its skills index is at its start) and the
// agent is told where the whole file is.
func (c *Collector) roomInstructions() string {
	rules := c.roomRulesText()
	p := c.roomAgentsFile()
	if p == "" {
		return rules
	}
	b, err := os.ReadFile(p)
	shared := strings.TrimSpace(string(b))
	if err != nil || !utf8.Valid(b) || shared == "" {
		return rules
	}
	sep := ""
	if rules != "" {
		sep = "\n\n"
	}
	if len(rules)+len(sep)+len(shared) <= maxRoomInstructions {
		return rules + sep + shared
	}
	more := "\n\n(cut here; the whole text is in " + p + ": read it)"
	n := maxRoomInstructions - len(rules) - len(sep) - len(more)
	if n < 0 {
		n = 0
	}
	for n > 0 && !utf8.RuneStart(shared[n]) {
		n--
	}
	return rules + sep + shared[:n] + more
}

// tomlString is s as a TOML basic string, for a Codex -c value.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			b.WriteString(`\u` + strconv.FormatInt(int64(r)+0x10000, 16)[1:])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
