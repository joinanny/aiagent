package relayclient

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/relaymux"
)

// NoiseHandler is the relay v1 slice T1 handler: it terminates the Noise IK
// handshake with a device and then serves exactly one framed request,
// GET /snapshot, returning a fixed TEST document. It has no access to the API,
// sessions, files or a shell, and it is not wired into cmd/aiagent.
//
// Per relayed connection: the first payload is IK message 1 (answered with
// message 2), every later payload is one Noise transport frame holding a
// request, answered with one frame holding the response. Any failure returns
// an error, which closes that connection only. Nothing here logs keys,
// tokens or payloads.
type NoiseHandler struct {
	// Server holds the identity and the allowlist (provisioned with
	// Server.AllowDevice in T1).
	Server *relaycrypto.Server
	// Token is the value X-Aiagent-Token must carry.
	Token string
	// CloseConn, when set, is called for every (id, gen) connection that RevokeDevice ended, so the
	// relay closes the device's socket too (Client.CloseConn). It is called without any lock held.
	CloseConn func(id, gen uint32)
	// Bridge, when set (slice A5, flag --relay-noise), serves every request of an authenticated session
	// through the mux layer and the HTTP bridge instead of the T1 test document.
	Bridge *Bridge
	// MuxLimits are the mux limits of every bridged session (zero: the plan's numbers). They can only be
	// lowered (relaymux refuses a raised one) and are local configuration: nothing on the wire sets them.
	// Tests lower them, e.g. the session lifetime of plan 4.5 (A7).
	MuxLimits relaymux.Limits
	// Pairing, when set (slice A3), lets a device pair over the relay with PAIR_M1 (IKpsk2 with the world's
	// one-time ticket) before it has a key on the allowlist. nil: PAIR_M1 is refused like any other bad
	// first message.
	Pairing *PairGate
	// Presence, when set, runs the presence check ("still here?", presence.go) on every bridged connection.
	// nil: the presence routes do not exist.
	Presence *Presence

	mu sync.Mutex
	// State is keyed by connection id AND the relay's generation, so a late
	// ClosedGen for generation g only touches state of generation g, never a
	// replacement that reused the id (generation 0 is the id-only legacy path).
	conns map[connRef]*relaycrypto.Session
	// pending marks a handshake in flight on a connection. Closed removes
	// the mark, so a handshake that finishes after Closed (or after the id was
	// reused) finds its mark gone and installs nothing.
	pending map[connRef]uint64
	gen     uint64 // last handshake generation issued
	seen    map[[32]byte]struct{}
	order   [][32]byte
	// closedGen remembers recently closed (id, gen) pairs, gen >= 1 only (R5-1);
	// closedRing is its FIFO order and closedNext the slot to overwrite next.
	closedGen map[connRef]struct{}
	// A5: the sender the client gave at OpenGen, and the mux of an authenticated connection (Bridge set).
	senders    map[connRef]func([]byte) error
	muxes      map[connRef]*muxState
	closedRing []connRef
	closedNext int
}

// maxClosedGens bounds the closed-pair memory (FIFO eviction).
const maxClosedGens = 1024

// nextGenLocked issues a handshake generation. It is a counter, not a pointer
// to a zero-size value: those may compare equal in Go, which would let an old
// handshake pass for its replacement.
//
// 0 is never issued: a missing pending entry reads as 0, so a counter that
// wrapped onto 0 would let a closed handshake pass for the current one.
func (h *NoiseHandler) nextGenLocked() uint64 {
	h.gen++
	if h.gen == 0 {
		h.gen = 1
	}
	return h.gen
}

// RequiresGeneration implements GenerationRequirer: Noise connections are only
// accepted when the relay numbers them, so a stale close can never end a
// replacement that reused the connection id.
func (h *NoiseHandler) RequiresGeneration() bool { return true }

// TestSnapshotBody is the fixed document served to a request with the right token.
const TestSnapshotBody = `{"test":true,"relay":"noise-t1"}`

const (
	// maxSeenM1 bounds the replay memory (FIFO). Only messages that
	// authenticated (an allowlisted device's static key) are kept, so junk
	// cannot flush it. A replayed message 1 older than this still cannot yield
	// a response (the replayer lacks the device's ephemeral key); the memory
	// only stops it from costing a session.
	maxSeenM1 = 4096
	// maxRequestJSON bounds what is parsed after decryption.
	maxRequestJSON = 8 * 1024
)

