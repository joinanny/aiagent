// internal/world/sent.go
//
// What became of each message a person sent to a session.
//
// A message sent while the agent is busy used to vanish from the sender's
// view until the agent answered it (owner, 2026-12-09). Every message sent
// with POST /sessions/:id/message now gets an id and a status the web and
// the phone app show under it:
//
//	queued     held in this service's outbox (outbox.go); not in the CLI yet.
//	           It can still be edited or cancelled.
//	sending    typed into the CLI; nothing in its transcript shows it yet.
//	delivered  the CLI took it into its own queue (Claude Code writes a
//	           queue-operation "enqueue" line; Antigravity a history line).
//	           It cannot be lost now.
//	started    the agent picked it up: it is a user turn in the transcript,
//	           either a new turn (after a queue-operation "dequeue") or taken
//	           into the running turn (queue-operation "remove" with reason
//	           absorbed_mid_turn, and a queued_command attachment).
//	failed     the session refused it, the service stopped mid-send, or it
//	           waited past the outbox's TTL. Sent again by a new send.
//	cancelled  the sender (or the admin) took it back while it was queued.
//	unknown    typed into a CLI that logs no queue line (Codex) and no turn
//	           showed it for sentUnknownAfter: it may well have arrived
//	           (owner, 2026-12-09). Shown and cleared like failed, but a
//	           later turn still moves it to started; rechecked once every
//	           sentUnknownRecheck until sentKeep.
//
// started, failed and cancelled are final. The transcript is the only
// evidence for delivered and started (delivery.go); the outbox is the only
// evidence for queued. The file keeps the text because an edit and a resend
// need it; it is served only to those who may read the session.
package world

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

const (
	SentQueued    = "queued"
	SentSending   = "sending"
	SentDelivered = "delivered"
	SentStarted   = "started"
	SentFailed    = "failed"
	SentCancelled = "cancelled"
	SentUnknown   = "unknown"

	sentFile = "sent.json"
	// sentKeep is how long a record is kept; the chat shows a status only
	// for what it recently sent.
	sentKeep = 24 * time.Hour
	// sentMaxPerSession bounds the file per session; the oldest go first.
	sentMaxPerSession = 100
	// sentShownFinal is how long a final status stays in /snapshot, long
	// enough for every page and phone to see it and for a push to go out.
	sentShownFinal = 10 * time.Minute
	sentTick       = 3 * time.Second
	// sentTranscriptTurns is how many recent turns are read for evidence.
	sentTranscriptTurns = 40
	// sentUnknownAfter is how long a message typed into a CLI with no queue
	// evidence stays sending before it is unknown.
	sentUnknownAfter = 30 * time.Minute
	// sentUnknownRecheck is how often unknown messages are read for a turn.
	sentUnknownRecheck = time.Minute
	// sentUnknownYoung: an unknown message this fresh is read on every tick.
	sentUnknownYoung = 10 * time.Minute
)

var sentMu sync.Mutex

// sentTurnWidths: how many recent turns are read, widened only while the
// oldest one read is still newer than the message looked for.
var sentTurnWidths = []int{sentTranscriptTurns, 400, 4000}

// sentIDRE is a message id as it appears in a route: an outbox id (q…) for
// a message that was queued, m… for one typed in at once.
var sentIDRE = regexp.MustCompile(`^[mq][0-9]{8}-[0-9]{6}-[0-9a-f]{12}$`)

func sentID(now time.Time) string {
	var rb [6]byte
	_, _ = rand.Read(rb[:])
	return "m" + now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(rb[:])
}

