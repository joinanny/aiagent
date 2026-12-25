// Package relayclient is the aiagent side of the relay v0 prototype: one
// outbound WebSocket to a relay Worker, multiplexed by a 4-byte connection id.
//
// v0 carries test payloads only. It is NOT end-to-end encrypted, it is off
// unless --relay-url is given, and its only handler is an echo. It has no
// access to the API, sessions, a shell or files.
package relayclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MaxFrame is the largest payload in either direction (the connId prefix
	// is extra).
	MaxFrame = 64 * 1024
	// MaxDevices is the relay's allow-list bound.
	MaxDevices = 100

	maxOpenConns     = 16
	maxHungCallbacks = 16 // Closed callbacks allowed to be running at once
	defaultTeardown  = 5 * time.Second
	defaultQueue     = 16
	heartbeatEvery   = 30 * time.Second
	deadAfter        = 90 * time.Second
	backoffMin       = time.Second
	backoffMax       = time.Minute
	healthyAfter     = time.Minute
	writeTimeout     = 10 * time.Second
	dialTimeout      = 15 * time.Second
	// defaultHandshakeTimeout: plan 4.2, "handshake must finish in 10 s". A relayed connection whose Noise
	// handshake is not done by then is closed (R7-M2).
	defaultHandshakeTimeout = 10 * time.Second
	// defaultConnIdleTimeout: no payload in either direction on an established connection. 5 min is the plan's
	// idle-stream bound (4.3); a device behind it reconnects with IK (4.3, backpressure row).
	defaultConnIdleTimeout = 5 * time.Minute
)

