// internal/world/osusers.go
//
// One OS user per user token. The admin's service (root, --os-users) never
// reads a user's files itself: each OS user has their own aiagent instance
// running as that user, reached over a root-owned unix socket, and a user's
// requests are forwarded to it. A user's agents can therefore touch only that
// user's files, and nothing a user leaves in their home is ever opened by root.
//
// Accounts are made and removed by packaging/osuser.sh, started through two
// systemd template units with a fixed argv, because this service's sandbox may
// not do it. Removing an account archives its home first.
package world

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/audit"
)

// AsHeader lets an admin act inside one user's instance.
const AsHeader = "X-Aiagent-As"

var (
	osUserRE = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
	// the link a room's instance answers POST /reviews/:id/view with
	reviewTicketRE = regexp.MustCompile(`^/aiagent/review-view/([0-9a-f]{16,128})$`)
)

// OSUsers is nil unless the service was started with --os-users.
type OSUsers struct {
	SocketDir string // /run/aiagent-users, root only
	TokenDir  string // <state>/instances, root only
	ModelDir  string // /run/aiagent-room, readable by rooms
	Runner    Runner
}

func (o *OSUsers) unit(ctx context.Context, action, name string) error {
	if !osUserRE.MatchString(name) {
		return ErrBadRequest("ชื่อผู้ใช้: a-z 0-9 และขีดกลาง ขึ้นต้นด้วยตัวอักษร")
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	out, err := o.Runner.Run(ctx, "systemctl", "start", "aiagent-osuser-"+action+"@"+name+".service")
	if err != nil {
		return &APIError{statusShown, "AIAGENT_OSUSER_FAILED", "could not " + action + " the OS user: " + truncateRunes(strings.TrimSpace(string(out)), 300)}
	}
	return nil
}

func (o *OSUsers) client(name string) *http.Client {
	sock := filepath.Join(o.SocketDir, name+".sock")
	return &http.Client{
		Timeout: 55 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

const maxForwardBody = 32 << 20

// do sends one request to a user's instance.
func (o *OSUsers) do(ctx context.Context, name, method, uri, contentType string, body []byte) (int, http.Header, []byte, error) {
	return o.doWith(ctx, name, method, uri, contentType, body, nil)
}

// doWith is do with headers the main service adds (never a browser's own).
func (o *OSUsers) doWith(ctx context.Context, name, method, uri, contentType string, body []byte, extra map[string]string) (int, http.Header, []byte, error) {
	if !osUserRE.MatchString(name) {
		return 0, nil, nil, ErrBadRequest("ชื่อผู้ใช้ไม่ถูกต้อง")
	}
	tok, err := os.ReadFile(filepath.Join(o.TokenDir, name+".token"))
	if err != nil {
		return 0, nil, nil, &APIError{statusShown, "AIAGENT_INSTANCE_DOWN", "ห้องของผู้ใช้นี้ยังตั้งค่าไม่เสร็จ"}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://instance"+uri, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set(TokenHeader, strings.TrimSpace(string(tok)))
	// the command, if this is one, is counted here, not again in the room
	req.Header.Set(forwardedHeader, "1")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := o.client(name).Do(req)
	if err != nil {
		return 0, nil, nil, &APIError{statusShown, "AIAGENT_INSTANCE_DOWN", "ห้องของผู้ใช้นี้ไม่ตอบ"}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxForwardBody))
	if err != nil {
		return 0, nil, nil, &APIError{statusShown, "AIAGENT_INSTANCE_DOWN", "ห้องของผู้ใช้นี้ไม่ตอบ"}
	}
	return resp.StatusCode, resp.Header, b, nil
}

// forward answers an API request from a user's instance.
func (s *Service) forward(c fiber.Ctx, name string) error {
	// a user's typed text was checked in the gate (usertext.go)
	if m := sessionPathRE.FindStringSubmatch(strings.TrimPrefix(c.Path(), apiPrefix)); m != nil && identity(c).Role == RoleUser {
		if mate := s.teammateOf(c.Context(), name, m[1]); mate != "" {
			tail := strings.TrimPrefix(strings.TrimPrefix(c.Path(), apiPrefix), m[0])
			if c.Method() != "GET" || (tail != "" && tail != "/messages") {
				return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_READ_ONLY", "session ของเพื่อนร่วมทีมอ่านได้อย่างเดียว"))
			}
			name = mate
		}
	}
	var extra map[string]string
	body := c.Body()
	if c.Method() == "POST" && strings.TrimPrefix(c.Path(), apiPrefix) == "/sessions" {
		extra = s.newSessionHeaders(identity(c)) // who opens it, and the user's limit
		var rerr error
		if body, extra, rerr = s.remoteSessionRequest(body, name, extra); rerr != nil { // remotews.go
			return s.fail(c, rerr)
		}
	}
	status, hdr, b, err := s.OSUsers.doWith(c.Context(), name, c.Method(), c.OriginalURL(), c.Get("Content-Type"), body, extra)
	if err != nil {
		return s.fail(c, err)
	}
	if status == 200 && c.Method() == "POST" {
		if sid := forwardedSend(strings.TrimPrefix(c.Path(), apiPrefix), b); sid != "" {
			s.countForwarded(c, name, sid)
		}
	}
	// The instance is the user's own process: a 401 or 429 from it must not
	// sign the browser out of this service.
	if status == fiber.StatusUnauthorized {
		status = statusShown
	}
	// an instance of an older release may still answer 502 or 504
	status = proxySafe(status)
	path := strings.TrimPrefix(c.Path(), apiPrefix)
	if status == 200 && path == "/snapshot" && identity(c).Role == RoleUser {
		b = s.withOthers(c, name, b)
	}
	if status == 200 && c.Method() == "GET" && path == "/snapshot" {
		b = withRemote(b, s.remotesFor(name))
	}
	if status == 200 && c.Method() == "GET" && path == "/accounts" && s.externalRoom(name) {
		b = lockedOwnAccounts(b)
	}
	if status == 200 && path == "/snapshot" && identity(c).RoomAdmin() && c.Get(AsHeader) == "" {
		b = s.withMachine(c.Context(), identity(c), name, b)
	}
	// The room hands out a one-load link to a review page; the frame asks
	// this service for it, so it must know which room the link belongs to.
	if t := roomReviewTicket(c.Method(), path, status, b); t != "" {
		s.mu.Lock()
		if s.userTickets == nil {
			s.userTickets = map[string]userTicket{}
		}
		for k, v := range s.userTickets {
			if time.Now().After(v.expires) {
				delete(s.userTickets, k)
			}
		}
		s.userTickets[t] = userTicket{name: name, expires: time.Now().Add(2 * time.Minute)}
		s.mu.Unlock()
	}
	// Only these types: an instance must not be able to serve a page or a
	// script from this origin.
	ct := hdr.Get("Content-Type")
	if !strings.HasPrefix(ct, "application/json") && ct != "image/png" && ct != "image/jpeg" && ct != "image/jpg" && ct != "image/gif" && ct != "image/webp" {
		ct = "application/octet-stream"
	}
	c.Set("Content-Type", ct)
	c.Set("Cache-Control", "no-store")
	return c.Status(status).Send(b)
}

// roomReviewTicket is the ticket in a room's answer to POST
// /reviews/:id/view ({"details":{"url":"/aiagent/review-view/<ticket>"}}),
// or "" for any other answer.
func roomReviewTicket(method, path string, status int, b []byte) string {
	if method != "POST" || status != 200 || !strings.HasPrefix(path, "/reviews/") || !strings.HasSuffix(path, "/view") {
		return ""
	}
	var env struct {
		Details struct {
			URL string `json:"url"`
		} `json:"details"`
	}
	if json.Unmarshal(b, &env) != nil {
		return ""
	}
	m := reviewTicketRE.FindStringSubmatch(env.Details.URL)
	if m == nil {
		return ""
	}
	return m[1]
}

type userTicket struct {
	name    string
	expires time.Time
}

// userReview serves a review page that lives in a user's instance, in the
// same opaque-origin frame as any other.
func (s *Service) userReview(c fiber.Ctx, ticket string) (bool, error) {
	if s.OSUsers == nil {
		return false, nil
	}
	s.mu.Lock()
	v, ok := s.userTickets[ticket]
	delete(s.userTickets, ticket)
	s.mu.Unlock()
	if !ok || time.Now().After(v.expires) {
		return false, nil
	}
	status, _, b, err := s.OSUsers.do(c.Context(), v.name, "GET", "/aiagent/review-view/"+ticket, "", nil)
	if err != nil || status != 200 {
		return true, hidden(c)
	}
	c.Set("Content-Security-Policy", reviewViewCSP)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Referrer-Policy", "no-referrer")
	c.Set("X-Frame-Options", "SAMEORIGIN")
	c.Set("Cache-Control", "no-store, no-transform")
	c.Status(fiber.StatusOK).Type("html")
	return true, c.Send(b)
}

// instanceSessions lists one user's own sessions, kept for a few seconds since
// every open tab polls.
func (s *Service) instanceSessions(ctx context.Context, name string) []Session {
	return s.instance(ctx, name).sessions
}

func (s *Service) instance(ctx context.Context, name string) mateEntry {
	s.mates.Lock()
	if e, ok := s.mates.m[name]; ok && time.Since(e.at) < mateTTL {
		s.mates.Unlock()
		return e
	}
	s.mates.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var env struct {
		Details struct {
			Sessions   []Session   `json:"sessions"`
			Quotas     []Quota     `json:"quotas"`
			Workspaces []Workspace `json:"workspaces"`
		} `json:"details"`
	}
	status, _, b, err := s.OSUsers.do(ctx, name, "GET", apiPrefix+"/snapshot", "", nil)
	ok := err == nil && status == 200 && json.Unmarshal(b, &env) == nil
	now := time.Now()
	s.mates.Lock()
	defer s.mates.Unlock()
	if s.mates.m == nil {
		s.mates.m = map[string]mateEntry{}
	}
	if !ok {
		// A room that answers late once (its own `claude agents` may take
		// longer than the wait above) keeps its last good list for a while:
		// otherwise its sessions leave the admin's list, and a send to one
		// of them is handled here, where it is "no open session".
		old, had := s.mates.m[name]
		if !old.down {
			log.Printf("rooms: %s did not answer its list (status %d, %v)", name, status, err)
		}
		if had && now.Sub(old.good) < mateStale {
			old.at, old.down = now, true
			s.mates.m[name] = old
			return old
		}
		env.Details.Sessions, env.Details.Quotas, env.Details.Workspaces = nil, nil, nil
	}
	e := mateEntry{at: now, down: !ok, sessions: env.Details.Sessions, quotas: env.Details.Quotas, workspaces: env.Details.Workspaces}
	if ok {
		e.good = now
	}
	s.mates.m[name] = e
	return e
}

const (
	mateTTL = 3 * time.Second
	// mateStale is how long a room's last good list stands in for one it
	// did not answer.
	mateStale = 30 * time.Second
)

type mateEntry struct {
	at         time.Time
	good       time.Time // when this list was last read from the room
	down       bool      // the last read failed (logged once, not every read)
	sessions   []Session
	quotas     []Quota
	workspaces []Workspace
}

// roomWorkspaces lists every room's workspaces but skip's, by room name, for
// an admin's new-session form. The rooms are the token store's, never what
// an instance claims; a session is then opened by the room itself.
func (s *Service) roomWorkspaces(ctx context.Context, skip string) []RoomWorkspace {
	st, err := s.Store.Load()
	if err != nil {
		return nil
	}
	rooms := []string{}
	for _, u := range st.Users {
		if u.OSUser != "" && u.Hash != "" && u.OSUser != skip && !slices.Contains(rooms, u.OSUser) {
			rooms = append(rooms, u.OSUser)
		}
	}
	slices.Sort(rooms)
	var out []RoomWorkspace
	for _, room := range rooms {
		for _, w := range s.instance(ctx, room).workspaces {
			if w.Name != "" {
				out = append(out, RoomWorkspace{Room: room, Name: w.Name, Dir: w.Dir, DirExists: w.DirExists})
			}
		}
	}
	return out
}

type mateCache struct {
	sync.Mutex
	m map[string]mateEntry
}

// teammates maps each session another user may read to its owner. A user's
// own sessions and the admin's are never in it, whatever an instance claims:
// instances are their users' own processes.
func (s *Service) teammates(ctx context.Context, name string) ([]Session, map[string]string) {
	st, err := s.Store.Load()
	if err != nil {
		return nil, nil
	}
	taken := map[string]bool{}
	if name != "" {
		for _, ss := range s.instanceSessions(ctx, name) {
			taken[ss.SessionID] = true
		}
	} else {
		// a room cannot stand in for one of the admin's own sessions
		for _, ss := range s.Collector.Snapshot(ctx).Sessions {
			taken[ss.SessionID] = true
		}
	}
	p := s.protections(ctx)
	// A session id two rooms both list belongs to neither: an instance could
	// otherwise claim another room's session and have the admin's message to
	// it sent to itself. Only the first room's copy used to count.
	claimed := map[string]int{}
	for _, u := range st.Users {
		if u.OSUser == "" || u.OSUser == name || u.Hash == "" {
			continue
		}
		seen := map[string]bool{}
		for _, ss := range s.instanceSessions(ctx, u.OSUser) {
			if ss.SessionID != "" && !seen[ss.SessionID] {
				seen[ss.SessionID] = true
				claimed[ss.SessionID]++
			}
		}
	}
	for id, n := range claimed {
		if n > 1 {
			log.Printf("rooms: session %s is listed by %d rooms; routed to none", id, n)
		}
	}
	var list []Session
	owner := map[string]string{}
	for _, u := range st.Users {
		if u.OSUser == "" || u.OSUser == name || u.Hash == "" {
			continue
		}
		for _, ss := range s.instanceSessions(ctx, u.OSUser) {
			// When protected.json is unreadable (p.all), fail closed for users
			// (name != "") but do not blind the admin (name == "") to every room;
			// taken already excludes all of the admin's own sessions.
			covered := p.covers(ss.SessionID)
			if name == "" && p.all {
				covered = false
			}
			if taken[ss.SessionID] || ss.SessionID == "" || covered || claimed[ss.SessionID] > 1 {
				continue
			}
			// a room set to admin is on the guard's admin list: other rooms
			// do not read it; the admin does
			if name != "" && p.adminRoom[strings.ToLower(ss.SessionID)] != "" {
				continue
			}
			taken[ss.SessionID] = true
			owner[ss.SessionID] = u.OSUser
			why := "ห้องของ " + u.OSUser + " — อ่านบทสนทนาได้ ส่งข้อความไม่ได้"
			if !lookRE.MatchString(ss.Look) {
				ss.Look = ""
			}
			ss.Owner, ss.RepoID, ss.Protected = u.OSUser, u.OSUser, false
			ss.Workspace, ss.Cwd, ss.Pid = "", "", 0
			// name == "" is the admin, who may type into a room and stop it
			// (the request is sent on to that room); a user only reads.
			if name != "" {
				ss.ReadOnly = true
				ss.MessageVia, ss.StopVia, ss.DispatchVia, ss.Prompt = "", "", "", nil
				ss.MessageBlocked, ss.StopBlocked = why, why
			}
			list = append(list, ss)
		}
	}
	return list, owner
}

func (s *Service) teammateOf(ctx context.Context, name, sessionID string) string {
	_, owner := s.teammates(ctx, name)
	return owner[sessionID]
}

// withOthers adds to a user's own snapshot their teammates' sessions, to read,
// and this service's live protected sessions, existence and state only.
func (s *Service) withOthers(c fiber.Ctx, name string, b []byte) []byte {
	return s.withOthersFor(c.Context(), identity(c), name, b)
}

func (s *Service) withOthersFor(ctx context.Context, who Identity, name string, b []byte) []byte {
	var env struct {
		Code    string                     `json:"code"`
		Details map[string]json.RawMessage `json:"details"`
	}
	var own []json.RawMessage
	if json.Unmarshal(b, &env) != nil || env.Details == nil || json.Unmarshal(env.Details["sessions"], &own) != nil {
		return b
	}
	others, _ := s.teammates(ctx, name)
	for _, ss := range s.forRole(who, s.Collector.Snapshot(ctx)).Sessions {
		if ss.Protected && ss.Live {
			others = append(others, ss)
		}
	}
	for _, ss := range others {
		if j, err := json.Marshal(ss); err == nil {
			own = append(own, j)
		}
	}
	j, err := json.Marshal(own)
	if err != nil {
		return b
	}
	env.Details["sessions"] = j
	out, err := json.Marshal(env)
	if err != nil {
		return b
	}
	return out
}

// localPaths are answered here even while a request is for a user's instance.
// The vault is not one of them: with no room named it is root's, answered
// here; a user's is its own room's, and an admin viewing a room
// (X-Aiagent-As) manages that room's (v1.29.1).
func localPath(path string) bool {
	return path == "/me" || path == "/accounts/own" || path == "/accounts/codex/api-key" || path == "/events" || path == "/events/ticket" || path == "/push/devices" || path == "/push/devices/remove" || path == "/connect/pair" || path == "/connect/pair/cancel" || path == "/connect/pair/confirm" || path == "/relay/bind-proof" || path == "/connect/devices" || strings.HasPrefix(path, "/connect/devices/") || strings.HasPrefix(path, "/login-qr/") || path == "/preview/ticket" || path == "/environments" || strings.HasPrefix(path, "/environments/") || strings.HasPrefix(path, "/guides/") || path == "/sow-template" || path == "/api-jobs" || strings.HasPrefix(path, "/api-jobs/") || path == "/task-records" || strings.HasPrefix(path, "/task-records/") || path == "/brief" || path == "/dashboard" || path == "/admin-actions" || strings.HasPrefix(path, "/admin-actions/") || path == "/night-queue" || strings.HasPrefix(path, "/night-queue/") || path == "/rooms" || path == "/tokens" || strings.HasPrefix(path, "/tokens/") ||
		// rules and change requests are the main service's (userrules.go)
		strings.HasPrefix(path, "/rules/") || strings.HasPrefix(path, "/rooms/") ||
		// photo faces are per token, the same whichever room the phone is in
		path == "/faces" || strings.HasPrefix(path, "/faces/") ||
		// the guard's admin list is the main service's: a room never answers this
		sessionAdminPathRE.MatchString(path)
}

// forwardAudited records a write before it leaves, as mutate does.
func (s *Service) forwardAudited(c fiber.Ctx, name string) error {
	if c.Method() != "GET" && strings.HasPrefix(strings.TrimPrefix(c.Path(), apiPrefix), "/reviews/") {
		// the answered review must leave the admin's list at the next read,
		// not after the room lists' cache runs out
		defer s.forgetRoomReviews()
	}
	if c.Method() != "GET" {
		rec := audit.Record{Event: "intent", RPC: "aiagent.forward", AdminSub: subject(c), ParamsHash: paramsHash(name, c.Path())}
		if err := s.Auditor.Write(rec); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(failEnv("AIAGENT_AUDIT_FAILED", "เขียนบันทึก audit ไม่ได้ จึงไม่ได้ทำคำสั่งนี้"))
		}
	}
	return s.forward(c, name)
}

// homePath is what an admin-duty account with no X-Aiagent-As sends to its
// own room: the List with its room's workspaces (withMachine adds every
// other session), new sessions, uploads, and its room's AI accounts and
// models.
// Everything else is the main service's, as for the admin; a session or a
// review page still goes to the room that holds it (route).
func homePath(method, path string) bool {
	switch {
	case method == "GET" && (path == "/snapshot" || path == "/accounts" || path == "/models"):
		return true
	case method == "POST" && (path == "/sessions" || path == "/codex/model" || path == "/uploads"):
		return true
	case method == "GET" && strings.HasPrefix(path, "/uploads/"):
		return true // pictures sent from here live in its room, where its agents read them
	}
	return method == "POST" && userAccountActionPath.MatchString(path)
}

// withMachine adds to an admin-duty account's own room snapshot every other
// session on the machine as the admin sees it: the main service's and the
// other rooms', each still sent to where it lives (route).
func (s *Service) withMachine(ctx context.Context, who Identity, home string, b []byte) []byte {
	var env struct {
		Code    string                     `json:"code"`
		Details map[string]json.RawMessage `json:"details"`
	}
	var own []json.RawMessage
	if json.Unmarshal(b, &env) != nil || env.Details == nil || json.Unmarshal(env.Details["sessions"], &own) != nil {
		return b
	}
	machine := s.snapshotFor(ctx, who)
	for _, ss := range machine.Sessions {
		if ss.Owner == home && ss.Room == home {
			continue // its own room's, listed already
		}
		if j, err := json.Marshal(ss); err == nil {
			own = append(own, j)
		}
	}
	j, err := json.Marshal(own)
	if err != nil {
		return b
	}
	env.Details["sessions"] = j
	if n, err := json.Marshal(machine.RuleRequests); err == nil {
		env.Details["ruleRequests"] = n
	}
	// the other rooms' workspaces, for its new-session form; its own room's
	// are its workspaces already
	others := []RoomWorkspace{}
	for _, w := range machine.RoomWorkspaces {
		if w.Room != home {
			others = append(others, w)
		}
	}
	if j, err := json.Marshal(others); err == nil {
		env.Details["roomWorkspaces"] = j
	}
	out, err := json.Marshal(env)
	if err != nil {
		return b
	}
	return out
}
