package relaymux

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"time"
)

// Role says who allocates stream ids: the client opens streams, the server answers.
type Role uint8

const (
	RoleClient Role = iota + 1
	RoleServer
)

// Transport carries whole messages (one WebSocket binary payload each).
// Close must make a blocked Send or Recv return.
type Transport interface {
	Send(msg []byte) error
	Recv() ([]byte, error)
	Close() error
}

// Sealer is the Noise session; *relaycrypto.Session satisfies it. A failed
// OpenAD must leave it closed (the real Session does).
type Sealer interface {
	SealAD(ad, plaintext []byte) ([]byte, error)
	OpenAD(ad, frame []byte) ([]byte, error)
	Close()
}

// Handler serves one request stream on a server Conn. It must return when
// ctx is done. Returning ends the response (see Stream).
type Handler func(ctx context.Context, s *Stream)

// Options configure a Conn.
type Options struct {
	Limits  Limits
	Handler Handler // required for RoleServer
}

// dataAD is the outer header ver||type of a DATA frame (plan 4.1). It is
// sent in clear in front of the ciphertext and is also its associated data.
var dataAD = [2]byte{0x01, 0x10}

const (
	tagLen = 16
	// maxWire bounds a received message before it is decrypted.
	maxWire = len(dataAD) + HeaderLen + MaxBody + tagLen
)

// closeGrace is how long a fatal ERROR may take to leave before the
// transport is closed under it.
var closeGrace = time.Second

var (
	ErrConnClosed         = errors.New("relaymux: connection closed")
	ErrStreamClosed       = errors.New("relaymux: stream closed")
	ErrCanceled           = errors.New("relaymux: stream canceled locally")
	ErrCanceledByPeer     = errors.New("relaymux: stream canceled by peer")
	ErrTooManyStreams     = errors.New("relaymux: too many open streams")
	ErrHeaderTooLarge     = errors.New("relaymux: header block too large")
	ErrStreamIDsExhausted = errors.New("relaymux: stream ids exhausted, start a new session")
	ErrWriteAfterEnd      = errors.New("relaymux: write after END")
	ErrHeadersNotSent     = errors.New("relaymux: response headers not sent")
	ErrHeadersSent        = errors.New("relaymux: headers already sent")
	ErrNotClient          = errors.New("relaymux: only a client opens streams")

	errBadWire       = errors.New("relaymux: bad outer header or size")
	errAuth          = errors.New("relaymux: frame failed authentication")
	errWindowOverrun = errors.New("relaymux: peer sent more than its window")
	errWindowCredit  = errors.New("relaymux: window credit overflow")
	errState         = errors.New("relaymux: frame not allowed in this stream state")
	errNoStream      = errors.New("relaymux: frame for a stream that was never opened")
	errIDOrder       = errors.New("relaymux: stream id not above the highest used")
	errQueueFull     = errors.New("relaymux: outbound queue full")
	errStreamReset   = errors.New("relaymux: stream reset")
	// ErrSessionLifetime is the cause of an E_LIMIT that ended the session at its age, frame or byte limit
	// (plan 4.5): reconnect with a fresh handshake.
	ErrSessionLifetime = errors.New("relaymux: session lifetime reached, reconnect with a fresh handshake")
)

// RemoteError is an ERROR frame received from the peer.
type RemoteError struct{ Code Code }

func (e *RemoteError) Error() string { return "relaymux: peer sent ERROR " + e.Code.String() }

// LocalError is an abort this side decided on (a violation it detected, a
// limit, a timeout, a handler's Reset). Code is what was sent to the peer.
type LocalError struct {
	Code Code
	Err  error
}

func (e *LocalError) Error() string { return "relaymux: " + e.Code.String() + ": " + e.Err.Error() }
func (e *LocalError) Unwrap() error { return e.Err }

// CodeOf extracts the mux error code from err, if it carries one.
func CodeOf(err error) (Code, bool) {
	var re *RemoteError
	if errors.As(err, &re) {
		return re.Code, true
	}
	var le *LocalError
	if errors.As(err, &le) {
		return le.Code, true
	}
	return 0, false
}