var (
	serverIDRe = regexp.MustCompile(`^[a-z2-7]{26}$`)
	hex64Re    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// MsgType is the WebSocket message type, independent of the library.
type MsgType int

const (
	Text MsgType = iota + 1
	Binary
)

// Conn is the slice of a WebSocket the client uses; tests substitute fakes.
type Conn interface {
	Read(ctx context.Context) (MsgType, []byte, error)
	Write(ctx context.Context, t MsgType, b []byte) error
	// Close tears the connection down at once (no close handshake).
	Close() error
}

// DialFunc opens the connection. The header carries the server key; it must
// never be logged.
type DialFunc func(ctx context.Context, url string, h http.Header) (Conn, error)

// Handler serves one payload from one relayed connection. A non-empty reply is
// sent back on the same connection; an error closes that connection only.
type Handler interface {
	Serve(connID uint32, payload []byte) (reply []byte, err error)
}

// ConnCloser is an optional Handler extension: Closed is called once a relayed
// connection ends (device left, relay said closed, handler error, or the relay
// connection itself went down), so a handler can drop per-connection state.
//
// Closed should return quickly. The client waits for it at most
// Client.TeardownTimeout (and never past its own cancellation); after that it
// logs one line, counts it (Client.HungCallbacks) and carries on, so a stuck
// Closed cannot stop the read loop or a reconnect. A goroutine cannot be
// killed: a Closed that never returns leaks that one goroutine, and at most
// maxHungCallbacks of them are ever started at the same time (further
// callbacks are skipped, with a log line, until some return).
type ConnCloser interface {
	Closed(connID uint32)
}

// GenerationHandler is an optional Handler extension for handlers that keep
// per-connection state. The client calls ServeGen and ClosedGen instead of
// Serve and Closed, passing the relay's generation of the connection (0 when
// the relay sent none), so a Closed that finishes late for generation g can
// only tear down state that belongs to generation g, never a replacement that
// reused the connection id. A handler without it keeps the id-only Serve and
// Closed, with the old guarantee: the client finishes (or abandons after
// TeardownTimeout) the old teardown before a replacement is installed, so a
// Closed that outlives the timeout may still act on the replacement.
type GenerationHandler interface {
	ServeGen(connID, gen uint32, payload []byte) (reply []byte, err error)
	ClosedGen(connID, gen uint32)
}

// GenerationRequirer is an optional Handler extension. A handler that returns
// true (NoiseHandler) is only given relayed connections whose open carried a
// generation (see "Generation" below); an open without one is refused. Handlers
// without it (the echo handler) accept a missing generation, as with a relay
// that predates it.
type GenerationRequirer interface {
	RequiresGeneration() bool
}

// HandshakeReporter is an optional Handler extension (NoiseHandler): Established says whether the relayed
// connection (id, gen) has finished its handshake. The client puts a handshake deadline and an idle timeout on
// every connection of such a handler (R7-M2); a handler without it (echo) gets neither.
type HandshakeReporter interface {
	Established(id, gen uint32) bool
}

// EchoHandler sends the payload back. It is the only v0 handler and exists for
// the transport measurements.
type EchoHandler struct{}

func (EchoHandler) Serve(_ uint32, p []byte) ([]byte, error) { return p, nil }

// Client keeps one relay connection alive. Zero values of the seams use the
// real thing.
type Client struct {
	URL      string // wss://host (or ws://127.0.0.1 for tests); the path is added
	ServerID string
	KeyPath  string
	Handler  Handler // nil: keep the connection, serve nothing
	// V2 dials the Worker's /v2/ route (relay v2, native TLS) instead of /v0/.
	V2    bool
	Allow []string // device hashes sent as the allow list on connect
	// AllowFn, when set, supplies the allow list at every send instead of Allow (A4: the persisted list).
	AllowFn func() []string
	// Revocations lists revoked devices the relay has not confirmed removing; they are sent as deny on
	// every connect and retried until the relay answers denied.
	Revocations RelayRevocations
	// Register sends {"op":"register"} (with the entitlement token EntitlementFn returns, if any) as the first message
	// of every session, so a Worker that enforces entitlements can bind this server (quota.go). Off: nothing is sent,
	// byte for byte as before. The token is never logged.
	Register      bool
	EntitlementFn func() string
	// Gate, when set, is the per-host "use the relay" switch: the client dials only while it returns true and ends a
	// live session when it turns false. GateSleep is its poll wait (test seam; default a 2 s context-aware sleep).
	Gate      func() bool
	GateSleep func(ctx context.Context, d time.Duration) error
	// RetrySleep waits between deny retries (test seam); default is a context-aware sleep.
	RetrySleep func(ctx context.Context, d time.Duration) error

	Dial           DialFunc
	Now            func() time.Time
	Sleep          func(ctx context.Context, d time.Duration) error // reconnect backoff
	HeartbeatSleep func(ctx context.Context, d time.Duration) error // ping interval
	Rand           func() float64                                   // [0,1) jitter source
	Logger         *log.Logger
	QueueLen       int // per-connection queue, default 16
	// TeardownTimeout bounds how long ending a connection waits for the
	// handler's Closed callback; default 5 s.
	TeardownTimeout time.Duration
	// HandshakeTimeout closes a relayed connection that has not finished its handshake this long after the
	// relay opened it (default 10 s). Only for a Handler that implements HandshakeReporter (R7-M2).
	HandshakeTimeout time.Duration
	// ConnIdleTimeout closes an established connection with no payload in either direction for this long
	// (default 5 min). Only for a Handler that implements HandshakeReporter (R7-M2).
	ConnIdleTimeout time.Duration

	sb       statusBox
	once     sync.Once
	wake     chan struct{}           // NotifyDevicesChanged, capacity 1
	pairWake chan struct{}           // SetPairWindow, capacity 1
	cur      atomic.Pointer[session] // the live relay session, if any
	pairEnd  atomic.Int64            // unix seconds the relay's pair window should stay open until, 0 closed (SetPairWindow)
	hung     atomic.Int64            // Closed callbacks abandoned after the timeout
	running  atomic.Int32            // Closed callbacks running right now (bounded by maxHungCallbacks)
}

func newLogger(w io.Writer) *log.Logger { return log.New(w, "relay: ", log.LstdFlags) }

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) defaults() {
	c.once.Do(func() {
		if c.Dial == nil {
			c.Dial = dialWebSocket
		}
		if c.Now == nil {
			c.Now = time.Now
		}
		if c.Sleep == nil {
			c.Sleep = sleepCtx
		}
		if c.GateSleep == nil {
			c.GateSleep = sleepCtx
		}
		if c.RetrySleep == nil {
			c.RetrySleep = sleepCtx
		}
		c.wake = make(chan struct{}, 1)
		c.pairWake = make(chan struct{}, 1)
		if c.HeartbeatSleep == nil {
			c.HeartbeatSleep = sleepCtx
		}
		if c.Rand == nil {
			c.Rand = mrand.Float64
		}
		if c.Logger == nil {
			c.Logger = newLogger(io.Discard)
		}
		if c.QueueLen <= 0 {
			c.QueueLen = defaultQueue
		}
		if c.TeardownTimeout <= 0 {
			c.TeardownTimeout = defaultTeardown
		}
		if c.HandshakeTimeout <= 0 {
			c.HandshakeTimeout = defaultHandshakeTimeout
		}
		if c.ConnIdleTimeout <= 0 {
			c.ConnIdleTimeout = defaultConnIdleTimeout
		}
	})
}

