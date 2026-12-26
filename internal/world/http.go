// internal/world/http.go
//
// Routes (mounted on this service's own listener, loopback by default):
//
//	GET  /aiagent                      the AI Agent World page (404 while disabled)
//	GET  /guide, /aiagent/guide        the usage page (404 while disabled), ?lang=th|en|ja|ru|zh, English when missing; its script is /aiagent/guide.js
//	GET  /aiagent/api/guide-admin      admin — the admin part of the usage page, ?lang= (guides.go)
//	GET  /aiagent/api/snapshot         token
//	GET  /aiagent/api/events           token or ?ticket= — server-sent events: what changed, never what it says (events.go)
//	POST /aiagent/api/events/ticket    token — one-time ticket for browser EventSource (events.go)
//	POST /aiagent/api/preview/ticket   token — {room} → one-time link to a room's page
//	GET  /aiagent/api/sessions/:id     token — session + tool timeline
//	GET  /aiagent/api/runs/:id/log     token — agcmd eng run notes (tail)
//	POST /aiagent/api/missions         token — {workspace, task}   → agcmd eng
//	POST /aiagent/api/messages         token — {workspace, message}→ agcmd dispatch
//	POST /aiagent/api/runs/:id/answer  token — {answer}            → agcmd eng answer
//	POST /aiagent/api/runs/:id/approve token                       → agcmd eng approve
//	POST /aiagent/api/runs/:id/abort   token                       → agcmd eng abort
//	GET  /aiagent/api/sessions/:id/messages token — redacted user/assistant text
//	POST /aiagent/api/sessions/:id/message  token — {message} → that session
//	POST /aiagent/api/sessions/:id/answer   token — {option: n} one choice, or {ask: {tabs,
//	                                    answers, submit, chat}} a whole AskUserQuestion (ask.go)
//	                                   (agcmd dispatch, or relay for own bg sessions)
//	POST /aiagent/api/sessions/:id/keys     token — {key: "Up"} one key on a menu the screen shows (keys.go)
//	POST /aiagent/api/connect/pair     token — {origin} → one-time pairing code + QR for the phone app (pair.go)
//	POST /aiagent/api/connect/pair/cancel token — ends one of the caller's pairing codes, by id (pair.go)
//	POST /aiagent/api/connect/pair/confirm admin — {sas} the 6 digits a phone paired over the relay shows (pair_relay.go; absent unless --relay-noise)
//	POST /aiagent/api/relay/enable    admin web token only, never over the relay — {enabled} → the per-host "use the relay" switch, default off (relay_switch.go)
//	GET  /aiagent/api/relay/status    admin web token only, never over the relay — switch, connected, bound, quota numbers (no tier, no secret)
//	POST /aiagent/api/relay/bind-proof admin web token only, never over the relay — {store,sid} → the host's bind proof for the push Worker (bindproof_http.go; 503 unless --relay-noise)
//	GET  /aiagent/api/connect/devices     token — paired phones in the caller's scope (devices.go)
//	POST /aiagent/api/connect/devices/:id/revoke token — end one paired phone (devices.go)
//	POST /aiagent/pair                 no token — {code} → the token, once, within 10 minutes (pair.go)
//	POST /aiagent/api/tokens/:id/pair  admin — {token, origin} → one-time pairing QR for a user token it holds (pair.go)
//	POST /aiagent/login-qr             no token — {origin} → a QR the app scans to sign this browser in (loginqr.go)
//	GET  /aiagent/login-qr/:id         no token, nonce header — pending, or the browser's new token once (loginqr.go)
//	POST /aiagent/api/login-qr/:id/info|approve token — the app sees who asks, then approves (loginqr.go)
//	POST /aiagent/api/push/devices     token — {handle} from the phone app's relay (push.go)
//	POST /aiagent/api/uploads          token — raw image or zip body → {path} for a message
//	POST /aiagent/api/sessions/:id/model token — /model <opus|sonnet|haiku> via the session's channel
//	POST /aiagent/api/sessions/:id/mode token (admin) — {action:"cycle"} presses Shift+Tab once in the session's pane
//	POST /aiagent/api/sessions/:id/stop token — claude stop <id> (own bg session)
//	                                   or agcmd restart <ws> (CLI in a agcmd pane);
//	                                   interactive/foreign sessions are refused
//	POST /aiagent/api/sessions/:id/remove token (admin) — dismiss an ended
//	                                   spawned session: kill its aiagent-ws-*
//	                                   tmux session, drop its record
//	POST /aiagent/api/sessions/:id/parent token (admin) — {parent: id|""} put a session under another, or back in the list (adopt.go)
//	POST /aiagent/api/sessions/:id/restart token — stop and resume on the installed claude
//	POST /aiagent/api/sessions/:id/resume token — start a stopped session on its
//	                                   own conversation, in the background
//	                                   (claude --bg --resume); nothing typed
//
// The on/off switch and the token live in the CLI, not on this listener.
package world

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/joinanny/aiagent/internal/apijob"
	"html"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/audit"
	"github.com/joinanny/aiagent/internal/orchestrator"
	"github.com/joinanny/aiagent/internal/planner"
	"github.com/joinanny/aiagent/internal/taskstore"
	"github.com/joinanny/aiagent/web"
)

// TokenHeader carries the AI Agent World access token.
const TokenHeader = "X-Aiagent-Token"

// uiFS is the embedded browser UI. It lives in its own root package so the
// tree sits at web/ rather than buried inside this package: //go:embed cannot
// reach a parent directory, so the embed declaration has to live beside the
// files it embeds.
var uiFS = web.FS

type envelope struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	Details any    `json:"details,omitempty"`
}

func okEnv(d any) envelope            { return envelope{Code: "SUCCESS", Details: d} }
func failEnv(code, m string) envelope { return envelope{Code: code, Message: m} }

// Service wires the switch, the collector and the audit log to HTTP.
type Service struct {
	Store     *Store
	Collector *Collector
	Auditor   *audit.Logger
	// renames types waiting web renames into the CLI (names_deferred.go).
	renames deferredRenames
	// reverts returns raised models to their default (modelrevert.go).
	reverts modelReverts
	// forge is where merged branches are looked up and deleted (branchcleanup.go);
	// the zero value is the real GitHub and GitLab.
	forge forgeAPI
	// cleanup remembers what branch clean-up has looked at.
	cleanup branchCleanupState
	// sentUnknownAt is when unknown sent messages were last read (sent.go),
	// under sentMu.
	sentUnknownAt time.Time
	// SentSendingTimeout is how long a typed message may show no sign of
	// arriving before it is resolved (sent_stuck.go); 0 is sentSendingTimeout.
	SentSendingTimeout time.Duration
	// cliPane reads the screen of a session's pane (clierror_track.go); nil is
	// tmux. Tests set it.
	cliPane func(ctx context.Context, sid string) (string, bool)
	// Tasks is the PM's task log; nil means the task routes are absent.
	Tasks *taskstore.Store
	// Orch dispatches and follows tasks; nil means dispatch is off.
	Orch *orchestrator.Orchestrator
	// PM is the central planner and PMThread its conversation log; with either
	// nil the PM routes are absent and review pages offer no second opinion.
	PM       PMAgent
	PMThread *planner.Thread
	// pmDeliver types the PM brief into a session; nil means the web's own
	// message path (pm_session.go). Tests replace it.
	pmDeliver func(ctx context.Context, sessionID, text string) error
	// pmRoomOf names the room account a session lives in, "" for the admin's
	// own; nil asks the OS-user teammates (pm_session.go). Tests replace it.
	pmRoomOf func(ctx context.Context, sessionID string) string

	// actions is what rooms ask the admin to do next (admin_actions.go)
	actions *adminActionStore
	// actionSend keeps sends to the admin one at a time (adminsend.go)
	actionSend sync.Mutex
	// night is the night queue; nightSend keeps its ticks one at a time
	// (night_queue.go)
	night     *nightStore
	nightSend sync.Mutex
	// OSUsers is set when each user token gets its own OS user (osusers.go).
	OSUsers *OSUsers
	// rootClaudeAt is when root's Claude was last made to refresh
	// (keepRootClaude); guarded by ownAccountsMu.
	rootClaudeAt time.Time
	// RelayPairing is the relay's side of pairing over the relay (pair_relay.go); nil with the relay off.
	RelayPairing RelayPairing
	// RelayTestOrigin is the one ws:// or wss:// origin the page's "Relay (test)" client may open a WebSocket to
	// (slice W2). Empty (the default, and always with the relay off) leaves the page CSP exactly as it was.
	RelayTestOrigin string
	// RelayServerID is this server's relay id (cmd/aiagent sets it with --relay-noise; "" otherwise). GET /me
	// carries it so the page can refuse a pairing link made for another server.
	RelayServerID string
	// RelayBindSigner is the relay identity that signs bind proofs (bindproof_http.go); nil with --relay-noise
	// off, then the route answers 503. bindNow and bindRand stand in for the clock and crypto/rand in tests;
	// bindHits are the callers' recent proofs, under mu.
	RelayBindSigner BindProofSigner
	bindNow         func() time.Time
	bindRand        io.Reader
	bindHits        map[string][]time.Time
	// RelayLink is the running relay client's status for GET /relay/status (relay_switch.go); nil with --relay-noise off.
	RelayLink RelayLink
	// AllowSharedUsers lets a user identity be made without --os-users
	// (AIAGENT_ALLOW_SHARED_USERS=1, sharedmode.go); off by default.
	AllowSharedUsers bool
	// AllowedHosts, when set, are the only Host names answered besides
	// loopback ones (hosts.go); empty answers every name.
	AllowedHosts []string
	userTickets  map[string]userTicket
	// Preview is set when rooms have pages of their own (preview.go).
	Preview *Preview
	// PushRelay is the relay phone notifications go through (push.go);
	// empty turns them off.
	PushRelay string
	// UpdateRepo is the checkout the web page updates from (selfupdate.go);
	// empty means the one packaging/install.sh recorded.
	UpdateRepo string
	// mcp is the sessions' MCP tools (delegations.go); nil turns them off.
	mcp *agentMCP
	// hb is the hand-back exchange (handback.go), made on first use.
	hb     *Exchange
	hbOnce sync.Once
	// mcpCallerFor and agentSendFn replace the process lookup and the typing
	// into sessions in tests.
	mcpCallerFor func(ctx context.Context, pid int) (*Session, error)
	agentSendFn  func(ctx context.Context, sid, text, origin string) (string, error)
	update       updateState
	release      releaseUpdate
	setup        setupCache // setup.go: the setup wizard's status, kept 5 s
	pushSource   func(context.Context, Identity) ([]PushItem, error)
	push         pushState
	// auto-close of finished child sessions (autoclose.go); closeStopFn
	// stands in for Collector.Stop in tests
	closeStopFn func(context.Context, string) (string, error)
	closeMu     sync.Mutex
	closeFailed map[string]time.Time
	// Duties records what each room is for (roomduties.go); nil without rooms.
	Duties  *RoomDuties
	roomRev roomReviewCache
	roomCap roomCaptureState
	mates   mateCache
	// events are the live streams (events.go)
	events eventHub

	mu       sync.Mutex
	failures map[string][]time.Time
	// lastWrite is the admin's (every admin token and phone), userWrites each
	// user token's: one user's writes never slow the admin or another user.
	lastWrite  time.Time
	userWrites map[string]time.Time
	// keyHits are each identity's menu keys in the last keyWindow (keys.go).
	keyHits map[string][]time.Time
	// wakes are each identity's wakes of finished sessions in the last
	// wakeWindow (allowWake)
	wakes map[string][]time.Time
	// uploads is the admin's limit, userUploads each user token's
	uploads     uploadLimiter
	userUploads map[string]*uploadLimiter
	tickets     map[string]viewTicket
	// sends remembers recent sends so one is never typed twice (sendonce.go)
	sends sendOnce
	// pair holds the phone app's one-time pairing tickets (pair.go)
	pair pairState
	// loginQR holds the browsers waiting to be signed in by the app (loginqr.go)
	loginQR loginQRState

	policyOnce sync.Once
	// bgCancel stops the background loops Mount starts; bgWG lets Close wait
	// for the ones that read shared state. The server never calls Close.
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	// recs are the task and evidence records (task_records.go), opened on first use
	recs     *recordStore
	recsOnce sync.Once

	// the API-key research jobs (apijobs_http.go); apiExec is a test seam
	apiStore *apijob.Store
	apiOnce  sync.Once
	apiExec  apijob.ExecFunc

	// cmds is the command ledger the Dashboard reads (command_ledger.go)
	cmds     *commandLedger
	cmdsOnce sync.Once

	// bg tracks background PM calls so tests and shutdown can wait for them.
	bg       sync.WaitGroup
	agentsMu sync.Mutex
	agentsAt time.Time
	agents   []planner.AgentBrief

	// ver stands in for Version in tests that upgrade the service under an
	// open page (stale_page_test.go); nil is Version
	ver atomic.Pointer[string]
}

