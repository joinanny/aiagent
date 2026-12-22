// internal/world/push.go
//
// Push notifications to the phone app, through a relay.
//
// The app registers with the relay (aiagent-push) and gets a handle: a random
// value bound to that phone and this server. It gives the handle to this
// service with its own token (POST /push/devices). Every 15 seconds this
// service works out what waits for each token's holder (an agent's question,
// an agent blocked for instructions, an open review page, a finished turn), and posts each NEW
// item once to the relay, which turns it into a notification with fixed text.
//
// What leaves this machine per item: the handle, the kind, the session's or
// review page's id, the character's look, the session's name (the agent's), and a short text (at most 80 characters): the agent's question
// for an answer, the chat's title for a waiting or finished turn, the page's
// title for a review (v1.32.6; its name is the agent that filed it), the user's message for a rule-change request (admins only, v1.29.0;
// named by the user who sent it). A name, title or text can be one an agent wrote (a session renamed by
// its agent, a review page's <title>, a question). The relay sees it, and
// Apple's or Google's push service shows it on the lock screen. A phone that
// registered as quiet ({"quiet": true}; the app's "Hide message content"
// switch) is sent an empty text and still the agent's name: names are not
// secret, what was said is (v1.32.6; before, it was sent neither).
// Never a token, never a full message or a page's contents, never a question's
// options.
//
// Every push carries its tier, level (urgent for answer and waiting, normal
// for review and rules, passive for done), and page (session, review or
// rules: what Ref names). No kind can be turned off (owner, 2026-12-09): the app
// sounds or quiets each by its level. One session's items within two minutes
// are one push (coalesce), with count and a text "N อัปเดต"; a review page is
// never merged with another page or a session.
//
// A device is bound to the SHA-256 of the token that registered it. Revoking,
// reissuing or rotating that token stops its pushes at the next tick, and the
// device is forgotten.
package world

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

// DefaultPushRelay is the relay the phone app registers with. A server that
// runs its own relay, or wants none, sets --push-relay.
const DefaultPushRelay = "https://aiagent-push.hotkhwan.workers.dev"

const (
	pushFile = "push.json"
	pushTick = 15 * time.Second
	// pushMaxDevices: the users' phones together. The admin's are not counted
	// and never refused, so users cannot fill the admin out.
	pushMaxDevices = 200
	// pushPerUser: one user's phones, across all its tokens and paired phones
	pushPerUser = 20
	// pushPerToken: one token's phones; the oldest gives way to a new one, so
	// one token can never fill the slots everyone shares
	pushPerToken   = 5
	pushMaxPerTick = 5
)

var pushHandleRE = regexp.MustCompile(`^aph_[A-Za-z0-9_-]{43}$`)

// PushItem is one thing waiting for a person.
type PushItem struct {
	Kind string // answer | waiting | done | review | rules
	Key  string // stable while the same thing waits
	Name string
	// Text is a short line for the notification body (see pushText).
	Text string
	Ref  string
	// Look is the agent's character, shown as the notification's picture.
	Look string
	// Count is how many items one push stands for (coalesce); 0 or 1 is one.
	Count int
	// keys are the items a coalesced push stands for, marked seen together.
	keys []string
}

// Push tiers (owner, 2026-12-09): no kind can be turned off; the app sounds
// and shows each by its level instead.
const (
	PushUrgent  = "urgent"  // answer, waiting: time-sensitive, with sound
	PushNormal  = "normal"  // review, rules
	PushPassive = "passive" // done: silent, notification centre only
)

func pushRank(kind string) int {
	switch kind {
	case "answer", "waiting":
		return 3
	case "review", "rules":
		return 2
	}
	return 1
}

func pushLevel(kind string) string {
	return [...]string{1: PushPassive, 2: PushNormal, 3: PushUrgent}[pushRank(kind)]
}

