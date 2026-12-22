package gpunode

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRunner stands in for podman. A train container writes model.pth and
// result.json to its /out mount; a serve container answers on its socket.
// With hold set, train containers run until released or cancelled.
type fakeRunner struct {
	mu      sync.Mutex
	specs   []RunSpec
	hold    bool
	release map[string]chan struct{}
	fail    error
	removed []string
	result  string // result.json of a train container; "" = a version 1/2 one
}

func newFakeRunner() *fakeRunner { return &fakeRunner{release: map[string]chan struct{}{}} }

func mountOf(s RunSpec, ctr string) (Mount, bool) {
	for _, m := range s.Mounts {
		if m.Container == ctr {
			return m, true
		}
	}
	return Mount{}, false
}

func (f *fakeRunner) Run(ctx context.Context, s RunSpec, log io.Writer) error {
	f.mu.Lock()
	f.specs = append(f.specs, s)
	rel := make(chan struct{})
	f.release[s.Name] = rel
	hold, fail := f.hold, f.fail
	f.mu.Unlock()
	io.WriteString(log, "starting "+s.Name+"\n")
	if strings.HasSuffix(s.Args[0], "serve.py") {
		return fakeServe(ctx, s)
	}
	if hold {
		select {
		case <-rel:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if fail != nil {
		return fail
	}
	out, _ := mountOf(s, "/out")
	os.WriteFile(filepath.Join(out.Host, "model.pth"), []byte("weights"), 0o600)
	result := f.result
	if result == "" {
		result = `{"recipe":"rfdetr-seg","size":"nano","classes":["flare_stack","smoke"],"metrics":{"val/segm_mAP_50_95":0.41}}`
	}
	os.WriteFile(filepath.Join(out.Host, "result.json"), []byte(result), 0o600)
	io.WriteString(log, "epoch 1 done\n")
	return nil
}

func fakeServe(ctx context.Context, s RunSpec) error {
	m, _ := mountOf(s, "/run/gpunode")
	l, err := net.Listen("unix", filepath.Join(m.Host, "serve.sock"))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Write([]byte(`{"ok":true}`))
		case "/predict":
			b, _ := io.ReadAll(r.Body)
			json.NewEncoder(w).Encode(map[string]any{"detections": []any{}, "bytes": len(b)})
		default:
			http.NotFound(w, r)
		}
	})}
	go srv.Serve(l)
	<-ctx.Done()
	srv.Close()
	return ctx.Err()
}

func (f *fakeRunner) Remove(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, name)
	return nil
}

func (f *fakeRunner) started() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.specs)
}

func (f *fakeRunner) releaseAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.release {
		select {
		case <-c:
		default:
			close(c)
		}
	}
}

func (f *fakeRunner) spec(i int) RunSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.specs[i]
}

type mrig struct {
	t      *testing.T
	m      *Manager
	st     *Store
	run    *fakeRunner
	gpu    *mutGPU
	cfg    Config
	lew    Identity
	netra  Identity
	admin  Identity
	cancel context.CancelFunc
}

type mutGPU struct {
	mu sync.Mutex
	st GPUStatus
}

func (g *mutGPU) Status(context.Context) (GPUStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.st, nil
}

func (g *mutGPU) setUsed(mib int) {
	g.mu.Lock()
	g.st.MemoryUsedMiB = mib
	g.mu.Unlock()
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "gn") // unix socket paths must stay short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func testConfig(t *testing.T) Config {
	dir := t.TempDir()
	return Config{
		WorkDir:          filepath.Join(dir, "work"),
		SockDir:          shortTempDir(t),
		StatePath:        filepath.Join(dir, "state.json"),
		ReserveMiB:       3000,
		GuardMiB:         256,
		MemoryMiB:        8192,
		CPUs:             4,
		Minute:           time.Minute,
		PollEvery:        5 * time.Millisecond,
		Limits:           testLimits,
		MaxUploadBytes:   1 << 20,
		UserDatasetBytes: 4 << 20,
		DiskPath:         dir,
		DiskMinBytes:     1,
	}
}

