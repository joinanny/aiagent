package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestInitThenUserAdd(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := run(context.Background(), []string{"init", "--state", dir}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "gpa_") {
		t.Fatalf("init output %q has no admin token", out.String())
	}
	if err := run(context.Background(), []string{"init", "--state", dir}, &out); err == nil {
		t.Fatal("second init succeeded")
	}
	out.Reset()
	if err := run(context.Background(), []string{"user", "add", "--state", dir, "lew"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "gpu_") {
		t.Fatalf("user add output %q has no token", out.String())
	}
	out.Reset()
	if err := run(context.Background(), []string{"user", "list", "--state", dir}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "lew") || strings.Contains(out.String(), "gpu_") {
		t.Fatalf("user list output %q", out.String())
	}
}

func TestServeRefusesNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8790", ":8790", "192.168.254.106:8790"} {
		err := run(context.Background(), []string{"serve", "--state", t.TempDir(), "--addr", addr}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("serve --addr %s: err %v, want a loopback refusal", addr, err)
		}
	}
}
