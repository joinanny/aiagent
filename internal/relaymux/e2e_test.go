package relaymux

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// noisePair makes a device and a server Noise session with the real
// relaycrypto package (IK reconnect, random keys).
func noisePair(t testing.TB) (dev, srv *relaycrypto.Session) {
	t.Helper()
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	server := relaycrypto.NewServer(id, relaycrypto.Options{})
	if _, err := server.AllowDevice(key.Public); err != nil {
		t.Fatal(err)
	}
	d, err := relaycrypto.NewDevice(key, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	dr, m1, err := d.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	m2, srv, err := server.AcceptReconnect(m1)
	if err != nil {
		t.Fatal(err)
	}
	dev, err = dr.Finish(m2)
	if err != nil {
		t.Fatal(err)
	}
	return dev, srv
}

// noiseConns: client Conn (device side) and server Conn over real sessions.
// tapC2S and tapS2C see every wire message.
func noiseConns(t testing.TB, lim Limits, h Handler, tapC2S, tapS2C func([]byte) []byte) (client, server *Conn) {
	t.Helper()
	guard(t)
	dev, srv := noisePair(t)
	a, b := newMemPair(256)
	a.tap, b.tap = tapC2S, tapS2C
	var err error
	if client, err = NewConn(RoleClient, a, dev, Options{Limits: lim}); err != nil {
		t.Fatal(err)
	}
	if server, err = NewConn(RoleServer, b, srv, Options{Limits: lim, Handler: h}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndWait(t, client, server) })
	return client, server
}