// viewTicket lets one iframe load one review page without the API token.
type viewTicket struct {
	reviewID string
	expires  time.Time
}

// NewService returns a service with packaged defaults.
func NewService(store *Store, col *Collector, auditor *audit.Logger) *Service {
	s := &Service{Store: store, Collector: col, Auditor: auditor, failures: map[string][]time.Time{}}
	if store != nil && store.AdminRoom == nil {
		// read at call time: Duties and OSUsers are set after NewService
		store.AdminRoom = func(room string) bool {
			return s.OSUsers != nil && s.Duties.Load()[room] == DutyAdmin
		}
	}
	if col != nil && store != nil {
		s.actions = &adminActionStore{dir: store.dir, now: col.now}
		s.night = &nightStore{dir: store.dir}
	}
	if col != nil && col.TrustedRoots == nil && store != nil {
		col.TrustedRoots = func() []string { return LoadTrustedRoots(store.dir) }
	}
	if col != nil && col.StateDir == "" && store != nil {
		col.StateDir = store.dir
	}
	if col != nil && col.OnTrust == nil {
		col.OnTrust = s.auditTrust
	}
	if col != nil && col.ModelTier == nil && store != nil {
		col.ModelTier = func(m string) string {
			p := s.LoadPolicy()
			return modelTierOf(m, p.Tiers, p.Defaults)
		}
	}
	if col != nil && col.DefaultModel == nil && store != nil {
		col.DefaultModel = func() string { return s.LoadPolicy().Defaults.ClaudeAdmin }
	}
	if col != nil && col.CodexDefault == nil && store != nil {
		col.CodexDefault = func() string {
			p := s.LoadPolicy()
			if p.CodexDefaultModel != "" {
				return p.CodexDefaultModel
			}
			return p.Defaults.Codex
		}
	}
	if col != nil && col.AutoApprove == nil && store != nil {
		col.AutoApprove = func() bool { return s.LoadPolicy().AutoApproveStart }
	}
	if col != nil && col.ModelDefaults == nil && store != nil {
		col.ModelDefaults = func() ModelDefaults { return s.LoadPolicy().Defaults }
	}
	if col != nil && col.SubagentEnv == nil && store != nil {
		col.SubagentEnv = func() []string { return subagentEnv(s.LoadPolicy().Tiers) }
	}
	return s
}

const (
	maxFailures    = 10
	maxFailureKeys = 4096
	failureWindow  = 5 * time.Minute
	writeSpacing   = time.Second
	securityHeader = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
)

func (s *Service) tooManyFailures(ip string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.failures[ip][:0]
	for _, t := range s.failures[ip] {
		if now.Sub(t) < failureWindow {
			kept = append(kept, t)
		}
	}
	s.failures[ip] = kept
	return len(kept) >= maxFailures
}

func (s *Service) recordFailure(ip string, now time.Time) {
	s.mu.Lock()
	s.failures[ip] = append(s.failures[ip], now)
	// a full table loses its stalest address, never everyone: wiping it
	// unlocked the guesser who filled it
	evictOldest(s.failures, maxFailureKeys)
	s.mu.Unlock()
}

// evictOldest drops the addresses whose last failure is oldest until m holds
// at most max of them.
func evictOldest(m map[string][]time.Time, max int) {
	for len(m) > max {
		var oldest string
		var at time.Time
		for k, ts := range m {
			last := time.Time{}
			if len(ts) > 0 {
				last = ts[len(ts)-1]
			}
			if oldest == "" || last.Before(at) {
				oldest, at = k, last
			}
		}
		delete(m, oldest)
	}
}

// clientAddr is the address wrong tokens are counted against.
//
// Through the Cloudflare tunnel every request arrives from loopback, so the
// peer address alone would put every visitor in one bucket and let anyone lock
// the owner out. When the peer is loopback, the visitor address the tunnel
// adds (Cf-Connecting-Ip) is used instead. Only loopback may name it: a client
// reaching the service directly is counted by its own address, or it could
// pick a fresh one for every guess.
func clientAddr(c fiber.Ctx) string {
	return visitorKey(c.IP(), c.Get("Cf-Connecting-Ip"), c.Get("X-Forwarded-For"), currentTrustedProxies())
}

// lockoutKey is clientAddr's decision on plain values with no other proxy
// named, so it can be tested without a socket (see proxies.go).
func lockoutKey(peer, cfConnectingIP string) string {
	return visitorKey(peer, cfConnectingIP, "", nil)
}

// hidden answers 404 so a disabled feature is indistinguishable from absent.
func hidden(c fiber.Ctx) error {
	return c.Status(fiber.StatusNotFound).JSON(failEnv("NOT_FOUND", "not found"))
}

func (s *Service) gate(c fiber.Ctx) error {
	if !s.Store.Enabled() {
		return hidden(c)
	}
	// The token is checked before the lockout, and a valid one is always let
	// in: anyone on this machine can name any visitor address (clientAddr),
	// and could otherwise lock the owner out by guessing under theirs. Only
	// wrong tokens are counted.
	var (
		who        Identity
		tokenSum   [32]byte
		ok         bool
		usedTicket bool
		ticketAs   string
	)
	if tok := c.Get(TokenHeader); tok != "" {
		tokenSum = sha256.Sum256([]byte(tok))
		who, ok = s.Store.IdentifyHash(tokenSum)
	} else if c.Method() == fiber.MethodGet && c.Path() == apiPrefix+"/events" {
		if tk, got := s.takeEventTicket(c.Query("ticket")); got {
			who, ok = s.Store.IdentifyHash(tk.tokenSum)
			if ok {
				tokenSum, usedTicket, ticketAs = tk.tokenSum, true, tk.as
			}
		}
	}
	if !ok {
		now := time.Now()
		ip := clientAddr(c)
		if s.tooManyFailures(ip, now) {
			return c.Status(fiber.StatusTooManyRequests).JSON(failEnv("AIAGENT_LOCKED", "ใส่ token ผิดหลายครั้งเกินไป รอสักครู่แล้วลองใหม่"))
		}
		s.recordFailure(ip, now)
		return c.Status(fiber.StatusUnauthorized).JSON(failEnv("AIAGENT_TOKEN_INVALID", "ไม่มี token หรือ token ของ AI Agent World ไม่ถูกต้อง"))
	}
	c.Set("X-Content-Type-Options", "nosniff")
	c.Locals("identity", who)
	c.Locals("tokenSum", tokenSum)
	if usedTicket {
		c.Locals("eventTicket", true)
		c.Locals("eventAs", ticketAs)
	}
	if who.Role != RoleAdmin && !s.userMay(c) {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	if who.DeviceID != "" && !deviceMay(c) && !s.deviceRoomAccounts(c, who) && !s.deviceRoomVault(c, who) {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_DEVICE_FORBIDDEN", "ทำจากโทรศัพท์ไม่ได้ ใช้หน้าเว็บด้วย token ของ admin"))
	}
	if who.Role != RoleAdmin && !userTextAllowed(c) {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_COMMAND_BLOCKED", "คำสั่งนี้ใช้ได้เฉพาะ admin"))
	}
	// the admin's rules for this user, before the request reaches the room
	if err := s.userRulesGate(c, who); err != nil {
		return s.fail(c, err)
	}
	// before a send is handed to a room: the room's instance checks again
	return s.once(c, func() error { return s.route(c, who) })
}

// route sends a request on to the room it belongs to, or to this service's
// own handlers.
func (s *Service) route(c fiber.Ctx, who Identity) error {
	if s.OSUsers != nil {
		target, home := who.OSUser, ""
		if who.Role == RoleAdmin {
			target = strings.Clone(c.Get(AsHeader))
			if target == "" && who.RoomAdmin() {
				home = who.OSUser
			}
		} else if target == "" {
			// never let a user without an account reach the admin's own agents
			return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "token นี้ไม่มีห้อง ให้ขอ token ใหม่จาก admin"))
		}
		path := strings.TrimPrefix(c.Path(), apiPrefix)
		local := localPath(path)
		if target != "" && !local {
			return s.forwardToRoom(c, who, target)
		}
		// an admin-duty account works from its own room (homePath); every
		// session on the machine stays in reach through the routing below
		if home != "" && !local && homePath(c.Method(), path) {
			return s.forwardAudited(c, home)
		}
		// an admin acts on a room's session straight from the list: the
		// request goes to the room that session lives in
		if target == "" && !local {
			if m := sessionPathRE.FindStringSubmatch(strings.TrimPrefix(c.Path(), apiPrefix)); m != nil {
				if mate := s.teammateOf(c.Context(), "", m[1]); mate != "" {
					return s.forwardAudited(c, strings.Clone(mate))
				}
			}
			// and answers a review page filed in a room the same way
			if m := reviewPathRE.FindStringSubmatch(strings.TrimPrefix(c.Path(), apiPrefix)); m != nil {
				if room := s.roomOfReview(c.Context(), m[1]); room != "" {
					s.roomRev.Lock()
					s.roomRev.at = time.Time{} // the answer changes the list
					s.roomRev.Unlock()
					return s.forwardToRoom(c, who, strings.Clone(room))
				}
			}
		}
	}
	return c.Next()
}