// sentRecord is one line of sent.json.
type sentRecord struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
	// Sender is userKey of who sent it ("" for the admin); never served.
	Sender   string    `json:"sender,omitempty"`
	SentAt   time.Time `json:"sentAt"`
	Status   string    `json:"status"`
	StatusAt time.Time `json:"statusAt"`
	Error    string    `json:"error,omitempty"`
	// TypedAt is when it was typed into the CLI; nil while it is queued.
	TypedAt *time.Time `json:"typedAt,omitempty"`
	// StartedTurn is the timestamp of the transcript turn that showed it
	// started, so one turn is never counted for two identical messages.
	StartedTurn *time.Time `json:"startedTurn,omitempty"`
	// Away: it was not started when the send answered, so the sender has
	// likely moved on; its start is pushed to their phone.
	Away bool `json:"away,omitempty"`
	// Source is the route it came by (SourceMessage when empty: records from
	// before v1.28.0 were all chat messages).
	Source string `json:"source,omitempty"`
	// ReviewID: a review answer; cancelled while queued, the review opens again.
	ReviewID string `json:"reviewId,omitempty"`
	// Retries counts how often the service typed it again after nothing showed
	// it arrived (sent_stuck.go); at most one.
	Retries int `json:"retries,omitempty"`
	// ResentAs is the id of the new message a person sent this one's text as,
	// so a failed one that was sent again says so.
	ResentAs string `json:"resentAs,omitempty"`
	// ErrChecks and ErrDone bound how often the pane is read for a CLI error
	// after the message started (clierror_track.go); CLIError is what it showed.
	ErrChecks int       `json:"errChecks,omitempty"`
	ErrDone   bool      `json:"errDone,omitempty"`
	CLIError  *CLIError `json:"cliError,omitempty"`
}

// The routes a message reaches a session by (owner, 2026-12-09: each one
// has the same delivery status).
const (
	SourceMessage    = "message"    // POST /sessions/:id/message
	SourceWorkspace  = "workspace"  // POST /messages
	SourceReview     = "review"     // a review answer ("ส่งให้ agent")
	SourceDelegation = "delegation" // work one session hands another (aiagent MCP)
	SourcePM         = "pm"         // the service's own message to the PM session
)

// senderPM is the sender of what the service itself sends the PM session:
// no person, so it is nobody's "mine" and only the admin may change it.
const senderPM = "system:pm"

func (r sentRecord) source() string {
	if r.Source == "" {
		return SourceMessage
	}
	return r.Source
}

func (r sentRecord) errorKind() string {
	if r.CLIError == nil {
		return ""
	}
	return r.CLIError.Kind
}

func (r sentRecord) final() bool {
	return r.Status == SentStarted || r.Status == SentFailed || r.Status == SentCancelled
}

// settled: final, or unknown (shown like failed, though it may still start).
func (r sentRecord) settled() bool { return r.final() || r.Status == SentUnknown }

// logsQueue reports whether a runtime's files show a message it queued
// (queuedInCLI); for the others a typed message shows nothing until it starts.
func logsQueue(runtime string) bool { return runtime == "claudeCode" || runtime == "agyCli" }

// SentMessage is one sent message as GET /sessions/:id/sent serves it.
type SentMessage struct {
	ID        string    `json:"id"`
	SessionID string    `json:"sessionId"`
	Text      string    `json:"text"`
	Status    string    `json:"status"`
	Position  int       `json:"position,omitempty"`
	SentAt    time.Time `json:"sentAt"`
	StatusAt  time.Time `json:"statusAt"`
	Error     string    `json:"error,omitempty"`
	// Mine: the caller sent it. CanEdit: it is queued and the caller sent it
	// or is the admin; only then may it be edited or cancelled.
	Mine      bool   `json:"mine"`
	CanEdit   bool   `json:"canEdit"`
	CanCancel bool   `json:"canCancel"`
	Source    string `json:"source"`
	// ResentAs: the failed message was sent again as this one.
	ResentAs string `json:"resentAs,omitempty"`
	// CLIError: the CLI took the message and answered with an error on its
	// terminal (status failed); the app composes its text from kind and resetsAt.
	CLIError *CLIError `json:"cliError,omitempty"`
}

// SentStatus is the short form /snapshot carries, without the text.
type SentStatus struct {
	ID        string    `json:"id"`
	SessionID string    `json:"sessionId"`
	Status    string    `json:"status"`
	Position  int       `json:"position,omitempty"`
	StatusAt  time.Time `json:"statusAt"`
	Mine      bool      `json:"mine"`
	Away      bool      `json:"away,omitempty"`
	Source    string    `json:"source"`
	// ErrorKind is CLIError.Kind of a message the CLI refused.
	ErrorKind string `json:"errorKind,omitempty"`
}

func (s *Service) sentPath() string { return filepath.Join(s.Store.dir, sentFile) }

