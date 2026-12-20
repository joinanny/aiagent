package relayclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// recorder keeps every WebSocket message that crosses a connection it wraps,
// in both directions: exactly what the relay Worker is handed or hands out
// (decoded from the WebSocket frame, so masking cannot hide a plaintext).
type recorder struct {
	mu     sync.Mutex
	all    bytes.Buffer
	binIn  int      // binary messages read
	binOut int      // binary messages written
	texts  [][]byte // every text (control) message, both directions
	dials  int      // how many connections were opened through recordingDial
}

// noteMeta records what is not a message body: dial URL, headers, close and
// read errors (they carry close reasons). Everything the relay could see.
func (r *recorder) noteMeta(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all.WriteString(s)
	r.all.WriteByte(0)
}

func (r *recorder) dialCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dials
}

func (r *recorder) note(in bool, t MsgType, b []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all.Write(b)
	r.all.WriteByte(0)
	if t == Text {
		r.texts = append(r.texts, append([]byte(nil), b...))
	}
	if t == Binary {
		if in {
			r.binIn++
		} else {
			r.binOut++
		}
	}
}

func (r *recorder) contains(s string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return bytes.Contains(r.all.Bytes(), []byte(s))
}

func (r *recorder) size() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.all.Len()
}

func (r *recorder) counts() (in, out int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.binIn, r.binOut
}

type recConn struct {
	Conn
	rec *recorder
}

func (c recConn) Read(ctx context.Context) (MsgType, []byte, error) {
	t, b, err := c.Conn.Read(ctx)
	if err == nil {
		c.rec.note(true, t, b)
	} else if ctx.Err() == nil {
		c.rec.noteMeta("read error: " + err.Error()) // carries the close status and reason
	}
	return t, b, err
}

func (c recConn) Write(ctx context.Context, t MsgType, b []byte) error {
	c.rec.note(false, t, b)
	return c.Conn.Write(ctx, t, b)
}

// recordingDial is a DialFunc for Client that records everything it carries.
func recordingDial(rec *recorder) DialFunc {
	return func(ctx context.Context, url string, h http.Header) (Conn, error) {
		rec.noteMeta("dial " + url)
		for k, v := range h {
			rec.noteMeta("header " + k + ": " + strings.Join(v, ","))
		}
		rec.mu.Lock()
		rec.dials++
		rec.mu.Unlock()
		c, err := dialWebSocket(ctx, url, h)
		if err != nil {
			rec.noteMeta("dial error: " + err.Error())
			return nil, err
		}
		return recConn{c, rec}, nil
	}
}

// testDevice is a Go device: it dials the device endpoint of the relay, runs
// Noise IK and sends framed requests. Test helper only.
type testDevice struct {
	conn Conn
	dev  *relaycrypto.Device
	sess *relaycrypto.Session
	m1   []byte
}

const deviceTimeout = 10 * time.Second

// dialDevice opens the device WebSocket (no handshake yet).
func dialDevice(base, sid string, dev *relaycrypto.Device, rec *recorder) (*testDevice, error) {
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	if rec != nil {
		rec.noteMeta("dial " + base + "/v0/device/" + sid)
	}
	c, err := DialDevice(ctx, base, sid, dev.Hash())
	if err != nil {
		if rec != nil {
			rec.noteMeta("dial error: " + err.Error())
		}
		return nil, err
	}
	if rec != nil {
		c = recConn{c, rec}
	}
	return &testDevice{conn: c, dev: dev}, nil
}

// readBinary returns the next binary message, skipping relay control text.
func (d *testDevice) readBinary() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	for {
		t, b, err := d.conn.Read(ctx)
		if err != nil {
			return nil, err
		}
		if t == Binary {
			return b, nil
		}
	}
}

func (d *testDevice) writeBinary(b []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	return d.conn.Write(ctx, Binary, b)
}

// handshake sends IK message 1 and finishes on message 2.
func (d *testDevice) handshake() error {
	rc, m1, err := d.dev.StartReconnect()
	if err != nil {
		return err
	}
	d.m1 = m1
	if err := d.writeBinary(m1); err != nil {
		return err
	}
	m2, err := d.readBinary()
	if err != nil {
		return fmt.Errorf("no handshake reply: %w", err)
	}
	d.sess, err = rc.Finish(m2)
	return err
}

type reply struct {
	Status int
	Body   string
}

// send seals one request and returns the decrypted response.
func (d *testDevice) send(req FrameRequest) (reply, error) {
	b, _ := json.Marshal(req)
	frame, err := d.sess.Seal(b)
	if err != nil {
		return reply{}, err
	}
	return d.sendRaw(frame)
}

// sendRaw sends an already-built frame and decrypts the answer.
func (d *testDevice) sendRaw(frame []byte) (reply, error) {
	if err := d.writeBinary(frame); err != nil {
		return reply{}, err
	}
	enc, err := d.readBinary()
	if err != nil {
		return reply{}, err
	}
	pt, err := d.sess.Open(enc)
	if err != nil {
		return reply{}, err
	}
	var r FrameResponse
	if err := json.Unmarshal(pt, &r); err != nil {
		return reply{}, err
	}
	return reply{r.Status, string(r.Body)}, nil
}

func (d *testDevice) close() { _ = d.conn.Close() }

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// expectClosed requires the relay to close this connection within wait, with
// no binary response before that.
func (d *testDevice) expectClosed(wait time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	for {
		t, _, err := d.conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return errors.New("connection still open after the wait")
			}
			return nil
		}
		if t == Binary {
			return errors.New("received a binary response, expected none")
		}
	}
}

// onlyKnownControl fails if the relay carried a text message that is not one
// of the control messages we know ("ping"/"pong", or JSON with a known op).
func (r *recorder) onlyKnownControl() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.texts {
		if string(m) == "ping" || string(m) == "pong" {
			continue
		}
		var c struct {
			Op string `json:"op"`
		}
		if json.Unmarshal(m, &c) != nil {
			return fmt.Errorf("unexpected non-JSON text message (%d bytes)", len(m))
		}
		switch c.Op {
		case "allow", "open", "close", "closed", "noserver":
		default:
			return fmt.Errorf("unexpected control op %q", c.Op)
		}
	}
	return nil
}