// FrameRequest and FrameResponse are the JSON inside a Noise transport frame.
type FrameRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
}

type FrameResponse struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// Serve implements Handler.
func (h *NoiseHandler) Serve(connID uint32, payload []byte) ([]byte, error) {
	return h.ServeGen(connID, 0, payload)
}

// ServeGen implements GenerationHandler.
func (h *NoiseHandler) ServeGen(connID, gen uint32, payload []byte) ([]byte, error) {
	k := connRef{connID, gen}
	h.mu.Lock()
	sess := h.conns[k]
	ms := h.muxes[k]
	h.mu.Unlock()
	if sess == nil {
		if h.Pairing != nil {
			if handled, reply, err := h.Pairing.serve(h, k, payload); handled {
				if err != nil {
					h.ClosedGen(connID, gen)
				}
				return reply, err
			}
		}
		return h.handshake(k, payload)
	}
	if ms != nil { // A5: the mux opens and seals its own frames; nothing is answered here
		if !ms.tr.push(payload) {
			h.ClosedGen(connID, gen)
			return nil, errors.New("noise handler: mux queue full")
		}
		return nil, nil
	}
	pt, err := sess.Open(payload)
	if err != nil {
		h.ClosedGen(connID, gen)
		return nil, err
	}
	resp := h.respond(pt)
	b, err := json.Marshal(resp)
	if err != nil {
		h.ClosedGen(connID, gen)
		return nil, err
	}
	frame, err := sess.Seal(b)
	if err != nil {
		h.ClosedGen(connID, gen)
		return nil, err
	}
	return frame, nil
}

// Established implements HandshakeReporter: true once the handshake of (id, gen) finished and its session is
// installed (until the connection is closed).
func (h *NoiseHandler) Established(id, gen uint32) bool {
	k := connRef{id, gen}
	h.mu.Lock()
	ok := h.conns[k] != nil
	h.mu.Unlock()
	// a pairing that proved the ticket counts too: the owner may take minutes (idle timeout, not the 10 s deadline)
	return ok || (h.Pairing != nil && h.Pairing.established(k))
}

// markClosedLocked remembers that (id, gen) is closed. Generation 0 is the
// id-only legacy path, where an id is legitimately reused, so it is never kept.
// Memory is bounded: past maxClosedGens the oldest pair is evicted (FIFO).
func (h *NoiseHandler) markClosedLocked(k connRef) {
	if k.gen == 0 {
		return
	}
	if _, ok := h.closedGen[k]; ok {
		return
	}
	if h.closedGen == nil {
		h.closedGen = map[connRef]struct{}{}
	}
	if len(h.closedRing) < maxClosedGens {
		h.closedRing = append(h.closedRing, k)
	} else {
		delete(h.closedGen, h.closedRing[h.closedNext])
		h.closedRing[h.closedNext] = k
		h.closedNext = (h.closedNext + 1) % maxClosedGens
	}
	h.closedGen[k] = struct{}{}
}