// pushPage is the page the app opens for an item: its Ref names a review
// page for a review, a rule-change request for rules, a session for every
// other kind.
func pushPage(kind string) string {
	switch kind {
	case "review", "rules":
		return kind
	}
	return "session"
}

// pushCoalesce: a session's items within this long of its last push become
// one push.
const pushCoalesce = 2 * time.Minute

// pushWindow is one session's (or review page's) coalescing window on one
// device: it opens with a push; what comes for the same page before it ends
// is held and sent as one push when it does.
type pushWindow struct {
	opened  time.Time
	top     int // the highest rank pushed in this window
	pending []PushItem
}

// pushGroup: items are merged only within one session or one review page.
func pushGroup(it PushItem) string { return pushPage(it.Kind) + "|" + it.Ref }

// summary makes one push of items of one group: the highest tier (the latest
// of equals) speaks for them, with their count.
func summary(items []PushItem) PushItem {
	top := items[0]
	keys := make([]string, 0, len(items))
	for _, it := range items {
		if pushRank(it.Kind) >= pushRank(top.Kind) {
			top = it
		}
		keys = append(keys, it.Key)
	}
	top.keys, top.Count = keys, len(items)
	if top.Count > 1 {
		top.Text = fmt.Sprintf("%d อัปเดต", top.Count)
	}
	return top
}

// stillDue drops a held question or wait that is no longer there: answered
// meanwhile, nobody needs waking for it. What happened (done, a
// review page) is kept.
func stillDue(items []PushItem, current map[string]bool) []PushItem {
	var out []PushItem
	for _, it := range items {
		if pushRank(it.Kind) == 3 && !current[it.Key] {
			continue
		}
		out = append(out, it)
	}
	return out
}

// coalesce decides what one device is sent now, given its windows, the new
// items and the keys of everything still waiting:
//   - a page with no open window: its items go at once, as one push, and
//     open a window;
//   - an open window: items are held, except an urgent one when nothing
//     urgent went in this window, which goes at once with what was held;
//   - a window past pushCoalesce: what it held (still due) goes as one push
//     and opens the next window; with nothing held it closes.
func coalesce(wins map[string]*pushWindow, fresh []PushItem, current map[string]bool, now time.Time) []PushItem {
	var out []PushItem
	send := func(g string, items []PushItem, w *pushWindow) {
		sum := summary(items)
		out = append(out, sum)
		if w == nil || now.Sub(w.opened) >= pushCoalesce {
			wins[g] = &pushWindow{opened: now, top: pushRank(sum.Kind)}
			return
		}
		w.pending = nil
		w.top = max(w.top, pushRank(sum.Kind))
	}
	var order []string
	byGroup := map[string][]PushItem{}
	for _, it := range fresh {
		g := pushGroup(it)
		if byGroup[g] == nil {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], it)
	}
	for _, g := range order {
		items, w := byGroup[g], wins[g]
		switch {
		case w == nil || now.Sub(w.opened) >= pushCoalesce:
			var held []PushItem
			if w != nil {
				held = stillDue(w.pending, current)
			}
			send(g, append(held, items...), nil)
		default:
			w.pending = append(w.pending, items...)
			urgent := false
			for _, it := range items {
				urgent = urgent || pushRank(it.Kind) == 3
			}
			if urgent && w.top < 3 {
				send(g, w.pending, w)
			}
		}
	}
	for g, w := range wins {
		if byGroup[g] != nil || now.Sub(w.opened) < pushCoalesce {
			continue
		}
		if held := stillDue(w.pending, current); len(held) > 0 {
			send(g, held, nil)
		} else {
			delete(wins, g)
		}
	}
	return out
}

// retry puts a push the relay did not take back in its window, due at once.
func retry(wins map[string]*pushWindow, p PushItem, items map[string]PushItem, now time.Time) {
	g := pushGroup(p)
	w := wins[g]
	if w == nil {
		w = &pushWindow{}
		wins[g] = w
	}
	for _, k := range p.keys {
		if it, ok := items[k]; ok {
			w.pending = append(w.pending, it)
		}
	}
	w.opened = now.Add(-pushCoalesce)
}

