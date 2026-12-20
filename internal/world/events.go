// internal/world/events.go
//
// POST /aiagent/api/events/ticket: mints a single-use, 30-second ticket for
// opening GET /aiagent/api/events with a browser EventSource (which cannot
// send X-Aiagent-Token). Only sha256(ticket) and the caller's token hash are
// kept in memory.
//
// GET /aiagent/api/events: server-sent events (authenticated by X-Aiagent-Token
// or ?ticket=<ticket>) that tell a page or the phone app WHAT changed, so it
// refetches only that instead of polling everything every few seconds. An event
// never carries content:
//
//	event: hello    data: {"rev":N,"version":V}  right after connect; V is the
//	                                             release serving it
//	event: snapshot data: {"rev":N}              the caller's /snapshot changed
//	event: session  data: {"id":"<id>","rev":N}  that session's messages changed
//	event: sent     data: {"id":"<id>","rev":N}  the status of a message sent to
//	                                             that session changed (sent.go):
//	                                             GET /sessions/<id>/sent
//	event: reviews  data: {"rev":N}              the caller's /reviews changed
//	event: tasks    data: {"rev":N}              /tasks changed (admin web only)
//	event: pm       data: {"rev":N}              /pm changed (admin web only)
//	event: policy   data: {"rev":N}              /policy changed (admin web only)
//	: ping                                       every 20 s, for proxies
//
// One watcher, running only while a stream is open, looks every ~1.5 s at
// each scope that has a stream (a scope is what one identity's /snapshot
// would show: the admin, the admin viewing a room, one user) and compares a
// fingerprint of it with the last one. Clients never cause a collection of
// their own. A session id is only ever sent to a stream whose own snapshot
// lists that session readable: a user never hears of a protected session.
//
// With --os-users the main service watches the rooms itself rather than
// proxying a room's own stream: it fetches the room's /snapshot and /reviews
// over the room's socket (the same requests a forwarded poll makes) and adds
// what withOthers adds, so a user's stream follows exactly what their
// forwarded /snapshot shows. Root never opens a room's files; a room
// session's messages are noticed by its snapshot entry (lastEventAt, status,
// usage) instead of its transcript.
package world

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	eventTick      = 1500 * time.Millisecond
	eventPing      = 20 * time.Second
	eventMaxAge    = 30 * time.Minute
	eventPerWho    = 4
	eventWriteWait = 30 * time.Second
	eventScopeWait = 5 * time.Second
	eventTicketTTL = 30 * time.Second
	// eventTicketsPerToken caps the live tickets of one token; a token only
	// ever evicts its own oldest one.
	eventTicketsPerToken = 4
)

// eventScope is whose view a stream follows.
type eventScope struct {
	who Identity
	// as is the room an admin is viewing (X-Aiagent-As), with --os-users only
	as string
}

// adminWeb reports whether this scope may call the admin-only board and
// machine routes (/tasks, /pm, /policy): neither user tokens (roles.go) nor
// paired phones (devicegate.go) may call them.
func (sc eventScope) adminWeb() bool {
	return sc.who.Role == RoleAdmin && sc.who.DeviceID == ""
}

func (sc eventScope) key() string {
	if sc.who.Role == RoleAdmin {
		if sc.who.DeviceID != "" {
			return "admin-device|" + sc.as
		}
		return "admin|" + sc.as
	}
	return "user|" + userKey(sc.who) + "|" + sc.who.OSUser
}

// eventState is one scope's fingerprints at one moment.
type eventState struct {
	snap     string
	reviews  string
	tasks    string
	pm       string
	policy   string
	sessions map[string]string
	// sent: per session, the statuses of its sent messages (sent.go)
	sent map[string]string
}

type sseEvent struct {
	name string
	id   string // session id for "session" and "sent"
	rev  uint64
}

// eventStream is one open connection.
type eventStream struct {
	scope eventScope
	whoK  string
	seq   uint64        // opening order, for giving way to a newer stream
	gone  chan struct{} // closed when a newer stream of the token took the slot
	mu    sync.Mutex
	pend  []sseEvent
	wake  chan struct{}
}