func (h *NoiseHandler) handshake(k connRef, msg1 []byte) ([]byte, error) {
	sum := sha256.Sum256(msg1)
	h.mu.Lock()
	if _, closed := h.closedGen[k]; closed {
		h.mu.Unlock()
		return nil, errors.New("noise handler: connection already closed")
	}
	if len(h.pending)+h.Pairing.awaiting() >= maxUnfinished { // plan 4.2: at most 8 unfinished handshakes
		h.mu.Unlock()
		return nil, errors.New("noise handler: too many unfinished handshakes")
	}
	mark := h.nextGenLocked()
	if _, dup := h.seen[sum]; dup {
		h.mu.Unlock()
		return nil, errors.New("noise handler: handshake message replayed")
	}
	if h.seen == nil {
		h.seen = map[[32]byte]struct{}{}
	}
	if h.pending == nil {
		h.pending = map[connRef]uint64{}
	}
	// Reserve the hash now so two identical messages racing cannot both pass;
	// it joins the bounded FIFO only if the handshake authenticates, so junk
	// that fails can never push a real entry out.
	h.seen[sum] = struct{}{}
	h.pending[k] = mark
	h.mu.Unlock()

	fail := func(err error) ([]byte, error) {
		h.mu.Lock()
		delete(h.seen, sum)
		if h.pending[k] == mark {
			delete(h.pending, k)
		}
		h.mu.Unlock()
		return nil, err
	}
	msg2, sess, err := h.Server.AcceptReconnect(msg1)
	if err != nil {
		return fail(err)
	}
	h.mu.Lock()
	if h.pending[k] != mark { // closed (or id reused) while we were answering
		h.mu.Unlock()
		sess.Close()
		return fail(errors.New("noise handler: connection closed during handshake"))
	}
	delete(h.pending, k)
	if h.conns == nil {
		h.conns = map[connRef]*relaycrypto.Session{}
	}
	// A revoke that ran before this point removed the device from the allowlist, and RevokeDevice scans
	// conns under this same lock: either it sees this session, or this check sees the revoke.
	if !h.Server.IsAllowed(sess.DeviceHash()) {
		h.mu.Unlock()
		sess.Close()
		return fail(errors.New("noise handler: device revoked during handshake"))
	}
	if h.Bridge != nil {
		send := h.senders[k]
		if send == nil {
			h.mu.Unlock()
			sess.Close()
			return fail(errors.New("noise handler: no sender for this connection"))
		}
		ms, err := h.newMuxLocked(k, sess, send)
		if err != nil {
			h.mu.Unlock()
			sess.Close()
			return fail(err)
		}
		if h.muxes == nil {
			h.muxes = map[connRef]*muxState{}
		}
		h.muxes[k] = ms
	}
	h.conns[k] = sess
	h.order = append(h.order, sum)
	if len(h.order) > maxSeenM1 {
		delete(h.seen, h.order[0])
		h.order = h.order[1:]
	}
	h.mu.Unlock()
	return msg2, nil
}

// RevokeDevice revokes a device at the server (Server.RevokeDevice: allowlist, store, live sessions), then
// ends and forgets every connection of that device held here and, through CloseConn, at the relay. The
// next IK of that device is refused by the server whatever the relay's allow list says. It reports whether
// the device was known; the error, if any, is from persisting (the revoke still holds in memory).
func (h *NoiseHandler) RevokeDevice(deviceHash string) (bool, error) {
	// 1. The revoke itself, at once and in full: the allowlist and the store change now, so no new IK of this
	// device is accepted from here on. Only the closing of the live Noise sessions is held back (step 3).
	known, finishRevoke, err := h.Server.RevokeDeviceDeferred(deviceHash)
	if h.Bridge != nil {
		h.Bridge.idem().dropDevice(deviceHash) // G2: a revoked device's retry keys go with it
	}
	var ended []connRef
	var muxes []*muxState
	var sessions []*relaycrypto.Session
	h.mu.Lock()
	for k, sess := range h.conns {
		if sess.DeviceHash() == deviceHash {
			ended = append(ended, k)
			sessions = append(sessions, sess)
			delete(h.conns, k)
			h.markClosedLocked(k)
			if ms := h.muxes[k]; ms != nil {
				muxes = append(muxes, ms)
				delete(h.muxes, k)
			}
			delete(h.senders, k)
		}
	}
	h.mu.Unlock()
	// 2. Tell each live device why, while its Noise session can still seal the frame: mux ERROR(0, E_REVOKED),
	// then the mux ends. Bounded: a device that does not read cannot hold the revoke up for more than the grace.
	for _, ms := range muxes {
		ms.conn.Revoke()
	}
	deadline := time.NewTimer(revokeNotifyGrace)
	for _, ms := range muxes {
		select {
		case <-ms.conn.Done():
		case <-deadline.C:
		}
	}
	deadline.Stop()
	// 3. Whatever is still open goes now, here and at the relay.
	finishRevoke()
	for _, sess := range sessions {
		sess.Close()
	}
	for _, ms := range muxes {
		ms.conn.Close()
	}
	if h.CloseConn != nil {
		for _, k := range ended {
			h.CloseConn(k.id, k.gen)
		}
	}
	if h.Bridge != nil {
		h.Bridge.idem().dropDevice(deviceHash) // again: an answer that finished while the session closed
	}
	return known, err
}

