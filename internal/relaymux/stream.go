package relaymux

import (
	"context"
	"io"
	"sync"
	"time"
)

// Stream is one request/response exchange. On a client the request is sent
// by Open, Write and CloseWrite, and the response is read with Header and
// Read. On a server the handler reads the request with Header and Read and
// answers with WriteHeaders, Write and CloseWrite. One goroutine may read
// and one may write at a time.
//
// A server stream completes when its handler returns: if no response HEADERS
// was sent the peer gets E_INTERNAL; otherwise END_STREAM is sent, and an
// unfinished request body is canceled.
type Stream struct {
	c      *Conn
	id     uint32
	ctx    context.Context
	cancel context.CancelFunc
	wmu    sync.Mutex // one writer at a time keeps DATA in order

	// guarded by c.mu
	hdr         []byte
	gotHdr      bool
	chunks      [][]byte
	off         int // consumed bytes of chunks[0]
	recvEnded   bool
	recvAvail   int64 // what we still let the peer send on this stream
	recvPending int64 // consumed, not yet credited
	reqBytes    int64
	sendWin     int64
	sentHdr     bool
	sendEnded   bool
	err         error // set once: the stream is over (reset, canceled, conn closed)
	finished    bool  // both directions ended
	upCanceled  bool  // the peer canceled our upload after its response was complete
	idle, resp  *time.Timer
	stopAfter   func() bool
}

func (c *Conn) newStreamLocked(id uint32) *Stream {
	s := &Stream{c: c, id: id, recvAvail: int64(c.lim.StreamWindow), sendWin: int64(c.lim.StreamWindow)}
	s.ctx, s.cancel = context.WithCancel(c.ctx)
	s.idle = time.AfterFunc(c.lim.IdleTimeout, func() { c.timeout(s) })
	c.streams[id] = s
	return s
}

func (s *Stream) alive() bool { return s.err == nil && !s.finished }

// touchLocked restarts the idle timer of a live stream; a finished or ended
// stream must not arm it again (it would pin the Stream and Conn for minutes).
func (s *Stream) touchLocked(c *Conn) {
	if s.idle != nil && s.alive() {
		s.idle.Reset(c.lim.IdleTimeout)
	}
}

func (s *Stream) stopTimersLocked() {
	if s.idle != nil {
		s.idle.Stop()
	}
	if s.resp != nil {
		s.resp.Stop()
	}
	if s.stopAfter != nil {
		s.stopAfter()
	}
}

// endLocked makes the stream terminal with err. tomb: remember the id so a
// late DATA from the peer is dropped instead of closing the session.
func (c *Conn) endLocked(s *Stream, err error, tomb bool) {
	if s.err != nil || s.finished {
		return
	}
	s.err = err
	s.chunks, s.off = nil, 0
	delete(c.streams, s.id)
	s.stopTimersLocked()
	s.cancel()
	if tomb {
		c.addTombLocked(s.id)
	}
	c.broadcastLocked()
}

// finishLocked retires a stream that both sides have ended. The id stays used
// (c.maxID) and is not tolerated again: a closed id never revives.
func (c *Conn) finishLocked(s *Stream) {
	if s.err != nil || s.finished || !s.sendEnded || !s.recvEnded {
		return
	}
	s.finished = true
	delete(c.streams, s.id)
	s.stopTimersLocked()
	s.cancel()
	c.broadcastLocked()
}

// resetLocked aborts one stream: ERROR to the peer, terminal locally.
func (c *Conn) resetLocked(s *Stream, code Code, cause error) {
	if !s.alive() {
		return
	}
	c.enqueueLocked(errFrame(s.id, code))
	c.endLocked(s, &LocalError{Code: code, Err: cause}, true)
}

// endAllLocked fails every stream when the session ends.
func (c *Conn) endAllLocked() {
	err := c.closedErrLocked()
	for _, s := range c.streams {
		if s.err == nil {
			s.err = err
		}
		s.chunks, s.off = nil, 0
		s.stopTimersLocked()
		s.cancel()
	}
	c.streams = map[uint32]*Stream{}
	c.tomb, c.tombQ = map[uint32]struct{}{}, nil
}

// ID is the stream id (odd, chosen by the client).
func (s *Stream) ID() uint32 { return s.id }

// Context is canceled when the stream ends in any way: the handler's cue to stop.
func (s *Stream) Context() context.Context { return s.ctx }

// Header returns the peer's HEADERS body (the request on a server, the
// response on a client), waiting for it if needed.
func (s *Stream) Header(ctx context.Context) ([]byte, error) {
	c := s.c
	c.mu.Lock()
	for {
		if s.gotHdr {
			h := s.hdr
			c.mu.Unlock()
			return h, nil
		}
		if s.err != nil {
			err := s.err
			c.mu.Unlock()
			return nil, err
		}
		ch := c.bcast
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		c.mu.Lock()
	}
}

