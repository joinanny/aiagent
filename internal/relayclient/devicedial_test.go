package relayclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// R1 / ADR 0003: a device sends its hash in the Sec-WebSocket-Protocol offer, never in the URL.
func TestDeviceDialKeepsHashOutOfURL(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	var mu sync.Mutex
	var gotURL, gotOffer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotURL, gotOffer = r.URL.String(), r.Header.Get("Sec-WebSocket-Protocol")
		mu.Unlock()
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{DeviceMarker}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		time.Sleep(100 * time.Millisecond)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sid := strings.Repeat("a", 26)
	c, err := DialDevice(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), sid, hash)
	if err != nil {
		t.Fatalf("DialDevice: %v", err)
	}
	c.Close()
	mu.Lock()
	defer mu.Unlock()
	if gotURL != "/v0/device/"+sid {
		t.Fatalf("URL = %q, want the bare device route", gotURL)
	}
	if strings.Contains(gotURL, hash) || strings.Contains(gotURL, "?") {
		t.Fatalf("hash or query in URL: %q", gotURL)
	}
	if want := DeviceMarker + ",aiagent.device." + hash; strings.ReplaceAll(gotOffer, " ", "") != want {
		t.Fatalf("offer = %q, want %q", gotOffer, want)
	}
}

func TestDeviceDialRefusesBadInputAndWrongSelection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sid := strings.Repeat("a", 26)
	for _, h := range []string{"", strings.Repeat("AB", 32), strings.Repeat("a", 63), strings.Repeat("a", 64) + "?x=1"} {
		if _, err := DialDevice(ctx, "ws://127.0.0.1:1", sid, h); err == nil {
			t.Errorf("hash %q accepted", h)
		}
	}
	if _, err := DialDevice(ctx, "ws://127.0.0.1:1", "short", strings.Repeat("a", 64)); err == nil {
		t.Error("bad serverId accepted")
	}
	// a relay that selects a different subprotocol than the marker is not our relay
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"aiagent.device." + strings.Repeat("a", 64)}})
		if err == nil {
			c.CloseNow()
		}
	}))
	defer srv.Close()
	if _, err := DialDevice(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), sid, strings.Repeat("a", 64)); err == nil {
		t.Error("a relay echoing the hash entry back was accepted")
	}
}