// HungCallbacks counts Closed callbacks (one per connection, not per batch)
// that had not returned when the client stopped waiting for them, because
// TeardownTimeout passed or the session was cancelled, since the client
// started. A callback that returns later is still counted: the number says how
// many callbacks were ever abandoned, not how many are stuck now.
func (c *Client) HungCallbacks() int64 { return c.hung.Load() }

// backoff is exponential with jitter: uniform in [1 s, min(1 s * 2^attempt, 60 s)].
func (c *Client) backoff(attempt int) time.Duration {
	if attempt > 6 {
		attempt = 6
	}
	ceil := backoffMin << attempt
	if ceil > backoffMax {
		ceil = backoffMax
	}
	return backoffMin + time.Duration(c.Rand()*float64(ceil-backoffMin))
}

// ValidateURL accepts wss://, or ws:// only for loopback (tests).
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return errors.New("relay url: not a valid URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("relay url: no credentials, query or fragment allowed")
	}
	switch u.Scheme {
	case "wss":
	case "ws":
		switch u.Hostname() {
		case "127.0.0.1", "localhost", "::1":
		default:
			return errors.New("relay url: ws:// is only allowed for 127.0.0.1 or localhost; use wss://")
		}
	default:
		return errors.New("relay url: must start with wss://")
	}
	return nil
}

// ValidateServerID checks the 26-character base32 id.
func ValidateServerID(id string) error {
	if !serverIDRe.MatchString(id) {
		return errors.New("relay server id: must be 26 characters of [a-z2-7]")
	}
	return nil
}

func validateAllow(devs []string) error {
	if len(devs) > MaxDevices {
		return fmt.Errorf("allow list: at most %d devices", MaxDevices)
	}
	for _, d := range devs {
		if !hex64Re.MatchString(d) {
			return errors.New("allow list: each device must be 64 lowercase hex characters")
		}
	}
	return nil
}

// Run connects and reconnects until ctx is done, then returns ctx's error once
// every goroutine it started has stopped. A configuration error returns at once.
func (c *Client) Run(ctx context.Context) error {
	c.defaults()
	if err := ValidateURL(c.URL); err != nil {
		return err
	}
	if err := ValidateServerID(c.ServerID); err != nil {
		return err
	}
	if err := validateAllow(c.Allow); err != nil {
		return err
	}
	key, err := LoadOrCreateKey(c.KeyPath)
	if err != nil {
		return err
	}
	route := "/v0/server/"
	if c.V2 {
		route = "/v2/server/" // native TLS (docs/V6_RELAY_TLS_V2.md): the Worker's separate room, same opaque forwarding
	}
	u := strings.TrimRight(c.URL, "/") + route + c.ServerID

	attempt := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.waitGate(ctx); err != nil {
			return err
		}
		began := c.Now()
		err := c.session(ctx, u, key)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if c.Now().Sub(began) > healthyAfter {
			attempt = 0
		}
		d := c.backoff(attempt)
		attempt++
		c.Logger.Printf("disconnected (%v); retrying in %s", err, d.Round(time.Millisecond))
		if err := c.Sleep(ctx, d); err != nil {
			return err
		}
	}
}

// Generation: the relay numbers every device connection (uint32, 1 and up, 0
// is reserved for "absent") and puts the number in its open and closed
// messages; the server echoes it in close. A close or closed for generation g
// therefore never ends generation g+1 that reused the same connection id. Old
// relays send no generation: that is accepted only for handlers that do not
// require one (see GenerationRequirer), and then the id alone decides, as before.
type connState struct {
	q      chan []byte
	cancel context.CancelFunc
	gen    uint32 // 0: the relay sent none
	// last is the time (UnixNano) of the last payload in either direction; timer is the handshake/idle
	// deadline (nil when the handler reports no handshake).
	last  atomic.Int64
	timer *time.Timer
}

// connRef names one relayed connection: the id plus the relay's generation.
type connRef struct{ id, gen uint32 }