// revokeNotifyGrace bounds how long a revoke waits for a device's mux to send its E_REVOKED and close. The revoke
// itself (allowlist, store) was already done before the wait, so it can only delay the teardown, never the refusal.
const revokeNotifyGrace = 2 * time.Second

// Closed implements ConnCloser for callers that know no generation: it ends
// every connection with that id, whatever its generation (the old id-only
// guarantee). The client uses ClosedGen instead.
func (h *NoiseHandler) Closed(connID uint32) {
	var gone []*relaycrypto.Session
	var muxes []*muxState
	h.mu.Lock()
	for k, sess := range h.conns {
		if k.id == connID {
			gone = append(gone, sess)
			delete(h.conns, k)
			h.markClosedLocked(k)
		}
	}
	for k, ms := range h.muxes {
		if k.id == connID {
			muxes = append(muxes, ms)
			delete(h.muxes, k)
		}
	}
	for k := range h.senders {
		if k.id == connID {
			delete(h.senders, k)
		}
	}
	for k := range h.pending {
		if k.id == connID {
			delete(h.pending, k)
			h.markClosedLocked(k)
		}
	}
	h.mu.Unlock()
	if h.Pairing != nil {
		h.Pairing.dropID(connID)
	}
	for _, ms := range muxes {
		ms.conn.Close()
	}
	for _, sess := range gone {
		sess.Close()
	}
}

// ClosedGen implements GenerationHandler: it ends only the connection of that
// generation, so a Closed that runs late cannot end a replacement.
func (h *NoiseHandler) ClosedGen(connID, gen uint32) {
	k := connRef{connID, gen}
	h.mu.Lock()
	sess := h.conns[k]
	ms := h.muxes[k]
	delete(h.conns, k)
	delete(h.muxes, k)
	delete(h.senders, k)
	delete(h.pending, k)
	h.markClosedLocked(k)
	h.mu.Unlock()
	if h.Pairing != nil {
		h.Pairing.drop(k)
	}
	if ms != nil {
		ms.conn.Close()
	}
	if sess != nil {
		sess.Close()
	}
}

// headerPairs reads a JSON object of string values and keeps every pair,
// duplicates included (a map would silently keep one).
type headerPairs []struct{ k, v string }

func (p *headerPairs) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if t == nil { // null
		return nil
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return errors.New("headers: not an object")
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		k, _ := kt.(string)
		vt, err := dec.Token()
		if err != nil {
			return err
		}
		v, ok := vt.(string)
		if !ok {
			return errors.New("headers: value is not a string")
		}
		*p = append(*p, struct{ k, v string }{k, v})
	}
	_, err = dec.Token()
	return err
}

type wireRequest struct {
	Method  string      `json:"method"`
	Path    string      `json:"path"`
	Headers headerPairs `json:"headers"`
}

func (h *NoiseHandler) respond(pt []byte) FrameResponse {
	var req wireRequest
	if len(pt) > maxRequestJSON || json.Unmarshal(pt, &req) != nil {
		return FrameResponse{Status: 400}
	}
	if req.Path != "/snapshot" {
		return FrameResponse{Status: 404}
	}
	if req.Method != "GET" {
		return FrameResponse{Status: 405}
	}
	// Fail closed on ambiguity: the token header must appear exactly once
	// (names compared case-insensitively), otherwise which value counts would
	// depend on map order or parser choice.
	var tok string
	n := 0
	for _, kv := range req.Headers {
		if strings.EqualFold(kv.k, "X-Aiagent-Token") {
			tok = kv.v
			n++
		}
	}
	if n != 1 || h.Token == "" || !tokenEqual(tok, h.Token) {
		return FrameResponse{Status: 401}
	}
	return FrameResponse{Status: 200, Body: json.RawMessage(TestSnapshotBody)}
}