// indexPage is index.html with the version serving it, which app.js keeps as
// the version of the page it is: a tab loaded before an upgrade then knows,
// even when it signs in afterwards, that it is old (v1.29.1).
func (s *Service) indexPage(c fiber.Ctx) error {
	if !s.Store.Enabled() {
		return hidden(c)
	}
	b, err := fs.ReadFile(uiFS, "index.html")
	if err != nil {
		return hidden(c)
	}
	b = bytes.Replace(b, []byte(`<meta name="aiagent-version" content="">`), []byte(`<meta name="aiagent-version" content="`+html.EscapeString(s.version())+`">`), 1)
	s.pageHeaders(c)
	c.Set("Cache-Control", "no-cache, no-store, must-revalidate, no-transform")
	c.Status(fiber.StatusOK).Type("html")
	return c.Send(b)
}

func (s *Service) pageHeaders(c fiber.Ctx) {
	c.Set("Content-Security-Policy", s.pageCSP())
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Referrer-Policy", "no-referrer")
	c.Set("X-Frame-Options", "DENY")
}

// pageCSP is securityHeader, plus the relay origin in connect-src when the operator started the relay test path
// (RelayTestOrigin). Nothing else changes: still no inline script or style, no other origin.
func (s *Service) pageCSP() string {
	// defence in depth: cmd/aiagent already validates the origin; a value with any CSP-significant character
	// (a second source list, a directive, a wildcard) never reaches the header
	if s.RelayTestOrigin == "" || strings.ContainsAny(s.RelayTestOrigin, ";, \t\r\n'\"*") {
		return securityHeader
	}
	return strings.Replace(securityHeader, "connect-src 'self'", "connect-src 'self' "+s.RelayTestOrigin, 1)
}

func (s *Service) asset(name, typ string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if !s.Store.Enabled() {
			return hidden(c)
		}
		b, err := fs.ReadFile(uiFS, name)
		if err != nil {
			return hidden(c)
		}
		s.pageHeaders(c)
		c.Set("Cache-Control", "no-cache, no-store, must-revalidate, no-transform")
		c.Status(fiber.StatusOK).Type(typ)
		return c.Send(b)
	}
}

// Close stops the background loops Mount started and waits for the usage
// ledger loop to leave. The server runs until the process ends and never
// calls it; tests do, so no loop outlives its test.
func (s *Service) Close() {
	s.policyOnce.Do(func() {})
	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.bgWG.Wait()
}