type session struct {
	c        *Client
	conn     Conn
	ctx      context.Context
	cancel   context.CancelFunc
	wmu      sync.Mutex
	mu       sync.Mutex
	conns    map[uint32]*connState
	closing  map[uint32]chan struct{} // id -> closed when its teardown is over
	lastRecv atomic.Int64             // unix nanos of the last frame received
	wg       sync.WaitGroup
}

func (c *Client) session(ctx context.Context, u, key string) error {
	h := http.Header{}
	h.Set("X-Relay-Server-Key", key)
	dctx, dcancel := context.WithTimeout(ctx, dialTimeout)
	conn, err := c.Dial(dctx, u, h)
	dcancel()
	if err != nil {
		return err
	}
	sctx, cancel := context.WithCancel(ctx)
	s := &session{c: c, conn: conn, ctx: sctx, cancel: cancel, conns: map[uint32]*connState{}}
	s.touch()
	defer func() {
		cancel()
		conn.Close()
		s.wg.Wait()
		// connection ids are only meaningful within one relay connection
		s.mu.Lock()
		ids := make([]connRef, 0, len(s.conns))
		for id, cs := range s.conns {
			ids = append(ids, connRef{id, cs.gen})
		}
		s.conns = map[uint32]*connState{}
		s.mu.Unlock()
		// The session context is over; the callbacks still get their bounded wait.
		s.c.callClosed(context.Background(), ids)
	}()

	c.cur.Store(s)
	defer c.cur.CompareAndSwap(s, nil)
	c.setStatus(func(st *Status) { st.Connected, st.Bound, st.Refused = true, false, "" })
	defer c.setStatus(func(st *Status) { st.Connected, st.Bound = false, false })
	if c.Register { // first, so a Worker that enforces entitlements knows this server before it sees the allow list
		if err := s.sendRegister(); err != nil {
			return err
		}
	}
	if err := s.sendAllow(); err != nil {
		return err
	}
	select { // a wake-up from before this session is covered by the send below
	case <-c.pairWake:
	default:
	}
	if err := s.sendPair(false); err != nil {
		return err
	}
	s.wg.Add(1)
	go s.pairLoop()
	s.wg.Add(1)
	go s.revokeLoop() // sends the pending denies right after the allow
	s.wg.Add(1)
	go s.heartbeat()
	if c.Gate != nil {
		s.wg.Add(1)
		go s.gateLoop()
	}
	return s.readLoop()
}

func (s *session) touch() { s.lastRecv.Store(s.c.Now().UnixNano()) }

func (s *session) write(t MsgType, b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	wctx, cancel := context.WithTimeout(s.ctx, writeTimeout)
	defer cancel()
	return s.conn.Write(wctx, t, b)
}

func (s *session) heartbeat() {
	defer s.wg.Done()
	for {
		if err := s.c.HeartbeatSleep(s.ctx, heartbeatEvery); err != nil {
			return
		}
		if s.c.Now().UnixNano()-s.lastRecv.Load() >= int64(deadAfter) {
			s.c.Logger.Printf("no pong or traffic for %s; dropping the connection", deadAfter)
			s.conn.Close()
			s.cancel()
			return
		}
		if err := s.write(Text, []byte("ping")); err != nil {
			s.cancel()
			return
		}
	}
}

func (s *session) readLoop() error {
	for {
		t, b, err := s.conn.Read(s.ctx)
		if err != nil {
			return err
		}
		s.touch()
		switch t {
		case Text:
			s.control(b)
		case Binary:
			if len(b) > MaxFrame+4 {
				return errors.New("frame over 64 KiB")
			}
			if len(b) < 4 {
				continue
			}
			s.dispatch(binary.BigEndian.Uint32(b), b[4:])
		}
	}
}

// controlMsg is the part of a relay control message the client reads.
type controlMsg struct {
	Op   string
	Conn *uint32
	Gen  json.RawMessage
	// Device is the deviceHash of a relay "denied" confirmation.
	Device string
	// The Worker's quota answers (quota.go): minutes/bytes are numbers, mode a presence schedule, reason a refusal.
	Minutes, Bytes json.RawMessage
	Mode, Reason   string
}