func (s *Service) loadSent() []sentRecord {
	out := []sentRecord{}
	b, err := os.ReadFile(s.sentPath())
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *Service) saveSent(list []sentRecord) error {
	if err := os.MkdirAll(s.Store.dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.sentPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.sentPath())
}

// pruneSent drops records past sentKeep and, per session, past the cap.
func pruneSent(list []sentRecord, now time.Time) []sentRecord {
	per := map[string]int{}
	for _, r := range list {
		per[r.SessionID]++
	}
	kept := list[:0]
	for _, r := range list {
		if now.Sub(r.SentAt) > sentKeep {
			per[r.SessionID]--
			continue
		}
		if per[r.SessionID] > sentMaxPerSession {
			per[r.SessionID]--
			continue
		}
		kept = append(kept, r)
	}
	return kept
}

// recordSent adds a message as the send route answered it.
func (s *Service) recordSent(r sentRecord, now time.Time) {
	sentMu.Lock()
	defer sentMu.Unlock()
	list := pruneSent(s.loadSent(), now)
	r.StatusAt = now
	list = append(list, r)
	_ = s.saveSent(list)
}

// updateSent changes the record id under the lock; fn reports whether it
// changed anything.
func (s *Service) updateSent(id string, fn func(*sentRecord) bool) (sentRecord, bool) {
	sentMu.Lock()
	defer sentMu.Unlock()
	list := s.loadSent()
	for i := range list {
		if list[i].ID != id {
			continue
		}
		if fn(&list[i]) {
			_ = s.saveSent(list)
		}
		return list[i], true
	}
	return sentRecord{}, false
}

// sentTyped records that the outbox typed a queued message into its CLI.
func (s *Service) sentTyped(id string, at time.Time) {
	s.updateSent(id, func(r *sentRecord) bool {
		if r.final() {
			return false
		}
		t := at
		r.TypedAt, r.Status, r.StatusAt = &t, SentSending, at
		return true
	})
}

// sentCancelled marks records cancelled (the outbox dropped them).
func (s *Service) sentCancelled(ids []string, now time.Time) {
	if len(ids) == 0 {
		return
	}
	drop := map[string]bool{}
	for _, id := range ids {
		drop[id] = true
	}
	sentMu.Lock()
	defer sentMu.Unlock()
	list := s.loadSent()
	changed := false
	for i := range list {
		if drop[list[i].ID] && !list[i].final() {
			list[i].Status, list[i].StatusAt, changed = SentCancelled, now, true
		}
	}
	if changed {
		_ = s.saveSent(list)
	}
}

// statusFromDelivery is a fresh send's status from what AwaitDelivery saw.
func statusFromDelivery(delivery string) string {
	switch delivery {
	case DeliveryAcked, DeliveryCommand:
		return SentStarted
	case DeliveryHeld:
		return SentDelivered
	}
	return SentSending
}

// outgoing is one message on its way to a session, whatever route sent it.
type outgoing struct {
	SessionID string // where it goes; send may name the session it reached instead
	Text      string // exactly what is typed, so the transcript can show it
	Sender    string // userKey of the person, mcp:<session> or senderPM
	Origin    string // counted as originHuman | originPM; "" is not counted
	Source    string // SourceMessage, SourceReview, …
	ReviewID  string
	// Await: wait for the transcript to show it before answering (the web
	// routes do); otherwise it answers sending and the tick follows it.
	Await bool
}

// sendOutcome is what every send route answers with.
type sendOutcome struct {
	SessionID string
	MessageID string
	Status    string
	Position  int    // its place in the outbox, when queued
	Via       string // how it was typed; "queued" when held in the outbox
	Delivery  string // what AwaitDelivery saw; "" when queued or not awaited
	Queued    bool
}