// Mount registers the page and API. When this service shares a listener with
// another app, call it BEFORE that app's static fallback so /aiagent is never
// answered with the other app's UI.
func (s *Service) Mount(app *fiber.App) {
	s.policyOnce.Do(func() {
		var ctx context.Context
		ctx, s.bgCancel = context.WithCancel(context.Background())
		s.StartPolicy(ctx)
		s.StartOutbox(ctx)
		s.StartOrchestrator(ctx)
		s.StartPush(ctx)
		s.StartUsageLedger(ctx)
		s.StartDispatchCount(ctx)
		s.StartUploadPrune(ctx)
		s.StartDeferredRenames(ctx)
		s.StartModelReverts(ctx)
		s.StartQuotaDowngrade(ctx)
		s.StartBranchCleanup(ctx)
	})
	// The preview host serves rooms' pages on its own listener; nothing of
	// this one is reachable by that name.
	app.Use(func(c fiber.Ctx) error {
		if s.Preview.onHost(string(c.Request().Host())) {
			return c.SendStatus(fiber.StatusNotFound)
		}
		if !s.hostAllowed(string(c.Request().Host())) {
			return hidden(c)
		}
		return c.Next()
	})
	page := s.indexPage
	// On its own hostname — behind a tunnel or a reverse proxy — the /aiagent
	// prefix is redundant, so the root serves the page itself rather than
	// bouncing through a redirect the operator then sees in the address bar.
	// The page's own asset and API URLs stay absolute under /aiagent, so both
	// entry points load exactly the same application.
	//
	// Like every other route it answers 404 while the switch is off: anything
	// else here would announce that something is installed at this address.
	app.Get("/", page)
	app.Get("/aiagent", page)
	app.Get("/aiagent/", page)
	app.Get("/aiagent/i18n.js", s.asset("i18n.js", "js"))
	app.Get("/aiagent/i18n_ja.js", s.asset("i18n_ja.js", "js"))
	app.Get("/aiagent/i18n_ru.js", s.asset("i18n_ru.js", "js"))
	app.Get("/aiagent/i18n_zh.js", s.asset("i18n_zh.js", "js"))
	// The usage page opens from the Help menu, on its own, so it answers on
	// both entry points like the page does; its script is the one thing it
	// loads (the manuals at its foot need the browser's token).
	app.Get("/guide", s.guidePage)
	app.Get("/aiagent/guide", s.guidePage)
	app.Get("/aiagent/guide.js", s.asset("guide.js", "js"))
	app.Get("/aiagent/app.js", s.asset("app.js", "js"))
	// The "Relay (test)" client (slice W2), loaded by app.js only when that switch is on. Static files, no token.
	app.Get("/aiagent/relay/relay-client.js", s.asset("relay/relay-client.js", "js"))
	app.Get("/aiagent/relay/relay-ui.js", s.asset("relay/relay-ui.js", "js"))
	app.Get("/aiagent/styles.css", s.asset("styles.css", "css"))
	// The manifest is what makes this installable to a home screen. It is not
	// secret, but it still answers 404 while the switch is off like everything
	// else, so a disabled install stays indistinguishable from an absent one.
	app.Get("/aiagent/manifest.webmanifest", func(c fiber.Ctx) error {
		if !s.Store.Enabled() {
			return hidden(c)
		}
		b, err := fs.ReadFile(uiFS, "manifest.webmanifest")
		if err != nil {
			return hidden(c)
		}
		// Set the header directly: Type() treats its argument as a file
		// extension, and "application/manifest+json" is not one, so the
		// manifest went out as application/octet-stream and was ignored.
		s.pageHeaders(c)
		c.Set("Content-Type", "application/manifest+json; charset=utf-8")
		return c.Status(fiber.StatusOK).Send(b)
	})
	app.Get("/aiagent/assets/:name", s.handleAsset)
	app.Get("/aiagent/fonts/:name", s.handleFont)
	app.Get("/aiagent/review-view/:ticket", s.handleReviewView)
	// the phone app trades a one-time pairing code for its token (pair.go)
	app.Post("/aiagent/pair", s.handlePairRedeem)
	// a terminal or VS Code session's own `aiagent channel` (channels_http.go)
	s.mountChannels(app)
	s.mountAgentMCP(app)
	// a browser on the login page asks to be signed in by the app, and
	// polls with its own nonce (loginqr.go)
	app.Post("/aiagent/login-qr", s.handleLoginQRCreate)
	app.Get("/aiagent/login-qr/:id", s.handleLoginQRPoll)

	api := app.Group("/aiagent/api", s.gate)
	api.Get("/me", s.handleMe)
	api.Post("/push/devices", s.handlePushDeviceAdd)
	api.Post("/connect/pair", s.handleConnectPair)
	api.Post("/connect/pair/cancel", s.handleConnectPairCancel)
	api.Post("/connect/pair/confirm", s.handlePairConfirm)
	api.Post("/relay/bind-proof", s.handleBindProof)
	api.Post("/relay/enable", s.handleRelayEnable)
	api.Get("/relay/status", s.handleRelayStatus)
	api.Get("/connect/devices", s.handleDeviceList)
	api.Post("/connect/devices/:id/revoke", s.handleDeviceRevoke)
	api.Post("/login-qr/:id/info", s.handleLoginQRInfo)
	api.Post("/login-qr/:id/approve", s.handleLoginQRApprove)
	api.Get("/update", s.handleUpdateCheck)
	api.Get("/update/release", s.handleReleaseCheck)
	api.Post("/update", s.handleUpdateApply)
	api.Post("/push/devices/remove", s.handlePushDeviceRemove)
	api.Get("/guides/:name", s.handleGuide)
	api.Get("/guide-admin", s.handleGuideAdmin)
	api.Get("/sow-template", s.handleSOWTemplate)
	api.Get("/rooms", s.handleRooms)
	api.Post("/rooms", s.handleSetRooms)
	api.Get("/vault", s.handleVault)
	api.Post("/vault", s.handleVaultAdd)
	api.Post("/vault/:id/remove", s.handleVaultRemove)
	api.Post("/vault/:id/edit", s.handleVaultEdit)
	api.Get("/tokens", s.handleTokens)
	api.Post("/tokens", s.handleTokenCreate)
	api.Post("/tokens/:id/revoke", s.handleTokenRevoke)
	api.Post("/tokens/:id/reissue", s.handleTokenReissue)
	api.Post("/tokens/:id/duty", s.handleTokenDuty)
	api.Post("/rooms/:room/capabilities", s.handleRoomCapabilities)
	api.Post("/tokens/:id/pair", s.handleTokenPair)
	s.mountRules(api)
	s.mountRemote(api)
	api.Post("/preview/ticket", s.handlePreviewTicket)
	// a room's own instance; the admin service has no work folder to show
	api.Get("/preview/state", s.handlePreviewState)
	api.Get("/preview/file", s.handlePreviewFile)
	api.Post("/preview/review", s.handlePreviewReview)
	// a room's agent asked for a capture (roomspool.go); only the admin
	// service, through the room's socket, calls these
	api.Get("/preview/capture/wanted", s.handleCaptureWanted)
	api.Post("/preview/capture/result", s.handleCaptureResult)
	api.Get("/snapshot", s.handleSnapshot)
	api.Post("/events/ticket", s.handleEventTicket)
	api.Get("/events", s.handleEvents)
	api.Get("/sessions/:id", s.handleSession)
	api.Post("/sessions", s.handleCreateSession)
	api.Get("/runs/:id/log", s.handleRunLog)
	api.Post("/missions", s.handleMission)
	api.Post("/sessions/:id/stop", s.handleStop)
	// admin only (not in userRoutes)
	api.Post("/sessions/:id/remove", s.handleRemoveEnded)
	api.Post("/sessions/:id/resume", s.handleResume)
	api.Post("/sessions/:id/restart", s.handleRestart)
	api.Get("/sessions/:id/messages", s.handleMessages)
	api.Get("/sessions/:id/suggest", s.handleSuggest)
	api.Post("/uploads", s.handleUpload)
	api.Get("/uploads/:name", s.handleUploadGet)
	api.Post("/sessions/:id/message", s.handleSessionMessage)
	s.mountTasks(api)
	s.mountTaskRecords(api)
	s.mountAPIJobs(api)
	s.mountPM(api)
	api.Post("/sessions/:id/model", s.handleSessionModel)
	api.Post("/sessions/:id/answer", s.handleSessionAnswer)
	api.Post("/sessions/:id/keys", s.handleSessionKey)
	api.Post("/sessions/:id/name", s.handleSessionName)
	api.Post("/sessions/:id/look", s.handleSessionLook)
	api.Post("/sessions/:id/mode", s.handleSessionMode)
	api.Post("/sessions/:id/admin", s.handleSessionAdmin)
	api.Post("/sessions/:id/parent", s.handleSessionParent)
	s.mountFaces(api)
	s.mountEnvironments(api)
	api.Post("/messages", s.handleMessage)
	api.Post("/runs/:id/answer", s.handleAnswer)
	api.Post("/runs/:id/approve", s.handleRunStatus("approve"))
	api.Post("/runs/:id/abort", s.handleRunStatus("abort"))
	api.Get("/accounts", s.handleAccounts)
	api.Post("/accounts/own", s.handleOwnAccounts)
	api.Post("/accounts/codex/api-key", s.handleCodexAPIKey)
	api.Post("/accounts/claude/keychain", s.handleClaudeKeychain)
	api.Post("/accounts/:provider/login", s.handleLogin)
	api.Post("/accounts/:provider/code", s.handleLoginCode)
	api.Post("/accounts/:provider/cancel", s.handleLoginCancel)
	api.Post("/accounts/:provider/logout", s.handleLogout)
	api.Post("/sessions/:id/pending/cancel", s.handleCancelPending)
	api.Get("/sessions/:id/sent", s.handleSent)
	api.Post("/sessions/:id/sent/:mid/edit", s.handleSentEdit)
	api.Post("/sessions/:id/sent/:mid/cancel", s.handleSentCancel)
	api.Get("/reviews", s.handleReviews)
	api.Get("/models", s.handleModels)
	api.Get("/clis", s.handleCLIs)
	api.Post("/clis/update", s.handleCLIUpdate)
	// admin only (not in userRoutes): the setup wizard's status (setup.go)
	api.Get("/setup/status", s.handleSetupStatus)
	api.Get("/policy", s.handlePolicy)
	api.Post("/policy", s.handleSetPolicy)
	api.Post("/policy/defaults", s.handleSetModelDefaults)
	api.Post("/policy/tiers", s.handleSetModelTiers)
	api.Post("/policy/model", s.handleSetMainModel)
	api.Post("/policy/autoapprove", s.handleSetAutoApprove)
	api.Post("/policy/delete-merged-branches", s.handleSetDeleteMergedBranches)
	api.Post("/policy/quota-downgrade", s.handleSetQuotaDowngrade)
	api.Post("/policy/idle", s.handleSetIdle)
	api.Get("/usage", s.handleUsage)
	api.Get("/dashboard", s.handleDashboard)
	api.Post("/codex/model", s.handleCodexModel)
	api.Post("/reviews/:id/view", s.handleReviewTicket)
	api.Get("/reviews/:id/code", s.handleReviewCode)
	api.Post("/reviews/:id/compose", s.handleReviewCompose)
	api.Post("/reviews/:id/decision", s.handleReviewDecision)
	api.Get("/admin-actions", s.handleAdminActions)
	api.Post("/admin-actions", s.handleAdminActionRequest)
	api.Post("/admin-actions/session", s.handleAdminActionSession)
	api.Post("/admin-actions/bundle", s.handleAdminActionBundle)
	api.Post("/admin-actions/:id/approve", s.handleAdminActionApprove)
	api.Post("/admin-actions/:id/reject", s.handleAdminActionReject)
	api.Post("/admin-actions/:id/retry", s.handleAdminActionRetry)
	// admin only, and closed to phones (night_queue.go)
	api.Get("/night-queue", s.handleNightQueue)
	api.Post("/night-queue", s.handleNightQueueAdd)
	api.Post("/night-queue/settings", s.handleNightQueueSettings)
	api.Post("/night-queue/:id/approve", s.handleNightQueueApprove)
	api.Post("/night-queue/:id/cancel", s.handleNightQueueCancel)
	// anything else under /aiagent stays 404 (never the webinit SPA)
	app.All("/aiagent/*", hidden)
}

// There is deliberately no HTTP route that turns the service on, off, or
// rotates its token. Those three used to sit on a host installer's listener
// behind a first-boot code; here the switch is the local CLI only (`aiagent enable` /
// `disable` / `rotate-token`). The web can make user tokens, admins only, and
// a user token always grants less than the admin token that made it.

var assetName = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}\.(png|jpg)$`)

// fontName is the allowlist for /aiagent/fonts/. Fonts live on their own
// route rather than under assets/ because they need a year-long immutable
// cache and a different content type, and because widening assetName to
// accept woff2 would also widen every scene-image path.
var fontName = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}\.woff2$`)

// handleFont serves one embedded web font. The files are content-addressed by
// weight and subset and never change in place, so they are safe to pin for a
// year; a new font means a new file name.
func (s *Service) handleFont(c fiber.Ctx) error {
	name := c.Params("name")
	if !s.Store.Enabled() || !fontName.MatchString(name) {
		return hidden(c)
	}
	b, err := fs.ReadFile(uiFS, "fonts/"+name)
	if err != nil {
		return hidden(c)
	}
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Cache-Control", "private, max-age=31536000, immutable")
	c.Set("Content-Type", "font/woff2")
	return c.Status(fiber.StatusOK).Send(b)
}

// handleAsset serves one embedded scene image (allowlisted names only).
func (s *Service) handleAsset(c fiber.Ctx) error {
	name := c.Params("name")
	if !s.Store.Enabled() || !assetName.MatchString(name) {
		return hidden(c)
	}
	b, err := fs.ReadFile(uiFS, "assets/"+name)
	if err != nil {
		return hidden(c)
	}
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Cache-Control", "private, max-age=86400")
	c.Status(fiber.StatusOK).Type(strings.TrimPrefix(filepath.Ext(name), "."))
	return c.Send(b)
}

func (s *Service) handleSnapshot(c fiber.Ctx) error {
	return c.JSON(okEnv(s.snapshotFor(c.Context(), identity(c))))
}

// snapshotFor is what /snapshot answers who on this service (the live events
// fingerprint the same value, events.go).
func (s *Service) snapshotFor(ctx context.Context, who Identity) Snapshot {
	snap := s.Collector.Snapshot(ctx)
	snap.Sessions = s.applyNames(snap.Sessions)
	snap.nonNil() // applyNames can hand back nil for an empty list
	snap.Sessions = s.applyLastErrors(snap.Sessions, s.Collector.now())
	snap.Pending = s.PendingFor("")
	snap.Sent = s.sentStatuses(who, time.Now())
	snap = s.forRole(who, snap)
	if s.OSUsers != nil && who.Role == RoleAdmin {
		// the rooms too, so the admin sees what each user sees
		rooms, _ := s.teammates(ctx, "")
		snap.Sessions = append(snap.Sessions, rooms...)
		// and their workspaces, to open a new session in (X-Aiagent-As)
		snap.RoomWorkspaces = s.roomWorkspaces(ctx, "")
		snap.RoomRemotes = s.remotesNow()
	}
	if who.Role == RoleAdmin {
		s.markRoles(snap.Sessions)
		s.markPM(snap.Sessions)
		// the badge on the rules inbox (userrules.go)
		snap.RuleRequests = s.pendingRuleRequests()
	}
	return snap
}

