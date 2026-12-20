package relayclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"sync"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaymux"
)

// Presence check ("still here?", docs/V6_RELAY_QUOTA.md), so a phone that was put down does not burn the quota.
//
// It rides the existing Noise mux and changes no mux frame: the device keeps one GET /relay/presence stream
// open (a server-sent-events stream, like /events) and the host writes one event on it per ask. The device's
// application answers by GET /relay/presence/ack, which the bridge answers itself with 204 and never hands to
// the app. Both routes exist only on a connection that has a presenceConn, they carry no body, change nothing
// on the host but the timer of that one connection, and are not in the bridge's allowlist table (routes), so
// they are not an HTTP mutation and not a route into the app.
//
// Schedule, by the Worker's word (Client.PresenceMode, never the host's own idea of a tier): "starter" asks
// every 10 minutes, "long" at a random 90 to 120 minutes per connection, "off" never. No answer within 60 s: the
// device is told (event presence-timeout, reason presence_timeout) and then only that relay connection is closed.
// The device may connect again at once. A device that never opened the stream is never asked (and so is never
// closed by this): see docs for the app side.

const (
	presenceStarter  = 10 * time.Minute
	presenceLongMin  = 90 * time.Minute
	presenceLongSpan = 30 * time.Minute
	presenceAckWait  = 60 * time.Second
	// presenceRecheck is how often a connection whose schedule is "off" looks again.
	presenceRecheck = time.Minute
	// presenceFlushGrace lets the timeout notice leave on the wire before the relay connection is closed.
	presenceFlushGrace = 2 * time.Second
)