// sendTracked types a message with send and records it in sent.json, the
// one lifecycle every route shares: a session too busy to take it
// (AIAGENT_RELAY_NOT_READY) gets it from the outbox, queued; otherwise it is
// sending, delivered or started from what the transcript shows. send returns
// the session it reached ("" for o.SessionID). A refused send records
// nothing and returns the error as it was.
func (s *Service) sendTracked(ctx context.Context, o outgoing, send func(context.Context) (sid, via string, err error)) (sendOutcome, error) {
	sentAt := s.Collector.now()
	sid, via, err := send(ctx)
	if sid == "" {
		sid = o.SessionID
	}
	rec := sentRecord{SessionID: sid, Text: o.Text, Sender: o.Sender, SentAt: sentAt, Source: o.Source, ReviewID: o.ReviewID}
	var ae *APIError
	if errors.As(err, &ae) && ae.Code == "AIAGENT_RELAY_NOT_READY" && sid != "" {
		p, qerr := s.enqueue(sid, o.Text, o.ReviewID, o.Origin, time.Now())
		if qerr != nil {
			return sendOutcome{SessionID: sid}, qerr
		}
		rec.ID, rec.Status, rec.Away = p.ID, SentQueued, true
		s.recordSent(rec, sentAt)
		return sendOutcome{SessionID: sid, MessageID: p.ID, Status: SentQueued, Position: queuePositions(s.PendingFor(sid))[p.ID], Via: "queued", Queued: true}, nil
	}
	if err != nil || sid == "" {
		return sendOutcome{SessionID: sid, Via: via}, err
	}
	if o.Origin != "" {
		s.Collector.countOrigin(sid, o.Origin)
	}
	out := sendOutcome{SessionID: sid, Via: via, Status: SentSending}
	if o.Await {
		// tmux exiting 0 is not delivery; the transcript is the evidence.
		out.Delivery = s.Collector.AwaitDelivery(ctx, sid, o.Text, sentAt)
		out.Status = statusFromDelivery(out.Delivery)
	}
	out.MessageID = sentID(sentAt)
	rec.ID, rec.Status, rec.TypedAt, rec.Away = out.MessageID, out.Status, &sentAt, out.Status != SentStarted
	s.recordSent(rec, s.Collector.now())
	return out, nil
}

// fields adds the outcome to a route's answer: messageId, status and, when
// queued, position (and queued, pendingId, as before v1.28.0).
func (o sendOutcome) fields(m fiber.Map) fiber.Map {
	if o.MessageID == "" {
		return m
	}
	m["messageId"], m["status"] = o.MessageID, o.Status
	if o.Queued {
		m["queued"], m["pendingId"], m["position"] = true, o.MessageID, o.Position
	}
	return m
}

// queuedState is what the outbox says of a message not yet typed.
func queuedState(r sentRecord, p *Pending, now time.Time) (status, errText string) {
	if p == nil {
		// gone from the outbox without being typed or cancelled: it waited
		// past the TTL (fresh), or the file was cleared
		return SentFailed, "รอนานเกินไป ข้อความนี้จึงไม่ได้ส่งให้ agent"
	}
	switch p.State {
	case PendingWaiting:
		return SentQueued, "รอ agent ว่างก่อน ระบบจะพิมพ์ให้เองเมื่อ agent พร้อมรับข้อความ"
	case PendingSending:
		return SentSending, ""
	}
	return SentFailed, p.LastError
}

// transcriptView is what one session's transcript shows, read once per tick.
type transcriptView struct {
	turns    []Message
	path     string
	runtime  string
	resolved bool
}

// advanceTyped moves a typed, unfinished record on from the transcript:
// started when a user turn shows it (taking the first such turn no other
// record has taken), delivered when the CLI recorded queueing it. It reports
// whether the record changed.
func advanceTyped(r *sentRecord, v transcriptView, taken map[time.Time]bool, now time.Time) bool {
	if r.TypedAt == nil || r.final() {
		return false
	}
	want := deliveryKey(r.Text)
	if want == "" {
		return false
	}
	from := r.TypedAt.Add(-deliverySkew)
	for _, m := range v.turns {
		if m.Role != "user" || m.At.Before(from) || taken[m.At] || !sameMessage(deliveryKey(m.Text), want) {
			continue
		}
		at := m.At
		taken[at] = true
		r.Status, r.StatusAt, r.StartedTurn = SentStarted, now, &at
		return true
	}
	if (r.Status == SentSending || r.Status == SentUnknown) && v.path != "" && queuedInCLI(v.path, v.runtime, want, *r.TypedAt) {
		r.Status, r.StatusAt = SentDelivered, now
		return true
	}
	if r.Status == SentSending && v.resolved && !logsQueue(v.runtime) && now.Sub(*r.TypedAt) >= sentUnknownAfter {
		r.Status, r.StatusAt = SentUnknown, now
		return true
	}
	return false
}