func newMRig(t *testing.T, cfg Config, run *fakeRunner) *mrig {
	t.Helper()
	st, err := OpenStore(filepath.Join(t.TempDir(), "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &mrig{t: t, st: st, run: run, cfg: cfg, gpu: &mutGPU{st: GPUStatus{MemoryTotalMiB: 12227, MemoryUsedMiB: 1200}}}
	for _, n := range []string{"lew", "netra"} {
		_, u, err := st.AddUser(n)
		if err != nil {
			t.Fatal(err)
		}
		gm, vr, im := 600, 8000, 100
		st.SetQuota(u.ID, QuotaChange{GPUMinutes: &gm, VRAMMiB: &vr, Images: &im})
		id := Identity{Role: RoleUser, UserID: u.ID, Name: n}
		if n == "lew" {
			r.lew = id
		} else {
			r.netra = id
		}
	}
	r.admin = Identity{Role: RoleAdmin, Name: "admin"}
	r.start()
	return r
}

func (r *mrig) start() {
	r.t.Helper()
	m, err := NewManager(r.cfg, r.st, r.gpu, r.run)
	if err != nil {
		r.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.Start(ctx)
	r.m, r.cancel = m, cancel
	r.t.Cleanup(func() { r.stop() })
}

func (r *mrig) stop() {
	if r.cancel != nil {
		r.run.releaseAll()
		r.cancel()
		r.m.Wait()
		r.cancel = nil
	}
}

func (r *mrig) upload(id Identity, name string) {
	r.t.Helper()
	b, _ := os.ReadFile(writeZip(r.t, goodCOCO()))
	half := len(b) / 2
	if _, err := r.m.UploadChunk(id, name, 0, b[:half], false); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.m.UploadChunk(id, name, int64(half), b[half:], true); err != nil {
		r.t.Fatal(err)
	}
}

func (r *mrig) waitState(id Identity, taskID string, want ...string) Task {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		tk, err := r.m.Task(id, taskID)
		if err != nil {
			r.t.Fatal(err)
		}
		for _, w := range want {
			if tk.State == w {
				return tk
			}
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("task %s state %q (%s), want %v", taskID, tk.State, tk.Error, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTrainJobRunsInAHardenedContainerAndRegistersAModel(t *testing.T) {
	r := newMRig(t, testConfig(t), newFakeRunner())
	r.upload(r.netra, "stacks-v1")
	ds := r.m.Datasets(r.netra)
	if len(ds) != 1 || ds[0].Name != "stacks-v1" || ds[0].Images != 4 {
		t.Fatalf("datasets %+v", ds)
	}
	tk, err := r.m.SubmitTrain(r.netra, TrainRequest{Recipe: "rfdetr-seg", Dataset: "stacks-v1", Model: "flare-seg",
		VRAMMiB: 4000, MaxMinutes: 30, Params: TrainParams{Epochs: 1}})
	if err != nil {
		t.Fatal(err)
	}
	done := r.waitState(r.netra, tk.ID, "succeeded", "failed")
	if done.State != "succeeded" || done.ModelVersion != 1 {
		t.Fatalf("job %+v", done)
	}
	s := r.run.spec(0)
	if s.Image != "localhost/gpunode/rfdetr-seg:3" || !s.GPU || s.Entrypoint != "python" || s.MemoryMiB != 8192 || s.CPUs != 4 {
		t.Errorf("spec %+v", s)
	}
	if m, ok := mountOf(s, "/data"); !ok || m.RW || !strings.HasSuffix(m.Host, filepath.Join(r.netra.UserID, "datasets", "stacks-v1")) {
		t.Errorf("/data mount %+v", m)
	}
	if m, ok := mountOf(s, "/out"); !ok || !m.RW || !strings.Contains(m.Host, r.netra.UserID) {
		t.Errorf("/out mount %+v", m)
	}
	if s.Env["GPUNODE_VRAM_FRACTION"] != "0.327" {
		t.Errorf("vram fraction %q, want 4000/12227", s.Env["GPUNODE_VRAM_FRACTION"])
	}
	models := r.m.Models(r.netra, "")
	if len(models) != 1 || models[0].Name != "flare-seg" || models[0].Version != 1 || models[0].Classes[1] != "smoke" || models[0].Metrics["val/segm_mAP_50_95"] != 0.41 {
		t.Fatalf("models %+v", models)
	}
	logs, err := r.m.Logs(r.netra, tk.ID, 50)
	if err != nil || !strings.Contains(logs, "epoch 1 done") {
		t.Fatalf("logs %q %v", logs, err)
	}
	if u := r.m.Usage(r.netra.UserID); u.ReservedMinutes != 0 || u.GPUMinutesUsed <= 0 {
		t.Errorf("usage after settle %+v", u)
	}

	// fine-tune from version 1: the base checkpoint is mounted read-only
	tk2, err := r.m.SubmitTrain(r.netra, TrainRequest{Recipe: "rfdetr-seg", Dataset: "stacks-v1", Model: "flare-seg",
		BaseModel: "flare-seg", BaseVersion: 1, Params: TrainParams{Epochs: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.waitState(r.netra, tk2.ID, "succeeded", "failed"); got.ModelVersion != 2 {
		t.Fatalf("second job %+v", got)
	}
	s2 := r.run.spec(1)
	if m, ok := mountOf(s2, "/base/model.pth"); !ok || m.RW || !strings.Contains(m.Host, tk.ID) {
		t.Errorf("base mount %+v", m)
	}
	if s2.Args[len(s2.Args)-1] != "/base/model.pth" {
		t.Errorf("args %q", s2.Args)
	}
}

func TestTrainRequestsAreCheckedAgainstQuotaAndInput(t *testing.T) {
	r := newMRig(t, testConfig(t), newFakeRunner())
	r.upload(r.lew, "d1")
	ok := TrainRequest{Recipe: "rfdetr-seg", Dataset: "d1", Model: "m"}
	cases := map[string]TrainRequest{
		"unknown recipe":   {Recipe: "shell", Dataset: "d1", Model: "m"},
		"other's dataset":  {Recipe: "rfdetr-seg", Dataset: "nope", Model: "m"},
		"bad model name":   {Recipe: "rfdetr-seg", Dataset: "d1", Model: "../x"},
		"vram over cap":    {Recipe: "rfdetr-seg", Dataset: "d1", Model: "m", VRAMMiB: 8001},
		"vram over card":   {Recipe: "rfdetr-seg", Dataset: "d1", Model: "m", VRAMMiB: 99999},
		"minutes too long": {Recipe: "rfdetr-seg", Dataset: "d1", Model: "m", MaxMinutes: 601},
		"bad params":       {Recipe: "rfdetr-seg", Dataset: "d1", Model: "m", Params: TrainParams{Epochs: 9999}},
		"missing base":     {Recipe: "rfdetr-seg", Dataset: "d1", Model: "m", BaseModel: "m", BaseVersion: 3},
	}
	for name, req := range cases {
		if _, err := r.m.SubmitTrain(r.lew, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := r.m.SubmitTrain(r.admin, ok); err == nil {
		t.Error("the admin's workspace has no dataset d1; another user's must not be found")
	}
	// netra cannot use lew's dataset
	if _, err := r.m.SubmitTrain(r.netra, ok); err == nil {
		t.Error("netra trained on lew's dataset")
	}
	// minutes are reserved at submit: 600 quota, two jobs of 300 fit, a third does not
	r.run.hold = true
	for range 2 {
		req := ok
		req.MaxMinutes = 300
		if _, err := r.m.SubmitTrain(r.lew, req); err != nil {
			t.Fatal(err)
		}
	}
	req := ok
	req.MaxMinutes = 1
	if _, err := r.m.SubmitTrain(r.lew, req); err == nil || !strings.Contains(err.Error(), "GPU minutes") {
		t.Errorf("over minutes: %v", err)
	}
	// a paused user cannot submit
	if err := r.m.PauseUser(r.netra.UserID, true); err != nil {
		t.Fatal(err)
	}
	r.upload(r.netra, "n1")
	if _, err := r.m.SubmitTrain(r.netra, TrainRequest{Recipe: "rfdetr-seg", Dataset: "n1", Model: "m"}); err == nil {
		t.Error("paused user submitted")
	}
}

func TestVRAMAdmissionQueuesAndCancelFreesTheCard(t *testing.T) {
	run := newFakeRunner()
	run.hold = true
	r := newMRig(t, testConfig(t), run) // budget 12227-3000 = 9227 MiB
	r.upload(r.lew, "d")
	r.upload(r.netra, "d")
	a, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m", VRAMMiB: 6000})
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(r.lew, a.ID, "running")
	b, err := r.m.SubmitTrain(r.netra, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m", VRAMMiB: 6000})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got, _ := r.m.Task(r.netra, b.ID); got.State != "queued" {
		t.Fatalf("b %s, want queued while a holds 6000 of 9227 MiB", got.State)
	}
	st := r.m.SchedStatus()
	if st.BudgetMiB != 9227 || st.ReservedMiB != 6000 || st.Queued != 1 || st.Running != 1 {
		t.Errorf("sched %+v", st)
	}
	// users see and cancel only their own tasks
	if _, err := r.m.Task(r.netra, a.ID); err == nil {
		t.Error("netra sees lew's job")
	}
	if err := r.m.Cancel(r.netra, a.ID); err == nil {
		t.Error("netra cancelled lew's job")
	}
	if n := len(r.m.Tasks(r.netra, "train")); n != 1 {
		t.Errorf("netra lists %d jobs", n)
	}
	if n := len(r.m.Tasks(r.admin, "train")); n != 2 {
		t.Errorf("admin lists %d jobs", n)
	}
	// the admin stops lew's job; netra's starts
	if err := r.m.Cancel(r.admin, a.ID); err != nil {
		t.Fatal(err)
	}
	if got := r.waitState(r.lew, a.ID, "cancelled"); !strings.Contains(got.Error, "admin") {
		t.Errorf("cancel reason %q", got.Error)
	}
	r.waitState(r.netra, b.ID, "running")
	if u := r.m.Usage(r.lew.UserID); u.ReservedMinutes != 0 {
		t.Errorf("lew still holds %d minutes", u.ReservedMinutes)
	}
}

func TestWatchdogStopsTheNewestTaskWhenTheCardIsFull(t *testing.T) {
	run := newFakeRunner()
	run.hold = true
	r := newMRig(t, testConfig(t), run)
	r.upload(r.lew, "d")
	a, _ := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m", VRAMMiB: 3000})
	r.waitState(r.lew, a.ID, "running")
	time.Sleep(10 * time.Millisecond)
	b, _ := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m", VRAMMiB: 3000})
	r.waitState(r.lew, b.ID, "running")

	r.m.checkVRAM(context.Background()) // 1200 of 12227 used: nothing happens
	if got, _ := r.m.Task(r.lew, b.ID); got.State != "running" {
		t.Fatalf("b %s", got.State)
	}
	r.gpu.setUsed(12100)
	r.m.checkVRAM(context.Background())
	if got := r.waitState(r.lew, b.ID, "failed"); !strings.Contains(got.Error, "watchdog") {
		t.Errorf("b error %q", got.Error)
	}
	if got, _ := r.m.Task(r.lew, a.ID); got.State != "running" {
		t.Errorf("older job a %s, want running", got.State)
	}
}

func TestTimeLimitAndFailures(t *testing.T) {
	cfg := testConfig(t)
	cfg.Minute = 20 * time.Millisecond
	run := newFakeRunner()
	run.hold = true
	r := newMRig(t, cfg, run)
	r.upload(r.lew, "d")
	a, _ := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m", MaxMinutes: 1})
	if got := r.waitState(r.lew, a.ID, "failed"); !strings.Contains(got.Error, "time limit") {
		t.Errorf("error %q", got.Error)
	}
	run.hold = false
	run.fail = errors.New("container exited with code 1")
	b, _ := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m"})
	if got := r.waitState(r.lew, b.ID, "failed"); !strings.Contains(got.Error, "code 1") {
		t.Errorf("error %q", got.Error)
	}
	if len(r.m.Models(r.lew, "")) != 0 {
		t.Error("failed jobs registered a model")
	}
}

func TestDeployServesOnASocketAndStopsAtTTL(t *testing.T) {
	cfg := testConfig(t)
	cfg.Minute = 300 * time.Millisecond
	r := newMRig(t, cfg, newFakeRunner())
	r.upload(r.netra, "d")
	j, _ := r.m.SubmitTrain(r.netra, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "flare-seg"})
	r.waitState(r.netra, j.ID, "succeeded")

	if _, err := r.m.CreateDeploy(r.lew, DeployRequest{Model: "flare-seg"}); err == nil {
		t.Error("lew deployed netra's model")
	}
	d, err := r.m.CreateDeploy(r.netra, DeployRequest{Model: "flare-seg", VRAMMiB: 2048, TTLMinutes: 1})
	if err != nil {
		t.Fatal(err)
	}
	got := r.waitState(r.netra, d.ID, "running")
	deadline := time.Now().Add(2 * time.Second)
	for !got.Ready && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		got, _ = r.m.Task(r.netra, d.ID)
	}
	if !got.Ready || got.ModelVersion != 1 {
		t.Fatalf("deploy %+v", got)
	}
	s := r.run.spec(1)
	if m, ok := mountOf(s, "/model"); !ok || m.RW || !strings.Contains(m.Host, j.ID) {
		t.Errorf("/model mount %+v", m)
	}
	sock, err := r.m.DeploySocket(r.netra, d.ID)
	if err != nil || !strings.HasSuffix(sock, "serve.sock") {
		t.Fatalf("socket %q %v", sock, err)
	}
	if _, err := r.m.DeploySocket(r.lew, d.ID); err == nil {
		t.Error("lew reached netra's deploy")
	}
	if got := r.waitState(r.netra, d.ID, "expired"); got.EndedAt.IsZero() {
		t.Errorf("expired deploy %+v", got)
	}
}

func TestRestartMarksRunningTasksLostAndKeepsTheQueue(t *testing.T) {
	cfg := testConfig(t)
	run := newFakeRunner()
	run.hold = true
	r := newMRig(t, cfg, run)
	r.upload(r.lew, "d")
	a, _ := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m", VRAMMiB: 6000})
	r.waitState(r.lew, a.ID, "running")
	b, _ := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m", VRAMMiB: 2000})
	r.waitState(r.lew, b.ID, "running")

	// simulate a crash: write the state as it was while running, then reopen
	raw, err := os.ReadFile(cfg.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	r.stop()
	os.WriteFile(cfg.StatePath, raw, 0o600)
	r.start()
	if got, _ := r.m.Task(r.lew, a.ID); got.State != "lost" {
		t.Errorf("after restart a is %s", got.State)
	}
	if len(run.removed) < 2 || run.removed[0] != "gpunode-"+a.ID {
		t.Errorf("leftover containers removed: %v", run.removed)
	}
}

func TestPauseByNameStopsTheUsersTasks(t *testing.T) {
	run := newFakeRunner()
	run.hold = true
	r := newMRig(t, testConfig(t), run)
	r.upload(r.lew, "d")
	a, _ := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m"})
	r.waitState(r.lew, a.ID, "running")
	if err := r.m.PauseUser("lew", true); err != nil {
		t.Fatal(err)
	}
	if got := r.waitState(r.lew, a.ID, "cancelled"); !strings.Contains(got.Error, "paused") {
		t.Errorf("error %q", got.Error)
	}
}

// symlinkRunner writes result.json as a link to a file outside the job's out dir.
type symlinkRunner struct {
	fakeRunner
	target string
}

func (s *symlinkRunner) Run(ctx context.Context, spec RunSpec, log io.Writer) error {
	out, _ := mountOf(spec, "/out")
	os.WriteFile(filepath.Join(out.Host, "model.pth"), []byte("w"), 0o600)
	return os.Symlink(s.target, filepath.Join(out.Host, "result.json"))
}

func TestJobOutputCannotPointOutsideItsDirectory(t *testing.T) {
	cfg := testConfig(t)
	secret := filepath.Join(t.TempDir(), "secret.json")
	os.WriteFile(secret, []byte(`{"recipe":"rfdetr-seg","classes":["leaked"],"metrics":{}}`), 0o600)
	st, _ := OpenStore(filepath.Join(t.TempDir(), "tokens.json"))
	_, u, _ := st.AddUser("lew")
	gm, vr := 60, 8000
	st.SetQuota(u.ID, QuotaChange{GPUMinutes: &gm, VRAMMiB: &vr})
	r := &mrig{t: t, st: st, cfg: cfg, run: newFakeRunner(), gpu: &mutGPU{st: GPUStatus{MemoryTotalMiB: 12227}}}
	r.lew = Identity{Role: RoleUser, UserID: u.ID, Name: "lew"}
	m, err := NewManager(cfg, st, r.gpu, &symlinkRunner{target: secret})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); m.Wait() }()
	m.Start(ctx)
	r.m = m
	r.upload(r.lew, "d")
	tk, _ := m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m"})
	if got := r.waitState(r.lew, tk.ID, "succeeded", "failed"); got.State != "failed" {
		t.Fatalf("job with a symlinked result.json: %+v, models %+v", got, m.Models(r.lew, ""))
	}
}

func TestSubmitIsRefusedWhenTheDiskIsLow(t *testing.T) {
	cfg := testConfig(t)
	r := newMRig(t, cfg, newFakeRunner())
	r.upload(r.lew, "d")
	r.m.cfg.DiskMinBytes = 1 << 62
	if _, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m"}); err == nil || !strings.Contains(err.Error(), "disk") {
		t.Fatalf("submit on a full disk: %v", err)
	}
}

func TestAbandonedUploadsCountTowardTheUsersSpace(t *testing.T) {
	cfg := testConfig(t)
	cfg.UserDatasetBytes = 1000
	r := newMRig(t, cfg, newFakeRunner())
	if _, err := r.m.UploadChunk(r.lew, "a", 0, make([]byte, 700), false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.UploadChunk(r.lew, "b", 0, make([]byte, 700), false); err == nil {
		t.Fatal("a second partial upload passed the user's space")
	}
}

// waitReady waits until a deploy answers, so its container has been started.
func (r *mrig) waitReady(id Identity, taskID string) {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !r.waitState(id, taskID, "running").Ready {
		if time.Now().After(deadline) {
			r.t.Fatalf("deploy %s never became ready", taskID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTrainPicksTheRecipeVersionAndDeploysServeWithIt(t *testing.T) {
	run := newFakeRunner()
	r := newMRig(t, testConfig(t), run)
	r.upload(r.lew, "d")
	const v1, v2, v3 = "localhost/gpunode/rfdetr-seg:1", "localhost/gpunode/rfdetr-seg:2", "localhost/gpunode/rfdetr-seg:3"
	for i, c := range []struct {
		ask, want int
		image     string
	}{{0, 3, v3}, {1, 1, v1}, {2, 2, v2}} {
		j, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", RecipeVersion: c.ask, Dataset: "d", Model: "m"})
		if err != nil {
			t.Fatalf("recipe_version %d: %v", c.ask, err)
		}
		if got := r.waitState(r.lew, j.ID, "succeeded"); got.RecipeVersion != c.want {
			t.Errorf("recipe_version %d: job has version %d, want %d", c.ask, got.RecipeVersion, c.want)
		}
		if got := run.spec(i).Image; got != c.image {
			t.Errorf("recipe_version %d trained with %s, want %s", c.ask, got, c.image)
		}
	}
	for i, image := range []string{v3, v1, v2} { // model versions 1, 2, 3
		d, err := r.m.CreateDeploy(r.lew, DeployRequest{Model: "m", Version: i + 1, VRAMMiB: 1024})
		if err != nil {
			t.Fatal(err)
		}
		r.waitReady(r.lew, d.ID)
		if got := run.spec(3 + i).Image; got != image {
			t.Errorf("model version %d is served with %s, want %s, which trained it", i+1, got, image)
		}
	}
	for _, v := range []int{-1, 4} {
		if _, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", RecipeVersion: v, Dataset: "d", Model: "m"}); err == nil {
			t.Errorf("recipe_version %d accepted", v)
		}
	}
}

// State written before recipes had versions: everything in it is version 1.
func TestModelsFromBeforeRecipeVersionsStillDeployWithVersion1(t *testing.T) {
	cfg := testConfig(t)
	run := newFakeRunner()
	r := newMRig(t, cfg, run)
	r.upload(r.lew, "d")
	j, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", RecipeVersion: 1, Dataset: "d", Model: "old"})
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(r.lew, j.ID, "succeeded")
	r.stop()
	raw, err := os.ReadFile(cfg.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	stripped := strings.ReplaceAll(string(raw), `"recipeVersion": 1,`, "")
	if stripped == string(raw) || strings.Contains(stripped, "recipeVersion") {
		t.Fatalf("could not turn the state into an old one:\n%s", raw)
	}
	if err := os.WriteFile(cfg.StatePath, []byte(stripped), 0o600); err != nil {
		t.Fatal(err)
	}
	r.start()
	if got := r.m.Models(r.lew, "old"); len(got) != 1 || got[0].RecipeVersion != 1 {
		t.Errorf("models after restart %+v", got)
	}
	d, err := r.m.CreateDeploy(r.lew, DeployRequest{Model: "old"})
	if err != nil {
		t.Fatal(err)
	}
	r.waitReady(r.lew, d.ID)
	if got := run.spec(1).Image; got != "localhost/gpunode/rfdetr-seg:1" {
		t.Errorf("old model served with %s", got)
	}
}

// Recipe version 1 knows no partial labels and would train them as background.
func TestPartialLabelsNeedRecipeVersion2(t *testing.T) {
	r := newMRig(t, testConfig(t), newFakeRunner())
	b, err := os.ReadFile(writeZip(t, cocoWith(`{"images":[{"id":1,"file_name":"a.jpg","width":8,"height":6,"not_exhaustive_category_ids":[4]}],`+
		partialCats+`,"annotations":[]}`)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.UploadChunk(r.lew, "part", 0, b, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", RecipeVersion: 1, Dataset: "part", Model: "m"}); err == nil || !strings.Contains(err.Error(), "recipe_version 2") {
		t.Errorf("version 1 on partial labels: %v", err)
	}
	if _, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "part", Model: "m"}); err != nil {
		t.Errorf("latest version on partial labels: %v", err)
	}
}

func TestSelectClassesPickTheCheckpoint(t *testing.T) {
	r := newMRig(t, testConfig(t), newFakeRunner())
	r.upload(r.lew, "d") // classes flare_stack, smoke
	r.run.result = `{"recipe":"rfdetr-seg","size":"nano","classes":["flare_stack","smoke"],"best_epoch":4,
"metrics":{"val/ema_segm_mAP_50_95":0.3},"class_ap":{"flare_stack":{"box":0.6,"mask":0.5},"smoke":{"box":0.25}}}`
	j, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", Dataset: "d", Model: "m",
		Params: TrainParams{SelectClasses: []string{"smoke"}}})
	if err != nil {
		t.Fatal(err)
	}
	done := r.waitState(r.lew, j.ID, "succeeded", "failed")
	if args := r.run.spec(0).Args; !slices.Contains(args, "--select-class=smoke") {
		t.Errorf("argv %q does not carry the class", args)
	}
	if ap := done.ClassAP["flare_stack"]; ap.Box == nil || *ap.Box != 0.6 || ap.Mask == nil || *ap.Mask != 0.5 {
		t.Errorf("job class AP %+v", done.ClassAP)
	}
	r.stop()
	r.start() // the registry keeps them
	md := r.m.Models(r.lew, "m")[0]
	if md.BestEpoch == nil || *md.BestEpoch != 4 || !slices.Equal(md.SelectClasses, []string{"smoke"}) {
		t.Errorf("model %+v", md)
	}
	if ap := md.ClassAP["smoke"]; ap.Box == nil || *ap.Box != 0.25 || ap.Mask != nil {
		t.Errorf("smoke has no mask AP in valid, so it must be absent, not 0: %+v", ap)
	}
}

func TestSelectClassesAreCheckedAtSubmit(t *testing.T) {
	r := newMRig(t, testConfig(t), newFakeRunner())
	r.upload(r.lew, "d") // classes flare_stack, smoke
	for name, c := range map[string]struct {
		version int
		sel     []string
		want    string
	}{
		"unknown class":   {0, []string{"smoke", "flame"}, `no class "flame"`},
		"wrong case":      {0, []string{"Smoke"}, `no class "Smoke"`},
		"looks like argv": {0, []string{"--out=/data"}, "no class"},
		"empty name":      {0, []string{""}, "no class"},
		"given twice":     {0, []string{"smoke", "smoke"}, "twice"},
		"older recipe":    {2, []string{"smoke"}, "recipe_version 3"},
	} {
		_, err := r.m.SubmitTrain(r.lew, TrainRequest{Recipe: "rfdetr-seg", RecipeVersion: c.version, Dataset: "d", Model: "m",
			Params: TrainParams{SelectClasses: c.sel}})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", name, err, c.want)
		}
	}
	if jobs := r.m.Tasks(r.lew, "train"); len(jobs) != 0 {
		t.Errorf("refused jobs were queued: %+v", jobs)
	}
}
