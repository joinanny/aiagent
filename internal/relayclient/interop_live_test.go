package relayclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaycrypto"
	"github.com/joinanny/aiagent/internal/relaymux"
)

// interopScenarios are the columns of the X1 matrix, in the order a client runs them.
var interopScenarios = []string{"pair", "sas", "ik", "me", "snapshot", "events", "revoke"}

// TestInteropLiveGoClient is the Go row of the X1 interop matrix (scripts/relay-interop.sh). Unlike the other
// e2e tests it starts nothing itself: it is a Go device that talks to an `aiagent serve --relay-noise` and a
// `wrangler dev --local` that the script started, through the same public routes a phone uses (the pairing
// link from POST /connect/pair, the device WebSocket, Noise, the mux). Skipped unless AIAGENT_INTEROP_SERVER is
// set, so a plain `go test ./...` never needs the stack.
//
//	AIAGENT_INTEROP_SERVER=http://127.0.0.1:<port> AIAGENT_INTEROP_TOKEN=<admin token> \
//	  go test -count=1 -run TestInteropLiveGoClient -v ./internal/relayclient
//
// It prints one `RESULT|go|<scenario>|PASS|FAIL|<detail>` line per scenario; the script builds the matrix from them.
// Test payloads only; the keys are ephemeral and nothing here touches a production Worker.
func TestInteropLiveGoClient(t *testing.T) {
	server := os.Getenv("AIAGENT_INTEROP_SERVER")
	if server == "" {
		t.Skip("AIAGENT_INTEROP_SERVER not set (run scripts/relay-interop.sh)")
	}
	admin := os.Getenv("AIAGENT_INTEROP_TOKEN")
	rec := map[string]bool{}
	report := func(name string, err error) {
		if err != nil {
			fmt.Printf("RESULT|go|%s|FAIL|%s\n", name, oneLine(err.Error()))
		} else {
			fmt.Printf("RESULT|go|%s|PASS|\n", name)
		}
		rec[name] = true
	}
	// a scenario that was never reached is a failure, not a skip
	defer func() {
		for _, s := range interopScenarios {
			if !rec[s] {
				fmt.Printf("RESULT|go|%s|FAIL|not reached\n", s)
			}
		}
	}()
	step := func(name string, f func() error) {
		t.Helper()
		if err := f(); err != nil {
			report(name, err)
			t.FailNow()
		}
		report(name, nil)
	}

	post1 := func(path, body string) (int, []byte, error) {
		rq, _ := http.NewRequest("POST", server+path, strings.NewReader(body))
		rq.Header.Set("Content-Type", "application/json")
		rq.Header.Set("X-Aiagent-Token", admin)
		resp, err := http.DefaultClient.Do(rq)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b, nil
	}
	// the server allows one write a second per token (429 AIAGENT_SLOW_DOWN): wait it out, as the owner's page does
	post := func(path, body string) (int, []byte, error) {
		for i := 0; ; i++ {
			code, b, err := post1(path, body)
			if code != 429 || i >= 6 {
				return code, b, err
			}
			time.Sleep(1100 * time.Millisecond)
		}
	}

	var (
		sid, base string
		secret    []byte
		dev       *relaycrypto.Device
		dp        *relaycrypto.DevicePairing
		td        *testDevice
		sess      *relaycrypto.Session
		sas       string
		confirm   []byte
		token     string
		deviceID  string
	)

	step("pair", func() error {
		code, body, err := post("/aiagent/api/connect/pair", `{"origin":"`+server+`"}`)
		if err != nil || code != 200 {
			return fmt.Errorf("POST /connect/pair: %d %v", code, err)
		}
		var env struct {
			Details struct {
				RelayLink string `json:"relayLink"`
			} `json:"details"`
		}
		if json.Unmarshal(body, &env) != nil || env.Details.RelayLink == "" {
			return fmt.Errorf("the server gave no relayLink (is --relay-noise on?)")
		}
		i := strings.Index(env.Details.RelayLink, "#")
		if i < 0 {
			return fmt.Errorf("the link has no fragment")
		}
		q, err := url.ParseQuery(env.Details.RelayLink[i+1:])
		if err != nil || q.Get("v") != "1" {
			return fmt.Errorf("bad link fragment: %v", err)
		}
		sid, base = q.Get("s"), q.Get("r")
		keys, err := base64.RawURLEncoding.DecodeString(q.Get("k"))
		if err != nil || len(keys) != 64 {
			return fmt.Errorf("link keys: %d bytes, %v", len(keys), err)
		}
		ticket := q.Get("t")
		sb, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ticket, "pair_"))
		if err != nil || len(sb) != 32 || !strings.HasPrefix(ticket, "pair_") {
			return fmt.Errorf("link ticket is not a pair_ secret")
		}
		secret = sb
		k, err := relaycrypto.GenerateDeviceKey(nil)
		if err != nil {
			return err
		}
		if dev, err = relaycrypto.NewDevice(k, sid, keys[:32], keys[32:], nil); err != nil {
			return err
		}
		// the owner's request opened the Worker's pair window; dial until it admits this unknown device
		var last error
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			if td, last = dialDevice(base, sid, dev, nil); last == nil {
				break
			}
		}
		if td == nil {
			return fmt.Errorf("the Worker never admitted the pairing device: %v", last)
		}
		var m1 []byte
		if dp, m1, err = dev.StartPairing(secret); err != nil {
			return err
		}
		if err := td.writeBinary(pairM1Frame(m1)); err != nil {
			return err
		}
		m2, err := td.readBinary()
		if err != nil {
			return fmt.Errorf("no PAIR_M2: %w", err)
		}
		if len(m2) < 2 || m2[0] != 0x01 || m2[1] != 0x02 {
			return fmt.Errorf("the reply is not a PAIR_M2 frame")
		}
		if sess, sas, confirm, err = dp.Finish(m2[2:]); err != nil {
			return fmt.Errorf("device Finish: %w", err)
		}
		if len(sas) != 6 {
			return fmt.Errorf("SAS %q is not six digits", sas)
		}
		return td.writeBinary(confirm)
	})

	step("sas", func() error {
		var code int
		var err error
		for i := 0; i < 80; i++ { // the server parks the pairing a moment after the confirm frame
			if code, _, err = post("/aiagent/api/connect/pair/confirm", `{"sas":"`+sas+`"}`); err == nil && code == 200 {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if code != 200 {
			return fmt.Errorf("POST /connect/pair/confirm never answered 200 (last %d %v)", code, err)
		}
		enc, err := td.readBinary()
		if err != nil {
			return fmt.Errorf("no token frame: %w", err)
		}
		pt, err := sess.Open(enc)
		if err != nil {
			return err
		}
		var tok struct {
			OK       bool   `json:"ok"`
			Token    string `json:"token"`
			DeviceID string `json:"deviceId"`
		}
		if json.Unmarshal(pt, &tok) != nil || !tok.OK || tok.Token == "" || tok.DeviceID == "" {
			return fmt.Errorf("the token frame is not ok")
		}
		if tok.Token == admin {
			return fmt.Errorf("the root token was handed to the phone")
		}
		token, deviceID = tok.Token, tok.DeviceID
		td.close()
		td = nil
		return nil
	})

	var mc *relaymux.Conn
	step("ik", func() error {
		var last error
		for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(300 * time.Millisecond) {
			x, err := dialDevice(base, sid, dev, nil)
			if err != nil {
				last = err
				continue
			}
			if err := x.handshake(); err != nil {
				last = err
				x.close()
				continue
			}
			td = x
			break
		}
		if td == nil {
			return fmt.Errorf("IK reconnect never succeeded: %v", last)
		}
		var err error
		mc, err = relaymux.NewConn(relaymux.RoleClient, wsTransport{td.conn}, td.sess, relaymux.Options{})
		return err
	})
	t.Cleanup(func() {
		if td != nil {
			td.close()
		}
	})

	call := func(path string) (int, []byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		st, err := mc.Open(ctx, req("GET", path, token), true)
		if err != nil {
			return 0, nil, err
		}
		h, err := st.Header(ctx)
		if err != nil {
			return 0, nil, err
		}
		var hdr struct {
			Status int `json:"status"`
		}
		if err := json.Unmarshal(h, &hdr); err != nil {
			return 0, nil, err
		}
		b, err := io.ReadAll(st)
		return hdr.Status, b, err
	}
	for _, p := range []string{"me", "snapshot"} {
		step(p, func() error {
			code, b, err := call("/" + p)
			if err != nil || code != 200 {
				return fmt.Errorf("GET /%s over the relay: %d %v", p, code, err)
			}
			if !bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) {
				return fmt.Errorf("GET /%s: the body is not JSON", p)
			}
			if p == "me" && !bytes.Contains(b, []byte(deviceID)) && !bytes.Contains(b, []byte("relayServerId")) {
				return fmt.Errorf("GET /me names neither this device nor the relay server id")
			}
			return nil
		})
	}

	var live *relaymux.Stream
	step("events", func() error {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		s, err := mc.Open(ctx, req("GET", "/events", token), true)
		if err != nil {
			return err
		}
		hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
		defer hcancel()
		h, err := s.Header(hctx)
		if err != nil {
			return fmt.Errorf("no response headers: %w", err)
		}
		var hdr struct {
			Status int `json:"status"`
		}
		if json.Unmarshal(h, &hdr) != nil || hdr.Status != 200 {
			return fmt.Errorf("GET /events status %s", h)
		}
		select {
		case fr, ok := <-sseFrames(s):
			if !ok || !strings.Contains(fr, "event: hello") {
				return fmt.Errorf("the first event is not hello: %q", fr)
			}
		case <-time.After(10 * time.Second):
			return fmt.Errorf("no hello event in 10 s")
		}
		live = s
		return nil
	})

	step("revoke", func() error {
		code, _, err := post("/aiagent/api/connect/devices/"+deviceID+"/revoke", `{}`)
		if err != nil || code != 200 {
			return fmt.Errorf("revoke: %d %v", code, err)
		}
		// the live session ends, and no new handshake from this device is accepted
		select {
		case <-mc.Done():
		case <-time.After(15 * time.Second):
			return fmt.Errorf("the relay session outlived the revoke")
		}
		if _, err := live.Read(make([]byte, 1)); err == nil {
			return fmt.Errorf("the revoked event stream is still readable")
		}
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(300 * time.Millisecond) {
			x, err := dialDevice(base, sid, dev, nil)
			if err != nil {
				return nil
			}
			err = x.handshake()
			x.close()
			if err != nil {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("a revoked device can still complete IK")
			}
		}
	})
}

func oneLine(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "|", "/")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// TestCIRunsRelayInterop: the X1 matrix must stay wired into CI (Go and Node rows; the Dart row is manual and
// the job must not pretend otherwise).
func TestCIRunsRelayInterop(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	ci := string(b)
	i := strings.Index(ci, "\n  relay-interop:")
	if i < 0 {
		t.Fatal("ci.yml has no relay-interop job")
	}
	job := ci[i+1:]
	if j := strings.Index(job[1:], "\n  # "); j >= 0 {
		job = job[:j+1]
	}
	for _, want := range []string{"cd relay && npm ci", "cd web/relay && npm ci --ignore-scripts", "AIAGENT_INTEROP_ONLY: go,node", "run: scripts/relay-interop.sh"} {
		if !strings.Contains(job, want) {
			t.Errorf("relay-interop job lacks %q", want)
		}
	}
	if strings.Contains(job, "AIAGENT_MOBILE_DIR") {
		t.Error("the Dart row must stay manual")
	}
	if sh, err := os.ReadFile("../../scripts/relay-interop.sh"); err != nil || !strings.Contains(string(sh), "SKIPPED") {
		t.Errorf("scripts/relay-interop.sh must report a missing Dart row as SKIPPED: %v", err)
	}
}
