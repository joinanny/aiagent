package relaymux

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"runtime"
	"runtime/pprof"
	"sync"
	"testing"
	"time"
)

// ---- in-memory message transport ------------------------------------------

type memTransport struct {
	in   chan []byte
	out  chan []byte
	done chan struct{}
	pdn  chan struct{} // the peer's done
	once sync.Once
	tap  func(msg []byte) []byte // sees (and may rewrite) every message sent; nil drops it
	// multi, if set, replaces the message by any number of messages (a
	// relay that duplicates, drops or reorders).
	multi func(msg []byte) [][]byte
}

func newMemPair(buf int) (*memTransport, *memTransport) {
	a2b, b2a := make(chan []byte, buf), make(chan []byte, buf)
	a := &memTransport{in: b2a, out: a2b, done: make(chan struct{})}
	b := &memTransport{in: a2b, out: b2a, done: make(chan struct{})}
	a.pdn, b.pdn = b.done, a.done
	return a, b
}

func (m *memTransport) Send(msg []byte) error {
	if m.multi != nil {
		for _, x := range m.multi(append([]byte(nil), msg...)) {
			if err := m.send(x); err != nil {
				return err
			}
		}
		return nil
	}
	return m.send(msg)
}

func (m *memTransport) send(msg []byte) error {
	cp := append([]byte(nil), msg...)
	if m.tap != nil {
		if cp = m.tap(cp); cp == nil {
			return nil
		}
	}
	select {
	case <-m.done:
		return io.ErrClosedPipe
	case <-m.pdn:
		return io.ErrClosedPipe
	default:
	}
	select {
	case m.out <- cp:
		return nil
	case <-m.done:
		return io.ErrClosedPipe
	case <-m.pdn:
		return io.ErrClosedPipe
	}
}

func (m *memTransport) recv(timeout <-chan time.Time) ([]byte, error) {
	select {
	case msg := <-m.in:
		return msg, nil
	default:
	}
	select {
	case msg := <-m.in:
		return msg, nil
	case <-m.done:
		return nil, io.EOF
	case <-m.pdn:
		select { // deliver what the peer sent before it closed
		case msg := <-m.in:
			return msg, nil
		default:
			return nil, io.EOF
		}
	case <-timeout:
		return nil, context.DeadlineExceeded
	}
}

func (m *memTransport) Recv() ([]byte, error) { return m.recv(nil) }
func (m *memTransport) Close() error          { m.once.Do(func() { close(m.done) }); return nil }

// ---- sealers ------------------------------------------------------------------

// plainSealer does no encryption; it records the AD it was given.
type plainSealer struct {
	mu     sync.Mutex
	ads    [][]byte
	closed bool
}

func (p *plainSealer) SealAD(ad, pt []byte) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("closed")
	}
	p.ads = append(p.ads, append([]byte(nil), ad...))
	return append(append([]byte(nil), pt...), make([]byte, tagLen)...), nil // a zero "tag", like the real overhead
}

func (p *plainSealer) OpenAD(ad, f []byte) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("closed")
	}
	if len(f) < tagLen {
		return nil, errors.New("short")
	}
	return append([]byte(nil), f[:len(f)-tagLen]...), nil
}

func (p *plainSealer) Close() { p.mu.Lock(); p.closed = true; p.mu.Unlock() }

// ---- goroutine leak guard ---------------------------------------------------

var guardMu sync.Mutex
var guarded = map[testing.TB]bool{}

// guard fails the test if goroutines started by it are still running after
// its cleanups (registered first, so it runs last).
func guard(t testing.TB) {
	guardMu.Lock()
	defer guardMu.Unlock()
	if guarded[t] {
		return
	}
	guarded[t] = true
	base := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(3 * time.Second)
		for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if n := runtime.NumGoroutine(); n > base {
			var buf bytes.Buffer
			_ = pprof.Lookup("goroutine").WriteTo(&buf, 1)
			t.Errorf("goroutine leak: %d now, %d before\n%s", n, base, buf.String())
		}
	})
}

func closeAndWait(t testing.TB, cs ...*Conn) {
	t.Helper()
	for _, c := range cs {
		c.Close()
	}
	for _, c := range cs {
		select {
		case <-c.Done():
		case <-time.After(3 * time.Second):
			t.Errorf("connection goroutines did not stop")
		}
	}
}

// ---- raw peer: the test speaks the wire format itself ----------------------------

type rawPeer struct {
	t  testing.TB
	tr *memTransport
	sl Sealer
}

func (r *rawPeer) send(f Frame) {
	r.t.Helper()
	plain, err := f.Append(nil)
	if err != nil {
		r.t.Fatalf("raw peer cannot encode %+v: %v", f, err)
	}
	r.sendPlain(plain)
}

func (r *rawPeer) sendPlain(plain []byte) {
	r.t.Helper()
	ct, err := r.sl.SealAD(dataAD[:], plain)
	if err != nil {
		r.t.Fatal(err)
	}
	_ = r.tr.Send(append(append([]byte{}, dataAD[:]...), ct...)) // a closed peer is the test's business
}

