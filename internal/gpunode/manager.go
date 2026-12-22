package gpunode

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Config sets where the manager keeps files and how much it hands out.
type Config struct {
	WorkDir    string // per-user workspaces: datasets, jobs, deploy logs
	SockDir    string // deploy sockets; kept short (unix socket path limit)
	StatePath  string // jobs, deploys, models, datasets, usage
	ReserveMiB int    // VRAM kept for the box's own services (Kokoro, flare node, Windows)
	GuardMiB   int    // the watchdog acts when the card has less than this free
	MemoryMiB  int    // RAM per container
	CPUs       int    // CPUs per container

	Minute     time.Duration // one quota minute (tests shorten it)
	PollEvery  time.Duration // deploy readiness poll
	WatchEvery time.Duration

	Limits           datasetLimits
	MaxUploadBytes   int64 // one dataset zip
	UserDatasetBytes int64 // all of one user's datasets and uploads
	DiskPath         string
	DiskMinBytes     uint64 // refuse uploads when DiskPath has less free

	// DatasetRoots are the directories on the box under which the admin may
	// register a server dataset (dataset_register). None: the tool refuses.
	DatasetRoots []string
}

// Task is one training job or one deploy.
type Task struct {
	ID            string      `json:"id"`
	Kind          string      `json:"kind"` // train | deploy
	UserID        string      `json:"userId"`
	UserName      string      `json:"user"`
	State         string      `json:"state"` // queued running succeeded failed cancelled expired interrupted lost
	Error         string      `json:"error,omitempty"`
	Recipe        string      `json:"recipe"`
	RecipeVersion int         `json:"recipeVersion"` // picks the image; state from before versions has none (= 1)
	Dataset       string      `json:"dataset,omitempty"`
	Model         string      `json:"model"`
	Params        TrainParams `json:"params,omitzero"`
	BaseVersion   int         `json:"baseVersion,omitempty"`
	BaseModel     string      `json:"baseModel,omitempty"`
	// ModelVersion is the version a train job produced, or the one a deploy serves.
	ModelVersion int `json:"modelVersion,omitempty"`
	// ClassAP is the validation AP per class of the model a train job produced.
	ClassAP     map[string]ClassAP `json:"classAP,omitempty"`
	BaseJobID   string             `json:"-"`
	ModelJobID  string             `json:"-"`
	VRAMMiB     int                `json:"vramMiB"`
	MaxMinutes  int                `json:"maxMinutes"`
	Ready       bool               `json:"ready,omitempty"`
	Images      int                `json:"images,omitempty"`
	SubmittedAt time.Time          `json:"submittedAt"`
	StartedAt   time.Time          `json:"startedAt,omitzero"`
	EndedAt     time.Time          `json:"endedAt,omitzero"`
}

func (t *Task) active() bool { return t.State == "queued" || t.State == "running" }

// persisted copy of the unexported job ids
type taskFile struct {
	Task
	BaseJobID  string `json:"baseJobId,omitempty"`
	ModelJobID string `json:"modelJobId,omitempty"`
}

// ClassAP is one class's validation AP (IoU 0.50:0.95) by box and by mask. A
// value is absent when the validation set has nothing to measure it on.
type ClassAP struct {
	Box  *float64 `json:"box,omitempty"`
	Mask *float64 `json:"mask,omitempty"`
}

// Model is one registered version: the output of a succeeded train job.
type Model struct {
	UserID        string             `json:"userId"`
	UserName      string             `json:"user"`
	Name          string             `json:"name"`
	Version       int                `json:"version"`
	JobID         string             `json:"jobId"`
	Recipe        string             `json:"recipe"`
	RecipeVersion int                `json:"recipeVersion"` // trained it, and serves it
	Size          string             `json:"size"`
	Resolution    int                `json:"resolution,omitempty"`
	Classes       []string           `json:"classes"`
	Metrics       map[string]float64 `json:"metrics"`
	ClassAP       map[string]ClassAP `json:"classAP,omitempty"`       // since recipe version 3
	SelectClasses []string           `json:"selectClasses,omitempty"` // picked the checkpoint; none = all classes
	BestEpoch     *int               `json:"bestEpoch,omitempty"`     // the epoch of the checkpoint, from 0
	CreatedAt     time.Time          `json:"createdAt"`
}

// Dataset is one unpacked upload in a user's workspace, or a directory on
// the box the admin registered (Path set; mounted read-only, never deleted).
type Dataset struct {
	UserID   string `json:"userId"`
	UserName string `json:"user"`
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	DatasetInfo
	CreatedAt time.Time `json:"createdAt"`
}

// Usage is what a user has spent; minutes settle when a task ends.
type Usage struct {
	GPUSeconds float64 `json:"gpuSeconds"`
	Images     int     `json:"images"`
}

type stateFile struct {
	Tasks    []taskFile        `json:"tasks"`
	Models   []Model           `json:"models"`
	Datasets []Dataset         `json:"datasets"`
	Usage    map[string]*Usage `json:"usage"`
}