// PresenceClock is the scheduler's time source; tests use a fake.
type PresenceClock interface {
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Presence is the shared configuration of the presence check of one NoiseHandler.
type Presence struct {
	// Mode returns "off", "starter" or "long" (Client.PresenceMode).
	Mode  func() string
	Clock PresenceClock
	// Rand is [0,1), the jitter of the long schedule.
	Rand func() float64
}

func (p *Presence) clock() PresenceClock {
	if p.Clock != nil {
		return p.Clock
	}
	return realClock{}
}

func (p *Presence) rand() float64 {
	if p.Rand != nil {
		return p.Rand()
	}
	return mrand.Float64()
}

func (p *Presence) mode() string {
	if p.Mode == nil {
		return "off"
	}
	return p.Mode()
}

// newConn makes the per-connection state; run drives it.
func (p *Presence) newConn() *presenceConn {
	return &presenceConn{p: p, acked: make(chan struct{}, 1)}
}

type presenceConn struct {
	p     *Presence
	acked chan struct{}

	mu      sync.Mutex
	body    *presenceBody // the device's open stream, nil if none
	waiting bool          // an ask is outstanding
	nonce   uint64
}

// run asks on the schedule until done is closed. expire is called once, after the device was told, to close
// that one relay connection.
func (pc *presenceConn) run(done <-chan struct{}, expire func()) {
	clk := pc.p.clock()
	for {
		mode := pc.p.mode()
		var d time.Duration
		switch mode {
		case "starter":
			d = presenceStarter
		case "long":
			d = presenceLongMin + time.Duration(pc.p.rand()*float64(presenceLongSpan))
		default:
			d = presenceRecheck
		}
		select {
		case <-clk.After(d):
		case <-done:
			return
		}
		if mode == "off" || pc.p.mode() == "off" {
			continue // a recheck tick only re-reads the mode; a switch to off cancels this ask
		}
		if !pc.ask() {
			continue // no stream open: nobody to ask, and nothing burning that this could stop
		}
		select {
		case <-pc.acked:
		case <-clk.After(presenceAckWait):
			pc.timeout()
			select {
			case <-clk.After(presenceFlushGrace):
			case <-done:
				return
			}
			expire()
			return
		case <-done:
			return
		}
	}
}

// ask writes one event on the device's stream; false if there is none (or it is gone).
func (pc *presenceConn) ask() bool {
	pc.mu.Lock()
	b := pc.body
	if b == nil {
		pc.mu.Unlock()
		return false
	}
	select { // an answer that arrived before this ask is not an answer to it
	case <-pc.acked:
	default:
	}
	pc.nonce++
	n := pc.nonce
	pc.mu.Unlock()
	if !b.send(fmt.Sprintf("event: presence\ndata: {\"nonce\":%d}\n\n", n)) {
		return false
	}
	pc.mu.Lock()
	pc.waiting = true
	pc.mu.Unlock()
	return true
}

// timeout tells the device why it is about to be disconnected, and ends its stream.
func (pc *presenceConn) timeout() {
	pc.mu.Lock()
	b := pc.body
	pc.waiting = false
	pc.mu.Unlock()
	if b != nil {
		b.send("event: presence-timeout\ndata: {\"reason\":\"presence_timeout\"}\n\n")
		b.finish()
	}
}

// answered is the device's ack: it counts only while an ask is outstanding.
func (pc *presenceConn) answered() {
	pc.mu.Lock()
	w := pc.waiting
	pc.waiting = false
	pc.mu.Unlock()
	if w {
		select {
		case pc.acked <- struct{}{}:
		default:
		}
	}
}

// serve answers the two presence routes of this connection. It reports whether hdr (the request's JSON) was one
// of them; anything else is the bridge's business.
func (pc *presenceConn) serve(ctx context.Context, s *relaymux.Stream, hdr []byte) bool {
	var w struct {
		Method string `json:"method"`
		Path   string `json:"path"`
	}
	if json.Unmarshal(hdr, &w) != nil || w.Method != "GET" {
		return false
	}
	switch w.Path {
	case "/relay/presence/ack":
		pc.answered()
		_ = s.WriteHeaders([]byte(`{"status":204}`), false) // the handler's return ends the stream
		return true
	case "/relay/presence":
		body := newPresenceBody()
		pc.mu.Lock()
		if old := pc.body; old != nil {
			old.finish() // one stream per connection: a new one replaces the old
		}
		pc.body = body
		pc.mu.Unlock()
		defer func() {
			pc.mu.Lock()
			if pc.body == body {
				pc.body = nil
			}
			pc.mu.Unlock()
		}()
		if s.WriteHeaders([]byte(`{"status":200,"headers":{"content-type":"text/event-stream","cache-control":"no-store"}}`), false) != nil {
			return true
		}
		pumpStream(ctx, s, body, streamQueueBytes)
		return true
	}
	return false
}

// presenceBody is the readable side of a presence stream: the scheduler sends events, pumpStream reads them.
type presenceBody struct {
	ch   chan []byte
	done chan struct{}
	once sync.Once
	rest []byte
}

func newPresenceBody() *presenceBody {
	return &presenceBody{ch: make(chan []byte, 8), done: make(chan struct{})}
}

// send queues one event; false if the stream is over or its queue is full.
func (b *presenceBody) send(ev string) bool {
	select {
	case <-b.done:
		return false
	default:
	}
	select {
	case b.ch <- []byte(ev):
		return true
	default:
		return false
	}
}

// finish ends the stream after the events already queued.
func (b *presenceBody) finish() { b.once.Do(func() { close(b.done) }) }

func (b *presenceBody) Read(p []byte) (int, error) {
	for len(b.rest) == 0 {
		select {
		case b.rest = <-b.ch:
		default:
			select {
			case b.rest = <-b.ch:
			case <-b.done:
				select {
				case b.rest = <-b.ch:
				default:
					return 0, io.EOF
				}
			}
		}
	}
	n := copy(p, b.rest)
	b.rest = b.rest[n:]
	return n, nil
}

// Close ends the stream (pumpStream closes its body when it is done).
func (b *presenceBody) Close() error { b.finish(); return nil }
