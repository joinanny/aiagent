package relaytls

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// ChunkSize is the most a Pipe writes in one relay payload. The relay's frame cap is 64 KiB (MaxFrame in
// relayclient); 16 KiB keeps one TLS record per payload at most and leaves head room.
const ChunkSize = 16 * 1024

// MaxMsg bounds one framed application message (the mux's wire message plus its length prefix).
const MaxMsg = 70 * 1024

var (
	errPipeClosed = errors.New("relaytls: connection closed")
	errPipeFull   = errors.New("relaytls: inbox full")
	errTimeout    = timeoutError{}
)

type timeoutError struct{}

func (timeoutError) Error() string   { return "relaytls: i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// Pipe is the TLS byte stream of one relayed connection, as a net.Conn. The relay hands whole WebSocket
// payloads whose boundaries mean nothing (the Worker may split or join nothing, but TLS records never line up
// with them anyway): Push feeds what arrived, Read hands it to crypto/tls as a stream, and Write cuts what TLS
// produced into ChunkSize payloads for send. It never inspects the bytes.
type Pipe struct {
	in   chan []byte
	send func([]byte) error
	done chan struct{}
	once sync.Once

	mu       sync.Mutex
	buf      []byte
	deadline time.Time
	dlWake   chan struct{} // closed and replaced when the read deadline changes
}

// NewPipe makes a Pipe. inbox is the number of payloads that may wait unread.
func NewPipe(send func([]byte) error, inbox int) *Pipe {
	return &Pipe{in: make(chan []byte, inbox), send: send, done: make(chan struct{}), dlWake: make(chan struct{})}
}

// Push queues one relay payload. It never blocks: false means the pipe is closed or the inbox is full (the
// peer is flooding or too slow), and the caller closes the connection.
func (p *Pipe) Push(b []byte) bool {
	select {
	case <-p.done:
		return false
	default:
	}
	select {
	case p.in <- append([]byte(nil), b...):
		return true
	default:
		return false
	}
}

// Read implements net.Conn.
func (p *Pipe) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for {
		p.mu.Lock()
		if len(p.buf) > 0 {
			n := copy(b, p.buf)
			p.buf = p.buf[n:]
			p.mu.Unlock()
			return n, nil
		}
		dl, wake := p.deadline, p.dlWake
		p.mu.Unlock()
		var timer <-chan time.Time
		if !dl.IsZero() {
			d := time.Until(dl)
			if d <= 0 {
				return 0, errTimeout
			}
			t := time.NewTimer(d)
			defer t.Stop()
			timer = t.C
		}
		select {
		case m := <-p.in:
			p.mu.Lock()
			p.buf = m
			p.mu.Unlock()
		case <-p.done:
			select { // bytes that arrived before the close are still delivered
			case m := <-p.in:
				p.mu.Lock()
				p.buf = m
				p.mu.Unlock()
			default:
				return 0, io.EOF
			}
		case <-timer:
			return 0, errTimeout
		case <-wake:
		}
	}
}

// Write implements net.Conn.
func (p *Pipe) Write(b []byte) (int, error) {
	n := 0
	for len(b) > 0 {
		select {
		case <-p.done:
			return n, errPipeClosed
		default:
		}
		c := b
		if len(c) > ChunkSize {
			c = c[:ChunkSize]
		}
		if err := p.send(append([]byte(nil), c...)); err != nil {
			return n, err
		}
		n += len(c)
		b = b[len(c):]
	}
	return n, nil
}

// Close implements net.Conn. It makes a blocked Read or Write return.
func (p *Pipe) Close() error { p.once.Do(func() { close(p.done) }); return nil }

// Done is closed once the pipe is closed.
func (p *Pipe) Done() <-chan struct{} { return p.done }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "relay" }
func (pipeAddr) String() string  { return "relay" }

func (p *Pipe) LocalAddr() net.Addr  { return pipeAddr{} }
func (p *Pipe) RemoteAddr() net.Addr { return pipeAddr{} }

// SetDeadline implements net.Conn; only the read side waits, writes go straight to the relay client's queue.
func (p *Pipe) SetDeadline(t time.Time) error { return p.SetReadDeadline(t) }

func (p *Pipe) SetReadDeadline(t time.Time) error {
	p.mu.Lock()
	p.deadline = t
	close(p.dlWake)
	p.dlWake = make(chan struct{})
	p.mu.Unlock()
	return nil
}

func (p *Pipe) SetWriteDeadline(time.Time) error { return nil }

// Transport carries whole messages over a stream (relaymux.Transport): a 4-byte big-endian length, then the
// message. Inside TLS the stream is already encrypted and authenticated; this only restores message edges.
type Transport struct {
	c  net.Conn
	wm sync.Mutex
}

// NewTransport frames messages over c.
func NewTransport(c net.Conn) *Transport { return &Transport{c: c} }

func (t *Transport) Send(m []byte) error {
	if len(m) > MaxMsg {
		return errors.New("relaytls: message too large")
	}
	t.wm.Lock()
	defer t.wm.Unlock()
	buf := make([]byte, 4+len(m))
	binary.BigEndian.PutUint32(buf, uint32(len(m)))
	copy(buf[4:], m)
	_, err := t.c.Write(buf)
	return err
}

func (t *Transport) Recv() ([]byte, error) {
	var h [4]byte
	if _, err := io.ReadFull(t.c, h[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(h[:])
	if n > MaxMsg {
		return nil, errors.New("relaytls: message too large")
	}
	m := make([]byte, n)
	if _, err := io.ReadFull(t.c, m); err != nil {
		return nil, err
	}
	return m, nil
}

func (t *Transport) Close() error { return t.c.Close() }

// NullSealer satisfies relaymux.Sealer for a transport that TLS already protects: it adds the mux's fixed
// 16-byte tag space as zeros and removes it again. It gives no protection of its own and must never be used
// on an unencrypted stream.
type NullSealer struct{}

const sealerTag = 16

func (NullSealer) SealAD(_, pt []byte) ([]byte, error) {
	return append(append([]byte(nil), pt...), make([]byte, sealerTag)...), nil
}

func (NullSealer) OpenAD(_, f []byte) ([]byte, error) {
	if len(f) < sealerTag {
		return nil, errors.New("relaytls: short frame")
	}
	return append([]byte(nil), f[:len(f)-sealerTag]...), nil
}

func (NullSealer) Close() {}
