package relayclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Slice G2: mutations over the relay. Design and threat model: docs/V6_RELAY_G2_DESIGN.md.

type routeKind int

const (
	kindJSON   routeKind = iota + 1 // a small JSON body, capped by maxJSONBody
	kindUpload                      // raw file bytes, capped by maxRelayUpload
)

const (
	maxJSONBody    = 1 << 20 // a JSON mutation body
	maxRelayUpload = 4 << 20 // an upload over the relay; direct HTTP still takes up to world.MaxUploadBody
	// maxUploadsInFlight is the ceiling of staged uploads over all devices; one device holds at most one.
	maxUploadsInFlight = 4

	jsonBodyTimeout = 15 * time.Second
	// the mux ends a stream whose response HEADERS are not out 30 s after the request (relaymux ResponseTimeout), so
	// the whole upload, app time included, has to fit in that; 25 s leaves the app 5 s
	uploadBodyTimeout = 25 * time.Second

	idemTTL        = 15 * time.Minute
	idemMaxEntries = 1024     // per device
	idemMaxBody    = 64 << 10 // largest stored answer; a bigger one is not kept
	idemMaxBytes   = 2 << 20  // stored answer bytes per device
)

// IdempotencyHeader names the retry key every mutation over the relay carries.
const IdempotencyHeader = "Idempotency-Key"

var (
	idemKeyRE = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	// a session id and a review id as the world's deviceRoutes spell them, bounded and never starting with a dot
	idSeg  = `[A-Za-z0-9-]{1,64}`
	revSeg = `[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}`
)

// mutRoutes is the mutation allowlist: method and anchored path, no wildcard, no query. It is a subset of the
// paired-phone routes of world.deviceRoutes (the gate of the app still applies on top).
var mutRoutes = []struct {
	re   *regexp.Regexp
	kind routeKind
}{
	{regexp.MustCompile(`^/messages$`), kindJSON},
	{regexp.MustCompile(`^/sessions$`), kindJSON},
	{regexp.MustCompile(`^/sessions/` + idSeg + `/(message|answer|stop|model|mode|keys|resume|pending/cancel)$`), kindJSON},
	{regexp.MustCompile(`^/reviews/` + revSeg + `/(compose|decision)$`), kindJSON},
	{regexp.MustCompile(`^/push/devices(/remove)?$`), kindJSON},
	{regexp.MustCompile(`^/uploads$`), kindUpload},
}

func mutRoute(method, path string) (routeKind, bool) {
	if method != "POST" || len(path) > 160 {
		return 0, false
	}
	for _, r := range mutRoutes {
		if r.re.MatchString(path) {
			return r.kind, true
		}
	}
	return 0, false
}

// Error codes of G2.
const (
	CodeIdemKey           = "AIAGENT_RELAY_IDEMPOTENCY_KEY"
	CodeIdemConflict      = "AIAGENT_RELAY_IDEMPOTENCY_CONFLICT"
	CodeIdemNoReplay      = "AIAGENT_RELAY_IDEMPOTENCY_NO_REPLAY"
	CodeTooLarge          = "AIAGENT_RELAY_BODY_TOO_LARGE"
	CodeBodyTimeout       = "AIAGENT_RELAY_BODY_TIMEOUT"
	CodeBusy              = "AIAGENT_RELAY_BUSY"
	CodeHeaderUnsupported = "AIAGENT_RELAY_HEADER_UNSUPPORTED"
)

var errBodyTimeout = errors.New("relay: request body timed out")
var errBodyTooLarge = errors.New("relay: request body over the cap")

// readCapped reads r to its end, at most max bytes, within d, into a buffer that starts at hint bytes and never
// grows past max+1 (an upload passes its cap, so there is no repeated growth). fin is closed when the reading
// goroutine has really ended: after a timeout it is still blocked in r.Read until the stream ends, and whoever
// holds a resource for the read must keep it until fin.
func readCapped(ctx context.Context, r io.Reader, max int, d time.Duration, hint int) (data []byte, err error, fin <-chan struct{}) {
	done := make(chan struct{})
	if r == nil {
		close(done)
		return nil, nil, done
	}
	type out struct {
		b   []byte
		err error
	}
	ch := make(chan out, 1)
	go func() {
		buf := make([]byte, 0, min(hint, max+1))
		var rerr error
		for len(buf) <= max {
			if len(buf) == cap(buf) {
				buf = append(buf, 0)[:len(buf)]
				if cap(buf) > max+1 {
					nb := make([]byte, len(buf), max+1)
					copy(nb, buf)
					buf = nb
				}
			}
			end := min(cap(buf), max+1)
			n, e := r.Read(buf[len(buf):end])
			buf = buf[:len(buf)+n]
			if e != nil {
				if e != io.EOF {
					rerr = e
				}
				break
			}
		}
		close(done) // before the answer, so a caller that has the answer also sees fin closed
		ch <- out{buf, rerr}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case o := <-ch:
		if o.err != nil {
			return nil, o.err, done
		}
		if len(o.b) > max {
			return nil, errBodyTooLarge, done
		}
		return o.b, nil, done
	case <-t.C:
		return nil, errBodyTimeout, done
	case <-ctx.Done():
		return nil, ctx.Err(), done
	}
}

