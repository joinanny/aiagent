package relayclient

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

// unavailable ends a test that cannot get a Worker: a skip on developer
// machines, a FAILURE when AIAGENT_REQUIRE_WRANGLER=1 (CI), so a missing or
// broken Worker can never turn the suite silently green.
func unavailable(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("AIAGENT_REQUIRE_WRANGLER") == "1" {
		t.Fatalf("AIAGENT_REQUIRE_WRANGLER=1 but the Worker is not available: "+format, args...)
	}
	t.Skipf(format+" (set AIAGENT_REQUIRE_WRANGLER=1 to make this a failure)", args...)
}

// startWorker runs the real relay Worker locally (wrangler dev --local, temp
// persistence, no account, no network resources) and returns its ws:// base.
// It skips with a reason when node or the relay's wrangler is not installed
// (cd relay && npm ci) or the Worker does not come up.
func startWorker(t *testing.T) string {
	t.Helper()
	if testing.Short() && os.Getenv("AIAGENT_REQUIRE_WRANGLER") != "1" {
		t.Skip("skipping the local Worker test in -short mode")
	}
	if _, err := exec.LookPath("node"); err != nil {
		unavailable(t, "node is not installed: cannot run the relay Worker locally (install Node, then cd relay && npm ci)")
	}
	relayDir, err := filepath.Abs("../../relay")
	if err != nil {
		t.Fatal(err)
	}
	wrangler := filepath.Join(relayDir, "node_modules", ".bin", "wrangler")
	if _, err := os.Stat(wrangler); err != nil {
		unavailable(t, "relay/node_modules/.bin/wrangler is missing: run `cd relay && npm ci` to enable this test")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		unavailable(t, "no free local port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	tmp := t.TempDir()
	logf, err := os.Create(filepath.Join(tmp, "wrangler.log"))
	if err != nil {
		t.Fatal(err)
	}
	// The Worker's real config, with two edits for a local run: an absolute
	// `main`, and a per-IP connection limit high enough for a test that opens
	// dozens of sockets from 127.0.0.1 (the limit itself is covered by the
	// vitest suite).
	cfg, err := os.ReadFile(filepath.Join(relayDir, "wrangler.toml"))
	if err != nil {
		t.Fatal(err)
	}
	local := strings.Replace(string(cfg), `main = "src/index.ts"`, fmt.Sprintf("main = %q", filepath.Join(relayDir, "src", "index.ts")), 1)
	local = strings.Replace(local, "limit = 20,", "limit = 100000,", 1)
	if local == string(cfg) || !strings.Contains(local, "limit = 100000,") {
		unavailable(t, "relay/wrangler.toml changed shape: update startWorker")
	}
	cfgPath := filepath.Join(tmp, "wrangler.toml")
	if err := os.WriteFile(cfgPath, []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(wrangler, "dev", "--local", "-c", cfgPath, "--ip", "127.0.0.1", "--port", fmt.Sprint(port),
		"--persist-to", filepath.Join(tmp, "state"))
	cmd.Dir = relayDir
	cmd.Env = append(os.Environ(), "CI=1", "WRANGLER_SEND_METRICS=false", "WRANGLER_LOG_PATH="+filepath.Join(tmp, "logs"),
		"CLOUDFLARE_API_TOKEN=", "CLOUDFLARE_ACCOUNT_ID=")
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		unavailable(t, "cannot start wrangler: %v", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-exited
		}
		logf.Close()
	})

	base := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			b, _ := os.ReadFile(logf.Name())
			unavailable(t, "the relay Worker exited at start-up: %s", tail(string(b)))
			return ""
		default:
		}
		if resp, err := http.Get("http://" + base + "/v0/server/aaaaaaaaaaaaaaaaaaaaaaaaaa"); err == nil {
			resp.Body.Close()
			return "ws://" + base
		}
		time.Sleep(300 * time.Millisecond)
	}
	unavailable(t, "the relay Worker did not become ready within 90 s")
	return ""
}

func tail(s string) string {
	if len(s) > 600 {
		s = s[len(s)-600:]
	}
	return s
}

// noiseServer is one server side: identity, Noise allowlist, handler, relay
// client, and a recorder of everything its WebSocket carries.
type noiseServer struct {
	id      *relaycrypto.ServerIdentity
	sid     string
	srv     *relaycrypto.Server
	handler *NoiseHandler
	rec     *recorder
}