func (es *eventStream) push(ev sseEvent) {
	es.mu.Lock()
	// coalesce: one pending event per name and session; the newest rev wins
	replaced := false
	for i := range es.pend {
		if es.pend[i].name == ev.name && es.pend[i].id == ev.id {
			es.pend[i].rev, replaced = ev.rev, true
		}
	}
	if !replaced {
		es.pend = append(es.pend, ev)
	}
	es.mu.Unlock()
	select {
	case es.wake <- struct{}{}:
	default:
	}
}

func (es *eventStream) take() []sseEvent {
	es.mu.Lock()
	defer es.mu.Unlock()
	out := es.pend
	es.pend = nil
	return out
}

// eventTicket is one outstanding single-use ticket for GET /events. Only its
// SHA-256 is stored as the map key, pointing to the caller's token hash.
type eventTicket struct {
	tokenSum [32]byte
	// as is the validated X-Aiagent-As room (admin + --os-users only), since
	// EventSource cannot send custom headers.
	as      string
	expires time.Time
	seq     uint64
}

// eventHub holds the open streams, outstanding tickets and the watcher. The
// zero value is ready; the knobs are zero for the packaged defaults (tests
// shorten them).
type eventHub struct {
	mu      sync.Mutex
	streams map[*eventStream]struct{}
	perWho  map[string]int
	prev    map[string]eventState
	rev     uint64
	seq     uint64
	stop    context.CancelFunc
	runCtx  context.Context

	tickets   map[[32]byte]eventTicket
	ticketSeq uint64

	tick, ping, maxAge, ticketTTL time.Duration
	now                           func() time.Time // nil is time.Now; tests move it
}

func (h *eventHub) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// issueEventTicket mints a 32-byte random base64url ticket bound to tokenSum
// (and optional validated room as). Only sha256(ticket) is stored.
func (s *Service) issueEventTicket(tokenSum [32]byte, as string) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	ticket := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(ticket))

	h := &s.events
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.clock()
	ttl := orDefault(h.ticketTTL, eventTicketTTL)
	if h.tickets == nil {
		h.tickets = map[[32]byte]eventTicket{}
	}
	for k, v := range h.tickets {
		if !now.Before(v.expires) {
			delete(h.tickets, k)
		}
	}
	// Only this token's own tickets count toward its cap, so no other token
	// (the admin included) loses a ticket to this one's requests.
	for {
		mine, oldest := 0, [32]byte{}
		var best eventTicket
		for k, v := range h.tickets {
			if v.tokenSum != tokenSum {
				continue
			}
			if mine == 0 || v.seq < best.seq {
				oldest, best = k, v
			}
			mine++
		}
		if mine < eventTicketsPerToken {
			break
		}
		delete(h.tickets, oldest)
	}
	h.ticketSeq++
	h.tickets[sum] = eventTicket{
		tokenSum: tokenSum,
		as:       as,
		expires:  now.Add(ttl),
		seq:      h.ticketSeq,
	}
	return ticket, nil
}