func (c Code) String() string {
	switch c {
	case CodeProto:
		return "E_PROTO"
	case CodeFlow:
		return "E_FLOW"
	case CodeLimit:
		return "E_LIMIT"
	case CodeRoute:
		return "E_ROUTE"
	case CodeRevoked:
		return "E_REVOKED"
	case CodeTimeout:
		return "E_TIMEOUT"
	case CodeInternal:
		return "E_INTERNAL"
	}
	return "E_UNKNOWN"
}

type outItem struct {
	f     Frame
	fatal bool // the last frame: the transport closes after it
}

// Conn is one mux session over one Noise session. All state is behind mu;
// the three kinds of goroutine are the reader, the writer and one per
// running handler.
type Conn struct {
	role    Role
	t       Transport
	sl      Sealer
	lim     Limits
	handler Handler

	ctx    context.Context
	cancel context.CancelFunc

	mu          sync.Mutex
	streams     map[uint32]*Stream
	tomb        map[uint32]struct{} // ids this side reset; late DATA is tolerated
	tombQ       []uint32
	skipped     map[uint32]struct{} // server: ids jumped over, never opened (at most MaxTombstones)
	nextID      uint32              // client: the id the next Open uses
	idsDone     bool
	maxID       uint32 // client: highest id issued; server: highest id seen
	sendWin     int64  // what the peer still lets us send, connection level
	recvAvail   int64  // what we still let the peer send, connection level
	recvPending int64  // received, not yet credited back
	outq        []outItem
	sig         chan struct{}
	bcast       chan struct{} // closed and replaced on every state change
	closed      bool
	err         error
	errSoft     bool // err came from a failed write, a violation found by the reader may still replace it
	live        int  // goroutines still running
	running     int  // server handlers not yet returned (a canceled stream's handler counts until it returns)
	done        chan struct{}
	grace       *time.Timer
	pinger      *time.Timer // PING while any stream is open (plan 4.3)
	pings       uint64
	// Lifetime counters (plan 4.5). Only this side moves them; no frame resets them, and they are bounded
	// by the limits (2^20 + 1 frames, 512 MiB + one frame), so they cannot overflow.
	sentFrames, recvFrames uint64
	sentBytes, recvBytes   uint64
	life                   *time.Timer

	closeOnce sync.Once
}

// NewConn starts the session goroutines. The Conn owns t and s from now on.
func NewConn(role Role, t Transport, s Sealer, o Options) (*Conn, error) {
	if role != RoleClient && role != RoleServer {
		return nil, errors.New("relaymux: unknown role")
	}
	if role == RoleServer && o.Handler == nil {
		return nil, errors.New("relaymux: a server needs a Handler")
	}
	if t == nil || s == nil {
		return nil, errors.New("relaymux: transport and sealer are required")
	}
	lim, err := o.Limits.resolve()
	if err != nil {
		return nil, err
	}
	c := &Conn{
		role: role, t: t, sl: s, lim: lim, handler: o.Handler,
		streams: map[uint32]*Stream{}, tomb: map[uint32]struct{}{}, nextID: 1,
		sendWin: int64(lim.ConnWindow), recvAvail: int64(lim.ConnWindow),
		sig: make(chan struct{}, 1), bcast: make(chan struct{}), done: make(chan struct{}), live: 2,
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	c.pinger = time.AfterFunc(lim.PingInterval, c.pingTick)
	c.life = time.AfterFunc(lim.MaxSessionAge, func() { c.fatal(CodeLimit, ErrSessionLifetime) })
	go c.readLoop()
	go c.writeLoop()
	return c, nil
}

// Done is closed when every goroutine of the Conn has stopped.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is why the session ended (nil while it is open).
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// pingTick sends one PING if a stream is open (plan 4.3: a long-lived stream shows the path is alive in both
// directions every PingInterval), then re-arms. It never takes the reserve the control frames need: with the
// queue that full the PING is skipped, not the session failed.
func (c *Conn) pingTick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if len(c.streams) > 0 && c.roomLocked() {
		c.pings++
		c.enqueueLocked(Frame{Kind: KindPing, Body: binary.BigEndian.AppendUint64(nil, c.pings)})
	}
	c.pinger.Reset(c.lim.PingInterval)
}