// decodeControl reads one control message strictly (R5-2). encoding/json is
// case-insensitive and last-key-wins, the Worker's JSON.parse is case-sensitive
// and last-wins, so the same text could mean different things to the two. It is
// refused outright (ok false) when a known key (op, conn, gen) appears twice or
// in another case ("GEN", "Gen"); unknown keys and anything nested are ignored.
func decodeControl(b []byte) (m controlMsg, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return m, false
	}
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return m, false
		}
		k, _ := kt.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return m, false
		}
		var field string
		for _, known := range [...]string{"op", "conn", "gen", "device", "minutes", "bytes", "mode", "reason"} {
			if strings.EqualFold(k, known) {
				if k != known || seen[k] {
					return m, false
				}
				field = k
			}
		}
		if field == "" {
			continue
		}
		seen[field] = true
		switch field {
		case "op":
			if json.Unmarshal(raw, &m.Op) != nil {
				return m, false
			}
		case "conn":
			var c uint32
			if string(raw) == "null" || json.Unmarshal(raw, &c) != nil {
				return m, false
			}
			m.Conn = &c
		case "gen":
			m.Gen = raw
		case "device":
			if json.Unmarshal(raw, &m.Device) != nil {
				return m, false
			}
		case "minutes":
			m.Minutes = raw
		case "bytes":
			m.Bytes = raw
		case "mode":
			if json.Unmarshal(raw, &m.Mode) != nil {
				return m, false
			}
		case "reason":
			if json.Unmarshal(raw, &m.Reason) != nil {
				return m, false
			}
		}
	}
	if _, err := dec.Token(); err != nil {
		return m, false
	}
	if dec.More() { // trailing data after the object
		return m, false
	}
	return m, true
}

func (s *session) control(b []byte) {
	if string(b) == "pong" || len(b) > 1024 {
		return
	}
	m, ok := decodeControl(b)
	if ok && s.quotaControl(m) {
		return
	}
	if ok && m.Op == "denied" {
		s.denied(m.Device)
		return
	}
	if !ok || m.Conn == nil {
		return
	}
	// A missing gen is 0 ("the relay sent none"). One that is present must be
	// an integer in 1..MaxUint32: null, 0, negative, fractional, string, huge
	// and every other shape make the whole message ignored, never "absent".
	var gen uint32
	if m.Gen != nil {
		g, err := strconv.ParseUint(string(m.Gen), 10, 32)
		if err != nil || g == 0 {
			return
		}
		gen = uint32(g)
	}
	strict := false
	if r, ok := s.c.Handler.(GenerationRequirer); ok {
		strict = r.RequiresGeneration()
	}
	switch m.Op {
	case "open":
		if strict && gen == 0 {
			s.c.Logger.Printf("connection %d: open without a generation refused (relay not updated?)", *m.Conn)
			s.sendClose(*m.Conn, 0)
			return
		}
		s.open(*m.Conn, gen)
	case "closed":
		if strict && gen == 0 {
			return
		}
		s.closedByRelay(*m.Conn, gen)
	}
}

// closedByRelay ends the connection the relay reports closed. With a
// generation it only ends that generation: a late closed for an earlier
// connection must not end the one that reused the id.
func (s *session) closedByRelay(id, gen uint32) {
	if gen != 0 {
		s.mu.Lock()
		cs := s.conns[id]
		s.mu.Unlock()
		if cs != nil && cs.gen != gen {
			return
		}
	}
	s.drop(id, false)
}

func (s *session) open(id, gen uint32) {
	s.drop(id, false) // a reused id replaces the old state
	s.mu.Lock()
	// The old connection's teardown (handler callback, relay close) must be
	// over before a replacement with the same id exists, or it could close it.
	for ch := s.closing[id]; ch != nil; ch = s.closing[id] {
		s.mu.Unlock()
		select {
		case <-ch:
		case <-s.ctx.Done():
			return
		}
		s.mu.Lock()
	}
	if len(s.conns) >= maxOpenConns {
		s.mu.Unlock()
		s.sendClose(id, gen)
		return
	}
	cctx, cancel := context.WithCancel(s.ctx)
	cs := &connState{q: make(chan []byte, s.c.QueueLen), cancel: cancel, gen: gen}
	cs.last.Store(time.Now().UnixNano())
	if hr, ok := s.c.Handler.(HandshakeReporter); ok {
		// Set up before cs is published; checkDeadline takes s.mu first, so it sees timer.
		cs.timer = time.AfterFunc(s.c.HandshakeTimeout, func() { s.checkDeadline(cctx, id, cs, hr) })
		cs.cancel = func() { cancel(); cs.timer.Stop() }
	}
	s.conns[id] = cs
	s.mu.Unlock()
	if ao, ok := s.c.Handler.(AsyncOpener); ok {
		ao.OpenGen(id, gen, func(p []byte) error { return s.sendTo(id, cs, p) })
	}
	s.wg.Add(1)
	go s.worker(cctx, id, cs)
}