type stopReason struct{ state, msg string }

// Manager queues tasks, admits them against the VRAM budget and each user's
// quota, runs them through a Runner, and keeps the registry and the ledger.
type Manager struct {
	cfg   Config
	store *Store
	gpu   GPU
	run   Runner

	mu        sync.Mutex
	ctx       context.Context
	wg        sync.WaitGroup
	totalMiB  int
	tasks     []*Task
	models    []Model
	datasets  []Dataset
	usage     map[string]*Usage
	cancels   map[string]context.CancelFunc
	reasons   map[string]stopReason
	uploading map[string]bool
	roots     []string // DatasetRoots with symlinks resolved
}

const maxLogBytes = 20 << 20

// NewManager loads the state file. Tasks that were running when gpunode last
// stopped are marked lost and their containers removed; queued tasks stay queued.
func NewManager(cfg Config, store *Store, gpu GPU, run Runner) (*Manager, error) {
	if cfg.Minute == 0 {
		cfg.Minute = time.Minute
	}
	if cfg.PollEvery == 0 {
		cfg.PollEvery = 2 * time.Second
	}
	if cfg.WatchEvery == 0 {
		cfg.WatchEvery = 15 * time.Second
	}
	st, err := gpu.Status(context.Background())
	if err != nil {
		return nil, fmt.Errorf("read the GPU: %w", err)
	}
	m := &Manager{cfg: cfg, store: store, gpu: gpu, run: run, totalMiB: st.MemoryTotalMiB,
		usage: map[string]*Usage{}, cancels: map[string]context.CancelFunc{},
		reasons: map[string]stopReason{}, uploading: map[string]bool{}}
	for _, r := range cfg.DatasetRoots {
		real, err := resolveDir(r)
		if err != nil {
			return nil, fmt.Errorf("dataset root: %w", err)
		}
		m.roots = append(m.roots, real)
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) load() error {
	b, err := os.ReadFile(m.cfg.StatePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var sf stateFile
	if err := json.Unmarshal(b, &sf); err != nil {
		return fmt.Errorf("parse %s: %w", m.cfg.StatePath, err)
	}
	fi, _ := os.Stat(m.cfg.StatePath)
	m.models, m.datasets = sf.Models, sf.Datasets
	for i := range m.models {
		m.models[i].RecipeVersion = max(m.models[i].RecipeVersion, 1)
	}
	if sf.Usage != nil {
		m.usage = sf.Usage
	}
	for _, tf := range sf.Tasks {
		t := tf.Task
		t.BaseJobID, t.ModelJobID = tf.BaseJobID, tf.ModelJobID
		t.RecipeVersion = max(t.RecipeVersion, 1)
		if t.State == "running" {
			// it ran until at least the last save; charge that much
			t.State, t.Error, t.EndedAt, t.Ready = "lost", "gpunode restarted while this ran", fi.ModTime().UTC(), false
			m.charge(&t)
			_ = m.run.Remove(context.Background(), containerName(t.ID))
			os.RemoveAll(m.sockDir(t.ID))
		}
		m.tasks = append(m.tasks, &t)
	}
	return m.saveLocked()
}

// Start runs queued tasks and the VRAM watchdog until ctx ends; then running
// tasks are stopped. Wait blocks until they are.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.kickLocked()
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		tick := time.NewTicker(m.cfg.WatchEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				m.checkVRAM(ctx)
			}
		}
	}()
}

func (m *Manager) Wait() { m.wg.Wait() }

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func containerName(taskID string) string { return "gpunode-" + taskID }

func (m *Manager) userDir(userID string, parts ...string) string {
	return filepath.Join(append([]string{m.cfg.WorkDir, userID}, parts...)...)
}

func (m *Manager) jobOut(userID, jobID string) string { return m.userDir(userID, "jobs", jobID, "out") }

func (m *Manager) logPath(t *Task) string {
	dir := "jobs"
	if t.Kind == "deploy" {
		dir = "deploys"
	}
	return m.userDir(t.UserID, dir, t.ID, "log.txt")
}

func (m *Manager) sockDir(taskID string) string { return filepath.Join(m.cfg.SockDir, taskID) }

// AdminWorkspace is the user id of the admin's own workspace. User ids start
// with "u-", so it cannot clash with one.
const AdminWorkspace = "admin"

// workspace returns id with UserID set to the workspace it works in: a
// user's own, or AdminWorkspace for the admin.
func workspace(id Identity) (Identity, error) {
	switch {
	case id.Role == RoleAdmin:
		id.UserID = AdminWorkspace
		return id, nil
	case id.Role == RoleUser && id.UserID != "":
		return id, nil
	}
	return id, errors.New("this token has no workspace")
}

// ---- datasets ----

// UploadState reports an upload in progress or the dataset it became.
type UploadState struct {
	Name     string   `json:"name"`
	Received int64    `json:"received"`
	Dataset  *Dataset `json:"dataset,omitempty"`
}

