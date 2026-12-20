package relayclient

import (
	"context"
	"io"
	"sync"
	"sync/atomic"

	"github.com/hotkhwan/aiagent/internal/relaymux"
)

const (
	// streamQueueBytes bounds what one event stream holds in the bridge for a device that is not reading:
	// bytes read from the service and not yet accepted by the mux (plan 4.3, "a bounded queue per stream,
	// over it: CANCEL that stream"). The mux itself holds at most one stream window (64 KiB) more.
	streamQueueBytes = 64 << 10
	// streamReadBuf is one read from the service; it must be below streamQueueBytes.
	streamReadBuf = 4 << 10
)

// streamQueueHook, when set (tests only), receives the queue of every pump as it starts, so a test can wait
// for the pump instead of sleeping.
var streamQueueHook atomic.Pointer[func(*streamQueue)]

// queued is the number of bytes read from the service and not yet taken by the pump.
func (q *streamQueue) queued() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.buf)
}

// streamQueue is the bounded buffer between the service's event stream and the mux stream.
type streamQueue struct {
	limit int
	wake  chan struct{}

	mu   sync.Mutex
	buf  []byte
	held int   // bytes taken by the writer and not yet written to the mux
	err  error // set once: the service ended the stream (io.EOF) or failed
}

func (q *streamQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// push adds p; false means the bound would be passed (nothing was added).
func (q *streamQueue) push(p []byte) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.buf)+q.held+len(p) > q.limit {
		return false
	}
	q.buf = append(q.buf, p...)
	q.signal()
	return true
}

func (q *streamQueue) end(err error) {
	q.mu.Lock()
	q.err = err
	q.mu.Unlock()
	q.signal()
}

// pop waits for bytes and takes all of them; they count against the bound until release. After the last
// byte it returns the service's end (io.EOF) or error.
func (q *streamQueue) pop(ctx context.Context) ([]byte, error) {
	for {
		q.mu.Lock()
		if len(q.buf) > 0 {
			out := q.buf
			q.buf, q.held = nil, len(out)
			q.mu.Unlock()
			return out, nil
		}
		err := q.err
		q.mu.Unlock()
		if err != nil {
			return nil, err
		}
		select {
		case <-q.wake:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// consume stops counting n held bytes against the bound: the mux has accepted them.
func (q *streamQueue) consume(n int) {
	q.mu.Lock()
	q.held = max(q.held-n, 0)
	q.mu.Unlock()
}

// pumpStream carries a long-lived response body (the service's event stream) to the device over s, after
// the response HEADERS were sent. It returns when the stream is over in any way, and by then the body is
// closed (the service's subscription has ended) and its reader goroutine has stopped:
//
//   - the service ends the stream: the caller's return sends END_STREAM;
//   - the service's stream fails: ERROR E_INTERNAL;
//   - the device sends CANCEL, is revoked, or its session closes (ctx is done): nothing more is sent;
//   - the device does not read: the mux window fills, then at most limit bytes wait here, then the stream
//     is canceled (CANCEL to the device). Memory per stream is bounded by limit + one mux stream window.
func pumpStream(ctx context.Context, s *relaymux.Stream, body io.ReadCloser, limit int) {
	q := &streamQueue{limit: limit, wake: make(chan struct{}, 1)}
	if h := streamQueueHook.Load(); h != nil {
		(*h)(q)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		buf := make([]byte, min(streamReadBuf, limit))
		for {
			n, err := body.Read(buf)
			if n > 0 && !q.push(buf[:n]) {
				_ = s.Cancel() // the device is not keeping up: end this stream only
				return
			}
			if err != nil {
				q.end(err)
				return
			}
		}
	}()
	defer func() {
		_ = body.Close() // unblocks the reader
		<-stopped
	}()
	for {
		chunk, err := q.pop(ctx)
		if err != nil {
			if err != io.EOF && ctx.Err() == nil {
				_ = s.Reset(relaymux.CodeInternal)
			}
			return
		}
		// Write in slices so bytes the mux took leave the bound at once. A whole chunk counted until its
		// last byte was written, and a chunk half inside the stream window shrank the queue by that half.
		for len(chunk) > 0 {
			k := min(len(chunk), streamReadBuf)
			if _, werr := s.Write(chunk[:k]); werr != nil {
				return
			}
			q.consume(k)
			chunk = chunk[k:]
		}
	}
}