// RefreshSent brings every unfinished record up to date with the outbox and
// the transcripts, and reports whether anything changed.
func (s *Service) RefreshSent(ctx context.Context, now time.Time) bool {
	sentMu.Lock()
	list := s.loadSent()
	recheck := now.Sub(s.sentUnknownAt) >= sentUnknownRecheck
	// due: an unknown one is read only every sentUnknownRecheck, until sentKeep
	due := func(r sentRecord) bool {
		if r.Status == SentUnknown {
			// young: every tick (the agent usually takes it within minutes);
			// older: once every sentUnknownRecheck; past sentKeep: never
			return (recheck || now.Sub(r.StatusAt) < sentUnknownYoung) && now.Sub(r.SentAt) <= sentKeep
		}
		return !r.final()
	}
	active := false
	for _, r := range list {
		if due(r) {
			active = true
			break
		}
	}
	sentMu.Unlock()
	if !active {
		return false
	}

	pend := map[string]*Pending{}
	for _, p := range s.PendingFor("") {
		p := p
		pend[p.ID] = &p
	}
	// since: per session, how far back the oldest unfinished typed message reaches
	since := map[string]time.Time{}
	for _, r := range list {
		if r.TypedAt != nil && due(r) {
			if t := r.TypedAt.Add(-deliverySkew); since[r.SessionID].IsZero() || t.Before(since[r.SessionID]) {
				since[r.SessionID] = t
			}
		}
	}
	views := map[string]*transcriptView{}
	view := func(sid string) transcriptView {
		if v, ok := views[sid]; ok {
			return *v
		}
		v := &transcriptView{}
		views[sid] = v
		d, err := s.Collector.Detail(ctx, sid)
		if err != nil || d.Session.sourcePath == "" {
			return *v
		}
		v.path, v.runtime, v.resolved = d.Session.sourcePath, d.Session.RuntimeType, true
		// a busy agent writes many turns in a minute: widen until the oldest turn
		// read is older than the oldest message waiting (or the file is read whole)
		for _, n := range sentTurnWidths {
			v.turns = transcriptMessages(v.path, v.runtime, n)
			if len(v.turns) < n || !v.turns[0].At.After(since[sid]) {
				break
			}
		}
		return *v
	}

	sentMu.Lock()
	defer sentMu.Unlock()
	list = s.loadSent() // again: a send or an edit may have landed meanwhile
	// turns already taken by a started record, per session
	taken := map[string]map[time.Time]bool{}
	for _, r := range list {
		if taken[r.SessionID] == nil {
			taken[r.SessionID] = map[time.Time]bool{}
		}
		if r.StartedTurn != nil {
			taken[r.SessionID][*r.StartedTurn] = true
		}
	}
	// oldest first, so of two identical messages the earlier takes the
	// earlier turn
	order := make([]int, len(list))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return list[order[a]].SentAt.Before(list[order[b]].SentAt) })
	changed := false
	var retype []string
	peeks := map[string]paneView{}
	peek := func(sid string) func() paneView {
		return func() paneView {
			if pv, ok := peeks[sid]; ok {
				return pv
			}
			read := s.cliPane
			if read == nil {
				read = s.defaultCLIPane
			}
			screen, ok := read(ctx, sid)
			peeks[sid] = viewScreen(screen, ok)
			return peeks[sid]
		}
	}
	timeout := s.sendingTimeout()
	for _, i := range order {
		r := &list[i]
		if !due(*r) {
			continue
		}
		if r.Status == SentUnknown {
			s.sentUnknownAt = now
		}
		if r.TypedAt == nil {
			st, why := queuedState(*r, pend[r.ID], now)
			if st != r.Status || why != r.Error {
				r.Status, r.Error, r.StatusAt, changed = st, why, now, true
			}
			continue
		}
		v := view(r.SessionID)
		if advanceTyped(r, v, taken[r.SessionID], now) {
			changed = true
			continue
		}
		if ch, again := stuckTyped(r, v, list, peek(r.SessionID), timeout, now); ch {
			changed = true
			if again {
				retype = append(retype, r.ID)
			}
		}
	}
	if changed {
		_ = s.saveSent(list)
	}
	if len(retype) > 0 {
		// unlock while typing; the deferred Unlock runs at return, so release
		// here and take it again for it
		sentMu.Unlock()
		s.retypeStuck(ctx, retype, now)
		sentMu.Lock()
	}
	return changed
}