func (s *Service) handleSession(c fiber.Ctx) error {
	d, err := s.Collector.Detail(c.Context(), c.Params("id"))
	if err != nil {
		return s.fail(c, err)
	}
	// a protected session is never woken, so it is never reported resumable
	if s.protections(c.Context()).covers(d.Session.SessionID) {
		d.Session.ResumeFirst = d.Session.Resumable && identity(c).Role == RoleAdmin
		d.Session.Resumable = false
	}
	if identity(c).Role == RoleAdmin {
		d.Session.PM = s.isPMSession(d.Session.SessionID)
	}
	return c.JSON(okEnv(d))
}

func (s *Service) handleRunLog(c fiber.Ctx) error {
	lines, err := s.Collector.RunLog(c.Params("id"), 60)
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(fiber.Map{"lines": lines}))
}

func (s *Service) fail(c fiber.Ctx, err error) error {
	var ae *APIError
	if errors.As(err, &ae) {
		return c.Status(proxySafe(ae.Status)).JSON(failEnv(ae.Code, ae.Msg))
	}
	return c.Status(fiber.StatusInternalServerError).JSON(failEnv("AIAGENT_INTERNAL", "เกิดข้อผิดพลาดภายใน"))
}

func paramsHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// mutate runs one audited, rate-limited write. An audit failure aborts the
// action: nothing reaches an agent unaudited.
func (s *Service) mutate(c fiber.Ctx, rpc string, params []string, fn func() (any, error)) error {
	if !s.allowWrite(identity(c), time.Now()) {
		return c.Status(fiber.StatusTooManyRequests).JSON(failEnv("AIAGENT_SLOW_DOWN", "ทำได้ 1 คำสั่งต่อวินาที รอสักครู่แล้วลองใหม่"))
	}
	return s.audited(c, rpc, params, fn)
}

// audited runs one write and its audit records. The caller has done the rate
// limit: mutate for the one write a second, handleSessionKey for its own.
func (s *Service) audited(c fiber.Ctx, rpc string, params []string, fn func() (any, error)) error {
	sub := subject(c)
	ph := paramsHash(params...)
	if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: sub, ParamsHash: ph}); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(failEnv("AIAGENT_AUDIT_FAILED", "เขียนบันทึก audit ไม่ได้ จึงไม่ได้ทำคำสั่งนี้"))
	}
	details, err := fn()
	rec := audit.Record{Event: "result", RPC: rpc, AdminSub: sub, ParamsHash: ph, Result: "ok"}
	if err != nil {
		rec.Result, rec.Err = "error", err.Error()
	}
	m, _ := details.(fiber.Map)
	if note, ok := m[auditNoteKey].(string); ok { // counts for the log, not for the client
		delete(m, auditNoteKey)
		if err == nil {
			rec.Result = "ok " + note
		}
	}
	if id, ok := m["runId"].(string); ok && id != "" {
		rec.JobID = id
	}
	_ = s.Auditor.Write(rec)
	if err != nil {
		return s.fail(c, err)
	}
	s.Collector.invalidate()
	return c.JSON(okEnv(details))
}

// userKey names a user token for the per-identity limits; "" is the admin.
// A user's phones share their room's limit.
func userKey(who Identity) string {
	if who.UserID != "" {
		return "id:" + who.UserID
	}
	if who.Role == RoleAdmin {
		return ""
	}
	return "name:" + who.Name
}

// wakeBurst wakes per wakeWindow for each identity. A wake starts a whole CLI,
// so it is limited more tightly than a plain write.
const (
	wakeBurst  = 3
	wakeWindow = time.Minute
)

// allowWake counts a wake against who's wakeBurst in wakeWindow.
func (s *Service) allowWake(who Identity, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wakes == nil {
		s.wakes = map[string][]time.Time{}
	}
	k := userKey(who)
	var kept []time.Time
	for _, t := range s.wakes[k] {
		if now.Sub(t) < wakeWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= wakeBurst {
		s.wakes[k] = kept
		return false
	}
	s.wakes[k] = append(kept, now)
	return true
}

// wakeForMessage starts a finished session before a message is typed into it.
// The route has already checked who may message this session (userMay in the
// gate). Here it refuses a protected session for everyone, counts the wake,
// and audits it by the params hash only. A session that needs no wake is left
// alone and returns false.
func (s *Service) wakeForMessage(c fiber.Ctx, id string) (bool, error) {
	ctx := c.Context()
	if !s.Collector.wakeNeeded(ctx, id) {
		return false, nil
	}
	if s.protections(ctx).covers(id) {
		return false, ErrConflict("session นี้ปักหมุดเป็นของผู้ดูแล ข้อความจึงไม่เปิดมันต่อเอง — กด \"เปิดต่อ\" ก่อน แล้วส่งงานอีกครั้ง")
	}
	if !s.allowWake(identity(c), time.Now()) {
		return false, &APIError{429, "AIAGENT_SLOW_DOWN", "ส่งงานให้ agent ที่พักอยู่ได้ 3 ครั้งต่อนาที รอสักครู่แล้วลองใหม่"}
	}
	sub, ph := subject(c), paramsHash(id)
	if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: "aiagent.sessionWake", AdminSub: sub, ParamsHash: ph}); err != nil {
		return false, &APIError{500, "AIAGENT_AUDIT_FAILED", "เขียนบันทึก audit ไม่ได้ จึงยังไม่ได้ส่ง"}
	}
	woken, err := s.Collector.WakeSession(ctx, id)
	rec := audit.Record{Event: "result", RPC: "aiagent.sessionWake", AdminSub: sub, ParamsHash: ph, Result: "ok"}
	if err != nil {
		rec.Result, rec.Err = "error", err.Error()
	}
	_ = s.Auditor.Write(rec)
	return woken, err
}

// allowWrite spaces each identity's writes writeSpacing apart.
func (s *Service) allowWrite(who Identity, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := userKey(who)
	if k == "" {
		if now.Sub(s.lastWrite) < writeSpacing {
			return false
		}
		s.lastWrite = now
		return true
	}
	if s.userWrites == nil {
		s.userWrites = map[string]time.Time{}
	}
	if now.Sub(s.userWrites[k]) < writeSpacing {
		return false
	}
	for x, t := range s.userWrites {
		if now.Sub(t) >= writeSpacing {
			delete(s.userWrites, x) // user tokens are few; the table stays small
		}
	}
	s.userWrites[k] = now
	return true
}

