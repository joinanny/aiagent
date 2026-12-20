//go:build relayspike_live

// Command server is the Go end of the W1 live check: the real relay server code (relayclient.StartNoise,
// the Noise handler, the mux bridge) against a local Worker, with a fixed test app in place of the world
// API. TEST ONLY. It only builds with -tags relayspike_live, so `go build ./...` and `go test ./...`
// never see it. It uses the relay packages as they are and changes nothing in them.
//
//	go run -tags relayspike_live ./web/relay-spike/live/server -url ws://127.0.0.1:8787 -token T -device <hex pub> ...
//
// It prints one JSON line {serverId, serverPublic, serverSigningPublic} once the devices are allowed, then
// serves until stdin closes.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/hotkhwan/aiagent/internal/relayclient"
	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

type devices []string

func (d *devices) String() string     { return strings.Join(*d, ",") }
func (d *devices) Set(v string) error { *d = append(*d, v); return nil }

// Body is what the test app answers for GET /me; the Node side compares it byte for byte.
const Body = `{"test":true,"relay":"w1-spike"}`

func main() {
	url := flag.String("url", "", "relay base URL (ws://127.0.0.1:port)")
	token := flag.String("token", "", "the device token the test app accepts (test value)")
	var devs devices
	flag.Var(&devs, "device", "hex X25519 public key of a device to allow (repeatable)")
	flag.Parse()

	dir, err := os.MkdirTemp("", "relay-spike-live-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app := func(_ context.Context, r relayclient.Request) (relayclient.Response, error) {
		h := http.Header{}
		h.Set("Content-Type", "application/json")
		if r.Path != "/aiagent/api/me" || r.Header.Get("X-Aiagent-Token") != *token {
			return relayclient.Response{Status: 401, Header: h, Body: io.NopCloser(strings.NewReader(`{"code":"no"}`))}, nil
		}
		return relayclient.Response{Status: 200, Header: h, Body: io.NopCloser(strings.NewReader(Body))}, nil
	}
	rt, err := relayclient.StartNoise(ctx, relayclient.Options{URL: *url, StateDir: dir, Logger: log.New(os.Stderr, "relay: ", 0)}, app)
	if err != nil {
		log.Fatal(err)
	}
	sum := sha256.Sum256([]byte(*token))
	for i, d := range devs {
		pub, err := hex.DecodeString(d)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := rt.Server.AllowBoundDevice(pub, relaycrypto.DeviceBinding{DeviceID: fmt.Sprintf("spikedevice%d", i), Name: "spike", TokenHash: hex.EncodeToString(sum[:])}); err != nil {
			log.Fatal(err)
		}
	}
	rt.Client.NotifyDevicesChanged()
	id, err := relaycrypto.LoadOrCreateServerIdentity(dir)
	if err != nil {
		log.Fatal(err)
	}
	out, _ := json.Marshal(map[string]string{
		"serverId": rt.ServerID(), "serverPublic": hex.EncodeToString(id.StaticPublic()),
		"serverSigningPublic": hex.EncodeToString(id.SigningPublic()),
	})
	fmt.Println(string(out))
	_, _ = io.Copy(io.Discard, os.Stdin) // serve until the parent closes stdin
}
