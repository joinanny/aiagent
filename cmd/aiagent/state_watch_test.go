package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/world"
)

// R7-L1: the CLI (another process, another Store) rotates the token; the running service's watcher must call
// the revoke hook without any HTTP request.
func TestWatchStateTellsHookAboutCLIRotate(t *testing.T) {
	dir := t.TempDir()
	serve := world.NewStore(dir)
	tok, err := serve.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	id, ok := serve.Identify(tok)
	if !ok {
		t.Fatal("setup: admin identity")
	}
	dev, _, err := serve.AddDevice(id, world.DeviceInfo{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	serve.OnDevicesRevoked = func(ids []string) { mu.Lock(); got = append(got, ids...); mu.Unlock() }
	_, _ = serve.Load()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchState(ctx, serve, 10*time.Millisecond)

	cli := world.NewStore(dir) // what `aiagent rotate-token` builds
	if _, err := cli.Enable("cli"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != dev.ID {
		t.Fatalf("hook got %v, want [%s]", got, dev.ID)
	}
}