// startServer starts the client against the Worker. relayAllow is the
// allowlist handed to the relay; noiseAllow is the keys the Noise server
// accepts. The probe device (relay-allowed only) proves the allowlist reached
// the Worker before the test goes on.
func startServer(t *testing.T, base, token string, relayAllow []string, noiseAllow ...[]byte) *noiseServer {
	t.Helper()
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := relaycrypto.NewServer(id, relaycrypto.Options{})
	for _, pub := range noiseAllow {
		if _, err := srv.AllowDevice(pub); err != nil {
			t.Fatal(err)
		}
	}
	probeKey, _ := relaycrypto.GenerateDeviceKey(nil)
	probe, _ := relaycrypto.NewDevice(probeKey, id.ServerID(), id.StaticPublic(), id.SigningPublic(), nil)
	h := &NoiseHandler{Server: srv, Token: token}
	s := &noiseServer{id: id, sid: id.ServerID(), srv: srv, handler: h, rec: &recorder{}}
	c := &Client{
		URL: base, ServerID: s.sid, KeyPath: filepath.Join(t.TempDir(), "relay-server.key"),
		Handler: h, Allow: append(append([]string{}, relayAllow...), probe.Hash()), Dial: recordingDial(s.rec),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if d, err := dialDevice(base, s.sid, probe, nil); err == nil {
			d.close()
			return s
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("the server never became reachable through the Worker")
	return nil
}

func newDeviceFor(t *testing.T, s *noiseServer) (*relaycrypto.Device, []byte) {
	t.Helper()
	key, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := relaycrypto.NewDevice(key, s.id.ServerID(), s.id.StaticPublic(), s.id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return dev, key.Public
}

// connect dials, handshakes and fails the test on error.
func connect(t *testing.T, base string, s *noiseServer, dev *relaycrypto.Device, rec *recorder) *testDevice {
	t.Helper()
	d, err := dialDevice(base, s.sid, dev, rec)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(d.close)
	if err := d.handshake(); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	return d
}

func snapshotReq(token string) FrameRequest {
	return FrameRequest{Method: "GET", Path: "/snapshot", Headers: map[string]string{"X-Aiagent-Token": token}}
}

// TestE2ENoiseSnapshotThroughRelay is slice T1 against the real Worker.
func TestE2ENoiseSnapshotThroughRelay(t *testing.T) {
	base := startWorker(t)
	token := "t1-secret-token-" + strings.Repeat("7c", 8)

	t.Run("right token gets the document, wrong token 401, nothing readable by the relay", func(t *testing.T) {
		devKey, _ := relaycrypto.GenerateDeviceKey(nil)
		// the device is built after the server so it can pin the server key
		s := startServer(t, base, token, []string{relaycrypto.DeviceHash(devKey.Public)}, devKey.Public)
		dev, _ := relaycrypto.NewDevice(devKey, s.id.ServerID(), s.id.StaticPublic(), s.id.SigningPublic(), nil)
		devRec := &recorder{}
		d := connect(t, base, s, dev, devRec)

		r, err := d.send(snapshotReq(token))
		if err != nil || r.Status != 200 || r.Body != TestSnapshotBody {
			t.Fatalf("right token: %+v, %v", r, err)
		}
		if r, err := d.send(snapshotReq("wrong")); err != nil || r.Status != 401 || r.Body != "" {
			t.Fatalf("wrong token: %+v, %v", r, err)
		}
		if r, err := d.send(FrameRequest{Method: "POST", Path: "/snapshot", Headers: map[string]string{"X-Aiagent-Token": token}}); err != nil || r.Status != 405 {
			t.Fatalf("POST: %+v, %v", r, err)
		}
		if r, err := d.send(FrameRequest{Method: "GET", Path: "/sessions", Headers: map[string]string{"X-Aiagent-Token": token}}); err != nil || r.Status != 404 {
			t.Fatalf("other path: %+v, %v", r, err)
		}

		// What the relay saw, on both of its sockets.
		if !s.rec.contains(`"op":"allow"`) || devRec.size() == 0 {
			t.Fatal("capture is empty: the check below would prove nothing")
		}
		for name, rec := range map[string]*recorder{"server side": s.rec, "device side": devRec} {
			if err := rec.onlyKnownControl(); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for _, secret := range []string{token, "noise-t1", `"test":true`, "/snapshot", "X-Aiagent-Token", "GET"} {
				if rec.contains(secret) {
					t.Fatalf("%s capture contains plaintext %q", name, secret)
				}
			}
		}
	})

	t.Run("device not on the Noise allowlist is refused and gets no response", func(t *testing.T) {
		okKey, _ := relaycrypto.GenerateDeviceKey(nil)
		// the relay lets the stranger in (its relay list names it) but the Noise allowlist does not
		strangerKey, _ := relaycrypto.GenerateDeviceKey(nil)
		s2 := startServer(t, base, token, []string{relaycrypto.DeviceHash(strangerKey.Public)}, okKey.Public)
		stranger, _ := relaycrypto.NewDevice(strangerKey, s2.id.ServerID(), s2.id.StaticPublic(), s2.id.SigningPublic(), nil)
		d, err := dialDevice(base, s2.sid, stranger, nil)
		if err != nil {
			t.Fatalf("relay should admit it (relay-level allow): %v", err)
		}
		defer d.close()
		if err := d.handshake(); err == nil {
			t.Fatal("handshake must not complete for a device that is not allowlisted")
		}
		if _, out := s2.rec.counts(); out != 0 {
			t.Fatalf("server wrote %d binary frames for a refused device, want 0", out)
		}
	})

	t.Run("device unknown to the relay allowlist cannot even connect", func(t *testing.T) {
		okKey, _ := relaycrypto.GenerateDeviceKey(nil)
		s := startServer(t, base, token, nil, okKey.Public)
		dev, _ := relaycrypto.NewDevice(okKey, s.id.ServerID(), s.id.StaticPublic(), s.id.SigningPublic(), nil)
		if d, err := dialDevice(base, s.sid, dev, nil); err == nil {
			d.close()
			t.Fatal("relay admitted a device that is not on its allowlist")
		}
	})

	t.Run("wrong server key: device pinned to another server fails at the handshake", func(t *testing.T) {
		devKey, _ := relaycrypto.GenerateDeviceKey(nil)
		s := startServer(t, base, token, []string{relaycrypto.DeviceHash(devKey.Public)}, devKey.Public)
		other, _ := relaycrypto.GenerateServerIdentity(nil)
		// pinned to `other`, but dialling s's endpoint
		dev, _ := relaycrypto.NewDevice(devKey, other.ServerID(), other.StaticPublic(), other.SigningPublic(), nil)
		d, err := dialDevice(base, s.sid, dev, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.close()
		if err := d.handshake(); err == nil {
			t.Fatal("handshake must fail when the device pins a different server key")
		}
		if _, out := s.rec.counts(); out != 0 {
			t.Fatalf("server answered a wrongly pinned device (%d binary frames)", out)
		}
	})

	t.Run("tampered ciphertext closes the session", func(t *testing.T) {
		devKey, _ := relaycrypto.GenerateDeviceKey(nil)
		s := startServer(t, base, token, []string{relaycrypto.DeviceHash(devKey.Public)}, devKey.Public)
		dev, _ := relaycrypto.NewDevice(devKey, s.id.ServerID(), s.id.StaticPublic(), s.id.SigningPublic(), nil)
		d := connect(t, base, s, dev, nil)
		if r, err := d.send(snapshotReq(token)); err != nil || r.Status != 200 {
			t.Fatalf("baseline: %+v %v", r, err)
		}
		b, _ := jsonMarshal(snapshotReq(token))
		frame, _ := d.sess.Seal(b)
		frame[len(frame)/2] ^= 0x80
		if err := d.writeBinary(frame); err != nil {
			t.Fatal(err)
		}
		if err := d.expectClosed(3 * time.Second); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("replayed handshake message 1 creates no second session and no response", func(t *testing.T) {
		devKey, _ := relaycrypto.GenerateDeviceKey(nil)
		s := startServer(t, base, token, []string{relaycrypto.DeviceHash(devKey.Public)}, devKey.Public)
		dev, _ := relaycrypto.NewDevice(devKey, s.id.ServerID(), s.id.StaticPublic(), s.id.SigningPublic(), nil)
		d := connect(t, base, s, dev, nil)
		if r, err := d.send(snapshotReq(token)); err != nil || r.Status != 200 {
			t.Fatalf("baseline: %+v %v", r, err)
		}
		_, outBefore := s.rec.counts()

		// the relay (or anyone on the path) replays M1 on a fresh connection
		atk, err := dialDevice(base, s.sid, dev, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer atk.close()
		if err := atk.writeBinary(d.m1); err != nil {
			t.Fatal(err)
		}
		if err := atk.expectClosed(3 * time.Second); err != nil {
			t.Fatalf("replayed M1 on a new connection: %v", err)
		}
		// ... and on the established connection
		_ = d.writeBinary(d.m1)
		if err := d.expectClosed(3 * time.Second); err != nil {
			t.Fatalf("replayed M1 on the live connection: %v", err)
		}
		if _, outAfter := s.rec.counts(); outAfter != outBefore {
			t.Fatalf("server wrote %d frames after replays, want 0 more", outAfter-outBefore)
		}
	})

	t.Run("frame over 64 KiB closes the connection", func(t *testing.T) {
		devKey, _ := relaycrypto.GenerateDeviceKey(nil)
		s := startServer(t, base, token, []string{relaycrypto.DeviceHash(devKey.Public)}, devKey.Public)
		dev, _ := relaycrypto.NewDevice(devKey, s.id.ServerID(), s.id.StaticPublic(), s.id.SigningPublic(), nil)

		d := connect(t, base, s, dev, nil)
		over := make([]byte, MaxFrame+1) // the Worker's limit
		_, _ = rand.Read(over)
		_ = d.writeBinary(over)
		if err := d.expectClosed(3 * time.Second); err != nil {
			t.Fatalf("frame of 64 KiB + 1: %v", err)
		}
		// The Worker must stop it: if it forwarded the frame, the server's
		// WebSocket read limit would tear down the whole relay connection
		// (every device), and the client would have to dial again.
		if n := s.rec.dialCount(); n != 1 {
			t.Fatalf("an oversize device frame made the server reconnect to the relay (%d dials)", n)
		}
		okDev := connect(t, base, s, dev, nil)
		if r, err := okDev.send(snapshotReq(token)); err != nil || r.Status != 200 {
			t.Fatalf("other connections must still be served: %+v %v", r, err)
		}

		// exactly 64 KiB passes the Worker but is over the Noise frame limit:
		// the server closes that connection
		d2 := connect(t, base, s, dev, nil)
		exact := make([]byte, MaxFrame)
		_, _ = rand.Read(exact)
		_ = d2.writeBinary(exact)
		if err := d2.expectClosed(3 * time.Second); err != nil {
			t.Fatalf("frame of exactly 64 KiB: %v", err)
		}
		if n := s.rec.dialCount(); n != 1 {
			t.Fatalf("the server reconnected to the relay (%d dials)", n)
		}
	})

	t.Run("two serverIds do not cross", func(t *testing.T) {
		devKey, _ := relaycrypto.GenerateDeviceKey(nil)
		devHash := relaycrypto.DeviceHash(devKey.Public)
		a := startServer(t, base, token, []string{devHash}, devKey.Public)
		b := startServer(t, base, token, nil) // B allows nobody
		devA, _ := relaycrypto.NewDevice(devKey, a.id.ServerID(), a.id.StaticPublic(), a.id.SigningPublic(), nil)

		// A works
		dA := connect(t, base, a, devA, nil)
		if r, err := dA.send(snapshotReq(token)); err != nil || r.Status != 200 {
			t.Fatalf("server A: %+v %v", r, err)
		}
		// at B: refused by the relay allowlist
		if d, err := dialDevice(base, b.sid, devA, nil); err == nil {
			d.close()
			t.Fatal("device allowlisted at A was admitted at B")
		}
		// B knows the device completely (relay list and Noise allowlist) but the
		// device is pinned to A's key: M1 is encrypted to A, B cannot open it
		b3 := startServer(t, base, token, []string{devHash}, devKey.Public)
		d3, err := dialDevice(base, b3.sid, devA, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d3.close()
		if err := d3.handshake(); err == nil {
			t.Fatal("a device pinned to A completed a handshake at B")
		}
		if _, out := b3.rec.counts(); out != 0 {
			t.Fatalf("server B answered a device pinned to A (%d binary frames)", out)
		}
		// at B even if B's relay list named the device but B's Noise did not
		b2 := startServer(t, base, token, []string{devHash})
		d, err := dialDevice(base, b2.sid, devA, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.close()
		if err := d.handshake(); err == nil {
			t.Fatal("device allowlisted at A completed a handshake at B")
		}
		if _, out := b2.rec.counts(); out != 0 {
			t.Fatalf("server B answered with %d binary frames", out)
		}
	})
}
