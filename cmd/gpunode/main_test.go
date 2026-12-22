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

func TestQuotaSetFromTheCLI(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := run(context.Background(), []string{"user", "add", "--state", dir, "netra"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(context.Background(), []string{"quota", "set", "--state", dir, "--gpu-min", "600", "--vram-mib", "6000", "--images", "5000", "netra"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), []string{"quota", "set", "--state", dir, "--images", "7000", "netra"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(context.Background(), []string{"user", "list", "--state", dir}, &out); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "600") || !strings.Contains(s, "6000") || !strings.Contains(s, "7000") {
		t.Fatalf("user list after quota set:\n%s", s)
	}
	if err := run(context.Background(), []string{"quota", "set", "--state", dir, "--gpu-min", "60", "nobody"}, &out); err == nil {
		t.Error("quota set for an unknown user succeeded")
	}
}

func TestAdminRotatePrintsANewTokenOnce(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := run(context.Background(), []string{"init", "--state", dir}, &out); err != nil {
		t.Fatal(err)
	}
	old := strings.TrimSpace(out.String()[strings.Index(out.String(), "gpa_"):])
	out.Reset()
	if err := run(context.Background(), []string{"admin", "rotate", "--state", dir}, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	i := strings.Index(s, "gpa_")
	if i < 0 || strings.TrimSpace(s[i:]) == old {
		t.Fatalf("admin rotate output %q", s)
	}
	if err := run(context.Background(), []string{"admin", "--state", dir}, &out); err == nil {
		t.Error("admin with no subcommand succeeded")
	}
	if err := run(context.Background(), []string{"admin", "show", "--state", dir}, &out); err == nil {
		t.Error("admin show succeeded")
	}
}

func TestDatasetRootFlagRepeats(t *testing.T) {
	var r roots
	for _, v := range []string{"/a", "/b"} {
		if err := r.Set(v); err != nil {
			t.Fatal(err)
		}
	}
	if len(r) != 2 || r[1] != "/b" {
		t.Fatalf("roots %v", r)
	}
}