// takeEventTicket consumes a ticket on first use and returns its record if it
// was present and not expired.
func (s *Service) takeEventTicket(ticket string) (eventTicket, bool) {
	if ticket == "" || len(ticket) > 128 {
		return eventTicket{}, false
	}
	sum := sha256.Sum256([]byte(ticket))
	h := &s.events
	h.mu.Lock()
	defer h.mu.Unlock()
	t, ok := h.tickets[sum]
	if !ok {
		return eventTicket{}, false
	}
	delete(h.tickets, sum)
	if !h.clock().Before(t.expires) {
		return eventTicket{}, false
	}
	return t, true
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// streamWho names one token for the stream limit: each user token, each
// paired phone and the admin token are counted apart.
func streamWho(who Identity) string {
	return who.Role + "|" + who.UserID + "|" + who.Name + "|" + who.DeviceID
}

// openStream registers a stream. A token keeps at most eventPerWho open: past
// that its oldest stream gives way. The server cannot tell a closed client
// from a quiet one until a write fails (the next ping), so a reloaded page or
// a phone that dropped off the tunnel leaves a stream behind for a while, and
// refusing the newest one would lock out the page actually being looked at.
// The first stream starts the watcher.
func (s *Service) openStream(sc eventScope) *eventStream {
	h := &s.events
	h.mu.Lock()
	defer h.mu.Unlock()
	k := streamWho(sc.who)
	if h.perWho[k] >= eventPerWho {
		var oldest *eventStream
		for es := range h.streams {
			if es.whoK == k && (oldest == nil || es.seq < oldest.seq) {
				oldest = es
			}
		}
		if oldest != nil {
			h.dropLocked(oldest)
			close(oldest.gone)
		}
	}
	if h.streams == nil {
		h.streams, h.perWho, h.prev = map[*eventStream]struct{}{}, map[string]int{}, map[string]eventState{}
	}
	h.seq++
	es := &eventStream{scope: sc, whoK: k, seq: h.seq, gone: make(chan struct{}), wake: make(chan struct{}, 1)}
	h.streams[es] = struct{}{}
	h.perWho[k]++
	if h.stop == nil {
		ctx, cancel := context.WithCancel(context.Background())
		h.runCtx, h.stop = ctx, cancel
		tick := orDefault(h.tick, eventTick)
		go s.watchEvents(ctx, tick)
	}
	return es
}

// closeStream frees the stream's slot; the last one stops the watcher.
func (s *Service) closeStream(es *eventStream) {
	h := &s.events
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropLocked(es)
}

// dropLocked forgets a stream, and stops the watcher with the last; h.mu is held.
func (h *eventHub) dropLocked(es *eventStream) {
	if _, ok := h.streams[es]; !ok {
		return
	}
	delete(h.streams, es)
	if h.perWho[es.whoK]--; h.perWho[es.whoK] <= 0 {
		delete(h.perWho, es.whoK)
	}
	if len(h.streams) == 0 && h.stop != nil {
		h.stop()
		h.stop, h.runCtx = nil, nil
		h.prev = map[string]eventState{}
	}
}

// openStreams is how many streams are open (tests).
func (s *Service) openStreams() int {
	s.events.mu.Lock()
	defer s.events.mu.Unlock()
	return len(s.events.streams)
}

// baseline records a new scope's state before its hello, so a change between
// the client's first fetch and the watcher's next look is not missed.
func (s *Service) baseline(ctx context.Context, sc eventScope) uint64 {
	h := &s.events
	h.mu.Lock()
	_, have := h.prev[sc.key()]
	run := h.runCtx
	rev := h.rev
	h.mu.Unlock()
	if have || run == nil {
		return rev
	}
	ctx, cancel := context.WithTimeout(ctx, eventScopeWait)
	defer cancel()
	state, ok := s.eventState(ctx, sc)
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, have := h.prev[sc.key()]; ok && !have && h.runCtx == run {
		h.prev[sc.key()] = state
	}
	return h.rev
}

func (s *Service) watchEvents(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.eventsTick(ctx)
		}
	}
}