// Running is how many handlers have not returned yet. Each holds one of the MaxStreams slots until it does,
// whatever happened to its stream (R7-M1); a long-lived stream (SSE) holds its slot for its whole life.
func (c *Conn) Running() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running
}

// Close ends the session without telling the peer why.
func (c *Conn) Close() {
	c.mu.Lock()
	c.closeLocked(ErrConnClosed)
	c.mu.Unlock()
	c.closeTransport()
}

// Revoke ends the session with E_REVOKED (the device was removed).
func (c *Conn) Revoke() {
	c.mu.Lock()
	c.failLocked(CodeRevoked, errors.New("device revoked"))
	c.mu.Unlock()
}

func (c *Conn) closeTransport() {
	c.closeOnce.Do(func() {
		_ = c.t.Close()
		c.sl.Close()
	})
}

func (c *Conn) exit() {
	c.mu.Lock()
	c.live--
	if c.live == 0 {
		if c.grace != nil {
			c.grace.Stop()
		}
		close(c.done)
	}
	c.mu.Unlock()
}

func (c *Conn) signal() {
	select {
	case c.sig <- struct{}{}:
	default:
	}
}

func (c *Conn) broadcastLocked() {
	close(c.bcast)
	c.bcast = make(chan struct{})
}

func (c *Conn) closedErrLocked() error { return errors.Join(ErrConnClosed, c.err) }

// closeLocked ends the session and every stream. Queued frames are dropped.
func (c *Conn) closeLocked(cause error) {
	if c.closed {
		return
	}
	c.closed = true
	c.err = cause
	c.outq = nil
	c.pinger.Stop()
	c.life.Stop()
	c.endAllLocked()
	c.cancel()
	c.signal()
	c.broadcastLocked()
}

// failLocked is the fail-closed path: a violation or a revoke. A connection
// level ERROR is the last frame sent, then the transport closes.
func (c *Conn) failLocked(code Code, cause error) {
	if c.closed {
		if c.errSoft { // the writer lost a race with the reader's own finding: report the finding
			c.err, c.errSoft = &LocalError{Code: code, Err: cause}, false
		}
		return
	}
	c.closeLocked(&LocalError{Code: code, Err: cause})
	body := binary.BigEndian.AppendUint32(nil, uint32(code))
	c.outq = []outItem{{f: Frame{Kind: KindError, Body: body}, fatal: true}}
	c.grace = time.AfterFunc(closeGrace, c.closeTransport)
}

func (c *Conn) fatal(code Code, cause error) {
	c.mu.Lock()
	c.failLocked(code, cause)
	c.mu.Unlock()
}

// enqueueLocked queues a frame. Every path is held to MaxQueue (a peer can
// provoke PONG, refusals, credits and, through a handler, ERROR/END/CANCEL):
// past it the session fails closed. Data and new streams stop earlier (see
// roomLocked) so a healthy session keeps room for these control frames.
func (c *Conn) enqueueLocked(f Frame) bool {
	if c.closed {
		return false
	}
	if len(c.outq) >= c.lim.MaxQueue {
		c.failLocked(CodeLimit, errQueueFull)
		return false
	}
	c.outq = append(c.outq, outItem{f: f})
	c.signal()
	return true
}

// headerCapLocked is the largest HEADERS body this side may send: the header
// limit, and never more than one frame body (a peer with the same limits
// refuses anything larger).
func (c *Conn) headerCapLocked() int { return min(c.lim.MaxHeaderBytes, c.lim.MaxFrameBody) }

// roomLocked: may a writer (DATA, a new stream) queue another frame? It
// leaves a reserve of the cap for the control frames that cannot wait.
func (c *Conn) roomLocked() bool {
	reserve := min(c.lim.MaxQueue/4, 2*c.lim.MaxStreams)
	return len(c.outq) < max(c.lim.MaxQueue-reserve, 1)
}

