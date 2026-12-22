package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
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

func writePNG(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDatasetConvertYOLO(t *testing.T) {
	src := t.TempDir()
	files := map[string]string{
		"data.yaml":          "train: images/train\nval: images/val\nnames: [flame, smoke]\n",
		"labels/train/a.txt": "1 0 0 1 0 1 1\nbad line\n",
		"labels/val/b.txt":   "0 0 0 1 0 1 1\n",
	}
	for name, body := range files {
		p := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writePNG(t, filepath.Join(src, "images/train/a.png"))
	writePNG(t, filepath.Join(src, "images/val/b.png"))
	state, dst := t.TempDir(), filepath.Join(t.TempDir(), "coco")

	var out bytes.Buffer
	err := run(context.Background(), []string{"dataset", "convert-yolo", "--state", state, "--src", src, "--dst", dst, "--box-lines", "rect"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"flame, smoke", "train: 1 images, 1 annotations", "valid: 1 images, 1 annotations", "bad lines 1", "labels/train/a.txt:2"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", out.String(), want)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "train", "_annotations.coco.json")); err != nil {
		t.Error(err)
	}
	if es, _ := os.ReadDir(state); len(es) != 0 {
		t.Errorf("convert-yolo touched the state dir: %v", es)
	}
	if err := os.WriteFile(filepath.Join(src, "no_smoke.txt"), []byte("b.png\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "labels/train/a.txt"), []byte("1 0.5 0.5 0.5 0.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = run(context.Background(), []string{"dataset", "convert-yolo", "--src", src, "--dst", dst + "-v2",
		"--box-lines", "no-mask", "--not-annotated", "smoke=no_smoke.txt"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"train: 1 images, 1 annotations (1 without a mask), 0 background, 0 with a class not annotated",
		"valid: 1 images, 1 annotations (0 without a mask), 0 background, 1 with a class not annotated"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", out.String(), want)
		}
	}
	for _, bad := range [][]string{{"--not-annotated", "smoke"}, {"--not-annotated", "smoke="},
		{"--not-annotated", "smoke=no_smoke.txt", "--not-annotated", "smoke=other.txt"}} {
		args := append([]string{"dataset", "convert-yolo", "--src", src, "--dst", dst + "-bad"}, bad...)
		if err := run(context.Background(), args, &out); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := run(context.Background(), []string{"dataset", "convert-yolo", "--src", src}, &out); err == nil {
		t.Error("convert-yolo without --dst succeeded")
	}
}