// uploadsFor is the upload limiter of one identity.
func (s *Service) uploadsFor(who Identity) *uploadLimiter {
	k := userKey(who)
	if k == "" {
		return &s.uploads
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.userUploads == nil {
		s.userUploads = map[string]*uploadLimiter{}
	}
	l := s.userUploads[k]
	if l == nil {
		l = &uploadLimiter{}
		s.userUploads[k] = l
	}
	return l
}

func (s *Service) handleCreateSession(c fiber.Ctx) error {
	var body CreateSessionRequest
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	who := identity(c)
	if who.Role != RoleAdmin {
		prov, ok := normalizeSpawnProvider(body.Provider)
		if !ok || !s.businessForUser(who).Allows(prov) {
			return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
		}
		body.Role = RoleUser
	} else if c.Get(AsHeader) != "" || (s.Collector != nil && s.Collector.IsUserRoom) {
		body.Role = RoleUser
	}
	// who opens it: a room is told by the main service, the only caller
	// holding its token; the main service names its own caller and never
	// reads the header a browser sent (userrules.go)
	if s.Collector != nil && s.Collector.IsUserRoom {
		body.CreatedByRole, body.CreatedBy = parseCreator(c.Get(creatorHeader))
		if body.WorkspaceType == "remote" {
			rw, also, err := remoteFromHeaders(c.Get(remoteHostHeader), c.Get(remotePathHeader), c.Get(remoteLabelHeader), c.Get(remoteAlsoHeader))
			if err != nil {
				return s.fail(c, err)
			}
			body.Remote, body.RemoteAlso = rw, also
		}
		if n, err := strconv.Atoi(c.Get(maxSessionsHeader)); err == nil && n > 0 {
			body.MaxRunning = n
		}
	} else {
		body.CreatedByRole, body.CreatedBy = creatorOf(who)
	}
	return s.mutate(c, "aiagent.sessionCreate", []string{body.Workspace, body.Provider, body.Model, body.Name, body.Prompt}, func() (any, error) {
		res, err := s.Collector.CreateSession(c.Context(), body)
		out := createSessionAnswer{CreateSessionResult: res}
		// a first prompt is a command; opening a session alone is not
		if err == nil && strings.TrimSpace(body.Prompt) != "" {
			s.countCommand(c, res.SessionID)
			out.CommandSID = res.SessionID
		}
		return out, err
	})
}

func (s *Service) handleMission(c fiber.Ctx) error {
	var body struct {
		Workspace string `json:"workspace"`
		Provider  string `json:"provider"`
		Task      string `json:"task"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	return s.mutate(c, "aiagent.mission", []string{body.Workspace, body.Provider, body.Task}, func() (any, error) {
		runID, ws, err := s.Collector.Dispatch(c.Context(), body.Workspace, body.Provider, body.Task)
		if err != nil && body.Workspace == "" && body.Provider != "" {
			if ae, ok := err.(*APIError); ok && ae.Status == fiber.StatusConflict {
				res, serr := s.Collector.spawnForMission(c.Context(), body.Provider, body.Task)
				if serr == nil {
					out := fiber.Map{
						"workspace": res.Workspace,
						"sessionId": res.SessionID,
						"workDir":   res.WorkDir,
						"branch":    res.Branch,
						"provider":  res.Provider,
					}
					s.commandSent(c, out, res.SessionID)
					return out, nil
				}
				// the routing 409 alone hid why no session opened
				return fiber.Map{"workspace": ws}, missionSpawnError(ae, serr)
			}
		}
		out := fiber.Map{"runId": runID, "workspace": ws}
		if err == nil {
			s.commandSent(c, out, s.runCommandSid(c, ws, runID))
		}
		return out, err
	})
}

// runCommandSid is where a command to an agcmd job is counted: the session
// running its workspace, or the run itself when none is known.
func (s *Service) runCommandSid(c fiber.Ctx, workspace, runID string) string {
	if sid := s.Collector.workspaceSession(c.Context(), workspace); sid != "" {
		return sid
	}
	return runID
}

// missionSpawnError joins the routing conflict with the reason the fallback
// session could not open, and the next step, so neither is lost.
func missionSpawnError(route *APIError, spawn error) error {
	status, code, reason := fiber.StatusInternalServerError, "AIAGENT_SPAWN_FAILED", spawn.Error()
	var ae *APIError
	if errors.As(spawn, &ae) {
		status, code, reason = ae.Status, ae.Code, ae.Msg
	}
	return &APIError{status, code, route.Msg + " และเปิด session ใหม่ให้ไม่ได้: " + reason + " — แก้ตามนี้ หรือเปิด session เองจากปุ่ม + New session"}
}

func (s *Service) handleMessage(c fiber.Ctx) error {
	var body struct {
		Workspace string `json:"workspace"`
		Message   string `json:"message"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	if identity(c).Role != RoleAdmin {
		// a workspace is not protected by its name alone: the session that
		// runs in it may be on the guard's list (pinned or protected)
		w, ok := s.Collector.lookupWorkspace(body.Workspace)
		if ok && w.protected {
			return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
		}
		if sid := s.Collector.workspaceSession(c.Context(), body.Workspace); sid != "" && s.protections(c.Context()).covers(sid) {
			return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
		}
	}
	return s.mutate(c, "aiagent.message", []string{body.Workspace, body.Message}, func() (any, error) {
		// The web's workspace chat posts here (web/app.js). agcmd dispatch
		// never calls this route, so a send here is counted as human.
		res, err := s.sendTracked(c.Context(), outgoing{Text: body.Message, Sender: userKey(identity(c)), Origin: originHuman, Source: SourceWorkspace, Await: true},
			func(ctx context.Context) (string, string, error) {
				err := s.Collector.Message(ctx, body.Workspace, body.Message)
				return s.Collector.workspaceSession(ctx, body.Workspace), "agcmd dispatch " + body.Workspace, err
			})
		if err != nil {
			return fiber.Map{"workspace": body.Workspace}, err
		}
		delivery := res.Delivery
		if delivery == "" {
			delivery = DeliveryUnknown
		}
		out := res.fields(fiber.Map{"workspace": body.Workspace, "delivery": delivery, "sessionId": res.SessionID})
		s.commandSent(c, out, res.SessionID)
		return out, nil
	})
}

func (s *Service) handleAnswer(c fiber.Ctx) error {
	var body struct {
		Answer string `json:"answer"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	id := c.Params("id")
	return s.mutate(c, "aiagent.answer", []string{id, body.Answer}, func() (any, error) {
		if err := s.Collector.Answer(c.Context(), id, body.Answer); err != nil {
			return fiber.Map{"runId": id}, err
		}
		out := fiber.Map{"runId": id}
		ws := ""
		if rf, err := s.Collector.loadRun(id); err == nil {
			ws = rf.Workspace
		}
		s.commandSent(c, out, s.runCommandSid(c, ws, id))
		return out, nil
	})
}

func (s *Service) handleRunStatus(action string) fiber.Handler {
	return func(c fiber.Ctx) error {
		id := c.Params("id")
		return s.mutate(c, "aiagent."+action, []string{id}, func() (any, error) {
			return fiber.Map{"runId": id}, s.Collector.SetRunStatus(c.Context(), id, action)
		})
	}
}

func (s *Service) handleMessages(c fiber.Ctx) error {
	limit := fiber.Query[int](c, "limit", 60)
	if limit < 1 || limit > 200 {
		limit = 60
	}
	msgs, err := s.Collector.Messages(c.Context(), c.Params("id"), limit)
	if err != nil {
		return s.fail(c, err)
	}
	msgs = s.withCLIErrors(c.Params("id"), msgs, limit)
	return c.JSON(okEnv(fiber.Map{"messages": msgs}))
}

func (s *Service) handleUpload(c fiber.Ctx) error {
	if !s.uploadsFor(identity(c)).allow(time.Now()) {
		return c.Status(fiber.StatusTooManyRequests).JSON(failEnv("AIAGENT_SLOW_DOWN", "อัปโหลดถี่เกินไป รอ 1 นาที"))
	}
	body := c.Body()
	sum := sha256.Sum256(body)
	sub := subject(c)
	ph := hex.EncodeToString(sum[:])[:32]
	if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: "aiagent.upload", AdminSub: sub, ParamsHash: ph}); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(failEnv("AIAGENT_AUDIT_FAILED", "เขียนบันทึก audit ไม่ได้ จึงไม่รับไฟล์"))
	}
	p, err := SaveUploadWithHint(filepath.Join(s.Store.dir, "uploads"), body, c.Get(UploadHintHeader), time.Now())
	rec := audit.Record{Event: "result", RPC: "aiagent.upload", AdminSub: sub, ParamsHash: ph, Result: "ok"}
	if err != nil {
		rec.Result, rec.Err = "error", err.Error()
	}
	_ = s.Auditor.Write(rec)
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(fiber.Map{"path": p}))
}

var uploadName = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{16}\.(png|jpg|gif|webp)$`)

// handleUploadGet returns one previously uploaded image (token-gated) so the
// page can preview what was sent. A stored zip is never served: the name
// pattern admits pictures only.
func (s *Service) handleUploadGet(c fiber.Ctx) error {
	name := c.Params("name")
	if !uploadName.MatchString(name) {
		return hidden(c)
	}
	b, err := os.ReadFile(filepath.Join(s.Store.dir, "uploads", name))
	if err != nil {
		return hidden(c)
	}
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Cache-Control", "private, max-age=3600")
	c.Status(fiber.StatusOK).Type(strings.TrimPrefix(filepath.Ext(name), "."))
	return c.Send(b)
}

func (s *Service) handleSessionModel(c fiber.Ctx) error {
	if who := identity(c); who.Role != RoleAdmin {
		// Business Mode counts only for an --os-users room user, as in handleCodexModel
		roomUser := s.OSUsers != nil && who.OSUser != ""
		if !roomUser || !s.businessForUser(who).Allows("claude") || s.protections(c.Context()).covers(c.Params("id")) {
			return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
		}
	}
	var body struct {
		Model string `json:"model"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	id := c.Params("id")
	return s.mutate(c, "aiagent.sessionModel", []string{id, body.Model}, func() (any, error) {
		how, err := s.Collector.SetModel(c.Context(), id, body.Model)
		if err == nil {
			s.modelSetOnWeb(id)
		}
		return fiber.Map{"sessionId": id, "model": body.Model, "via": how}, err
	})
}

func (s *Service) handleSessionMessage(c fiber.Ctx) error {
	var body struct {
		Message string `json:"message"`
		// ResendOf is the failed message this one sends again (sent.go).
		ResendOf string `json:"resendOf"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	id := c.Params("id")
	return s.mutate(c, "aiagent.sessionMessage", []string{id, body.Message}, func() (any, error) {
		// A finished session is started first (wake.go), so the message goes
		// to a session that is running. "woken" says it was started for this.
		woken, err := s.wakeForMessage(c, id)
		if err != nil {
			return fiber.Map{"sessionId": id}, err
		}
		ctx, note := withSendNote(c.Context())
		// An agent that is mid-task cannot be typed into. Rather than lose
		// the message — the picture it refers to is already uploaded — the
		// outbox holds it and delivers it when the session is free.
		res, err := s.sendTracked(ctx, outgoing{SessionID: id, Text: body.Message, Sender: userKey(identity(c)), Origin: originHuman, Source: SourceMessage, Await: true},
			func(ctx context.Context) (string, string, error) {
				how, err := s.Collector.SendToSession(ctx, id, body.Message)
				return id, how, err
			})
		if err != nil {
			return fiber.Map{"sessionId": id, "via": res.Via}, err
		}
		out := res.fields(fiber.Map{"sessionId": id, "woken": woken})
		if !res.Queued {
			out["via"], out["delivery"] = res.Via, res.Delivery
		}
		if body.ResendOf != "" {
			s.markResent(id, body.ResendOf, res.MessageID, identity(c))
		}
		// optional: other text cleared from the agent's input box first
		if d := note.ClearedDraft(); d != "" && !res.Queued {
			out["clearedDraft"] = d
		}
		s.commandSent(c, out, id)
		return out, nil
	})
}

func (s *Service) handleCancelPending(c fiber.Ctx) error {
	id := c.Params("id")
	return s.mutate(c, "aiagent.pendingCancel", []string{id}, func() (any, error) {
		return fiber.Map{"sessionId": id, "cancelled": s.CancelPending(id, "")}, nil
	})
}

func (s *Service) handleStop(c fiber.Ctx) error {
	id := c.Params("id")
	return s.mutate(c, "aiagent.stop", []string{id}, func() (any, error) {
		how, err := s.Collector.Stop(c.Context(), id)
		return fiber.Map{"sessionId": id, "via": how}, err
	})
}

// handleRemoveEnded dismisses an ended spawned session from the List.
func (s *Service) handleRemoveEnded(c fiber.Ctx) error {
	id := c.Params("id")
	return s.mutate(c, "aiagent.removeEnded", []string{id}, func() (any, error) {
		return fiber.Map{"sessionId": id}, s.Collector.RemoveEnded(c.Context(), id)
	})
}

func (s *Service) handleResume(c fiber.Ctx) error {
	id := c.Params("id")
	return s.mutate(c, "aiagent.resume", []string{id}, func() (any, error) {
		state, err := s.Collector.ResumeSession(c.Context(), id)
		if err == nil {
			// a rename made on the web while it was not running goes in now,
			// if the session is already idle; otherwise the poll does it
			s.applyDeferredRename(c.Context(), id)
		}
		return fiber.Map{"sessionId": id, "state": state}, err
	})
}

// handleRestart is stop then resume in one audited write, for a session on an
// older Claude Code. Admin and admin's phone only, as resume is.
func (s *Service) handleRestart(c fiber.Ctx) error {
	id := c.Params("id")
	return s.mutate(c, "aiagent.restart", []string{id}, func() (any, error) {
		err := s.Collector.RestartSession(c.Context(), id)
		if err == nil {
			s.applyDeferredRename(c.Context(), id)
		}
		return fiber.Map{"sessionId": id}, err
	})
}

// handleSessionName sets or clears an operator-chosen name. It is a write, so
// it goes through mutate() for the audit record and the write rate limit like
// every other write.
func (s *Service) handleSessionName(c fiber.Ctx) error {
	id := c.Params("id")
	var body struct {
		Name string `json:"name"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return s.fail(c, ErrBadRequest(`expected {"name": "..."}`))
	}
	return s.mutate(c, "aiagent.renameSession", []string{id}, func() (any, error) {
		name, err := cleanSessionName(body.Name)
		if err != nil {
			return nil, err
		}

		// Ask the CLI to rename itself first. `/rename` inside the session is
		// the only supported way to change the name Claude Code holds, and it
		// is the only outcome where the two agree: a local alias always
		// disagrees with one side or the other.
		//
		// job: a background job keeps its alias across session moves, so an
		// alias left under an earlier session id of the job counts too.
		job := jobOf(s.Collector.sessionByID(c.Context(), id))
		if name != "" {
			if via, err := s.Collector.RenameInCLI(c.Context(), id, name); err == nil {
				// The CLI owns the name now, so no alias is needed — and a
				// leftover one would override the very rename just made.
				if _, err := s.setSessionName(id, "", "", false, job); err != nil {
					return nil, err
				}
				return fiber.Map{"sessionId": id, "name": name, "via": via, "syncedToCli": true, "cliPending": false}, nil
			}
		}

		// Not reachable, not Claude Code, or clearing the name: keep a local
		// alias. The CLI's own name goes with it, so a later /rename there
		// takes the name back rather than being ignored.
		//
		// A Claude Code session that can take /rename later (finished and
		// resumable, or busy in a pane of ours) keeps the alias pending, and
		// it is typed in when the session is back and idle (names_deferred.go).
		// A finished session's listed name is only a placeholder, not the CLI's
		// name, so no "over" is kept for it: the alias then shows until the
		// rename has gone in.
		sessions := s.Collector.Snapshot(c.Context()).Sessions
		over := s.cliName(sessions, id)
		var ss *Session
		for i := range sessions {
			if sessions[i].SessionID == id {
				ss = &sessions[i]
			}
		}
		pending := name != "" && canDeferRename(ss)
		if pending && !ss.Live {
			over = ""
		}
		name, err = s.setSessionName(id, name, over, pending, job)
		return fiber.Map{"sessionId": id, "name": name, "via": "local", "syncedToCli": false, "cliPending": pending}, err
	})
}

func (s *Service) handleAccounts(c fiber.Ctx) error {
	m := fiber.Map{"accounts": s.Collector.Accounts(c.Context())}
	if col := s.Collector; col.IsUserRoom {
		// the room's "use my own AI accounts" switch (ownaccounts.go)
		m["ownAccounts"], m["room"] = col.OwnAccounts(), col.RoomName
	} else if s.OSUsers != nil {
		// whether the rooms have root's Codex key (roomcodex.go), never the key
		set := s.codexAPIKey() != ""
		accs := m["accounts"].([]Account)
		for i := range accs {
			if accs[i].Provider == "codex" {
				accs[i].APIKey = &set
			}
		}
	}
	return c.JSON(okEnv(m))
}

func (s *Service) handleLogin(c fiber.Ctx) error {
	var body struct {
		Email string `json:"email"`
	}
	_ = c.Bind().Body(&body)
	p := c.Params("provider")
	return s.mutate(c, "aiagent.accountLogin", []string{p, body.Email}, func() (any, error) {
		f, err := s.Collector.StartLogin(c.Context(), p, strings.TrimSpace(body.Email))
		return fiber.Map{"provider": p, "login": f}, err
	})
}

// handleClaudeKeychain: POST /accounts/claude/keychain {"key": "<file login
// key>"}, the Accounts page's "use the web sign-in" on macOS (admin only).
func (s *Service) handleClaudeKeychain(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "เฉพาะ admin"))
	}
	var body struct {
		Key string `json:"key"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	return s.mutate(c, "aiagent.claudeKeychain", []string{"claude"}, func() (any, error) {
		l, err := s.Collector.UseClaudeFileLogin(c.Context(), strings.TrimSpace(body.Key))
		return fiber.Map{"provider": "claude", "login": l}, err
	})
}

func (s *Service) handleLoginCode(c fiber.Ctx) error {
	var body struct {
		Code string `json:"code"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	p := c.Params("provider")
	return s.mutate(c, "aiagent.accountCode", []string{p, body.Code}, func() (any, error) {
		return fiber.Map{"provider": p}, s.Collector.SubmitLoginCode(c.Context(), p, body.Code)
	})
}

func (s *Service) handleLoginCancel(c fiber.Ctx) error {
	p := c.Params("provider")
	return s.mutate(c, "aiagent.accountCancel", []string{p}, func() (any, error) {
		return fiber.Map{"provider": p}, s.Collector.CancelLogin(c.Context(), p)
	})
}

func (s *Service) handleLogout(c fiber.Ctx) error {
	p := c.Params("provider")
	return s.mutate(c, "aiagent.accountLogout", []string{p}, func() (any, error) {
		return fiber.Map{"provider": p}, s.Collector.Logout(c.Context(), p)
	})
}

func (s *Service) handleReviews(c fiber.Ctx) error {
	return c.JSON(okEnv(fiber.Map{"reviews": s.reviewListFor(c.Context(), identity(c))}))
}

// reviewListFor is what /reviews answers who on this service.
func (s *Service) reviewListFor(ctx context.Context, who Identity) []Review {
	rs := s.Collector.Reviews()
	if rs == nil {
		rs = []Review{}
	}
	rs = s.reviewsOf(ctx, who, rs)
	if who.Role == RoleAdmin {
		more, _ := s.roomReviews(ctx)
		rs = append(rs, more...)
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].CreatedAt.After(rs[j].CreatedAt) })
	}
	return rs
}

const reviewViewCSP = "sandbox allow-scripts allow-popups; default-src 'none'; img-src data: blob:; media-src data: blob:; font-src data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'"

func (s *Service) handleReviewTicket(c fiber.Ctx) error {
	// Params point into fasthttp's reused buffer; copy before keeping it
	id := strings.Clone(c.Params("id"))
	if _, err := s.Collector.ReviewPage(id); err != nil {
		return s.fail(c, err)
	}
	var rb [24]byte
	_, _ = rand.Read(rb[:])
	t := hex.EncodeToString(rb[:])
	now := time.Now()
	s.mu.Lock()
	if s.tickets == nil {
		s.tickets = map[string]viewTicket{}
	}
	for k, v := range s.tickets {
		if now.After(v.expires) {
			delete(s.tickets, k)
		}
	}
	s.tickets[t] = viewTicket{reviewID: id, expires: now.Add(2 * time.Minute)}
	s.mu.Unlock()
	return c.JSON(okEnv(fiber.Map{"url": "/aiagent/review-view/" + t}))
}

// handleReviewView serves a review page once per ticket, in an opaque-origin
// sandbox (no access to the token, cookies or the API) with no network.
func (s *Service) handleReviewView(c fiber.Ctx) error {
	if !s.Store.Enabled() {
		return hidden(c)
	}
	t := strings.Clone(c.Params("ticket"))
	if done, err := s.userReview(c, t); done {
		return err
	}
	s.mu.Lock()
	v, ok := s.tickets[t]
	delete(s.tickets, t)
	s.mu.Unlock()
	if !ok || time.Now().After(v.expires) {
		return hidden(c)
	}
	page, err := s.Collector.ReviewPage(v.reviewID)
	if err != nil {
		return hidden(c)
	}
	c.Set("Content-Security-Policy", reviewViewCSP)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Referrer-Policy", "no-referrer")
	c.Set("X-Frame-Options", "SAMEORIGIN")
	c.Set("Cache-Control", "no-store, no-transform")
	c.Status(fiber.StatusOK).Type("html")
	return c.Send(withReviewFrame(page))
}

// handleReviewCode answers the review's code tab: the diff of the commit the
// page describes, read from the room's own checkout.
func (s *Service) handleReviewCode(c fiber.Ctx) error {
	v, err := s.Collector.ReviewCodeDiff(strings.Clone(c.Params("id")))
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(v))
}

func (s *Service) handleReviewCompose(c fiber.Ctx) error {
	var body struct {
		Items []ReviewItem `json:"items"`
		Note  string       `json:"note"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	decision, reply, err := s.Collector.ComposeReview(c.Params("id"), body.Items, body.Note)
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(fiber.Map{"decision": decision, "reply": reply}))
}

func (s *Service) handleReviewDecision(c fiber.Ctx) error {
	var body struct {
		Decision string       `json:"decision"`
		Note     string       `json:"note"`
		Items    []ReviewItem `json:"items"`
		Send     bool         `json:"send"`
		// SendTo is a running session the admin picked to take the answer when
		// the review's own cannot be reached.
		SendTo string `json:"sendTo"`
		// Resend sends an answered review's unconfirmed reply again; the page
		// sets it only after the operator chose "send again".
		Resend bool `json:"resend"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	id := c.Params("id")
	return s.mutate(c, "aiagent.reviewDecision", []string{id, body.Decision, body.Note, fmt.Sprint(body.Items), fmt.Sprint(body.Send), body.SendTo}, func() (any, error) {
		if body.SendTo != "" && !sessionUUIDRE.MatchString(body.SendTo) {
			return nil, ErrBadRequest("session ปลายทางไม่ถูกต้อง")
		}
		var deliver ReviewDeliver
		if body.Send {
			deliver = s.deliverReviewTo(userKey(identity(c)), body.SendTo)
		}
		var reply string
		var sent *ReviewSent
		var err error
		if body.Send && body.Resend {
			reply, sent, err = s.Collector.ResendReview(c.Context(), id, deliver)
		} else {
			reply, sent, err = s.Collector.DecideReview(c.Context(), id, body.Decision, body.Note, body.Items, deliver)
		}
		out := fiber.Map{"reviewId": id, "reply": reply, "via": ""}
		if err == nil && !body.Resend {
			// a delegated task moves on, and the session that asked is told
			s.reviewDecided(id, sent != nil)
		}
		if sent != nil {
			out["via"], out["delivery"], out["queued"] = sent.Via, sent.Delivery, sent.Queued
			if sent.MessageID != "" {
				out["messageId"], out["status"] = sent.MessageID, sent.Status
				if sent.Queued {
					out["position"] = sent.Position
				}
			}
			if err == nil {
				s.commandSent(c, out, sent.SessionID)
			}
		}
		return out, err
	})
}

// deliverReview sends a review answer to the review's own session. A busy
// agent gets it from the outbox when it is free, like any web message, and
// a sent one is checked against the session's transcript.
func (s *Service) deliverReview(ctx context.Context, r *Review, reply string) (ReviewSent, error) {
	return s.deliverReviewTo("", "")(ctx, r, reply)
}

// deliverReviewTo is deliverReview for the person who answered (userKey),
// who may then edit or cancel it while it is queued.
func (s *Service) deliverReviewTo(sender, to string) ReviewDeliver {
	return func(ctx context.Context, r *Review, reply string) (ReviewSent, error) {
		return s.sendReviewAnswer(ctx, r, reply, sender, to)
	}
}

// otherSessionLine tells a session that takes an answer for another one.
const otherSessionLine = "(aiagent: หน้าตรวจนี้ session อื่นเป็นผู้ส่ง แต่ส่งคำตอบกลับไปที่นั่นไม่ได้ เจ้าของจึงเลือกส่งให้ session นี้)"

// sendReviewAnswer types reply into the review's own session, or into the
// running session to when the admin picked one (kept for a resend).
func (s *Service) sendReviewAnswer(ctx context.Context, r *Review, reply, sender, to string) (ReviewSent, error) {
	if to == "" {
		to = r.SentTo
	}
	target := r
	if to != "" {
		other := *r
		// no runtime: a session that is not running is not brought back
		other.SessionID, other.Runtime = to, ""
		target = &other
		reply += "\n" + otherSessionLine
	}
	if t := s.reviewTask(r.ID); t != "" {
		reply += "\n(task_id " + t + ": file the next round with the aiagent tool file_review and this task_id)"
	}
	res, err := s.sendTracked(ctx, outgoing{Text: reply, Sender: sender, Source: SourceReview, ReviewID: r.ID, Await: true},
		func(ctx context.Context) (string, string, error) { return s.Collector.SendReview(ctx, target, reply) })
	if err != nil {
		return ReviewSent{}, err
	}
	return ReviewSent{Via: res.Via, Delivery: res.Delivery, Queued: res.Queued, SessionID: res.SessionID, MessageID: res.MessageID, Status: res.Status, Position: res.Position, To: to}, nil
}

func (s *Service) handleModels(c fiber.Ctx) error {
	type opt struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	var cl []opt
	for _, m := range s.Collector.ClaudeModelMenu() {
		cl = append(cl, opt{m[0], m[1]})
	}
	return c.JSON(okEnv(fiber.Map{"claude": cl, "agy": s.Collector.AgyModels(), "codex": s.Collector.CodexModels(), "codexDefault": s.Collector.CodexDefaultModel(), "tiers": tierTable(s.LoadPolicy(), s.Collector.IsUserRoom)}))
}

func (s *Service) handleCLIs(c fiber.Ctx) error {
	return c.JSON(okEnv(fiber.Map{"clis": s.Collector.InstalledCLIs(c.Context()), "update": s.Collector.CLIUpdateStatus()}))
}

func (s *Service) handleCLIUpdate(c fiber.Ctx) error {
	return s.mutate(c, "aiagent.cliUpdate", nil, func() (any, error) {
		_, err := s.Collector.StartCLIUpdate()
		return fiber.Map{"update": s.Collector.CLIUpdateStatus()}, err
	})
}

func (s *Service) handlePolicy(c fiber.Ctx) error {
	// trustedRoots is read-only here: the roots in effect (env or policy),
	// changed only with `aiagent trust-roots` on the machine itself.
	return c.JSON(okEnv(s.policyPayload()))
}

// policyPayload is what GET /policy returns (the live events fingerprint the
// same value, events.go).
func (s *Service) policyPayload() fiber.Map {
	roots := []string{}
	if s.Collector != nil && s.Collector.TrustedRoots != nil {
		roots = append(roots, s.Collector.TrustedRoots()...)
	}
	return fiber.Map{"policy": s.LoadPolicy(), "trustedRoots": roots}
}

func (s *Service) handleSetPolicy(c fiber.Ctx) error {
	var body map[string]any
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
		}
	}
	return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_AUTO_MODEL_REMOVED", "ยกเลิกระบบลดโมเดลอัตโนมัติแล้ว — ผู้ดูแลเปลี่ยนโมเดลเองเท่านั้น"))
}

func (s *Service) handleSetModelDefaults(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	var body ModelDefaults
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	return s.mutate(c, "aiagent.modelDefaults", []string{body.ClaudeAdmin, body.ClaudeNew, body.Agy, body.Codex}, func() (any, error) {
		p, err := s.SetModelDefaults(body)
		if err == nil && s.Collector != nil {
			s.Collector.invalidate()
		}
		return fiber.Map{"policy": p}, err
	})
}

// handleSetAutoApprove switches whether new sessions start in the CLI's safe
// auto-approve mode. Admin only; running sessions are not touched.
func (s *Service) handleSetAutoApprove(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.Bind().Body(&body); err != nil || body.Enabled == nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", `expected {"enabled": true|false}`))
	}
	on := *body.Enabled
	return s.mutate(c, "aiagent.autoApproveStart", []string{fmt.Sprint(on)}, func() (any, error) {
		p, err := s.SetAutoApproveStart(on)
		return fiber.Map{"policy": p}, err
	})
}

// handleSetDeleteMergedBranches switches the clean-up of merged review
// branches (branchcleanup.go). Admin only; no screen has it, it is an API and
// policy.json setting.
func (s *Service) handleSetDeleteMergedBranches(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.Bind().Body(&body); err != nil || body.Enabled == nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", `expected {"enabled": true|false}`))
	}
	on := *body.Enabled
	return s.mutate(c, "aiagent.deleteMergedBranches", []string{fmt.Sprint(on)}, func() (any, error) {
		p, err := s.SetDeleteMergedBranches(on)
		return fiber.Map{"policy": p}, err
	})
}

// handleSetQuotaDowngrade switches the automatic downgrade by plan quota
// (quotadowngrade.go). Admin only; API and policy.json, no screen has it.
func (s *Service) handleSetQuotaDowngrade(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	var body struct {
		Enabled      *bool   `json:"enabled"`
		ThresholdPct float64 `json:"thresholdPct"`
	}
	if err := c.Bind().Body(&body); err != nil || body.Enabled == nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", `expected {"enabled": true|false, "thresholdPct": 0-100 (optional)}`))
	}
	on, pct := *body.Enabled, body.ThresholdPct
	return s.mutate(c, "aiagent.quotaDowngradeSwitch", []string{fmt.Sprint(on), fmt.Sprint(pct)}, func() (any, error) {
		p, err := s.SetQuotaDowngrade(on, pct)
		return fiber.Map{"policy": p}, err
	})
}

func (s *Service) handleSetMainModel(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	var body struct {
		Model string `json:"model"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	return s.mutate(c, "aiagent.mainModel", []string{body.Model}, func() (any, error) {
		p, err := s.SetMainModel(body.Model)
		if err == nil && s.Collector != nil {
			s.Collector.invalidate()
		}
		return fiber.Map{"policy": p}, err
	})
}

func (s *Service) handleCodexModel(c fiber.Ctx) error {
	if who := identity(c); who.Role != RoleAdmin {
		if s.OSUsers == nil || who.OSUser == "" || !s.businessForUser(who).Allows("codex") {
			return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
		}
	}
	var body struct {
		Model string `json:"model"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	return s.mutate(c, "aiagent.codexModel", []string{body.Model}, func() (any, error) {
		// The choice is aiagent's own (policy.json in its state dir): the
		// service's unit keeps ~/.codex read-only on purpose. An admin or
		// Business Mode user acting inside a room is forwarded to that room's
		// own instance (route), which stores it in its own state dir; this
		// handler only ever writes the state of the instance it runs in.
		before, err := s.SetCodexDefault(body.Model)
		if err != nil {
			return nil, err
		}
		s.Collector.invalidate()
		prev := before.CodexDefaultModel
		if prev == "" {
			prev = s.Collector.codexConfigModel()
		}
		return fiber.Map{"model": body.Model, "previous": prev, "home": "aiagent"}, nil
	})
}

func (s *Service) handleSetIdle(c fiber.Ctx) error {
	var body struct {
		Enabled  bool    `json:"enabled"`
		Minutes  int     `json:"minutes"`
		MaxQuota float64 `json:"maxQuota"`
		Target   string  `json:"target"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	return s.mutate(c, "aiagent.idlePolicy", []string{fmt.Sprint(body.Enabled), fmt.Sprint(body.Minutes), fmt.Sprint(body.MaxQuota), body.Target}, func() (any, error) {
		p, err := s.SetIdlePolicy(body.Enabled, body.Minutes, body.MaxQuota, body.Target)
		return fiber.Map{"policy": p}, err
	})
}

func (s *Service) handleSuggest(c fiber.Ctx) error {
	v, err := s.Collector.Suggest(c.Context(), c.Params("id"))
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(fiber.Map{"suggestion": v}))
}