func (c *Conn) addTombLocked(id uint32) {
	if _, ok := c.tomb[id]; ok {
		return
	}
	for len(c.tomb) >= c.lim.MaxTombstones && len(c.tombQ) > 0 {
		old := c.tombQ[0]
		c.tombQ = c.tombQ[1:]
		delete(c.tomb, old)
	}
	if len(c.tomb) >= c.lim.MaxTombstones { // MaxTombstones is 0 after a drain: remember nothing
		return
	}
	c.tomb[id] = struct{}{}
	c.tombQ = append(c.tombQ, id)
	if len(c.tombQ) > 2*c.lim.MaxTombstones+16 { // drop stale queue entries
		q := c.tombQ[:0]
		for _, x := range c.tombQ {
			if _, ok := c.tomb[x]; ok {
				q = append(q, x)
			}
		}
		c.tombQ = q
	}
}

func (c *Conn) dropTombLocked(id uint32) { delete(c.tomb, id) }

// ---- writer -------------------------------------------------------------------

func (c *Conn) writeLoop() {
	defer c.exit()
	for {
		c.mu.Lock()
		for len(c.outq) == 0 {
			if c.closed {
				c.mu.Unlock()
				c.closeTransport()
				return
			}
			c.mu.Unlock()
			<-c.sig
			c.mu.Lock()
		}
		it := c.outq[0]
		c.outq[0] = outItem{}
		c.outq = c.outq[1:]
		w := wireLen(len(it.f.Body))
		if !it.fatal && c.overLifetimeLocked(w) {
			// the closing ERROR takes the slot kept for it: it is the last frame of the session
			c.failLocked(CodeLimit, ErrSessionLifetime)
			c.mu.Unlock()
			continue
		}
		c.sentFrames++
		c.sentBytes += uint64(w)
		if len(c.outq)+1 >= c.lim.MaxQueue-min(c.lim.MaxQueue/4, 2*c.lim.MaxStreams) { // room again for blocked writers
			c.broadcastLocked()
		}
		c.mu.Unlock()
		if err := c.writeFrame(it.f); err != nil {
			c.mu.Lock()
			if !c.closed {
				c.errSoft = true
			}
			c.closeLocked(err)
			c.mu.Unlock()
			c.closeTransport()
			return
		}
		if it.fatal {
			c.closeTransport()
			return
		}
	}
}

// wireLen is the size on the wire of a frame with an n-byte body: outer header, mux header, body, AEAD tag.
func wireLen(n int) int { return len(dataAD) + HeaderLen + n + tagLen }

// overLifetimeLocked: would sending one more ordinary frame of w wire bytes leave no room for the closing
// ERROR within the frame and byte limits (plan 4.5)?
func (c *Conn) overLifetimeLocked(w int) bool {
	return c.sentFrames+2 > uint64(c.lim.MaxSessionFrames) ||
		c.sentBytes+c.recvBytes+uint64(w)+uint64(wireLen(4)) > uint64(c.lim.MaxSessionBytes)
}

// Usage is what the session has moved so far: wire bytes sent and received (plan 4.5 counts both).
func (c *Conn) Usage() (sent, received uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sentBytes, c.recvBytes
}

func (c *Conn) writeFrame(f Frame) error {
	plain, err := f.Append(make([]byte, 0, HeaderLen+len(f.Body)))
	if err != nil {
		return err
	}
	ct, err := c.sl.SealAD(dataAD[:], plain)
	if err != nil {
		return err
	}
	wire := make([]byte, 0, len(dataAD)+len(ct))
	wire = append(wire, dataAD[:]...)
	return c.t.Send(append(wire, ct...))
}

// ---- reader --------------------------------------------------------------------

func (c *Conn) readLoop() {
	defer c.exit()
	for {
		msg, err := c.t.Recv()
		if err != nil {
			c.mu.Lock()
			c.closeLocked(errors.Join(ErrConnClosed, err))
			c.mu.Unlock()
			return
		}
		if !c.handleWire(msg) {
			return
		}
	}
}