// queuePositions numbers each session's waiting outbox messages from 1.
func queuePositions(pending []Pending) map[string]int {
	out := map[string]int{}
	n := map[string]int{}
	for _, p := range pending {
		if p.State != PendingWaiting {
			continue
		}
		n[p.SessionID]++
		out[p.ID] = n[p.SessionID]
	}
	return out
}

// mayChangeSent: the admin, or the person who sent it.
func mayChangeSent(who Identity, r sentRecord) bool {
	if who.Role == RoleAdmin {
		return true
	}
	k := userKey(who)
	return k != "" && k == r.Sender
}

func sentMine(who Identity, r sentRecord) bool { return userKey(who) == r.Sender }

// SentFor lists a session's recent messages for who, oldest first.
func (s *Service) SentFor(sessionID string, who Identity) []SentMessage {
	pos := queuePositions(s.PendingFor(sessionID))
	sentMu.Lock()
	list := s.loadSent()
	sentMu.Unlock()
	out := []SentMessage{}
	for _, r := range list {
		if r.SessionID != sessionID {
			continue
		}
		may := mayChangeSent(who, r)
		out = append(out, SentMessage{
			ID: r.ID, SessionID: r.SessionID, Text: r.Text, Status: r.Status, Position: pos[r.ID],
			SentAt: r.SentAt, StatusAt: r.StatusAt, Error: r.Error, Mine: sentMine(who, r),
			CanEdit: may && r.Status == SentQueued, CanCancel: may && (r.Status == SentQueued || r.Status == SentFailed || r.Status == SentUnknown),
			Source: r.source(), CLIError: r.CLIError, ResentAs: r.ResentAs,
		})
	}
	return out
}

// sentStatuses is what /snapshot carries: every unfinished message, and a
// finished or unknown one for sentShownFinal after it got there.
func (s *Service) sentStatuses(who Identity, now time.Time) []SentStatus {
	pos := queuePositions(s.PendingFor(""))
	sentMu.Lock()
	list := s.loadSent()
	sentMu.Unlock()
	out := []SentStatus{}
	for _, r := range list {
		if r.settled() && now.Sub(r.StatusAt) > sentShownFinal {
			continue
		}
		out = append(out, SentStatus{ID: r.ID, SessionID: r.SessionID, Status: r.Status, Position: pos[r.ID], StatusAt: r.StatusAt, Mine: sentMine(who, r), Away: r.Away, Source: r.source(), ErrorKind: r.errorKind()})
	}
	return out
}

// errNotQueued is the answer to an edit or cancel that came too late.
func errNotQueued() error {
	return &APIError{409, "AIAGENT_NOT_QUEUED", "ข้อความนี้ส่งเข้า agent แล้ว แก้หรือยกเลิกไม่ได้"}
}

func errNotSender() error {
	return &APIError{403, "AIAGENT_NOT_SENDER", "แก้หรือยกเลิกได้เฉพาะคนที่ส่งข้อความนี้ หรือ admin"}
}

// sentOf finds a session's record and checks who may change it.
func (s *Service) sentOf(sessionID, id string, who Identity) (sentRecord, error) {
	sentMu.Lock()
	list := s.loadSent()
	sentMu.Unlock()
	for _, r := range list {
		if r.ID == id && r.SessionID == sessionID {
			if !mayChangeSent(who, r) {
				return sentRecord{}, errNotSender()
			}
			return r, nil
		}
	}
	return sentRecord{}, ErrNotFound("ไม่พบข้อความนี้")
}

// EditSent replaces the text of a message still waiting in the outbox. The
// outbox decides under its own lock, so an edit and the flush that types the
// message never both win.
func (s *Service) EditSent(sessionID, id, text string, who Identity, now time.Time) (SentMessage, error) {
	if _, err := s.sentOf(sessionID, id, who); err != nil {
		return SentMessage{}, err
	}
	if !s.editPending(sessionID, id, text) {
		return SentMessage{}, errNotQueued()
	}
	s.updateSent(id, func(r *sentRecord) bool {
		r.Text, r.StatusAt = text, now
		return true
	})
	return s.sentMessage(sessionID, id, who), nil
}