// tokenEqual compares in constant time; hashing first hides the length too.
func tokenEqual(got, want string) bool {
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// AsyncOpener is an optional Handler extension (slice A5): the client calls OpenGen when a relayed connection
// opens, handing over send, which writes one payload to that connection (and fails once it is gone).
type AsyncOpener interface {
	OpenGen(id, gen uint32, send func(payload []byte) error)
}

// OpenGen implements AsyncOpener. Only a handler with a Bridge keeps the sender.
func (h *NoiseHandler) OpenGen(id, gen uint32, send func([]byte) error) {
	if h.Bridge == nil && h.Pairing == nil {
		return
	}
	h.mu.Lock()
	if h.senders == nil {
		h.senders = map[connRef]func([]byte) error{}
	}
	h.senders[connRef{id, gen}] = send
	h.mu.Unlock()
}

// muxState is the mux of one authenticated connection.
type muxState struct {
	conn *relaymux.Conn
	tr   *muxTransport
}

// muxTransport carries the mux's messages for one relayed connection: Recv takes what ServeGen pushed, Send
// writes to the relay through the client's sender.
type muxTransport struct {
	in   chan []byte
	send func([]byte) error
	done chan struct{}
	once sync.Once
}

const muxInbox = 64

func (t *muxTransport) push(m []byte) bool {
	select {
	case <-t.done:
		return false
	default:
	}
	select {
	case t.in <- append([]byte(nil), m...):
		return true
	default:
		return false
	}
}

func (t *muxTransport) Send(m []byte) error {
	select {
	case <-t.done:
		return io.ErrClosedPipe
	default:
	}
	return t.send(m)
}

func (t *muxTransport) Recv() ([]byte, error) {
	select {
	case m := <-t.in:
		return m, nil
	case <-t.done:
		return nil, io.EOF
	}
}

func (t *muxTransport) Close() error { t.once.Do(func() { close(t.done) }); return nil }

// newMuxLocked starts the mux for an authenticated session. When the mux ends by itself (a protocol error,
// the device's close) the relay connection is closed too. h.mu is held.
func (h *NoiseHandler) newMuxLocked(k connRef, sess *relaycrypto.Session, send func([]byte) error) (*muxState, error) {
	tr := &muxTransport{in: make(chan []byte, muxInbox), send: send, done: make(chan struct{})}
	var pc *presenceConn
	if h.Presence != nil {
		pc = h.Presence.newConn()
	}
	conn, err := relaymux.NewConn(relaymux.RoleServer, tr, sess, relaymux.Options{Limits: h.MuxLimits, Handler: h.Bridge.HandlerWith(sess.DeviceHash(), pc)})
	if err != nil {
		return nil, err
	}
	ms := &muxState{conn: conn, tr: tr}
	if pc != nil {
		// an unanswered presence check ends this connection only: its session here and its socket at the relay
		go pc.run(conn.Done(), func() {
			h.mu.Lock()
			own := h.muxes[k] == ms
			h.mu.Unlock()
			if own {
				h.ClosedGen(k.id, k.gen)
				if h.CloseConn != nil {
					h.CloseConn(k.id, k.gen)
				}
			}
		})
	}
	go func() {
		<-conn.Done()
		h.mu.Lock()
		own := h.muxes[k] == ms
		h.mu.Unlock()
		if own {
			h.ClosedGen(k.id, k.gen)
			if h.CloseConn != nil {
				h.CloseConn(k.id, k.gen)
			}
		}
	}()
	return ms, nil
}

// senderFor is the sender the client gave OpenGen for (id, gen), nil if none.
func (h *NoiseHandler) senderFor(k connRef) func([]byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.senders[k]
}

// pendingCount is the number of IK handshakes in flight.
func (h *NoiseHandler) pendingCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.pending)
}

// reserveM1 marks a handshake message as seen; false if it was already. releaseM1 undoes it for a handshake
// that failed (junk must not flush real entries); keepM1 moves a message that authenticated into the bounded
// FIFO. The same memory serves IK message 1 and PAIR_M1.
func (h *NoiseHandler) reserveM1(sum [32]byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, dup := h.seen[sum]; dup {
		return false
	}
	if h.seen == nil {
		h.seen = map[[32]byte]struct{}{}
	}
	h.seen[sum] = struct{}{}
	return true
}

func (h *NoiseHandler) releaseM1(sum [32]byte) {
	h.mu.Lock()
	delete(h.seen, sum)
	h.mu.Unlock()
}

func (h *NoiseHandler) keepM1(sum [32]byte) {
	h.mu.Lock()
	h.order = append(h.order, sum)
	if len(h.order) > maxSeenM1 {
		delete(h.seen, h.order[0])
		h.order = h.order[1:]
	}
	h.mu.Unlock()
}