// eventsTick looks once at every scope with a stream and tells its streams
// what changed.
func (s *Service) eventsTick(ctx context.Context) {
	h := &s.events
	h.mu.Lock()
	scopes := map[string]eventScope{}
	for es := range h.streams {
		scopes[es.scope.key()] = es.scope
	}
	h.mu.Unlock()

	now := map[string]eventState{}
	for k, sc := range scopes {
		cctx, cancel := context.WithTimeout(ctx, eventScopeWait)
		st, ok := s.eventState(cctx, sc)
		cancel()
		if ok {
			now[k] = st
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil {
		return // stopped meanwhile: these baselines belong to no one
	}
	changes := map[string][]sseEvent{}
	changed := false
	for k, cur := range now {
		old, had := h.prev[k]
		h.prev[k] = cur
		if !had {
			continue
		}
		var evs []sseEvent
		if old.snap != cur.snap || old.reviews != cur.reviews {
			// review counts and states are on the snapshot's badges too
			evs = append(evs, sseEvent{name: "snapshot"})
		}
		if old.reviews != cur.reviews {
			evs = append(evs, sseEvent{name: "reviews"})
		}
		if old.tasks != cur.tasks {
			evs = append(evs, sseEvent{name: "tasks"})
		}
		if old.pm != cur.pm {
			evs = append(evs, sseEvent{name: "pm"})
		}
		if old.policy != cur.policy {
			evs = append(evs, sseEvent{name: "policy"})
		}
		for id, fp := range cur.sessions {
			if was, ok := old.sessions[id]; ok && was != fp {
				evs = append(evs, sseEvent{name: "session", id: id})
			}
		}
		for id := range sentChanged(old.sent, cur.sent) {
			evs = append(evs, sseEvent{name: "sent", id: id})
		}
		if len(evs) > 0 {
			changes[k], changed = evs, true
		}
	}
	// forget scopes nobody follows now (not at the start of this tick: a
	// stream that opened meanwhile has put its baseline here)
	live := map[string]bool{}
	for es := range h.streams {
		live[es.scope.key()] = true
	}
	for k := range h.prev {
		if !live[k] {
			delete(h.prev, k)
		}
	}
	if !changed {
		return
	}
	h.rev++
	for es := range h.streams {
		for _, ev := range changes[es.scope.key()] {
			ev.rev = h.rev
			es.push(ev)
		}
	}
}

// eventState fingerprints what the scope's /snapshot and /reviews (and, for
// an admin browser, /tasks, /pm and /policy) answer.
func (s *Service) eventState(ctx context.Context, sc eventScope) (eventState, bool) {
	var snapJSON, revJSON []byte
	var tasksFP, pmFP, policyFP string
	var sessions []Session
	var sent []SentStatus
	local := map[string]string{} // session id → transcript, this service's own
	room := sc.as
	if sc.who.Role != RoleAdmin && s.OSUsers != nil {
		room = sc.who.OSUser
	}
	if room != "" {
		status, _, b, err := s.OSUsers.do(ctx, room, "GET", apiPrefix+"/snapshot", "", nil)
		if err != nil || status != 200 {
			return eventState{}, false
		}
		if sc.who.Role != RoleAdmin {
			b = s.withOthersFor(ctx, sc.who, room, b)
		}
		status, _, rb, err := s.OSUsers.do(ctx, room, "GET", apiPrefix+"/reviews", "", nil)
		if err != nil || status != 200 {
			return eventState{}, false
		}
		if sc.adminWeb() {
			var ok bool
			if tasksFP, ok = s.roomOptionalPrint(ctx, room, "/tasks"); !ok {
				return eventState{}, false
			}
			if pmFP, ok = s.roomOptionalPrint(ctx, room, "/pm"); !ok {
				return eventState{}, false
			}
			if policyFP, ok = s.roomOptionalPrint(ctx, room, "/policy"); !ok {
				return eventState{}, false
			}
		}
		var env struct {
			Details struct {
				Sessions []Session    `json:"sessions"`
				Sent     []SentStatus `json:"sent"`
			} `json:"details"`
		}
		if json.Unmarshal(b, &env) != nil {
			return eventState{}, false
		}
		snapJSON, revJSON, sessions, sent = b, rb, env.Details.Sessions, env.Details.Sent
	} else {
		snap := s.snapshotFor(ctx, sc.who)
		var err error
		if snapJSON, err = json.Marshal(snap); err != nil {
			return eventState{}, false
		}
		if revJSON, err = json.Marshal(s.reviewListFor(ctx, sc.who)); err != nil {
			return eventState{}, false
		}
		if sc.adminWeb() {
			if s.Tasks != nil {
				tb, err := json.Marshal(fiber.Map{"tasks": s.Tasks.List()})
				if err != nil {
					return eventState{}, false
				}
				tasksFP = fingerprint(tb)
			}
			if s.pmOn() {
				pb, err := json.Marshal(s.pmPayload(ctx))
				if err != nil {
					return eventState{}, false
				}
				pmFP = fingerprint(pb)
			}
			polb, err := json.Marshal(s.policyPayload())
			if err != nil {
				return eventState{}, false
			}
			policyFP = fingerprint(polb)
		}
		sessions, sent = snap.Sessions, snap.Sent
		for _, ss := range s.Collector.Snapshot(ctx).Sessions {
			if ss.sourcePath != "" {
				local[ss.SessionID] = ss.sourcePath
			}
		}
	}
	st := eventState{
		snap:     fingerprint(snapJSON),
		reviews:  fingerprint(revJSON),
		tasks:    tasksFP,
		pm:       pmFP,
		policy:   policyFP,
		sessions: map[string]string{},
		sent:     map[string]string{},
	}
	// the snapshot is already cut to what the scope may read
	for _, m := range sent {
		st.sent[m.SessionID] += fmt.Sprintf("%s:%s:%d;", m.ID, m.Status, m.Position)
	}
	for _, ss := range sessions {
		// a user reads no protected session's messages, so hears nothing of them
		if ss.SessionID == "" || (sc.who.Role != RoleAdmin && ss.Protected) {
			continue
		}
		st.sessions[ss.SessionID] = sessionPrint(ss, local[ss.SessionID])
	}
	return st, true
}

// sentChanged is every session whose sent statuses differ between two looks.
func sentChanged(old, cur map[string]string) map[string]bool {
	out := map[string]bool{}
	for id, fp := range cur {
		if old[id] != fp {
			out[id] = true
		}
	}
	for id := range old {
		if _, ok := cur[id]; !ok {
			out[id] = true
		}
	}
	return out
}

// roomOptionalPrint fingerprints one optional route on a room's instance. A
// 404 means that feature is off there (empty fingerprint, not an error).
func (s *Service) roomOptionalPrint(ctx context.Context, room, path string) (string, bool) {
	status, _, b, err := s.OSUsers.do(ctx, room, "GET", apiPrefix+path, "", nil)
	if err != nil {
		return "", false
	}
	if status == fiber.StatusNotFound {
		return "", true
	}
	if status != fiber.StatusOK {
		return "", false
	}
	return fingerprint(b), true
}

// sessionPrint changes when a session's messages may have: its transcript's
// size and time when this service has it, else what its snapshot entry says.
func sessionPrint(ss Session, transcript string) string {
	if transcript != "" {
		if fi, err := os.Stat(transcript); err == nil {
			return fmt.Sprintf("f%d:%d", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	at := ""
	if ss.LastEventAt != nil {
		at = ss.LastEventAt.UTC().Format(time.RFC3339Nano)
	}
	return fmt.Sprintf("s%s|%s|%t|%d|%d", at, ss.Status, ss.Live, ss.Usage.InputTokens, ss.Usage.OutputTokens)
}

// volatileKeys change without anything a reader would see changing: the
// collection time, event times shown as ages, token counts.
var volatileKeys = map[string]bool{"generatedAt": true, "lastEventAt": true, "usage": true, "observedAt": true, "lastActivity": true, "at": true}

func stripVolatile(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, sub := range x {
			if volatileKeys[k] {
				delete(x, k)
				continue
			}
			stripVolatile(sub)
		}
	case []any:
		for _, sub := range x {
			stripVolatile(sub)
		}
	}
}

// fingerprint hashes a JSON value without its volatile fields; map keys
// marshal sorted, so equal values hash equal.
func fingerprint(b []byte) string {
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:16])
	}
	stripVolatile(v)
	out, _ := json.Marshal(v)
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:16])
}