// UploadChunk appends data at offset to the user's upload of a dataset zip.
// The offset must equal what was received so far, so a client can resume.
// With done, the zip is checked and unpacked into the workspace.
func (m *Manager) UploadChunk(id Identity, name string, offset int64, data []byte, done bool) (UploadState, error) {
	id, err := workspace(id)
	if err != nil {
		return UploadState{}, err
	}
	if !nameRE.MatchString(name) {
		return UploadState{}, fmt.Errorf("dataset name %q: use 1-40 of a-z 0-9 . _ -", name)
	}
	key := id.UserID + "/" + name
	m.mu.Lock()
	if m.findDataset(id.UserID, name) != nil {
		m.mu.Unlock()
		return UploadState{}, fmt.Errorf("dataset %q exists; delete it or pick a new name", name)
	}
	if m.uploading[key] {
		m.mu.Unlock()
		return UploadState{}, fmt.Errorf("dataset %q is being written by another call", name)
	}
	m.uploading[key] = true
	used := m.datasetBytesLocked(id.UserID)
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.uploading, key)
		m.mu.Unlock()
	}()

	if err := m.checkDisk(); err != nil {
		return UploadState{}, err
	}
	up := m.userDir(id.UserID, "uploads")
	used += partialUploads(up, name+".zip")
	if err := os.MkdirAll(up, 0o700); err != nil {
		return UploadState{}, err
	}
	zipPath := filepath.Join(up, name+".zip")
	f, err := os.OpenFile(zipPath, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return UploadState{}, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return UploadState{}, err
	}
	have := fi.Size()
	if offset != have {
		f.Close()
		return UploadState{Name: name, Received: have}, fmt.Errorf("offset %d: the server has %d bytes of %q; send from there", offset, have, name)
	}
	if have+int64(len(data)) > m.cfg.MaxUploadBytes {
		f.Close()
		return UploadState{}, fmt.Errorf("a dataset zip may be at most %d MB", m.cfg.MaxUploadBytes>>20)
	}
	if used+have+int64(len(data)) > m.cfg.UserDatasetBytes {
		f.Close()
		return UploadState{}, fmt.Errorf("your datasets would pass %d MB; delete one first", m.cfg.UserDatasetBytes>>20)
	}
	if _, err := f.WriteAt(data, have); err != nil {
		f.Close()
		return UploadState{}, err
	}
	if err := f.Close(); err != nil {
		return UploadState{}, err
	}
	st := UploadState{Name: name, Received: have + int64(len(data))}
	if !done {
		return st, nil
	}
	dest := m.userDir(id.UserID, "datasets", name)
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return st, err
	}
	lim := m.cfg.Limits
	if room := m.cfg.UserDatasetBytes - used; room < lim.MaxBytes {
		lim.MaxBytes = room
	}
	info, err := extractDataset(zipPath, dest, lim)
	os.Remove(zipPath) // a bad zip is not kept; the user uploads again from 0
	if err != nil {
		return UploadState{Name: name}, fmt.Errorf("dataset %q rejected: %w", name, err)
	}
	ds := Dataset{UserID: id.UserID, UserName: id.Name, Name: name, DatasetInfo: info, CreatedAt: time.Now().UTC()}
	m.mu.Lock()
	m.datasets = append(m.datasets, ds)
	err = m.saveLocked()
	m.mu.Unlock()
	st.Dataset = &ds
	return st, err
}

func (m *Manager) checkDisk() error {
	if free, err := diskFree(m.cfg.DiskPath); err != nil || free < m.cfg.DiskMinBytes {
		return fmt.Errorf("the box is low on disk (%d GB free at %s); ask the admin", free>>30, m.cfg.DiskPath)
	}
	return nil
}

// partialUploads is the size of a user's unfinished uploads other than skip.
func partialUploads(dir, skip string) int64 {
	var n int64
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if fi, err := e.Info(); err == nil && e.Name() != skip && fi.Mode().IsRegular() {
			n += fi.Size()
		}
	}
	return n
}

func diskFree(path string) (uint64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return 0, err
	}
	return s.Bavail * uint64(s.Bsize), nil
}

func (m *Manager) findDataset(userID, name string) *Dataset {
	for i := range m.datasets {
		if m.datasets[i].UserID == userID && m.datasets[i].Name == name {
			return &m.datasets[i]
		}
	}
	return nil
}

func (m *Manager) datasetBytesLocked(userID string) int64 {
	var n int64
	for _, d := range m.datasets {
		if d.UserID == userID {
			n += d.Bytes
		}
	}
	return n
}

// Datasets lists the caller's datasets (every user's for the admin).
func (m *Manager) Datasets(id Identity) []Dataset {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Dataset
	for _, d := range m.datasets {
		if id.Role == RoleAdmin || d.UserID == id.UserID {
			out = append(out, d)
		}
	}
	return out
}