// upSlots limits staged uploads: one per device and maxUploadsInFlight in all.
type upSlots struct {
	mu    sync.Mutex
	byDev map[string]bool
	total int
}

func (u *upSlots) acquire(dev string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.byDev == nil {
		u.byDev = map[string]bool{}
	}
	if u.byDev[dev] || u.total >= maxUploadsInFlight {
		return false
	}
	u.byDev[dev] = true
	u.total++
	return true
}

func (u *upSlots) release(dev string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.byDev[dev] {
		delete(u.byDev, dev)
		u.total--
	}
}

func copyHeader(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

// idemEntry is one remembered mutation. done is closed when the answer (or the abort) is known. Every field but
// hash and done is guarded by idemStore.mu.
type idemEntry struct {
	hash   [32]byte
	done   chan struct{}
	at     time.Time // when it was started, then when it finished
	status int
	header map[string]string
	body   []byte
	kept   bool // false: only the fact that it ran is kept (a tombstone: no answer)
	gone   bool // aborted: the waiter must start over
}

// idemSnap is a copy of a finished entry, safe to use outside the lock.
type idemSnap struct {
	status int
	header map[string]string
	body   []byte
}

type idemKey struct{ dev, route, key string }

// idemStore remembers (device, route, key, body hash) for idemTTL with the stored answer. Bounded per device.
// An unexpired key is never forgotten: when the answers outgrow the byte cap the oldest ones are cut down to a
// tombstone (a retry is refused NO_REPLAY, never run again); at the entry cap a new key is refused.
type idemStore struct {
	mu    sync.Mutex
	m     map[idemKey]*idemEntry
	count map[string]int // entries per device
	bytes map[string]int // stored answer bytes per device
	dead  map[string]bool
}

func (s *idemStore) init() {
	if s.m == nil {
		s.m = map[idemKey]*idemEntry{}
		s.count = map[string]int{}
		s.bytes = map[string]int{}
		s.dead = map[string]bool{}
	}
}

func (s *idemStore) size(dev string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count[dev]
}

func (s *idemStore) removeLocked(k idemKey, e *idemEntry) {
	delete(s.m, k)
	s.count[k.dev]--
	s.bytes[k.dev] -= len(e.body)
}

// sweepLocked drops every expired finished entry of every device (a revoked or idle device frees its memory
// when anyone else calls).
func (s *idemStore) sweepLocked(now time.Time) {
	for k, e := range s.m {
		if e.finished() && now.Sub(e.at) > idemTTL {
			s.removeLocked(k, e)
		}
	}
}

// roomLocked makes space for one more entry of dev without forgetting an unexpired key: the oldest stored
// answers are cut to tombstones while the bytes are over the cap. False: the entry cap is reached.
func (s *idemStore) roomLocked(dev string) bool {
	for s.bytes[dev] > idemMaxBytes {
		var oe *idemEntry
		for k, e := range s.m {
			if k.dev == dev && e.finished() && e.kept && len(e.body) > 0 && (oe == nil || e.at.Before(oe.at)) {
				oe = e
			}
		}
		if oe == nil {
			break
		}
		s.bytes[dev] -= len(oe.body)
		oe.body, oe.header, oe.kept = nil, nil, false
	}
	return s.count[dev] < idemMaxEntries
}

func (e *idemEntry) finished() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

type idemOutcome int

const (
	idemRun      idemOutcome = iota // the caller owns the entry and must finish or abort it
	idemReplay                      // the stored answer is in the snapshot
	idemConflict                    // same key, another body
	idemNoReplay                    // same key and body, but no answer is kept
	idemFull                        // the device is at its entry cap, or the first try is still running too long
)

// begin claims the key or finds the earlier claim. For a claim still running it waits for the answer (idemWait).
func (s *idemStore) begin(ctx context.Context, dev, route, key string, hash [32]byte, now func() time.Time) (*idemEntry, idemOutcome, idemSnap) {
	k := idemKey{dev, route, key}
	for {
		s.mu.Lock()
		s.init()
		t := now()
		s.sweepLocked(t)
		e := s.m[k]
		if e == nil {
			if s.dead[dev] || !s.roomLocked(dev) {
				s.mu.Unlock()
				return nil, idemFull, idemSnap{}
			}
			e = &idemEntry{hash: hash, done: make(chan struct{}), at: t}
			s.m[k] = e
			s.count[dev]++
			s.mu.Unlock()
			return e, idemRun, idemSnap{}
		}
		s.mu.Unlock()
		if e.hash != hash {
			return nil, idemConflict, idemSnap{}
		}
		select {
		case <-e.done:
		case <-ctx.Done():
			return nil, idemFull, idemSnap{}
		case <-time.After(idemWait):
			return nil, idemFull, idemSnap{}
		}
		s.mu.Lock()
		gone, kept := e.gone, e.kept
		snap := idemSnap{status: e.status, header: copyHeader(e.header), body: e.body}
		s.mu.Unlock()
		if gone {
			continue // the first try was aborted before it ran: take the key over
		}
		if !kept {
			return e, idemNoReplay, idemSnap{}
		}
		return e, idemReplay, snap
	}
}

// finish stores the answer; keep=false stores only that it ran. The header map is copied. A device that was
// dropped meanwhile (revoked) keeps nothing.
func (s *idemStore) finish(dev, route, key string, e *idemEntry, status int, header map[string]string, body []byte, keep bool, now time.Time) {
	k := idemKey{dev, route, key}
	s.mu.Lock()
	defer s.mu.Unlock()
	e.status, e.at, e.kept = status, now, keep
	if keep {
		e.header, e.body = copyHeader(header), body
	}
	if s.dead[dev] {
		if s.m[k] == e {
			s.removeLocked(k, e)
		}
	} else if keep && s.m[k] == e {
		s.bytes[dev] += len(body)
	}
	close(e.done)
}

// abort forgets a claim that never ran the handler (refused, canceled, revoked); a waiter starts over.
func (s *idemStore) abort(dev, route, key string, e *idemEntry) {
	k := idemKey{dev, route, key}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[k] == e {
		s.removeLocked(k, e)
	}
	e.gone = true
	close(e.done)
}

// dropDevice forgets everything finished of a revoked device and marks it, so an answer that lands later is
// not kept. A running entry ends by itself.
func (s *idemStore) dropDevice(dev string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	s.dead[dev] = true
	for k, e := range s.m {
		if k.dev == dev && e.finished() {
			s.removeLocked(k, e)
		}
	}
}

// notExecuted lists the answers that mean the handler did not act, so a retry must run: refusals by the
// gate and the rate limiter. Anything else may mean the action ran, and is replayed.
func notExecuted(status int) bool { return status == 401 || status == 403 || status == 429 }

func bodyHash(parts ...[]byte) [32]byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
		h.Write([]byte{0})
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// idemWait bounds how long a duplicate waits for a running first try. It stays under the mux's 30 s response
// timeout (a var so a test can lower it).
var idemWait = 25 * time.Second

// mutate runs one mutation: token binding, headers, key, body under its cap, idempotency, binding again, the
// app. Everything that can refuse happens before the app is called and drops the claim. Once the app has been
// called the claim is never dropped (the action may have happened whatever becomes of the stream): the app runs
// on a context detached from the stream and its answer is always stored.
func (b *Bridge) mutate(ctx context.Context, dev string, w wireRequest, kind routeKind, body io.Reader) Result {
	h, tok, ok := pickHeaders(w.Headers)
	if !ok {
		return errResult(400, CodeBadRequest, "bad request")
	}
	if be := CheckTokenBinding(b.Store, dev, tok); be != nil {
		b.logf("device %.8s: request refused (token binding)", dev)
		return errResult(be.Status, be.Code, "token does not belong to this device")
	}
	if unsupportedHeader(w.Headers) {
		return errResult(400, CodeHeaderUnsupported, "a request header is not carried over the relay")
	}
	key := h.Get(IdempotencyHeader)
	if !idemKeyRE.MatchString(key) {
		return errResult(400, CodeIdemKey, "an Idempotency-Key header (8 to 64 of A-Z a-z 0-9 _ -) is required")
	}
	h.Del(IdempotencyHeader)
	hint := h.Get("X-Upload-Hint")
	if kind != kindUpload {
		hint = ""
		h.Del("X-Upload-Hint")
	} else if hint != "" && hint != "md" && hint != "txt" {
		return errResult(400, CodeBadRequest, "bad upload hint")
	}
	maxBody, wait, ctype, prealloc := maxJSONBody, jsonBodyTimeout, "application/json", 8<<10
	if kind == kindUpload {
		maxBody, wait, ctype, prealloc = maxRelayUpload, uploadBodyTimeout, "application/octet-stream", maxRelayUpload+1
		b.setup()
		if !b.upSem.acquire(dev) {
			return errResult(429, CodeBusy, "an upload is already running, try again")
		}
	}
	if b.BodyTimeout > 0 {
		wait = b.BodyTimeout
	}
	data, err, fin := readCapped(ctx, body, maxBody, wait, prealloc)
	if kind == kindUpload {
		// the slot is the memory of the staged body: it comes back only when the reading goroutine has ended
		select {
		case <-fin:
			b.upSem.release(dev) // the read ended: the next upload of this device may start at once
		default:
			go func() { <-fin; b.upSem.release(dev) }()
		}
	}
	switch {
	case errors.Is(err, errBodyTooLarge):
		return errResult(413, CodeTooLarge, "request body too large for the relay")
	case errors.Is(err, errBodyTimeout):
		return errResult(408, CodeBodyTimeout, "request body too slow")
	case err != nil:
		return errResult(400, CodeBadRequest, "request body not received")
	}
	st := b.idem()
	e, out, snap := st.begin(ctx, dev, w.Path, key, bodyHash([]byte(hint), data), b.now)
	switch out {
	case idemConflict:
		return errResult(409, CodeIdemConflict, "this Idempotency-Key was used with a different request")
	case idemNoReplay:
		return errResult(409, CodeIdemNoReplay, "this request already ran; its answer is not kept")
	case idemFull:
		return errResult(429, CodeBusy, "too many requests in flight or still running, try again")
	case idemReplay:
		hd := snap.header
		hd["idempotent-replay"] = "true"
		return Result{Status: snap.status, Header: hd, Body: io.NopCloser(bytes.NewReader(snap.body))}
	}
	// this call owns the key. The device may have been revoked, or the session may have ended, while the body
	// was coming or a duplicate was waiting: look again right before the app runs.
	if be := CheckTokenBinding(b.Store, dev, tok); be != nil || ctx.Err() != nil {
		st.abort(dev, w.Path, key, e)
		if be != nil {
			return errResult(be.Status, be.Code, "token does not belong to this device")
		}
		return errResult(400, CodeBadRequest, "request canceled")
	}
	h.Set(ViaRelayHeader, "1")
	h.Set("Content-Type", ctype)
	appCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appTimeout)
	defer cancel()
	resp, err := b.App(appCtx, Request{Method: "POST", Path: "/aiagent/api" + w.Path, Header: h, Body: data})
	if err != nil {
		b.logf("device %.8s: app error", dev)
		// the app may have acted before it failed: remember the failure rather than let a retry act twice
		res := errResult(502, CodeInternal, "app error")
		st.finish(dev, w.Path, key, e, res.Status, res.Header, nil, false, b.now())
		return res
	}
	hd := passHeaders(resp.Header)
	var first []byte
	var rerr error
	if resp.Body != nil {
		first, rerr = io.ReadAll(io.LimitReader(resp.Body, idemMaxBody+1))
	}
	if rerr != nil { // a partly read answer is never stored as the answer
		resp.Body.Close()
		res := errResult(502, CodeInternal, "app answer not read")
		st.finish(dev, w.Path, key, e, res.Status, res.Header, nil, false, b.now())
		return res
	}
	var rest io.ReadCloser = io.NopCloser(bytes.NewReader(first))
	keep := len(first) <= idemMaxBody
	if !keep && resp.Body != nil {
		rest = &joinedBody{io.MultiReader(bytes.NewReader(first), resp.Body), resp.Body}
	} else if resp.Body != nil {
		resp.Body.Close()
	}
	if notExecuted(resp.Status) {
		st.abort(dev, w.Path, key, e)
	} else {
		st.finish(dev, w.Path, key, e, resp.Status, hd, first, keep, b.now())
	}
	return Result{Status: resp.Status, Header: copyHeader(hd), Body: rest}
}

type joinedBody struct {
	io.Reader
	c io.Closer
}

func (j *joinedBody) Close() error { return j.c.Close() }

// unsupportedHeader reports a request header that would change what a request means on the host (the room an
// admin phone names, who created a session, a remote workspace, a forwarded command). The bridge drops every
// header it does not know; for these a silent drop would run the request against the default room, so the
// request is refused instead. The token and the marker of the bridge are the only other X-Aiagent-* names.
func unsupportedHeader(in headerPairs) bool {
	for _, kv := range in {
		n := strings.ToLower(kv.k)
		if strings.HasPrefix(n, "x-aiagent-") && n != "x-aiagent-token" && n != strings.ToLower(ViaRelayHeader) {
			return true
		}
	}
	return false
}