func TestEndToEndOverRealNoiseSession(t *testing.T) {
	const token = "TEST-ONLY-TOKEN-xyz"
	var mu sync.Mutex
	var wires [][]byte
	record := func(m []byte) []byte {
		mu.Lock()
		wires = append(wires, append([]byte(nil), m...))
		mu.Unlock()
		return m
	}
	big := bytes.Repeat([]byte("snapshot-line\n"), 20_000) // 280 KB: several windows
	client, _ := noiseConns(t, Limits{}, func(ctx context.Context, s *Stream) {
		h, _ := s.Header(ctx)
		if !strings.Contains(string(h), token) {
			_ = s.WriteHeaders([]byte(`{"status":401}`), true)
			return
		}
		_ = s.WriteHeaders([]byte(`{"status":200}`), false)
		_, _ = s.Write(big)
	}, record, record)

	st, err := client.Open(ctx2s(t), []byte(`{"method":"GET","path":"/snapshot","headers":{"X-Aiagent-Token":"`+token+`"}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	h, err := st.Header(ctx2s(t))
	if err != nil || string(h) != `{"status":200}` {
		t.Fatalf("%q %v", h, err)
	}
	got, err := io.ReadAll(st)
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("body %d bytes, %v", len(got), err)
	}
	st2, _ := client.Open(ctx2s(t), []byte(`{"method":"GET","path":"/snapshot","headers":{"X-Aiagent-Token":"wrong"}}`), true)
	if h, err := st2.Header(ctx2s(t)); err != nil || string(h) != `{"status":401}` {
		t.Fatalf("%q %v", h, err)
	}

	mu.Lock()
	defer mu.Unlock()
	for i, w := range wires {
		if len(w) < 2 || w[0] != 0x01 || w[1] != 0x10 {
			t.Fatalf("wire %d does not start with ver||type 0110: %x", i, w[:2])
		}
		if len(w) > 65535+2 {
			t.Fatalf("wire %d is %d bytes, over the 64 KiB frame cap", i, len(w))
		}
		for _, secret := range []string{token, "snapshot-line", "/snapshot", "X-Aiagent-Token"} {
			if bytes.Contains(w, []byte(secret)) {
				t.Fatalf("wire %d contains plaintext %q", i, secret)
			}
		}
	}
	if len(wires) < 8 {
		t.Fatalf("only %d wire messages: the capture is suspiciously small", len(wires))
	}
}

func TestSSEOverRealNoiseSessionThenCancel(t *testing.T) {
	stopped := make(chan struct{})
	client, _ := noiseConns(t, Limits{}, func(ctx context.Context, s *Stream) {
		_ = s.WriteHeaders([]byte(`{"status":200,"headers":{"content-type":"text/event-stream"}}`), false)
		for i := 0; ctx.Err() == nil; i++ {
			if _, err := s.Write([]byte("data: tick\n\n")); err != nil {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		close(stopped)
	}, nil, nil)
	st, _ := client.Open(ctx2s(t), []byte(`{"method":"GET","path":"/events"}`), true)
	if _, err := st.Header(ctx2s(t)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 12*5)
	if _, err := io.ReadFull(st, buf); err != nil || !strings.HasPrefix(string(buf), "data: tick") {
		t.Fatalf("%q %v", buf, err)
	}
	st.Cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE writer did not stop after CANCEL")
	}
	if client.Err() != nil {
		t.Fatal(client.Err())
	}
}

func TestTamperedWireClosesTheSession(t *testing.T) {
	var n int
	var mu sync.Mutex
	flip := func(m []byte) []byte {
		mu.Lock()
		defer mu.Unlock()
		if n++; n == 2 { // the second message from the server: flip its last (tag) byte
			m[len(m)-1] ^= 1
		}
		return m
	}
	client, server := noiseConns(t, Limits{}, func(ctx context.Context, s *Stream) {
		_ = s.WriteHeaders([]byte(`{"status":200}`), false)
		_, _ = s.Write([]byte("a"))
		_, _ = s.Write([]byte("b"))
	}, nil, flip)
	st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
	_, err := io.ReadAll(st)
	if err == nil {
		t.Fatal("a tampered frame must fail the stream")
	}
	<-client.Done()
	if code, ok := CodeOf(client.Err()); !ok || code != CodeProto {
		t.Fatalf("client Err %v", client.Err())
	}
	<-server.Done() // the client closed the transport: the server follows
}

func TestWrongHeaderOrSizeClosesTheSession(t *testing.T) {
	tests := map[string]func([]byte) []byte{
		"version":   func(m []byte) []byte { m[0] = 2; return m },
		"type":      func(m []byte) []byte { m[1] = 0x11; return m },
		"too short": func([]byte) []byte { return []byte{0x01, 0x10, 1, 2, 3} },
		"oversize":  func([]byte) []byte { return append([]byte{0x01, 0x10}, make([]byte, 65536)...) },
	}
	for name, mut := range tests {
		t.Run(name, func(t *testing.T) {
			var once sync.Once
			client, _ := noiseConns(t, Limits{}, func(ctx context.Context, s *Stream) { _ = s.WriteHeaders([]byte(`{}`), true) }, nil,
				func(m []byte) []byte { once.Do(func() { m = mut(m) }); return m })
			st, _ := client.Open(ctx2s(t), []byte(`{}`), true)
			_, _ = st.Header(ctx2s(t))
			<-client.Done()
			if code, ok := CodeOf(client.Err()); !ok || code != CodeProto {
				t.Fatalf("Err %v", client.Err())
			}
		})
	}
}

func TestReplayedAndReorderedWireClosesTheSession(t *testing.T) {
	tests := map[string]func() func([]byte) [][]byte{
		"duplicate": func() func([]byte) [][]byte { // the relay delivers every message twice
			return func(m []byte) [][]byte { return [][]byte{m, m} }
		},
		"reorder": func() func([]byte) [][]byte { // the relay swaps messages 1 and 2
			var held []byte
			n := 0
			return func(m []byte) [][]byte {
				if n++; n == 1 {
					held = m
					return nil
				}
				if n == 2 {
					return [][]byte{m, held}
				}
				return [][]byte{m}
			}
		},
	}
	for name, mk := range tests {
		t.Run(name, func(t *testing.T) {
			guard(t)
			dev, srv := noisePair(t)
			a, b := newMemPair(16)
			a.multi = mk()
			client, err := NewConn(RoleClient, a, dev, Options{})
			if err != nil {
				t.Fatal(err)
			}
			server, err := NewConn(RoleServer, b, srv, Options{Handler: echo})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeAndWait(t, client, server) })
			for i := 0; i < 2; i++ {
				if _, err := client.Open(ctx2s(t), []byte(`{}`), true); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-server.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("a replayed or reordered frame must close the session")
			}
			if code, ok := CodeOf(server.Err()); !ok || code != CodeProto {
				t.Fatalf("server Err %v", server.Err())
			}
		})
	}
}

// ---- vectors from V1 through the mux --------------------------------------------

type transcriptFile struct {
	V2 struct {
		Transcripts []struct {
			Name  string `json:"name"`
			Steps []struct {
				Direction string `json:"direction"`
				Kind      string `json:"kind"`
				StreamID  uint32 `json:"streamId"`
				Flags     int    `json:"flags"`
				Body      string `json:"body"`
				BodyText  string `json:"bodyText"`
				Plaintext string `json:"plaintext"`
			} `json:"steps"`
		} `json:"transcripts"`
	} `json:"v2"`
}

// The device->server frames of the V1 transcripts drive a real server Conn;
// every frame decodes and re-encodes to the stored bytes.
func TestTranscriptFramesThroughTheMux(t *testing.T) {
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var v transcriptFile
	if err := json.Unmarshal(raw, &v); err != nil || len(v.V2.Transcripts) != 2 {
		t.Fatalf("transcripts: %d, %v", len(v.V2.Transcripts), err)
	}
	for _, tr := range v.V2.Transcripts {
		t.Run(tr.Name, func(t *testing.T) {
			var gotReq atomicString
			canceled := make(chan struct{})
			_, rp := startServer(t, Options{Handler: func(ctx context.Context, s *Stream) {
				h, _ := s.Header(ctx)
				gotReq.set(string(h))
				_ = s.WriteHeaders([]byte(`{"status":200}`), false)
				<-ctx.Done()
				close(canceled)
			}})
			var wantReq string
			for _, st := range tr.Steps {
				plain, _ := hex.DecodeString(st.Plaintext)
				f, err := DecodeFrame(plain)
				if err != nil {
					t.Fatalf("%s %s: %v", tr.Name, st.Kind, err)
				}
				if enc, err := f.Append(nil); err != nil || !bytes.Equal(enc, plain) {
					t.Fatalf("re-encode differs: %v", err)
				}
				if st.Direction != "deviceToServer" {
					continue
				}
				if st.Kind == "HEADERS" {
					wantReq = st.BodyText
				}
				if st.Kind == "WINDOW_UPDATE" && st.StreamID != 0 {
					continue // credit for a response this transcript's server never sent
				}
				if st.Kind == "PONG" {
					continue // answers a PING the vector server sent
				}
				if st.Kind == "CANCEL" { // let the server answer first, or the handler never gets to write
					rp.until(func(f Frame) bool { return f.Kind == KindHeaders && f.StreamID == st.StreamID })
				}
				rp.sendPlain(plain)
			}
			if tr.Name == "get_snapshot" {
				rp.until(func(f Frame) bool { return f.Kind == KindHeaders && f.StreamID == tr.Steps[0].StreamID })
			}
			if gotReq.get() != wantReq || wantReq == "" {
				t.Fatalf("handler saw %q, transcript has %q", gotReq.get(), wantReq)
			}
			if tr.Name == "sse_three_events_then_cancel" {
				select {
				case <-canceled:
				case <-time.After(2 * time.Second):
					t.Fatal("the transcript's CANCEL did not reach the handler")
				}
			}
		})
	}
}

type atomicString struct {
	mu sync.Mutex
	s  string
}

func (a *atomicString) set(s string) { a.mu.Lock(); a.s = s; a.mu.Unlock() }
func (a *atomicString) get() string  { a.mu.Lock(); defer a.mu.Unlock(); return a.s }