// handleWire validates the outer layer and one frame. false: stop reading.
func (c *Conn) handleWire(msg []byte) bool {
	// Every check that needs no key comes first and allocates nothing.
	if len(msg) < len(dataAD)+tagLen || len(msg) > maxWire || msg[0] != dataAD[0] || msg[1] != dataAD[1] {
		c.fatal(CodeProto, errBadWire)
		return false
	}
	// Lifetime (plan 4.5), before the frame is decrypted: a peer may send its closing ERROR as frame number
	// MaxSessionFrames, never more.
	c.mu.Lock()
	c.recvFrames++
	c.recvBytes += uint64(len(msg))
	over := c.recvFrames > uint64(c.lim.MaxSessionFrames) || c.sentBytes+c.recvBytes > uint64(c.lim.MaxSessionBytes)
	c.mu.Unlock()
	if over {
		c.fatal(CodeLimit, ErrSessionLifetime)
		return false
	}
	plain, err := c.sl.OpenAD(msg[:len(dataAD)], msg[len(dataAD):])
	if err != nil {
		c.fatal(CodeProto, errAuth)
		return false
	}
	f, err := DecodeFrame(plain)
	if err == nil && len(f.Body) > c.lim.MaxFrameBody {
		err = ErrOversize
	}
	if err != nil {
		c.fatal(CodeProto, err)
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.dispatchLocked(f)
	return !c.closed
}

func (c *Conn) dispatchLocked(f Frame) {
	switch f.Kind {
	case KindHeaders:
		c.onHeadersLocked(f)
	case KindData:
		c.onDataLocked(f)
	case KindWindowUpdate:
		c.onWindowUpdateLocked(f)
	case KindCancel:
		if !c.knownIDLocked(f.StreamID) {
			return
		}
		if s := c.streams[f.StreamID]; s != nil {
			if c.role == RoleClient && s.recvEnded && !s.sendEnded {
				// The response is complete and the peer only stops our
				// upload (its handler answered early): keep the response.
				s.sendEnded, s.upCanceled = true, true
				c.finishLocked(s)
				c.broadcastLocked()
			} else {
				c.endLocked(s, ErrCanceledByPeer, false)
			}
		}
		c.dropTombLocked(f.StreamID)
	case KindError:
		code := Code(binary.BigEndian.Uint32(f.Body))
		if f.StreamID == 0 {
			c.closeLocked(&RemoteError{Code: code}) // no echo: the peer already closed
			return
		}
		if !c.knownIDLocked(f.StreamID) {
			return
		}
		if s := c.streams[f.StreamID]; s != nil {
			c.endLocked(s, &RemoteError{Code: code}, false)
		}
		c.dropTombLocked(f.StreamID)
	case KindPing:
		c.enqueueLocked(Frame{Kind: KindPong, Body: append([]byte(nil), f.Body...)})
	case KindPong:
		// Nothing asked for it; harmless.
	}
}

// knownIDLocked: a frame may name a stream only if its id was issued (client)
// or seen (server). A late frame for an id that is already closed is fine
// (the caller ignores it); a frame for an id never used is a violation.
func (c *Conn) knownIDLocked(id uint32) bool {
	if _, skipped := c.skipped[id]; id > c.maxID || skipped {
		c.failLocked(CodeProto, errNoStream)
		return false
	}
	return true
}

func (c *Conn) onHeadersLocked(f Frame) {
	end := f.Flags&FlagEndStream != 0
	if s := c.streams[f.StreamID]; s != nil {
		if c.role == RoleServer || s.gotHdr { // a second HEADERS, or a request HEADERS on an open id
			c.failLocked(CodeProto, errState)
			return
		}
		if len(f.Body) > c.lim.MaxHeaderBytes {
			c.resetLocked(s, CodeLimit, errors.New("response headers over the limit"))
			return
		}
		s.hdr, s.gotHdr = f.Body, true
		s.recvEnded = end
		s.touchLocked(c)
		c.finishLocked(s)
		c.broadcastLocked()
		return
	}
	if _, ok := c.tomb[f.StreamID]; ok && c.role == RoleClient {
		if end { // the response was in flight when we canceled
			c.dropTombLocked(f.StreamID)
		}
		return
	}
	if c.role == RoleClient || f.StreamID <= c.maxID { // unsolicited, or a closed id coming back
		c.failLocked(CodeProto, errIDOrder)
		return
	}
	if !c.skipIDsLocked(f.StreamID) {
		return
	}
	c.maxID = f.StreamID
	if len(f.Body) > c.lim.MaxHeaderBytes || len(c.streams) >= c.lim.MaxStreams || c.running >= c.lim.MaxStreams {
		if c.enqueueLocked(errFrame(f.StreamID, CodeLimit)) && !end {
			c.addTombLocked(f.StreamID) // its body may already be in flight
		}
		return
	}
	s := c.newStreamLocked(f.StreamID)
	s.hdr, s.gotHdr, s.recvEnded = f.Body, true, end
	s.resp = time.AfterFunc(c.lim.ResponseTimeout, func() { c.timeout(s) })
	c.live++
	c.running++
	go c.serve(s)
	c.broadcastLocked()
}

// skipIDsLocked records the ids a new stream id jumps over. They were never
// opened and never become valid, so a later frame naming one is a violation
// (knownIDLocked). A client allocates ids one after another, so skips are rare
// (the V1 vectors skip one); at most MaxTombstones are remembered, and a jump
// that would exceed that fails the session, which keeps the memory bounded.
func (c *Conn) skipIDsLocked(id uint32) bool {
	next := uint64(c.maxID) + 2
	if c.maxID == 0 {
		next = 1
	}
	if uint64(id) <= next {
		return true
	}
	if n := (uint64(id) - next + 1) / 2; uint64(len(c.skipped))+n > uint64(c.lim.MaxTombstones) {
		c.failLocked(CodeProto, errIDOrder)
		return false
	}
	if c.skipped == nil {
		c.skipped = map[uint32]struct{}{}
	}
	for x := next; x < uint64(id); x += 2 {
		c.skipped[uint32(x)] = struct{}{}
	}
	return true
}

func (c *Conn) onDataLocked(f Frame) {
	n := int64(len(f.Body))
	if n > c.recvAvail { // checked before anything is kept
		c.failLocked(CodeFlow, errWindowOverrun)
		return
	}
	c.recvAvail -= n
	c.recvPending += n
	if c.recvPending >= half(c.lim.ConnWindow) {
		pending := c.recvPending
		if !c.enqueueLocked(wuFrame(0, pending)) {
			return
		}
		c.recvAvail += pending
		c.recvPending = 0
	}
	end := f.Flags&FlagEndStream != 0
	s := c.streams[f.StreamID]
	if s == nil {
		if _, ok := c.tomb[f.StreamID]; ok { // in flight when we reset the stream
			if end {
				c.dropTombLocked(f.StreamID)
			}
			return
		}
		c.failLocked(CodeProto, errNoStream)
		return
	}
	if !s.gotHdr || s.recvEnded {
		c.failLocked(CodeProto, errState)
		return
	}
	if n > s.recvAvail {
		c.failLocked(CodeFlow, errWindowOverrun)
		return
	}
	s.recvAvail -= n
	if c.role == RoleServer {
		s.reqBytes += n
		if s.reqBytes > int64(c.lim.MaxRequestBody) {
			c.resetLocked(s, CodeLimit, errors.New("request body over the limit"))
			return
		}
	}
	if n > 0 {
		s.chunks = append(s.chunks, f.Body)
	}
	if end {
		s.recvEnded = true
	}
	s.touchLocked(c)
	c.finishLocked(s)
	c.broadcastLocked()
}

func (c *Conn) onWindowUpdateLocked(f Frame) {
	inc := int64(binary.BigEndian.Uint32(f.Body))
	if f.StreamID == 0 {
		if c.sendWin+inc > MaxWindowUpdate {
			c.failLocked(CodeFlow, errWindowCredit)
			return
		}
		c.sendWin += inc
		c.broadcastLocked()
		return
	}
	if !c.knownIDLocked(f.StreamID) {
		return
	}
	s := c.streams[f.StreamID]
	if s == nil {
		return // the stream is closed; a late credit is harmless
	}
	if s.sendWin+inc > MaxWindowUpdate {
		c.failLocked(CodeFlow, errWindowCredit)
		return
	}
	s.sendWin += inc
	s.touchLocked(c)
	c.broadcastLocked()
}

// ---- helpers -----------------------------------------------------------------------

func half(n int) int64 {
	if n < 2 {
		return 1
	}
	return int64(n / 2)
}

func errFrame(id uint32, code Code) Frame {
	return Frame{Kind: KindError, StreamID: id, Body: binary.BigEndian.AppendUint32(nil, uint32(code))}
}

func wuFrame(id uint32, n int64) Frame {
	return Frame{Kind: KindWindowUpdate, StreamID: id, Body: binary.BigEndian.AppendUint32(nil, uint32(n))}
}

// timeout is the idle and response timer of one stream.
func (c *Conn) timeout(s *Stream) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.err == nil && !s.finished && !c.closed {
		c.resetLocked(s, CodeTimeout, errors.New("timeout"))
	}
}

