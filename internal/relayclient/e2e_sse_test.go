package relayclient

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaycrypto"
	"github.com/joinanny/aiagent/internal/relaymux"
	"github.com/joinanny/aiagent/internal/world"
)

// TestSSEOverRealWorker is slice A6 end to end: the real world app, the Go server started as --relay-noise
// does (StartNoise with the stream app), the real local Worker (wrangler dev --local), and a Go test device
// speaking Noise IK and the mux. GET /events through the relay gives the same events as plain HTTP for the
// same token; CANCEL frees the stream slot (more opens than the 8-stream limit succeed in turn); revoking
// the device ends a live stream. Skips unless the Worker is available; AIAGENT_REQUIRE_WRANGLER=1 makes that
// a failure.
func TestSSEOverRealWorker(t *testing.T) {
	base := startWorker(t)
	f := newWorldFix(t)
	tr := f.liveSession(t, "4747", "1001", "s-ev-0002")
	httpBase := f.listen(t)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	rt, err := StartNoise(ctx, Options{URL: base, StateDir: dir, Stream: FiberStream(f.app, "localhost")}, FiberApp(f.app, "localhost"))
	if err != nil {
		t.Fatal(err)
	}
	f.store.OnDevicesRevoked = rt.DevicesRevoked
	t.Cleanup(cancel)

	k, _ := relaycrypto.GenerateDeviceKey(nil)
	if _, err := rt.Server.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: f.adminDev.ID, Name: f.adminDev.Name, TokenHash: f.adminDev.Hash}); err != nil {
		t.Fatal(err)
	}
	rt.Client.NotifyDevicesChanged()
	dev, err := relaycrypto.NewDevice(k, rt.ServerID(), mustPub(t, dir), mustSign(t, dir), nil)
	if err != nil {
		t.Fatal(err)
	}
	var td *testDevice
	waitUntil(t, "the device to connect through the Worker", 40*time.Second, func() bool {
		x, err := dialDevice(base, rt.ServerID(), dev, nil)
		if err != nil {
			return false
		}
		if err := x.handshake(); err != nil {
			x.close()
			return false
		}
		td = x
		return true
	})
	t.Cleanup(td.close)
	mc, err := relaymux.NewConn(relaymux.RoleClient, wsTransport{td.conn}, td.sess, relaymux.Options{})
	if err != nil {
		t.Fatal(err)
	}

	// plain HTTP, same token
	hctx, hcancel := context.WithCancel(context.Background())
	defer hcancel()
	hr, _ := http.NewRequestWithContext(hctx, "GET", httpBase+"/aiagent/api/events", nil)
	hr.Header.Set(world.TokenHeader, f.adminTok)
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	httpCh := sseFrames(resp.Body)
	httpHello := nextFrame(t, httpCh, "http hello")

	s, status, hdr := openSSE(t, mc, f.adminTok)
	if status != 200 || hdr["content-type"] != resp.Header.Get("Content-Type") {
		t.Fatalf("relay %d %v", status, hdr)
	}
	relayCh := sseFrames(s)
	if got := nextFrame(t, relayCh, "relay hello"); got != httpHello {
		t.Fatalf("hello differs:\nrelay %q\nhttp  %q", got, httpHello)
	}
	fh, err := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fh.WriteString(transcriptLine("m1", "TEST-ONLY-REPLY"))
	fh.Close()
	if h, r := nextFrame(t, httpCh, "http event"), nextFrame(t, relayCh, "relay event"); h != r {
		t.Fatalf("event differs:\nrelay %q\nhttp  %q", r, h)
	}
	_ = s.Cancel()

	// more streams than the 8 slots, one after the other: each CANCEL gives its slot back
	for i := 0; i < 10; i++ {
		s, status, _ := openSSE(t, mc, f.adminTok)
		if status != 200 {
			t.Fatalf("stream %d: status %d", i, status)
		}
		if fr := nextFrame(t, sseFrames(s), "hello"); len(fr) == 0 {
			t.Fatal("empty hello")
		}
		_ = s.Cancel()
		time.Sleep(50 * time.Millisecond) // the server's handler returns, then the slot is free (R7-M1)
	}

	// a live stream ends when the device is revoked
	s, _, _ = openSSE(t, mc, f.adminTok)
	liveCh := sseFrames(s)
	nextFrame(t, liveCh, "hello before revoke")
	if err := f.store.RevokeDevice(world.Identity{Role: world.RoleAdmin}, f.adminDev.ID); err != nil {
		t.Fatal(err)
	}
	end := time.After(15 * time.Second)
	for open := true; open; { // a frame already in flight may arrive; the stream must still end
		select {
		case _, open = <-liveCh:
		case <-end:
			t.Fatal("the stream outlived the revoke")
		}
	}
	if _, err := s.Read(make([]byte, 1)); err == nil {
		t.Fatal("revoked stream still readable")
	}
}