// handleEventTicket mints a single-use, short-lived ticket for EventSource.
func (s *Service) handleEventTicket(c fiber.Ctx) error {
	who := identity(c)
	var as string
	if who.Role == RoleAdmin && s.OSUsers != nil {
		if v := strings.Clone(c.Get(AsHeader)); v != "" {
			if !s.isRoom(v) {
				return c.Status(fiber.StatusNotFound).JSON(failEnv("NOT_FOUND", "ไม่พบห้องนี้"))
			}
			as = v
		}
	}
	tokenSum, ok := c.Locals("tokenSum").([32]byte)
	if !ok {
		tokenSum = sha256.Sum256([]byte(c.Get(TokenHeader)))
	}
	ticket, err := s.issueEventTicket(tokenSum, as)
	if err != nil {
		return s.fail(c, err)
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(okEnv(fiber.Map{"ticket": ticket}))
}

// handleEvents serves one event stream.
func (s *Service) handleEvents(c fiber.Ctx) error {
	who := identity(c)
	sc := eventScope{who: who}
	if who.Role == RoleAdmin && s.OSUsers != nil {
		var as string
		if viaTicket, _ := c.Locals("eventTicket").(bool); viaTicket {
			as, _ = c.Locals("eventAs").(string)
		} else {
			as = strings.Clone(c.Get(AsHeader))
		}
		if as != "" {
			if !s.isRoom(as) {
				return c.Status(fiber.StatusNotFound).JSON(failEnv("NOT_FOUND", "ไม่พบห้องนี้"))
			}
			sc.as = as
		}
	}
	es := s.openStream(sc)
	// the stream ends when this token stops naming the same identity
	tokenSum, ok := c.Locals("tokenSum").([32]byte)
	if !ok {
		tokenSum = sha256.Sum256([]byte(c.Get(TokenHeader)))
	}
	rev := s.baseline(c.Context(), sc)

	c.Set("Content-Type", "text/event-stream")
	c.Set("Cache-Control", "no-store")
	c.Set("X-Accel-Buffering", "no")
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Connection", "keep-alive")

	// Nothing of c may be used once the handler returns (fiber reuses it):
	// the writer below runs on its own goroutine after that.
	conn := c.RequestCtx().Conn()
	done := c.RequestCtx().Done()
	h := &s.events
	h.mu.Lock()
	ping, maxAge := orDefault(h.ping, eventPing), orDefault(h.maxAge, eventMaxAge)
	h.mu.Unlock()
	return c.SendStreamWriter(func(w *bufio.Writer) {
		defer s.closeStream(es)
		s.runStream(w, conn, done, es, tokenSum, rev, ping, maxAge)
	})
}

// isRoom reports whether name is the room of a live user token.
func (s *Service) isRoom(name string) bool {
	if !osUserRE.MatchString(name) {
		return false
	}
	st, err := s.Store.Load()
	if err != nil {
		return false
	}
	for _, u := range st.Users {
		if u.OSUser == name && u.Hash != "" {
			return true
		}
	}
	return false
}

func (s *Service) runStream(w *bufio.Writer, conn net.Conn, done <-chan struct{}, es *eventStream, tokenSum [32]byte, rev uint64, ping, maxAge time.Duration) {
	// fasthttp sets the write deadline once per response (WriteTimeout); a
	// stream outlives it, so every write gets a fresh one. A client that stops
	// reading is dropped after eventWriteWait.
	write := func(b []byte) bool {
		if conn != nil {
			_ = conn.SetWriteDeadline(time.Now().Add(eventWriteWait))
		}
		if _, err := w.Write(b); err != nil {
			return false
		}
		return w.Flush() == nil
	}
	stillValid := func() bool {
		if !s.Store.Enabled() {
			return false
		}
		now, ok := s.Store.IdentifyHash(tokenSum)
		return ok && now.Role == es.scope.who.Role && now.UserID == es.scope.who.UserID && now.DeviceID == es.scope.who.DeviceID && now.OSUser == es.scope.who.OSUser
	}
	// An in-process connection (the relay bridge, V6 slice A6) can say when its client has gone; a TCP
	// connection cannot, and is noticed at the next failed write as before. nil never fires.
	var gone <-chan struct{}
	if cn, ok := conn.(interface{ CloseNotify() <-chan struct{} }); ok {
		gone = cn.CloseNotify()
	}
	if !write(helloFrame(rev, s.version())) {
		return
	}
	pinger := time.NewTicker(ping)
	defer pinger.Stop()
	end := time.NewTimer(maxAge)
	defer end.Stop()
	for {
		select {
		case <-done:
			return
		case <-gone:
			return
		case <-es.gone:
			return
		case <-end.C:
			return
		case <-pinger.C:
			if !stillValid() || !write([]byte(": ping\n\n")) {
				return
			}
		case <-es.wake:
			if !stillValid() {
				return
			}
			var buf bytes.Buffer
			for _, ev := range es.take() {
				buf.Write(sseFrame(ev))
			}
			if buf.Len() > 0 && !write(buf.Bytes()) {
				return
			}
		}
	}
}

// helloFrame also names the release serving the stream: a page loaded from
// another one (the service was upgraded under it) loads itself again.
func helloFrame(rev uint64, version string) []byte {
	data, _ := json.Marshal(struct {
		Rev     uint64 `json:"rev"`
		Version string `json:"version"`
	}{rev, version})
	return []byte("event: hello\ndata: " + string(data) + "\n\n")
}

func sseFrame(ev sseEvent) []byte {
	var data []byte
	if ev.name == "session" || ev.name == "sent" {
		data, _ = json.Marshal(struct {
			ID  string `json:"id"`
			Rev uint64 `json:"rev"`
		}{ev.id, ev.rev})
	} else {
		data, _ = json.Marshal(struct {
			Rev uint64 `json:"rev"`
		}{ev.rev})
	}
	return []byte("event: " + ev.name + "\ndata: " + string(data) + "\n\n")
}