// checkDeadline is the handshake deadline and then the idle timeout of one connection (R7-M2). A connection that
// is still not established at the first firing, or that saw no payload for ConnIdleTimeout, is dropped through the
// normal path (handler Closed, relay told to close); otherwise the timer is re-armed for the time left.
func (s *session) checkDeadline(cctx context.Context, id uint32, cs *connState, hr HandshakeReporter) {
	s.mu.Lock()
	timer := cs.timer
	s.mu.Unlock()
	if cctx.Err() != nil {
		return
	}
	if !hr.Established(id, cs.gen) {
		s.c.Logger.Printf("connection %d: no completed handshake within %s; closing it", id, s.c.HandshakeTimeout)
		s.dropConn(id, cs, true)
		return
	}
	idle := time.Since(time.Unix(0, cs.last.Load()))
	if idle >= s.c.ConnIdleTimeout {
		s.c.Logger.Printf("connection %d: idle for %s; closing it", id, s.c.ConnIdleTimeout)
		s.dropConn(id, cs, true)
		return
	}
	timer.Reset(s.c.ConnIdleTimeout - idle)
}

// drop forgets whatever connection holds id; with notify it also tells the
// relay to close it. It is for the relay's own instructions (open, closed).
func (s *session) drop(id uint32, notify bool) { s.dropConn(id, nil, notify) }

// dropConn is drop for a worker or dispatcher that holds a specific
// connection: if id has since been reused by a newer connection it does
// nothing, so an old worker can never close its replacement (nor tell the
// relay to). own nil means whatever is there.
func (s *session) dropConn(id uint32, own *connState, notify bool) {
	s.mu.Lock()
	cs, ok := s.conns[id]
	if ok && own != nil && cs != own {
		s.mu.Unlock()
		own.cancel()
		return
	}
	delete(s.conns, id)
	var done chan struct{}
	if ok {
		// Teardown is announced under the same lock that decided it, so open
		// can wait for it instead of racing it.
		done = make(chan struct{})
		if s.closing == nil {
			s.closing = map[uint32]chan struct{}{}
		}
		s.closing[id] = done
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	defer func() {
		s.mu.Lock()
		if s.closing[id] == done {
			delete(s.closing, id)
		}
		s.mu.Unlock()
		close(done)
	}()
	cs.cancel()
	s.c.callClosed(s.ctx, []connRef{{id, cs.gen}})
	if notify {
		s.sendClose(id, cs.gen)
	}
}

// callClosed runs the handler's Closed for every id, concurrently, and waits for
// them at most TeardownTimeout (and not past ctx). It never waits for a stuck
// callback: that one is logged, counted and left running (it cannot be killed).
// At most maxHungCallbacks callbacks run at once; the rest are skipped.
func (c *Client) callClosed(ctx context.Context, ids []connRef) {
	cc, isCloser := c.Handler.(ConnCloser)
	gh, isGen := c.Handler.(GenerationHandler)
	if (!isCloser && !isGen) || len(ids) == 0 {
		return
	}
	var wg sync.WaitGroup
	var left atomic.Int64 // callbacks started and not yet returned
	done := make(chan struct{})
	for _, id := range ids {
		if c.running.Add(1) > maxHungCallbacks {
			c.running.Add(-1)
			c.Logger.Printf("connection %d: %d Closed callbacks already stuck; skipping this one", id.id, maxHungCallbacks)
			continue
		}
		wg.Add(1)
		left.Add(1)
		go func(id connRef) {
			defer c.running.Add(-1)
			defer wg.Done()
			defer left.Add(-1)
			if isGen {
				gh.ClosedGen(id.id, id.gen)
				return
			}
			cc.Closed(id.id)
		}(id)
	}
	go func() { wg.Wait(); close(done) }()
	t := time.NewTimer(c.TeardownTimeout)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		c.hung.Add(left.Load())
		c.Logger.Printf("a Closed callback did not return within %s; continuing without it", c.TeardownTimeout)
	case <-ctx.Done():
		c.hung.Add(left.Load())
		c.Logger.Printf("session ended while a Closed callback was running; not waiting for it")
	}
}