// pushTextMax is the most runes of a PushItem's Text, the ellipsis included.
const pushTextMax = 80

// pushText makes a short single line: whitespace runs (newlines, tabs) become
// one space, control characters go, and a text over pushTextMax runes is cut
// with an ellipsis. Counted in runes, so Thai and emoji are not cut mid-character.
func pushText(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	out := b.String()
	if utf8.RuneCountInString(out) <= pushTextMax {
		return out
	}
	return string([]rune(out)[:pushTextMax-1]) + "…"
}

// webChars are the characters the web gives an agent that has none chosen
// (app.js `chars`), picked by webLook from its id.
var webChars = []string{"dev", "tester", "infra", "deploy", "research", "designer"}

// webLook is app.js `chars[hash(id) % chars.length]`: 32-bit, multiply by 31.
func webLook(id string) string {
	var x uint32
	for _, c := range []byte(id) {
		x = x*31 + uint32(c)
	}
	return webChars[x%uint32(len(webChars))]
}

func lookOf(ss Session) string {
	if ss.Look != "" {
		return ss.Look
	}
	return webLook(ss.SessionID)
}

type pushDevice struct {
	Handle    string    `json:"handle"`
	TokenHash string    `json:"tokenHash"`
	AddedAt   time.Time `json:"addedAt"`
	// Admin and User say whose it is when it was registered, for the caps;
	// an entry from before has neither and counts as a user's.
	Admin bool   `json:"admin,omitempty"`
	User  string `json:"user,omitempty"`
	// Quiet: the phone hides message content; it is sent no text (the
	// agent's name is still sent). Called "names" before v1.32.6; the stored
	// key and the registered flag are unchanged.
	Quiet bool `json:"quiet,omitempty"`
}

type pushState struct {
	mu sync.Mutex
	// seen: per handle, the item keys already pushed or held for a push (or
	// waiting when the device was first seen). A missing handle has not been
	// seen yet.
	seen map[string]map[string]bool
	// wins: per handle, each page's coalescing window (coalesce).
	wins map[string]map[string]*pushWindow
}