// CancelSent takes back a queued message, or clears a failed or unknown one.
func (s *Service) CancelSent(sessionID, id string, who Identity, now time.Time) (SentMessage, error) {
	r, err := s.sentOf(sessionID, id, who)
	if err != nil {
		return SentMessage{}, err
	}
	switch r.Status {
	case SentFailed, SentUnknown:
		// a failed queued one is still in the outbox file; clear it there too
		s.CancelPending(sessionID, id)
	case SentQueued:
		if !s.cancelWaiting(sessionID, id) {
			return SentMessage{}, errNotQueued()
		}
	default:
		return SentMessage{}, errNotQueued()
	}
	s.updateSent(id, func(r *sentRecord) bool {
		r.Status, r.StatusAt = SentCancelled, now
		return true
	})
	if r.ReviewID != "" {
		// nothing reached the agent: the review is the operator's again
		s.Collector.reopenReview(r.ReviewID)
	}
	return s.sentMessage(sessionID, id, who), nil
}

func (s *Service) sentMessage(sessionID, id string, who Identity) SentMessage {
	for _, m := range s.SentFor(sessionID, who) {
		if m.ID == id {
			return m
		}
	}
	return SentMessage{}
}

// StartSent follows unfinished messages while the service runs. It does
// nothing on a tick with none.
func (s *Service) startSent(ctx context.Context) {
	go func() {
		t := time.NewTicker(sentTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.Store.Enabled() {
					now := time.Now()
					s.RefreshSent(ctx, now)
					s.checkCLIErrors(ctx, now)
				}
			}
		}
	}()
}

// GET /sessions/:id/sent
func (s *Service) handleSent(c fiber.Ctx) error {
	id := c.Params("id")
	return c.JSON(okEnv(fiber.Map{"sessionId": id, "messages": s.SentFor(id, identity(c))}))
}

// POST /sessions/:id/sent/:mid/edit {message}
func (s *Service) handleSentEdit(c fiber.Ctx) error {
	var body struct {
		Message string `json:"message"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	id, mid := c.Params("id"), c.Params("mid")
	if !sentIDRE.MatchString(mid) {
		return s.fail(c, ErrNotFound("ไม่พบข้อความนี้"))
	}
	if strings.TrimSpace(body.Message) == "" || utf8.RuneCountInString(body.Message) > maxTextRunes {
		return s.fail(c, ErrBadRequest("ข้อความว่างหรือยาวเกินไป"))
	}
	return s.mutate(c, "aiagent.sentEdit", []string{id, mid, body.Message}, func() (any, error) {
		m, err := s.EditSent(id, mid, body.Message, identity(c), s.Collector.now())
		if err != nil {
			return fiber.Map{"sessionId": id, "messageId": mid}, err
		}
		return fiber.Map{"sessionId": id, "messageId": mid, "message": m}, nil
	})
}

// POST /sessions/:id/sent/:mid/cancel
func (s *Service) handleSentCancel(c fiber.Ctx) error {
	id, mid := c.Params("id"), c.Params("mid")
	if !sentIDRE.MatchString(mid) {
		return s.fail(c, ErrNotFound("ไม่พบข้อความนี้"))
	}
	return s.mutate(c, "aiagent.sentCancel", []string{id, mid}, func() (any, error) {
		m, err := s.CancelSent(id, mid, identity(c), s.Collector.now())
		if err != nil {
			return fiber.Map{"sessionId": id, "messageId": mid}, err
		}
		return fiber.Map{"sessionId": id, "messageId": mid, "message": m}, nil
	})
}

// markResent notes on a failed or unknown message that its text was sent again
// as newID, so the old one stays on screen (a duplicate is then visible) but
// offers no second Send again.
func (s *Service) markResent(sessionID, oldID, newID string, who Identity) {
	if !sentIDRE.MatchString(oldID) || newID == "" {
		return
	}
	if r, err := s.sentOf(sessionID, oldID, who); err != nil || (r.Status != SentFailed && r.Status != SentUnknown) {
		return
	}
	s.updateSent(oldID, func(r *sentRecord) bool {
		if r.Status != SentFailed && r.Status != SentUnknown {
			return false
		}
		r.ResentAs = newID
		return true
	})
}