// serve runs the handler of one stream, then completes the response.
func (c *Conn) serve(s *Stream) {
	defer c.exit()
	defer func() {
		c.mu.Lock()
		c.running-- // the slot is held until the handler is really done (R7-M1)
		c.mu.Unlock()
	}()
	panicked := true
	func() {
		defer func() {
			if panicked {
				_ = recover() // the text never reaches the peer
				c.mu.Lock()
				if s.alive() {
					c.resetLocked(s, CodeInternal, errors.New("handler panic"))
				}
				c.mu.Unlock()
			}
		}()
		c.handler(s.ctx, s)
		panicked = false
	}()
	if panicked {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !s.alive() {
		return
	}
	switch {
	case !s.sentHdr:
		c.resetLocked(s, CodeInternal, errors.New("handler returned without a response"))
	default:
		if !s.sendEnded {
			s.sendEnded = true
			c.enqueueLocked(Frame{Kind: KindData, StreamID: s.id, Flags: FlagEndStream})
		}
		if !s.recvEnded { // the request body is still coming: stop it
			c.enqueueLocked(Frame{Kind: KindCancel, StreamID: s.id})
			c.endLocked(s, ErrStreamClosed, true)
		} else {
			c.finishLocked(s)
		}
	}
}

// Open starts a client stream: it allocates the next odd id and sends the
// HEADERS frame (END_STREAM if the request has no body). Canceling ctx
// cancels the stream.
func (c *Conn) Open(ctx context.Context, header []byte, end bool) (*Stream, error) {
	if c.role != RoleClient {
		return nil, ErrNotClient
	}
	if len(header) == 0 {
		return nil, ErrBadLength
	}
	c.mu.Lock()
	for {
		if c.closed {
			err := c.closedErrLocked()
			c.mu.Unlock()
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			c.mu.Unlock()
			return nil, err
		}
		if len(header) > c.headerCapLocked() {
			c.mu.Unlock()
			return nil, ErrHeaderTooLarge
		}
		if len(c.streams) >= c.lim.MaxStreams {
			c.mu.Unlock()
			return nil, ErrTooManyStreams
		}
		if c.idsDone {
			c.mu.Unlock()
			return nil, ErrStreamIDsExhausted
		}
		if c.roomLocked() {
			break
		}
		ch := c.bcast
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		c.mu.Lock()
	}
	id := c.nextID
	if c.nextID += 2; c.nextID < id {
		c.idsDone = true // never wrap: an id is not used twice in a session
	}
	c.maxID = id
	s := c.newStreamLocked(id)
	s.sentHdr, s.sendEnded = true, end
	f := Frame{Kind: KindHeaders, StreamID: id, Body: append([]byte(nil), header...)}
	if end {
		f.Flags = FlagEndStream
	}
	c.enqueueLocked(f)
	s.stopAfter = context.AfterFunc(ctx, func() { _ = s.Cancel() })
	c.mu.Unlock()
	return s, nil
}