func (r *rawPeer) recvFrame(d time.Duration) (Frame, error) {
	r.t.Helper()
	msg, err := r.tr.recv(time.After(d))
	if err != nil {
		return Frame{}, err
	}
	if len(msg) < 2 || msg[0] != dataAD[0] || msg[1] != dataAD[1] {
		r.t.Fatalf("peer sent a wire message without the DATA header: %x", msg[:min(len(msg), 4)])
	}
	pt, err := r.sl.OpenAD(msg[:2], msg[2:])
	if err != nil {
		r.t.Fatal(err)
	}
	f, err := DecodeFrame(pt)
	if err != nil {
		r.t.Fatalf("the Conn emitted an invalid frame: %v", err)
	}
	return f, nil
}

// until reads frames until pred matches (2 s limit).
func (r *rawPeer) until(pred func(Frame) bool) Frame {
	r.t.Helper()
	end := time.Now().Add(2 * time.Second)
	for time.Now().Before(end) {
		f, err := r.recvFrame(time.Until(end))
		if err != nil {
			r.t.Fatalf("waiting for a frame: %v", err)
		}
		if pred(f) {
			return f
		}
	}
	r.t.Fatal("timed out waiting for a frame")
	return Frame{}
}

func (r *rawPeer) expectError(id uint32, code Code) {
	r.t.Helper()
	f := r.until(func(f Frame) bool { return f.Kind == KindError && f.StreamID == id })
	if got := Code(binary.BigEndian.Uint32(f.Body)); got != code {
		r.t.Fatalf("ERROR on stream %d has code %d, want %d", id, got, code)
	}
}

// expectFatal wants a connection-level ERROR with code, then the close.
func (r *rawPeer) expectFatal(code Code) {
	r.t.Helper()
	r.expectError(0, code)
	if _, err := r.recvFrame(2 * time.Second); err == nil || errors.Is(err, context.DeadlineExceeded) {
		r.t.Fatalf("expected the transport to close after the fatal ERROR, got %v", err)
	}
}

// sumData reads until the wire is quiet for quiet, returns DATA bytes per stream.
func (r *rawPeer) sumData(quiet time.Duration) map[uint32]int {
	r.t.Helper()
	out := map[uint32]int{}
	for {
		f, err := r.recvFrame(quiet)
		if err != nil {
			return out
		}
		if f.Kind == KindData {
			out[f.StreamID] += len(f.Body)
		}
	}
}

// ---- builders ------------------------------------------------------------------------

func hdrF(id uint32, end bool, body string) Frame {
	f := Frame{Kind: KindHeaders, StreamID: id, Body: []byte(body)}
	if end {
		f.Flags = FlagEndStream
	}
	return f
}

func dataF(id uint32, end bool, body []byte) Frame {
	f := Frame{Kind: KindData, StreamID: id, Body: body}
	if end {
		f.Flags = FlagEndStream
	}
	return f
}

func wuF(id uint32, n uint32) Frame {
	return Frame{Kind: KindWindowUpdate, StreamID: id, Body: binary.BigEndian.AppendUint32(nil, n)}
}

func cancelF(id uint32) Frame { return Frame{Kind: KindCancel, StreamID: id} }

func errF(id uint32, c Code) Frame {
	return Frame{Kind: KindError, StreamID: id, Body: binary.BigEndian.AppendUint32(nil, uint32(c))}
}

// ---- constructors ---------------------------------------------------------------------

// startServer: a server Conn plus a raw client peer.
func startServer(t testing.TB, o Options) (*Conn, *rawPeer) {
	t.Helper()
	guard(t)
	a, b := newMemPair(256)
	c, err := NewConn(RoleServer, a, &plainSealer{}, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndWait(t, c) })
	return c, &rawPeer{t: t, tr: b, sl: &plainSealer{}}
}

// startClient: a client Conn plus a raw server peer.
func startClient(t testing.TB, o Options) (*Conn, *rawPeer) {
	t.Helper()
	guard(t)
	a, b := newMemPair(256)
	c, err := NewConn(RoleClient, a, &plainSealer{}, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndWait(t, c) })
	return c, &rawPeer{t: t, tr: b, sl: &plainSealer{}}
}

// startPair: a client Conn and a server Conn talking to each other.
func startPair(t testing.TB, lim Limits, h Handler) (client, server *Conn) {
	t.Helper()
	guard(t)
	a, b := newMemPair(256)
	var err error
	client, err = NewConn(RoleClient, a, &plainSealer{}, Options{Limits: lim})
	if err != nil {
		t.Fatal(err)
	}
	server, err = NewConn(RoleServer, b, &plainSealer{}, Options{Limits: lim, Handler: h})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndWait(t, client, server) })
	return client, server
}

// echo answers 200, then returns the request body.
func echo(ctx context.Context, s *Stream) {
	body, _ := io.ReadAll(s)
	if s.WriteHeaders([]byte(`{"status":200}`), false) != nil {
		return
	}
	_, _ = s.Write(body)
}

func waitFor(t testing.TB, what string, cond func() bool) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
