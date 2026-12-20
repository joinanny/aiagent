//go:build relaye2e

// End-to-end test against a running relay v0 Worker (wrangler dev or a preview
// deploy). It is off unless built with -tags relaye2e and RELAY_E2E_URL is set:
//
//	RELAY_E2E_URL=ws://127.0.0.1:8789 go test -tags relaye2e -run E2E -v ./internal/relayclient/
//
// It starts the client with the echo handler and an allow list holding one
// device, connects as that device, sends test frames and reports round-trip
// times. Test payloads only: v0 is not end-to-end encrypted.
package relayclient

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func randomServerID(t *testing.T) string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))[:26]
}

func TestE2EEchoThroughRelay(t *testing.T) {
	base := os.Getenv("RELAY_E2E_URL")
	if base == "" {
		t.Skip("RELAY_E2E_URL not set")
	}
	// Split mode for a two-network test: run RELAY_E2E_ROLE=server on one
	// machine and RELAY_E2E_ROLE=device on another, with the same
	// RELAY_E2E_SID and RELAY_E2E_DEVICE. Without a role both sides run here.
	role := os.Getenv("RELAY_E2E_ROLE")
	sid := os.Getenv("RELAY_E2E_SID")
	if sid == "" {
		sid = randomServerID(t)
	}
	device := os.Getenv("RELAY_E2E_DEVICE")
	if device == "" {
		dev := make([]byte, 32)
		_, _ = rand.Read(dev)
		device = hex.EncodeToString(dev)
	}

	hold := 60 * time.Second
	if role == "server" {
		hold = 180 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), hold)
	defer cancel()
	if role != "device" {
		c := &Client{URL: base, ServerID: sid, KeyPath: filepath.Join(t.TempDir(), "relay.key"), Handler: EchoHandler{}, Allow: []string{device}}
		go func() { _ = c.Run(ctx) }()
	}
	if role == "server" {
		t.Logf("server side up for %v: sid=%s device=%s", hold, sid, device)
		<-ctx.Done()
		return
	}

	// the server connects and sends the allow list; retry the device until admitted
	var ws Conn
	var err error
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		ws, err = DialDevice(ctx, base, sid, device)
		if err == nil {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("device was never admitted: %v", err)
	}
	defer ws.Close()

	const n = 100
	var rtts []time.Duration
	for i := 0; i < n; i++ {
		payload := []byte(fmt.Sprintf("probe-%03d-%s", i, strings.Repeat("x", 200)))
		start := time.Now()
		if err := ws.Write(ctx, Binary, payload); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		for {
			typ, got, err := ws.Read(ctx)
			if err != nil {
				t.Fatalf("read %d: %v", i, err)
			}
			if typ != Binary {
				continue // control notices such as {"op":"noserver"} while the server attaches
			}
			if string(got) != string(payload) {
				t.Fatalf("echo %d mismatch", i)
			}
			break
		}
		rtts = append(rtts, time.Since(start))
	}
	sort.Slice(rtts, func(i, j int) bool { return rtts[i] < rtts[j] })
	t.Logf("relay echo through %s: n=%d payload=%dB p50=%v p95=%v max=%v", base, n, len("probe-000-")+200, rtts[n/2], rtts[n*95/100], rtts[n-1])
}