// ParsePushRelay checks a --push-relay value: an https origin, or "off"/""
// for none. Plain http is taken for loopback only (tests, a local relay).
func ParsePushRelay(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "off" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil {
		return "", fmt.Errorf("push relay %q is not an https address", raw)
	}
	loop := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && loop) {
		return "", fmt.Errorf("push relay %q must use https", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

func digestHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// reviewPushTitle is a page's title for its notification: a page that takes
// the place of earlier rounds says it was modified, so the reviewer rechecks
// instead of reading it as new work.
func reviewPushTitle(r Review) string {
	if len(r.Replaces) > 0 || len(r.Supersedes) > 0 {
		return "✏️ แก้ไขแล้ว: " + r.Title
	}
	return r.Title
}

// pushItems lists what waits for a person in a snapshot already cut to what
// they may see, and the review pages they may see.
func pushItems(snap Snapshot, reviews []Review) []PushItem {
	var out []PushItem
	looks := map[string]string{}
	names := map[string]string{}
	for _, ss := range snap.Sessions {
		looks[ss.SessionID] = lookOf(ss)
		names[ss.SessionID] = ss.DisplayName
	}
	for _, ss := range snap.Sessions {
		if ss.Protected && ss.MessageBlocked != "" {
			continue // an admin's session shown to a user: nothing to act on
		}
		switch {
		case ss.Prompt != nil && !ss.Prompt.ReadOnly:
			var b strings.Builder
			b.WriteString(ss.Prompt.Question)
			for _, o := range ss.Prompt.Options {
				fmt.Fprintf(&b, "\x00%d %s", o.N, o.Label)
			}
			out = append(out, PushItem{Kind: "answer", Key: "a|" + ss.SessionID + "|" + digestHex(b.String())[:16], Name: ss.DisplayName, Text: pushText(ss.Prompt.Question), Ref: ss.SessionID, Look: lookOf(ss)})
		case ss.AgentState == "blocked":
			out = append(out, PushItem{Kind: "waiting", Key: "w|" + ss.SessionID, Name: ss.DisplayName, Text: chatTitleText(ss), Ref: ss.SessionID, Look: lookOf(ss)})
		case ss.Live && (ss.Status == StatusIdle || ss.Status == StatusCompleted) && ss.LastEventAt != nil && !ss.SystemTurn:
			// a finished turn: each one is its own item, keyed by when it ended,
			// so the next finished turn notifies again. A turn no person started
			// (a sub-agent's or background task's report woke the agent) is not.
			out = append(out, PushItem{Kind: "done", Key: "d|" + ss.SessionID + "|" + ss.LastEventAt.UTC().Format(time.RFC3339Nano), Name: ss.DisplayName, Text: chatTitleText(ss), Ref: ss.SessionID, Look: lookOf(ss)})
		}
	}
	for _, r := range reviews {
		if r.Status == "open" {
			look := looks[r.SessionID]
			if look == "" && r.SessionID != "" {
				look = webLook(r.SessionID)
			}
			// the name is the agent that filed the page (as for every other
			// kind); the page's title is content, so it rides as the text
			out = append(out, PushItem{Kind: "review", Key: "r|" + r.ID, Name: names[r.SessionID], Text: pushText(reviewPushTitle(r)), Ref: r.ID, Look: look})
		}
	}
	return out
}

// ruleRequestPushItems are the pending rule-change requests, for an admin
// (the root admin or an admin-duty account): one item per request, named by
// the user who sent it, its message as the text.
func ruleRequestPushItems(rs []RuleRequest) []PushItem {
	var out []PushItem
	for _, r := range rs {
		if r.Status == "pending" {
			out = append(out, PushItem{Kind: "rules", Key: "q|" + r.ID, Name: r.Name, Text: pushText(r.Message), Ref: r.ID})
		}
	}
	return out
}

// adminActionPushItems are the merge requests waiting for an admin's approval.
// They use the review kind, which the app already knows, and name the review
// page; the text holds only the repository's folder name and the branch.
func adminActionPushItems(list []AdminAction) []PushItem {
	var out []PushItem
	for _, a := range list {
		if a.Status == actionPending {
			out = append(out, PushItem{Kind: "review", Key: "aa|" + a.ID, Name: a.Room, Text: pushText("รออนุมัติ MR: " + filepath.Base(a.Repo) + " " + a.Branch), Ref: a.ReviewID})
		}
	}
	return out
}

// chatTitleText is the chat's title as a push text, or "" when the title is
// empty or is the name the notification already shows.
func chatTitleText(ss Session) string {
	t := pushText(ss.Title)
	if t == pushText(ss.DisplayName) {
		return ""
	}
	return t
}

// --- devices -------------------------------------------------------------

var pushFileMu sync.Mutex

func (s *Service) pushPath() string { return filepath.Join(s.Store.dir, pushFile) }

func (s *Service) pushDevices() []pushDevice {
	pushFileMu.Lock()
	defer pushFileMu.Unlock()
	return s.readPushDevices()
}

func (s *Service) readPushDevices() []pushDevice {
	b, err := os.ReadFile(s.pushPath())
	if err != nil {
		return nil
	}
	var d []pushDevice
	if json.Unmarshal(b, &d) != nil {
		return nil
	}
	return d
}

func (s *Service) writePushDevices(d []pushDevice) error {
	if err := os.MkdirAll(s.Store.dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.pushPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.pushPath())
}

// addPushDevice binds a handle to the token presented with it. A handle
// registered again moves to the new token.
func (s *Service) addPushDevice(handle, token string) error {
	return s.addPushDeviceQuiet(handle, token, false)
}

func (s *Service) addPushDeviceQuiet(handle, token string, quiet bool) error {
	if !pushHandleRE.MatchString(handle) {
		return ErrBadRequest("handle ไม่ถูกต้อง")
	}
	who, ok := s.Store.Identify(token)
	if !ok {
		return ErrBadRequest("token ไม่ถูกต้อง")
	}
	admin, user := who.Role == RoleAdmin, userKey(who)
	pushFileMu.Lock()
	defer pushFileMu.Unlock()
	cur := s.readPushDevices()
	out := make([]pushDevice, 0, len(cur)+1)
	for _, d := range cur {
		if d.Handle != handle {
			out = append(out, d)
		}
	}
	th := digestHex(token)
	mine := 0
	for _, d := range out {
		if d.TokenHash == th {
			mine++
		}
	}
	for mine >= pushPerToken {
		oldest := -1
		for i, d := range out {
			if d.TokenHash == th && (oldest < 0 || d.AddedAt.Before(out[oldest].AddedAt)) {
				oldest = i
			}
		}
		out = append(out[:oldest], out[oldest+1:]...)
		mine--
	}
	if !admin {
		users, theirs := 0, 0
		for _, d := range out {
			if !d.Admin {
				users++
				if d.User == user {
					theirs++
				}
			}
		}
		if users >= pushMaxDevices || theirs >= pushPerUser {
			return ErrConflict("ลงทะเบียนอุปกรณ์เต็มแล้ว")
		}
	}
	out = append(out, pushDevice{Handle: handle, TokenHash: th, AddedAt: time.Now().UTC(), Admin: admin, User: user, Quiet: quiet})
	return s.writePushDevices(out)
}

// removePushDevices drops the devices for which drop is true.
func (s *Service) removePushDevices(drop func(pushDevice) bool) error {
	pushFileMu.Lock()
	defer pushFileMu.Unlock()
	cur := s.readPushDevices()
	out := make([]pushDevice, 0, len(cur))
	for _, d := range cur {
		if !drop(d) {
			out = append(out, d)
		}
	}
	if len(out) == len(cur) {
		return nil
	}
	return s.writePushDevices(out)
}

func pushHandleOf(c fiber.Ctx) (string, error) {
	h, _, err := pushBodyOf(c)
	return h, err
}

// pushBodyOf reads {handle[, quiet]}; quiet asks for notifications without
// names, as the phone app's "hide names" setting does at the relay.
func pushBodyOf(c fiber.Ctx) (string, bool, error) {
	var body struct {
		Handle string `json:"handle"`
		Quiet  bool   `json:"quiet"`
	}
	if err := json.Unmarshal(c.Body(), &body); err != nil || !pushHandleRE.MatchString(body.Handle) {
		return "", false, ErrBadRequest(`expected {"handle": "aph_…"}`)
	}
	return body.Handle, body.Quiet, nil
}

func (s *Service) handlePushDeviceAdd(c fiber.Ctx) error {
	h, quiet, err := pushBodyOf(c)
	if err != nil {
		return s.fail(c, err)
	}
	token := strings.Clone(c.Get(TokenHeader))
	// the audit log gets a digest: a handle can send to a phone
	return s.mutate(c, "aiagent.pushDevice", []string{digestHex(h)}, func() (any, error) {
		return fiber.Map{"registered": true}, s.addPushDeviceQuiet(h, token, quiet)
	})
}

// handlePushDeviceRemove removes a device registered with the caller's own
// token; an admin may remove any. Unknown handles are not an error.
func (s *Service) handlePushDeviceRemove(c fiber.Ctx) error {
	h, err := pushHandleOf(c)
	if err != nil {
		return s.fail(c, err)
	}
	mine := digestHex(c.Get(TokenHeader))
	admin := identity(c).Role == RoleAdmin
	return s.mutate(c, "aiagent.pushDeviceRemove", []string{digestHex(h)}, func() (any, error) {
		return fiber.Map{"removed": true}, s.removePushDevices(func(d pushDevice) bool {
			return d.Handle == h && (admin || d.TokenHash == mine)
		})
	})
}

// --- the tick ------------------------------------------------------------

// StartPush runs PushTick every 15 seconds while a relay is set.
func (s *Service) StartPush(ctx context.Context) {
	go func() {
		t := time.NewTicker(pushTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.PushTick(ctx)
			}
		}
	}()
}

// PushTick sends what is new since the last tick to every device.
func (s *Service) PushTick(ctx context.Context) { s.pushTickAt(ctx, time.Now()) }

func (s *Service) pushTickAt(ctx context.Context, now time.Time) {
	if s.PushRelay == "" || !s.Store.Enabled() {
		return
	}
	devs := s.pushDevices()
	if len(devs) == 0 {
		return
	}
	source := s.pushSource
	if source == nil {
		source = s.defaultPushSource
	}
	type who struct {
		id    Identity
		ok    bool
		items []PushItem
		err   error
	}
	byToken := map[string]*who{}
	gone := map[string]bool{}
	for _, d := range devs {
		w := byToken[d.TokenHash]
		if w == nil {
			w = &who{}
			if sum, err := hex.DecodeString(d.TokenHash); err == nil && len(sum) == sha256.Size {
				w.id, w.ok = s.Store.IdentifyHash([sha256.Size]byte(sum))
			}
			if w.ok {
				w.items, w.err = source(ctx, w.id)
			}
			byToken[d.TokenHash] = w
		}
		if !w.ok {
			gone[d.Handle] = true // its token was revoked, reissued or rotated
			continue
		}
		if w.err != nil {
			continue // read again next tick; nothing is marked seen
		}
		if s.pushDevice(ctx, d.Handle, d.Quiet, w.items, now) {
			gone[d.Handle] = true
		}
	}
	if len(gone) > 0 {
		_ = s.removePushDevices(func(d pushDevice) bool { return gone[d.Handle] })
		s.push.mu.Lock()
		for h := range gone {
			delete(s.push.seen, h)
			delete(s.push.wins, h)
		}
		s.push.mu.Unlock()
	}
}

// pushDevice sends the new items to one device, coalesced per page; true
// means the relay says the device is gone.
func (s *Service) pushDevice(ctx context.Context, handle string, quiet bool, items []PushItem, at time.Time) bool {
	s.push.mu.Lock()
	if s.push.seen == nil {
		s.push.seen = map[string]map[string]bool{}
	}
	if s.push.wins == nil {
		s.push.wins = map[string]map[string]*pushWindow{}
	}
	seen, known := s.push.seen[handle]
	now := map[string]bool{}
	byKey := map[string]PushItem{}
	var fresh []PushItem
	for _, it := range items {
		now[it.Key] = true
		byKey[it.Key] = it
		if known && !seen[it.Key] {
			fresh = append(fresh, it)
		}
	}
	// What waited when the device was first seen is not pushed: the app
	// shows it on opening. Afterwards only a new item is, sent or held at
	// once, so it is never held twice.
	keep := map[string]bool{}
	for k := range now {
		if !known || seen[k] {
			keep[k] = true
		}
	}
	for _, it := range fresh {
		keep[it.Key] = true
	}
	s.push.seen[handle] = keep
	wins := s.push.wins[handle]
	if wins == nil {
		wins = map[string]*pushWindow{}
		s.push.wins[handle] = wins
	}
	// held items stay known by key, for a retry after they left the list
	for _, w := range wins {
		for _, it := range w.pending {
			if _, ok := byKey[it.Key]; !ok {
				byKey[it.Key] = it
			}
		}
	}
	out := coalesce(wins, fresh, now, at)
	s.push.mu.Unlock()

	for i, it := range out {
		if i >= pushMaxPerTick {
			s.push.mu.Lock()
			retry(wins, it, byKey, at)
			s.push.mu.Unlock()
			continue
		}
		if quiet {
			// the person hides message content, not who is speaking: the
			// agent's name and character stay; titles, questions and
			// summaries (the text) never leave this machine
			it.Text = "" // the key stays: the payload's shape does not change
		}
		status, err := s.sendPush(ctx, handle, it)
		if status == http.StatusNotFound || status == http.StatusGone {
			return true
		}
		// 400 is the relay refusing this item for good (e.g. a kind it does
		// not know answers bad_kind): dropped, not retried
		if err != nil || (status >= 300 && status != http.StatusBadRequest) {
			s.push.mu.Lock()
			retry(wins, it, byKey, at) // tried again next tick
			s.push.mu.Unlock()
		}
	}
	return false
}

var pushClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *Service) sendPush(ctx context.Context, handle string, it PushItem) (int, error) {
	// level, page and count are v1.28.0's; a relay that does not know them
	// ignores them (it reads only the fields it knows)
	body := map[string]string{"handle": handle, "kind": it.Kind, "name": it.Name, "text": it.Text, "ref": it.Ref,
		"level": pushLevel(it.Kind), "page": pushPage(it.Kind)}
	if it.Look != "" {
		body["look"] = it.Look
	}
	if it.Count > 1 {
		body["count"] = strconv.Itoa(it.Count)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.PushRelay+"/v1/notify", bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := pushClient.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// defaultPushSource reads what one identity may see, the way the web does.
func (s *Service) defaultPushSource(ctx context.Context, id Identity) ([]PushItem, error) {
	if s.OSUsers != nil && id.Role == RoleUser {
		return s.instancePushItems(ctx, id.OSUser)
	}
	snap := s.Collector.Snapshot(ctx)
	snap.Sessions = s.applyNames(snap.Sessions)
	snap.nonNil()
	snap.Sent = s.sentStatuses(id, time.Now())
	snap = s.forRole(id, snap)
	if s.OSUsers != nil && id.Role == RoleAdmin {
		// every room's sessions too, as the admin's /snapshot has them
		rooms, _ := s.teammates(ctx, "")
		snap.Sessions = append(snap.Sessions, rooms...)
	}
	rs := s.Collector.Reviews()
	if id.Role == RoleAdmin {
		if more, err := s.roomReviews(ctx); err == nil {
			rs = append(rs, more...)
		}
	} else {
		p := s.protections(ctx)
		kept := []Review{}
		for _, r := range rs {
			if r.SessionID != "" && !p.covers(r.SessionID) {
				kept = append(kept, r)
			}
		}
		rs = kept
	}
	items := pushItems(snap, rs)
	if id.Role == RoleAdmin {
		items = append(items, ruleRequestPushItems(s.ruleRequestsNow())...)
		if list, err := s.actions.list(); err == nil {
			items = append(items, adminActionPushItems(list)...)
		}
	}
	return items, nil
}

// instancePushItems asks a user's own instance, as the web does for them.
func (s *Service) instancePushItems(ctx context.Context, osUser string) ([]PushItem, error) {
	if osUser == "" {
		return nil, nil
	}
	read := func(path string, into any) error {
		status, _, b, err := s.OSUsers.do(ctx, osUser, "GET", apiPrefix+path, "", nil)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return fmt.Errorf("instance %s: %s answered %d", osUser, path, status)
		}
		var env struct {
			Details json.RawMessage `json:"details"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			return err
		}
		return json.Unmarshal(env.Details, into)
	}
	var snap Snapshot
	if err := read("/snapshot", &snap); err != nil {
		return nil, err
	}
	var rv struct {
		Reviews []Review `json:"reviews"`
	}
	if err := read("/reviews", &rv); err != nil {
		return nil, err
	}
	return pushItems(snap, rv.Reviews), nil
}