// Read reads the peer's body. It returns io.EOF after END_STREAM, and an
// error as soon as the stream is reset or canceled (buffered data is dropped).
func (s *Stream) Read(p []byte) (int, error) {
	c := s.c
	c.mu.Lock()
	for {
		if s.err != nil {
			err := s.err
			c.mu.Unlock()
			return 0, err
		}
		if len(s.chunks) > 0 {
			if len(p) == 0 {
				c.mu.Unlock()
				return 0, nil
			}
			n := copy(p, s.chunks[0][s.off:])
			if s.off += n; s.off == len(s.chunks[0]) {
				s.chunks[0] = nil
				s.chunks, s.off = s.chunks[1:], 0
			}
			s.recvPending += int64(n)
			if !s.recvEnded && s.recvPending >= half(c.lim.StreamWindow) {
				c.enqueueLocked(wuFrame(s.id, s.recvPending))
				s.recvAvail += s.recvPending
				s.recvPending = 0
			}
			s.touchLocked(c)
			c.mu.Unlock()
			return n, nil
		}
		if s.recvEnded {
			c.mu.Unlock()
			return 0, io.EOF
		}
		ch := c.bcast
		c.mu.Unlock()
		<-ch
		c.mu.Lock()
	}
}

// WriteHeaders sends the response HEADERS once, on a server stream.
func (s *Stream) WriteHeaders(h []byte, end bool) error {
	c := s.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if s.sentHdr {
		return ErrHeadersSent
	}
	if len(h) == 0 {
		return ErrBadLength
	}
	if len(h) > c.headerCapLocked() {
		return ErrHeaderTooLarge
	}
	f := Frame{Kind: KindHeaders, StreamID: s.id, Body: append([]byte(nil), h...)}
	if end {
		f.Flags = FlagEndStream
	}
	if !c.enqueueLocked(f) {
		return c.closedErrLocked()
	}
	s.sentHdr, s.sendEnded = true, end
	if s.resp != nil {
		s.resp.Stop()
	}
	s.touchLocked(c)
	c.finishLocked(s)
	return nil
}

// Write sends body bytes, waiting while the stream or connection window is
// empty. Returns the number of bytes sent.
func (s *Stream) Write(p []byte) (int, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	c := s.c
	n := 0
	for {
		c.mu.Lock()
		var k int
		for {
			if s.err != nil {
				err := s.err
				c.mu.Unlock()
				return n, err
			}
			if !s.sentHdr {
				c.mu.Unlock()
				return n, ErrHeadersNotSent
			}
			if s.upCanceled {
				c.mu.Unlock()
				return n, ErrCanceledByPeer
			}
			if s.sendEnded {
				c.mu.Unlock()
				return n, ErrWriteAfterEnd
			}
			if len(p) == 0 {
				c.mu.Unlock()
				return n, nil
			}
			k = min(len(p), c.lim.MaxFrameBody)
			k = int(min(int64(k), s.sendWin, c.sendWin))
			if k > 0 && c.roomLocked() {
				break
			}
			ch := c.bcast
			c.mu.Unlock()
			<-ch
			c.mu.Lock()
		}
		s.sendWin -= int64(k)
		c.sendWin -= int64(k)
		c.enqueueLocked(Frame{Kind: KindData, StreamID: s.id, Body: append([]byte(nil), p[:k]...)})
		s.touchLocked(c)
		c.mu.Unlock()
		n += k
		p = p[k:]
	}
}

// CloseWrite sends END_STREAM: nothing more will be written.
func (s *Stream) CloseWrite() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	c := s.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if !s.sentHdr {
		return ErrHeadersNotSent
	}
	if s.sendEnded {
		return nil
	}
	if !c.enqueueLocked(Frame{Kind: KindData, StreamID: s.id, Flags: FlagEndStream}) {
		return c.closedErrLocked()
	}
	s.sendEnded = true
	s.touchLocked(c)
	c.finishLocked(s)
	return nil
}

// Cancel sends CANCEL and ends the stream locally. A no-op if it is over.
func (s *Stream) Cancel() error {
	c := s.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if !s.alive() {
		return nil
	}
	c.enqueueLocked(Frame{Kind: KindCancel, StreamID: s.id})
	c.endLocked(s, ErrCanceled, true)
	return nil
}

// Reset sends ERROR(code) for this stream and ends it (E_ROUTE and the like).
func (s *Stream) Reset(code Code) error {
	if code < CodeProto || code > CodeInternal {
		return ErrBadValue
	}
	c := s.c
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resetLocked(s, code, errStreamReset)
	return nil
}
