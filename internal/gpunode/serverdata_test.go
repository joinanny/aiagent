package gpunode

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeCOCODir lays out a COCO dataset directory like the ones copied to the box.
func writeCOCODir(t *testing.T, dir string) {
	t.Helper()
	for _, e := range goodCOCO() {
		p := filepath.Join(dir, e.name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(e.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// serverDataRig has one allowed root, reached through a symlink like
// ~/data/node/files -> /mnt/d/..., with a COCO dataset inside and a COCO
// dataset outside it.
func serverDataRig(t *testing.T) (r *mrig, link, real, outside string) {
	t.Helper()
	base := t.TempDir()
	real = filepath.Join(base, "real-root")
	link = filepath.Join(base, "files")
	outside = filepath.Join(base, "outside")
	writeCOCODir(t, filepath.Join(real, "flare", "coco-v1"))
	writeCOCODir(t, outside)
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t)
	cfg.DatasetRoots = []string{link}
	return newMRig(t, cfg, newFakeRunner()), link, real, outside
}

func TestAdminRegistersAServerDatasetAndTrainsOnItReadOnly(t *testing.T) {
	r, link, real, _ := serverDataRig(t)
	ds, err := r.m.RegisterDataset(r.admin, "flare-big", filepath.Join(link, "flare", "coco-v1"))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(real, "flare", "coco-v1"))
	if ds.Path != want || ds.Images != 4 || len(ds.Classes) != 2 || ds.UserID != AdminWorkspace {
		t.Fatalf("registered %+v, want path %s", ds, want)
	}
	if got := r.m.Datasets(r.netra); len(got) != 0 {
		t.Fatalf("a user sees the admin's server dataset: %+v", got)
	}
	if got := r.m.Datasets(r.admin); len(got) != 1 || got[0].Path != want {
		t.Fatalf("admin dataset_list %+v", got)
	}

	tk, err := r.m.SubmitTrain(r.admin, TrainRequest{Recipe: "rfdetr-seg", Dataset: "flare-big", Model: "flare-seg",
		VRAMMiB: 4000, MaxMinutes: 30, Params: TrainParams{Epochs: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if done := r.waitState(r.admin, tk.ID, "succeeded", "failed"); done.State != "succeeded" {
		t.Fatalf("admin job %+v", done)
	}
	s := r.run.spec(0)
	if m, ok := mountOf(s, "/data"); !ok || m.RW || m.Host != want {
		t.Errorf("/data mount %+v, want %s read-only", m, want)
	}
	if m, ok := mountOf(s, "/out"); !ok || !strings.Contains(m.Host, AdminWorkspace) {
		t.Errorf("/out mount %+v", m)
	}
	if md := r.m.Models(r.admin, "flare-seg"); len(md) != 1 {
		t.Fatalf("admin models %+v", md)
	}
	if md := r.m.Models(r.netra, ""); len(md) != 0 {
		t.Fatalf("user sees admin models %+v", md)
	}

	// a user cannot train on it by name
	if _, err := r.m.SubmitTrain(r.netra, TrainRequest{Recipe: "rfdetr-seg", Dataset: "flare-big", Model: "x"}); err == nil {
		t.Error("a user trained on the admin's server dataset")
	}
	// deleting unregisters only; the files on the box stay
	if err := r.m.DeleteDataset(r.admin, "flare-big"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(want, "train", "_annotations.coco.json")); err != nil {
		t.Fatalf("dataset_delete removed the server files: %v", err)
	}
	if got := r.m.Datasets(r.admin); len(got) != 0 {
		t.Fatalf("still listed after delete: %+v", got)
	}
}

func TestRegisterDatasetRefusesUsersAndPathsOutsideTheRoots(t *testing.T) {
	r, link, real, outside := serverDataRig(t)
	good := filepath.Join(link, "flare", "coco-v1")
	if _, err := r.m.RegisterDataset(r.netra, "x", good); err == nil {
		t.Error("a user registered a server dataset")
	}
	if err := os.Symlink(outside, filepath.Join(real, "escape")); err != nil {
		t.Fatal(err)
	}
	notCOCO := filepath.Join(real, "yolo")
	os.MkdirAll(filepath.Join(notCOCO, "images", "train"), 0o755)
	colon := filepath.Join(real, "a:b")
	writeCOCODir(t, colon)
	cases := map[string]string{
		"outside":           outside,
		"dot-dot":           link + "/flare/../../outside",
		"symlink escape":    filepath.Join(link, "escape"),
		"relative":          "flare/coco-v1",
		"missing":           filepath.Join(link, "nope"),
		"not COCO":          notCOCO,
		"a file":            filepath.Join(good, "train", "_annotations.coco.json"),
		"colon in path":     colon,
		"root's own parent": filepath.Dir(link),
	}
	for name, p := range cases {
		if _, err := r.m.RegisterDataset(r.admin, "x", p); err == nil {
			t.Errorf("%s: %s registered", name, p)
		}
	}
	if _, err := r.m.RegisterDataset(r.admin, "bad name!", good); err == nil {
		t.Error("bad dataset name registered")
	}
	if _, err := r.m.RegisterDataset(r.admin, "ok", good); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.RegisterDataset(r.admin, "ok", good); err == nil {
		t.Error("the same name registered twice")
	}
}

func TestRegisteredDatasetIsCheckedAgainAtSubmit(t *testing.T) {
	r, link, real, outside := serverDataRig(t)
	if _, err := r.m.RegisterDataset(r.admin, "d", filepath.Join(link, "flare", "coco-v1")); err != nil {
		t.Fatal(err)
	}
	// someone on the box swaps the directory for a symlink to elsewhere
	dir := filepath.Join(real, "flare", "coco-v1")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.SubmitTrain(r.admin, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m"}); err == nil {
		t.Fatal("submit followed a swapped server dataset")
	}
}

func TestRegisterDatasetNeedsAConfiguredRoot(t *testing.T) {
	r := newMRig(t, testConfig(t), newFakeRunner())
	dir := t.TempDir()
	writeCOCODir(t, dir)
	if _, err := r.m.RegisterDataset(r.admin, "d", dir); err == nil || !strings.Contains(err.Error(), "--dataset-root") {
		t.Fatalf("no roots: err %v", err)
	}
}

func TestDatasetRegisterIsAdminOnlyOverMCP(t *testing.T) {
	r := newRig(t)
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	_, ub := r.rpc(r.user, list)
	_, ab := r.rpc(r.admin, list)
	if toolNames(t, ub)["dataset_register"] {
		t.Error("a user sees dataset_register in tools/list")
	}
	if !toolNames(t, ab)["dataset_register"] {
		t.Error("the admin lacks dataset_register")
	}
	_, body := r.rpc(r.user, call("dataset_register", `{"name":"x","path":"/tmp"}`))
	if body["error"] == nil {
		t.Fatalf("dataset_register by a user: %v, want a JSON-RPC error", body)
	}
	_, ib := r.rpc(r.user, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if strings.Contains(strings.ToLower(jsonString(t, ib)), "register") {
		t.Error("the instructions every user reads mention dataset registration")
	}
}

func jsonString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRotatedAdminTokenTakesEffectOnTheRunningServer(t *testing.T) {
	r := newRig(t)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	cli, err := OpenStore(r.storePath) // `gpunode admin rotate` in another process
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := cli.RotateAdmin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < lockoutTries; i++ {
		if code, _ := r.rpc(r.admin, ping); code != http.StatusUnauthorized {
			t.Fatalf("old admin token after rotate: %d, want 401", code)
		}
	}
	if code, _ := r.rpc(r.admin, ping); code != http.StatusTooManyRequests {
		t.Fatalf("old token after %d tries: %d, want 429", lockoutTries, code)
	}
	if code, _ := r.rpc(fresh, ping); code != http.StatusOK {
		t.Fatalf("new admin token from a locked-out address: %d, want 200", code)
	}
}

func TestQueuedJobOnASwappedServerDatasetFailsAtStart(t *testing.T) {
	r, link, real, outside := serverDataRig(t)
	r.run.hold = true
	if _, err := r.m.RegisterDataset(r.admin, "d", filepath.Join(link, "flare", "coco-v1")); err != nil {
		t.Fatal(err)
	}
	req := TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m", VRAMMiB: 9000}
	first, err := r.m.SubmitTrain(r.admin, req)
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(r.admin, first.ID, "running")
	req.VRAMMiB = 4000
	queued, err := r.m.SubmitTrain(r.admin, req) // waits for the card
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(real, "flare", "coco-v1")
	os.RemoveAll(dir)
	os.Symlink(outside, dir)
	// "running" is set before the runner is called: release only a started one
	for end := time.Now().Add(5 * time.Second); r.run.started() == 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	r.run.releaseAll()
	got := r.waitState(r.admin, queued.ID, "failed", "succeeded")
	if got.State != "failed" || !strings.Contains(got.Error, "register it again") {
		t.Fatalf("queued job on a swapped dataset: %+v", got)
	}
	if n := len(r.run.specs); n != 1 {
		t.Fatalf("%d containers ran, want only the first", n)
	}
}