// DeleteDataset removes one of the caller's datasets unless a queued or
// running job uses it.
func (m *Manager) DeleteDataset(id Identity, name string) error {
	id, err := workspace(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.findDataset(id.UserID, name)
	if d == nil {
		return fmt.Errorf("no dataset %q", name)
	}
	for _, t := range m.tasks {
		if t.active() && t.UserID == id.UserID && t.Dataset == name {
			return fmt.Errorf("job %s uses dataset %q", t.ID, name)
		}
	}
	if d.Path == "" { // a server dataset is only unregistered; its files are not gpunode's
		if err := os.RemoveAll(m.userDir(id.UserID, "datasets", name)); err != nil {
			return err
		}
	}
	m.datasets = slices.DeleteFunc(m.datasets, func(d Dataset) bool { return d.UserID == id.UserID && d.Name == name })
	return m.saveLocked()
}

// ---- submit ----

// TrainRequest is what train_submit accepts. RecipeVersion 0 means the latest.
type TrainRequest struct {
	Recipe        string      `json:"recipe"`
	RecipeVersion int         `json:"recipe_version"`
	Dataset       string      `json:"dataset"`
	Model         string      `json:"model"`
	VRAMMiB       int         `json:"vram_mib"`
	MaxMinutes    int         `json:"max_minutes"`
	BaseModel     string      `json:"base_model"`
	BaseVersion   int         `json:"base_version"`
	Params        TrainParams `json:"params"`
}

// DeployRequest is what deploy_create accepts. Version 0 means the latest.
type DeployRequest struct {
	Model      string `json:"model"`
	Version    int    `json:"version"`
	VRAMMiB    int    `json:"vram_mib"`
	TTLMinutes int    `json:"ttl_minutes"`
}

// admitLocked checks quota for a new task of vram MiB and minutes.
func (m *Manager) admitLocked(id Identity, vram, minutes int) error {
	q, ok := m.store.Quota(id.UserID)
	if !ok {
		return errors.New("unknown user")
	}
	if q.Paused {
		return errors.New("your account is paused by the admin")
	}
	budget := m.totalMiB - m.cfg.ReserveMiB
	if vram < 256 || vram > budget {
		return fmt.Errorf("vram_mib %d: allowed 256-%d on this card", vram, budget)
	}
	if vram > q.VRAMMiB {
		return fmt.Errorf("vram_mib %d is over your VRAM cap of %d MiB", vram, q.VRAMMiB)
	}
	u := m.usageLocked(id.UserID)
	if u.GPUMinutesUsed+float64(u.ReservedMinutes+minutes) > float64(q.GPUMinutes) {
		return fmt.Errorf("not enough GPU minutes: quota %d, used %.1f, held by queued/running tasks %d, asked %d",
			q.GPUMinutes, u.GPUMinutesUsed, u.ReservedMinutes, minutes)
	}
	return nil
}

func (m *Manager) findModel(userID, name string, version int) *Model {
	var best *Model
	for i := range m.models {
		md := &m.models[i]
		if md.UserID != userID || md.Name != name {
			continue
		}
		if version == md.Version || (version == 0 && (best == nil || md.Version > best.Version)) {
			best = md
		}
	}
	return best
}

// SubmitTrain queues a training job from a fixed recipe.
func (m *Manager) SubmitTrain(id Identity, req TrainRequest) (Task, error) {
	id, err := workspace(id)
	if err != nil {
		return Task{}, err
	}
	r, ok := findRecipe(req.Recipe, req.RecipeVersion)
	if !ok {
		return Task{}, fmt.Errorf("unknown recipe %q version %d; see recipe_list", req.Recipe, req.RecipeVersion)
	}
	if !nameRE.MatchString(req.Model) {
		return Task{}, fmt.Errorf("model name %q: use 1-40 of a-z 0-9 . _ -", req.Model)
	}
	if req.VRAMMiB == 0 {
		req.VRAMMiB = r.DefaultVRAMMiB
	}
	if req.MaxMinutes == 0 {
		req.MaxMinutes = 60
	}
	if req.MaxMinutes < 1 || req.MaxMinutes > 1440 {
		return Task{}, fmt.Errorf("max_minutes %d: allowed 1-1440", req.MaxMinutes)
	}
	if err := m.checkDisk(); err != nil { // every job writes a checkpoint
		return Task{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ds := m.findDataset(id.UserID, req.Dataset)
	if ds == nil {
		return Task{}, fmt.Errorf("no dataset %q in your workspace; see dataset_list", req.Dataset)
	}
	if ds.partial() && !r.partialLabels {
		return Task{}, fmt.Errorf("dataset %q has partial labels (no_mask or not_exhaustive_category_ids), which %s version %d would train as background; use recipe_version 2",
			req.Dataset, r.Name, r.Version)
	}
	if err := m.checkServerDataLocked(id.UserID, req.Dataset); err != nil {
		return Task{}, err
	}
	t := &Task{ID: newID("j-"), Kind: "train", UserID: id.UserID, UserName: id.Name, State: "queued",
		Recipe: r.Name, RecipeVersion: r.Version, Dataset: req.Dataset, Model: req.Model, VRAMMiB: req.VRAMMiB, MaxMinutes: req.MaxMinutes,
		SubmittedAt: time.Now().UTC()}
	if req.BaseModel != "" {
		base := m.findModel(id.UserID, req.BaseModel, req.BaseVersion)
		if base == nil || base.Recipe != r.Name {
			return Task{}, fmt.Errorf("no %s model %q version %d of yours to start from", r.Name, req.BaseModel, req.BaseVersion)
		}
		if req.Params.Size == "" {
			req.Params.Size = base.Size
		}
		if req.Params.Size != base.Size {
			return Task{}, fmt.Errorf("base model is size %s; size must match", base.Size)
		}
		t.BaseModel, t.BaseVersion, t.BaseJobID = base.Name, base.Version, base.JobID
	}
	if err := r.validate(&req.Params); err != nil {
		return Task{}, err
	}
	if err := r.checkSelectClasses(req.Params.SelectClasses, ds); err != nil {
		return Task{}, err
	}
	t.Params = req.Params
	if err := m.admitLocked(id, t.VRAMMiB, t.MaxMinutes); err != nil {
		return Task{}, err
	}
	m.tasks = append(m.tasks, t)
	if err := m.saveLocked(); err != nil {
		m.tasks = m.tasks[:len(m.tasks)-1]
		return Task{}, err
	}
	m.kickLocked()
	return *t, nil
}

// CreateDeploy queues a test endpoint for one of the caller's model versions.
func (m *Manager) CreateDeploy(id Identity, req DeployRequest) (Task, error) {
	id, err := workspace(id)
	if err != nil {
		return Task{}, err
	}
	if req.VRAMMiB == 0 {
		req.VRAMMiB = 2048
	}
	if req.TTLMinutes == 0 {
		req.TTLMinutes = 60
	}
	if req.TTLMinutes < 1 || req.TTLMinutes > 480 {
		return Task{}, fmt.Errorf("ttl_minutes %d: allowed 1-480", req.TTLMinutes)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	md := m.findModel(id.UserID, req.Model, req.Version)
	if md == nil {
		return Task{}, fmt.Errorf("no model %q version %d of yours; see model_list", req.Model, req.Version)
	}
	if err := m.admitLocked(id, req.VRAMMiB, req.TTLMinutes); err != nil {
		return Task{}, err
	}
	t := &Task{ID: newID("d-"), Kind: "deploy", UserID: id.UserID, UserName: id.Name, State: "queued",
		Recipe: md.Recipe, RecipeVersion: md.RecipeVersion, Model: md.Name, ModelVersion: md.Version, ModelJobID: md.JobID,
		VRAMMiB: req.VRAMMiB, MaxMinutes: req.TTLMinutes, SubmittedAt: time.Now().UTC()}
	m.tasks = append(m.tasks, t)
	if err := m.saveLocked(); err != nil {
		m.tasks = m.tasks[:len(m.tasks)-1]
		return Task{}, err
	}
	m.kickLocked()
	return *t, nil
}

// ---- scheduling ----

// SchedStatus is the card's budget as the scheduler sees it.
type SchedStatus struct {
	TotalMiB    int `json:"totalMiB"`
	ReserveMiB  int `json:"reservedForBoxMiB"`
	BudgetMiB   int `json:"budgetMiB"`
	ReservedMiB int `json:"reservedByTasksMiB"`
	Running     int `json:"running"`
	Queued      int `json:"queued"`
}

func (m *Manager) SchedStatus() SchedStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := SchedStatus{TotalMiB: m.totalMiB, ReserveMiB: m.cfg.ReserveMiB, BudgetMiB: m.totalMiB - m.cfg.ReserveMiB}
	for _, t := range m.tasks {
		switch t.State {
		case "running":
			s.Running++
			s.ReservedMiB += t.VRAMMiB
		case "queued":
			s.Queued++
		}
	}
	return s
}

// kickLocked starts every queued task that fits, oldest first. A task that
// does not fit yet does not block smaller ones behind it.
func (m *Manager) kickLocked() {
	if m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	budget := m.totalMiB - m.cfg.ReserveMiB
	reserved, perUser := 0, map[string]int{}
	for _, t := range m.tasks {
		if t.State == "running" {
			reserved += t.VRAMMiB
			perUser[t.UserID] += t.VRAMMiB
		}
	}
	for _, t := range m.tasks {
		if t.State != "queued" {
			continue
		}
		q, ok := m.store.Quota(t.UserID)
		if !ok || q.Paused || reserved+t.VRAMMiB > budget || perUser[t.UserID]+t.VRAMMiB > q.VRAMMiB {
			continue
		}
		reserved += t.VRAMMiB
		perUser[t.UserID] += t.VRAMMiB
		m.launchLocked(t)
	}
	_ = m.saveLocked()
}

func (m *Manager) specLocked(t *Task) RunSpec {
	r, _ := findRecipe(t.Recipe, t.RecipeVersion)
	s := RunSpec{Name: containerName(t.ID), Image: r.Image, Entrypoint: "python", GPU: true,
		MemoryMiB: m.cfg.MemoryMiB, CPUs: m.cfg.CPUs,
		Env: map[string]string{"GPUNODE_VRAM_FRACTION": fmt.Sprintf("%.3f", float64(t.VRAMMiB)/float64(m.totalMiB)),
			"NO_COLOR": "1", "TERM": "dumb"}}
	if t.Kind == "train" {
		s.Args = r.trainArgs(t.Params, t.BaseJobID != "")
		data := m.userDir(t.UserID, "datasets", t.Dataset)
		if d := m.findDataset(t.UserID, t.Dataset); d != nil && d.Path != "" {
			data = d.Path
		}
		s.Mounts = []Mount{
			{Host: data, Container: "/data"},
			{Host: m.jobOut(t.UserID, t.ID), Container: "/out", RW: true},
		}
		if t.BaseJobID != "" {
			s.Mounts = append(s.Mounts, Mount{Host: filepath.Join(m.jobOut(t.UserID, t.BaseJobID), "model.pth"), Container: "/base/model.pth"})
		}
		return s
	}
	s.Args = r.serveArgs()
	s.Mounts = []Mount{
		{Host: m.jobOut(t.UserID, t.ModelJobID), Container: "/model"},
		{Host: m.sockDir(t.ID), Container: "/run/gpunode", RW: true},
	}
	return s
}

func (m *Manager) launchLocked(t *Task) {
	if t.Kind == "train" {
		if err := m.checkServerDataLocked(t.UserID, t.Dataset); err != nil {
			t.State, t.Error, t.EndedAt = "failed", err.Error(), time.Now().UTC()
			return
		}
	}
	t.State, t.StartedAt = "running", time.Now().UTC()
	ctx, cancel := context.WithTimeout(m.ctx, time.Duration(t.MaxMinutes)*m.cfg.Minute)
	m.cancels[t.ID] = cancel
	spec, logPath, kind, id := m.specLocked(t), m.logPath(t), t.Kind, t.ID
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		err := m.runOne(ctx, kind, id, spec, logPath)
		m.finish(ctx, id, err)
	}()
}

func (m *Manager) runOne(ctx context.Context, kind, id string, spec RunSpec, logPath string) error {
	for _, mt := range spec.Mounts {
		if mt.RW {
			if err := os.MkdirAll(mt.Host, 0o700); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if kind == "deploy" {
		go m.waitReady(ctx, id)
	}
	return m.run.Run(ctx, spec, &cappedWriter{w: f, left: maxLogBytes})
}

// cappedWriter stops writing after left bytes so a chatty job cannot fill the disk.
type cappedWriter struct {
	mu   sync.Mutex
	w    io.Writer
	left int64
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.left <= 0 {
		return len(p), nil
	}
	q := p
	if int64(len(q)) > c.left {
		q = q[:c.left]
	}
	n, err := c.w.Write(q)
	c.left -= int64(n)
	if err == nil && c.left <= 0 {
		_, _ = io.WriteString(c.w, "\n[gpunode] log limit reached; further output dropped\n")
	}
	return len(p), err
}

func unixClient(sock string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
}

func (m *Manager) waitReady(ctx context.Context, id string) {
	c := unixClient(filepath.Join(m.sockDir(id), "serve.sock"))
	tick := time.NewTicker(m.cfg.PollEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://deploy/health", nil)
		resp, err := c.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			m.mu.Lock()
			if t := m.findTask(id); t != nil && t.State == "running" {
				t.Ready = true
				_ = m.saveLocked()
			}
			m.mu.Unlock()
			return
		}
	}
}

func (m *Manager) findTask(id string) *Task {
	for _, t := range m.tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// charge settles a finished task's wall time into the ledger.
func (m *Manager) charge(t *Task) {
	u := m.usage[t.UserID]
	if u == nil {
		u = &Usage{}
		m.usage[t.UserID] = u
	}
	if !t.StartedAt.IsZero() && t.EndedAt.After(t.StartedAt) {
		u.GPUSeconds += t.EndedAt.Sub(t.StartedAt).Seconds()
	}
}

func (m *Manager) finish(ctx context.Context, id string, runErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.findTask(id)
	delete(m.cancels, id)
	reason, stopped := m.reasons[id]
	delete(m.reasons, id)
	t.EndedAt, t.Ready = time.Now().UTC(), false
	m.charge(t)
	if t.Kind == "deploy" {
		os.RemoveAll(m.sockDir(id))
	}
	switch {
	case stopped:
		t.State, t.Error = reason.state, reason.msg
	case errors.Is(ctx.Err(), context.DeadlineExceeded) && t.Kind == "deploy":
		t.State = "expired"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		t.State, t.Error = "failed", fmt.Sprintf("time limit of %d minutes reached", t.MaxMinutes)
	case m.ctx.Err() != nil:
		t.State, t.Error = "interrupted", "gpunode stopped"
	case runErr != nil:
		t.State, t.Error = "failed", runErr.Error()
	case t.Kind == "deploy":
		t.State, t.Error = "failed", "the serve container exited"
	default:
		if err := m.registerLocked(t); err != nil {
			t.State, t.Error = "failed", err.Error()
		} else {
			t.State = "succeeded"
		}
	}
	_ = m.saveLocked()
	m.kickLocked()
}

type trainResult struct {
	Recipe     string             `json:"recipe"`
	Size       string             `json:"size"`
	Resolution int                `json:"resolution"`
	Classes    []string           `json:"classes"`
	Metrics    map[string]float64 `json:"metrics"`
	ClassAP    map[string]ClassAP `json:"class_ap"`
	BestEpoch  *int               `json:"best_epoch"`
}

func (m *Manager) registerLocked(t *Task) error {
	// the container wrote this directory: read it through a Root so a symlink
	// cannot lead gpunode to a file outside it
	root, err := os.OpenRoot(m.jobOut(t.UserID, t.ID))
	if err != nil {
		return errors.New("the job wrote no output")
	}
	defer root.Close()
	if fi, err := root.Lstat("result.json"); err != nil || !fi.Mode().IsRegular() {
		return errors.New("the job wrote no regular result.json") // a FIFO would block here
	}
	f, err := root.Open("result.json")
	if err != nil {
		return errors.New("the job wrote no result.json inside its output")
	}
	defer f.Close()
	var res trainResult
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&res); err != nil {
		return fmt.Errorf("result.json: %w", err)
	}
	if fi, err := root.Lstat("model.pth"); err != nil || !fi.Mode().IsRegular() {
		return errors.New("the job wrote no model.pth")
	}
	if len(res.Classes) > 1000 {
		res.Classes = res.Classes[:1000]
	}
	v := 1
	if prev := m.findModel(t.UserID, t.Model, 0); prev != nil {
		v = prev.Version + 1
	}
	m.models = append(m.models, Model{UserID: t.UserID, UserName: t.UserName, Name: t.Model, Version: v, JobID: t.ID,
		Recipe: t.Recipe, RecipeVersion: t.RecipeVersion, Size: t.Params.Size, Resolution: t.Params.Resolution, Classes: res.Classes, Metrics: res.Metrics,
		ClassAP: res.ClassAP, SelectClasses: t.Params.SelectClasses, BestEpoch: res.BestEpoch, CreatedAt: time.Now().UTC()})
	t.ModelVersion, t.ClassAP = v, res.ClassAP
	return nil
}

// stopLocked ends a queued or running task with a reason.
func (m *Manager) stopLocked(t *Task, state, msg string) {
	switch t.State {
	case "queued":
		t.State, t.Error, t.EndedAt = state, msg, time.Now().UTC()
	case "running":
		m.reasons[t.ID] = stopReason{state, msg}
		m.cancels[t.ID]()
	}
}

// checkVRAM is the watchdog: when the card is nearly full, the most recently
// started task is stopped (jobs cannot be capped inside the container on WSL).
func (m *Manager) checkVRAM(ctx context.Context) {
	st, err := m.gpu.Status(ctx)
	if err != nil || st.MemoryTotalMiB == 0 || st.MemoryUsedMiB <= st.MemoryTotalMiB-m.cfg.GuardMiB {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var newest *Task
	for _, t := range m.tasks {
		if t.State == "running" && m.reasons[t.ID] == (stopReason{}) && (newest == nil || t.StartedAt.After(newest.StartedAt)) {
			newest = t
		}
	}
	if newest != nil {
		m.stopLocked(newest, "failed", fmt.Sprintf("stopped by the VRAM watchdog: card at %d of %d MiB (task reserved %d MiB)",
			st.MemoryUsedMiB, st.MemoryTotalMiB, newest.VRAMMiB))
		_ = m.saveLocked()
	}
}

// ---- queries and control ----

func visible(id Identity, t *Task) bool { return id.Role == RoleAdmin || t.UserID == id.UserID }

// Task returns one task the caller may see.
func (m *Manager) Task(id Identity, taskID string) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.findTask(taskID)
	if t == nil || !visible(id, t) {
		return Task{}, fmt.Errorf("no task %q", taskID)
	}
	return *t, nil
}

// Tasks lists the caller's tasks of a kind (everyone's for the admin), newest first.
func (m *Manager) Tasks(id Identity, kind string) []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Task
	for i := len(m.tasks) - 1; i >= 0; i-- {
		if t := m.tasks[i]; t.Kind == kind && visible(id, t) {
			out = append(out, *t)
		}
	}
	return out
}

// Cancel stops a queued or running task of the caller's (any, for the admin).
func (m *Manager) Cancel(id Identity, taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.findTask(taskID)
	if t == nil || !visible(id, t) {
		return fmt.Errorf("no task %q", taskID)
	}
	if !t.active() {
		return fmt.Errorf("task %s already %s", t.ID, t.State)
	}
	msg := "cancelled by the owner"
	if id.Role == RoleAdmin {
		msg = "stopped by the admin"
	}
	m.stopLocked(t, "cancelled", msg)
	return m.saveLocked()
}

// PauseUser blocks or unblocks a user's (by id or name) new work; pausing also stops their tasks.
func (m *Manager) PauseUser(idOrName string, paused bool) error {
	u, err := m.store.SetQuota(idOrName, QuotaChange{Paused: &paused})
	if err != nil {
		return err
	}
	userID := u.ID
	m.mu.Lock()
	defer m.mu.Unlock()
	if paused {
		for _, t := range m.tasks {
			if t.UserID == userID && t.active() {
				m.stopLocked(t, "cancelled", "the admin paused this user")
			}
		}
	}
	m.kickLocked()
	return nil
}

// Logs returns the last lines of a task's log (at most 500 lines and 256 KB).
func (m *Manager) Logs(id Identity, taskID string, lines int) (string, error) {
	t, err := m.Task(id, taskID)
	if err != nil {
		return "", err
	}
	if lines <= 0 || lines > 500 {
		lines = 100
	}
	f, err := os.Open(m.logPath(&t))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	const tail = 256 << 10
	if fi, err := f.Stat(); err == nil && fi.Size() > tail {
		_, _ = f.Seek(fi.Size()-tail, io.SeekStart)
	}
	b, err := io.ReadAll(io.LimitReader(f, tail))
	if err != nil {
		return "", err
	}
	ls := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(ls) > lines {
		ls = ls[len(ls)-lines:]
	}
	return strings.Join(ls, "\n"), nil
}

// Models lists the caller's model versions (everyone's for the admin), optionally one name.
func (m *Manager) Models(id Identity, name string) []Model {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Model
	for _, md := range m.models {
		if (id.Role == RoleAdmin || md.UserID == id.UserID) && (name == "" || md.Name == name) {
			out = append(out, md)
		}
	}
	return out
}

// UsageView is a user's quota and spend.
type UsageView struct {
	GPUMinutesUsed  float64 `json:"gpuMinutesUsed"`
	ReservedMinutes int     `json:"gpuMinutesHeld"`
	ImagesUsed      int     `json:"imagesUsed"`
	VRAMHeldMiB     int     `json:"vramHeldMiB"`
}

// Usage reports a user's spend and what their active tasks hold.
func (m *Manager) Usage(userID string) UsageView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.usageLocked(userID)
}

func (m *Manager) usageLocked(userID string) UsageView {
	var v UsageView
	if u := m.usage[userID]; u != nil {
		v.GPUMinutesUsed = u.GPUSeconds / m.cfg.Minute.Seconds()
		v.ImagesUsed = u.Images
	}
	for _, t := range m.tasks {
		if t.UserID == userID && t.active() {
			v.ReservedMinutes += t.MaxMinutes
			if t.State == "running" {
				v.VRAMHeldMiB += t.VRAMMiB
			}
		}
	}
	return v
}

// DeploySocket returns the socket of a ready deploy the caller may use, after
// checking the owner's image quota.
func (m *Manager) DeploySocket(id Identity, taskID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.findTask(taskID)
	if t == nil || t.Kind != "deploy" || !visible(id, t) {
		return "", fmt.Errorf("%w %q", errNoDeploy, taskID)
	}
	if t.State != "running" || !t.Ready {
		return "", fmt.Errorf("deploy %s is %s and not ready", t.ID, t.State)
	}
	q, _ := m.store.Quota(t.UserID)
	if q.Paused {
		return "", errors.New("the owner of this deploy is paused")
	}
	used := 0
	if u := m.usage[t.UserID]; u != nil {
		used = u.Images
	}
	if used >= q.Images {
		return "", fmt.Errorf("%w (%d)", errImageQuota, q.Images)
	}
	return filepath.Join(m.sockDir(t.ID), "serve.sock"), nil
}

// CountImage charges one prediction to a deploy's owner.
func (m *Manager) CountImage(taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.findTask(taskID)
	if t == nil {
		return
	}
	t.Images++
	u := m.usage[t.UserID]
	if u == nil {
		u = &Usage{}
		m.usage[t.UserID] = u
	}
	u.Images++
	_ = m.saveLocked()
}

func (m *Manager) saveLocked() error {
	sf := stateFile{Models: m.models, Datasets: m.datasets, Usage: m.usage}
	for _, t := range m.tasks {
		sf.Tasks = append(sf.Tasks, taskFile{Task: *t, BaseJobID: t.BaseJobID, ModelJobID: t.ModelJobID})
	}
	b, err := json.MarshalIndent(sf, "", " ")
	if err != nil {
		return err
	}
	return writeFileAtomic(m.cfg.StatePath, b)
}

func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// DefaultLimits fills the dataset limits gpunode serve uses when cfg leaves them zero.
func DefaultLimits(cfg *Config) {
	if cfg.Limits == (datasetLimits{}) {
		cfg.Limits = datasetLimits{MaxFiles: 200_000, MaxBytes: 8 << 30}
	}
	if cfg.MaxUploadBytes == 0 {
		cfg.MaxUploadBytes = 4 << 30
	}
	if cfg.UserDatasetBytes == 0 {
		cfg.UserDatasetBytes = 40 << 30
	}
}