func (s *session) sendClose(id, gen uint32) {
	b, _ := json.Marshal(struct {
		Op   string `json:"op"`
		Conn uint32 `json:"conn"`
		Gen  uint32 `json:"gen,omitempty"`
	}{"close", id, gen})
	if err := s.write(Text, b); err != nil {
		s.cancel()
	}
}

var errConnGone = errors.New("relay: connection is gone")

// sendTo writes one payload to connection id, only while cs is still that connection: a sender kept past the
// close (or past a reuse of the id) can never write into another device's connection.
func (s *session) sendTo(id uint32, cs *connState, payload []byte) error {
	s.mu.Lock()
	cur := s.conns[id] == cs
	s.mu.Unlock()
	if !cur {
		return errConnGone
	}
	if len(payload) > MaxFrame {
		return errors.New("relay: payload too large")
	}
	cs.last.Store(time.Now().UnixNano())
	frame := make([]byte, 4, 4+len(payload))
	binary.BigEndian.PutUint32(frame, id)
	return s.write(Binary, append(frame, payload...))
}

// dispatch never blocks the read loop: a full queue drops that connection.
func (s *session) dispatch(id uint32, payload []byte) {
	s.mu.Lock()
	cs := s.conns[id]
	s.mu.Unlock()
	if cs == nil || s.c.Handler == nil {
		return
	}
	cs.last.Store(time.Now().UnixNano())
	select {
	case cs.q <- append([]byte(nil), payload...):
	default:
		s.c.Logger.Printf("connection %d is too slow; closing it", id)
		s.dropConn(id, cs, true)
	}
}

func (s *session) worker(ctx context.Context, id uint32, cs *connState) {
	defer s.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-cs.q:
			var reply []byte
			var err error
			if gh, ok := s.c.Handler.(GenerationHandler); ok {
				reply, err = gh.ServeGen(id, cs.gen, p)
			} else {
				reply, err = s.c.Handler.Serve(id, p)
			}
			if err != nil || len(reply) > MaxFrame {
				s.c.Logger.Printf("connection %d: handler failed or reply too large; closing it", id)
				s.dropConn(id, cs, true)
				return
			}
			if len(reply) == 0 {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			cs.last.Store(time.Now().UnixNano())
			frame := make([]byte, 4, 4+len(reply))
			binary.BigEndian.PutUint32(frame, id)
			if err := s.write(Binary, append(frame, reply...)); err != nil {
				s.cancel()
				return
			}
		}
	}
}

// Options are what cmd/aiagent passes in.
type Options struct {
	URL      string
	ServerID string
	Echo     bool
	StateDir string
	Allow    []string
	Logger   *log.Logger
	// HandshakeTimeout and ConnIdleTimeout are the Client fields of the same name (0: 10 s and 5 min).
	HandshakeTimeout, ConnIdleTimeout time.Duration
	// Gate is the per-host "use the relay" switch (--relay-noise only): the client dials only while it returns true.
	// nil: always on (the echo path and the tests).
	Gate func() bool
	// Stream serves the bridge's stream route GET /events (--relay-noise only, slice A6; nil: 501).
	Stream AppFunc
}

// KeyFileName is the server key's file in the state directory.
const KeyFileName = "relay-server.key"

// Start validates the options and runs the client in its own goroutine until
// ctx is done. With no URL it does nothing. It returns without waiting for the
// relay, so an unreachable relay can never delay or stop local serving.
func Start(ctx context.Context, o Options) error {
	if o.URL == "" {
		return nil
	}
	if err := ValidateURL(o.URL); err != nil {
		return err
	}
	if err := ValidateServerID(o.ServerID); err != nil {
		return err
	}
	if err := validateAllow(o.Allow); err != nil {
		return err
	}
	if o.StateDir == "" {
		return errors.New("relay: no state directory for the server key")
	}
	if o.Logger == nil {
		o.Logger = newLogger(log.Writer())
	}
	c := &Client{URL: o.URL, ServerID: o.ServerID, KeyPath: filepath.Join(o.StateDir, KeyFileName), Allow: o.Allow, Logger: o.Logger}
	if o.Echo {
		c.Handler = EchoHandler{}
	}
	go func() {
		if err := c.Run(ctx); err != nil && ctx.Err() == nil {
			o.Logger.Printf("stopped: %v", err)
		}
	}()
	return nil
}
