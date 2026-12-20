// internal/world/task_records.go
//
// Task and evidence records: one structured local record per piece of work
// the PM hands out (brief section 3.2), with the evidence that it was really
// done (section 6.1). This is NOT the orchestrator's task board
// (internal/taskstore): that store is an event log of code tasks moved by the
// orchestrator (queued, ready, running, verifying, awaitingReview...), and
// bending its state machine to the six-step evidence flow would break the
// board. A record here is plain data a person or the PM writes through the
// admin API; nothing runs it and nothing in it is ever executed.
//
// The file lives in the state directory (0600, written atomically). The
// store keeps everything in memory behind one mutex; the volume is a few
// hundred records at most.
package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	taskRecordsFile      = "task-records.json"
	maxTaskRecords       = 500
	maxEvidencePerRecord = 100
	maxRecordHistory     = 200
)

// recordsNow is the clock the records read. Tests replace it.
var recordsNow = time.Now

// Record statuses. The happy path is assigned, running, reportedDone,
// evidenceVerified, humanAccepted, delivered.
const (
	recAssigned         = "assigned"
	recRunning          = "running"
	recReportedDone     = "reportedDone"
	recEvidenceVerified = "evidenceVerified"
	recHumanAccepted    = "humanAccepted"
	recDelivered        = "delivered"
	recBlocked          = "blocked"
	recFailed           = "failed"
	recNeedsChanges     = "needsChanges"
	recRejected         = "rejected"
	recCancelled        = "cancelled"
)

// recordMoves is the whole state machine. A move that is not listed is refused.
var recordMoves = map[string][]string{
	recAssigned:         {recRunning, recBlocked, recCancelled},
	recRunning:          {recReportedDone, recBlocked, recFailed, recCancelled},
	recBlocked:          {recAssigned, recRunning, recCancelled},
	recReportedDone:     {recEvidenceVerified, recNeedsChanges, recFailed, recCancelled},
	recEvidenceVerified: {recHumanAccepted, recNeedsChanges, recRejected, recCancelled},
	recHumanAccepted:    {recDelivered, recNeedsChanges, recCancelled},
	recNeedsChanges:     {recRunning, recCancelled},
	recFailed:           {recAssigned, recCancelled},
	// delivered, rejected and cancelled are final
}

var (
	recordProviders = []string{"", "claudeCode", "codex", "antigravity", "human"}
	recordApprovals = []string{"publicDeploy", "externalPublish", "spend", "deleteData", "productionChange"}
	evidenceTypes   = []string{"code", "test", "artwork", "research", "deployment", "delivery"}
	evidenceResults = []string{"passed", "failed", "notRun", "unknown"}
)

// RecordUsage is what a task cost. A nil field is Unknown, never zero.
type RecordUsage struct {
	InputTokens  *int64   `json:"inputTokens"`
	OutputTokens *int64   `json:"outputTokens"`
	CachedTokens *int64   `json:"cachedTokens"`
	ActualCost   *float64 `json:"actualCost"`
}

// EvidenceItem is one proof. Criterion is the index into acceptanceCriteria
// it speaks for; delivery and deployment items may leave it out.
type EvidenceItem struct {
	Type       string    `json:"type"`
	Ref        string    `json:"ref"`
	Revision   string    `json:"revision"`
	Command    string    `json:"command,omitempty"`
	ExitCode   *int      `json:"exitCode"`
	Result     string    `json:"result"`
	Criterion  *int      `json:"criterion"`
	RecordedAt time.Time `json:"recordedAt"`
	By         string    `json:"by"`
}

// RecordStep is one line of a record's status history.
type RecordStep struct {
	Status string    `json:"status"`
	At     time.Time `json:"at"`
	By     string    `json:"by"`
	Note   string    `json:"note,omitempty"`
}

// TaskRecord is the contract of brief section 3.2 plus its timestamps.
type TaskRecord struct {
	TaskID              string         `json:"taskId"`
	MissionID           string         `json:"missionId"`
	Workstream          string         `json:"workstream"`
	Goal                string         `json:"goal"`
	AssignedRole        string         `json:"assignedRole"`
	PreferredProvider   string         `json:"preferredProvider"`
	Dependencies        []string       `json:"dependencies"`
	AllowedPaths        []string       `json:"allowedPaths"`
	AcceptanceCriteria  []string       `json:"acceptanceCriteria"`
	TestCommands        []string       `json:"testCommands"`
	ApprovalRequiredFor []string       `json:"approvalRequiredFor"`
	Status              string         `json:"status"`
	Evidence            []EvidenceItem `json:"evidence"`
	Usage               RecordUsage    `json:"usage"`
	HumanMinutes        *int           `json:"humanMinutes"`
	History             []RecordStep   `json:"history"`
	CreatedAt           time.Time      `json:"createdAt"`
	UpdatedAt           time.Time      `json:"updatedAt"`
	StartedAt           *time.Time     `json:"startedAt"`
	ReportedAt          *time.Time     `json:"reportedAt"`
	VerifiedAt          *time.Time     `json:"verifiedAt"`
	AcceptedAt          *time.Time     `json:"acceptedAt"`
	DeliveredAt         *time.Time     `json:"deliveredAt"`
}

// TaskRecordInput is what create accepts: the fields a person writes.
type TaskRecordInput struct {
	TaskID              string   `json:"taskId"`
	MissionID           string   `json:"missionId"`
	Workstream          string   `json:"workstream"`
	Goal                string   `json:"goal"`
	AssignedRole        string   `json:"assignedRole"`
	PreferredProvider   string   `json:"preferredProvider"`
	Dependencies        []string `json:"dependencies"`
	AllowedPaths        []string `json:"allowedPaths"`
	AcceptanceCriteria  []string `json:"acceptanceCriteria"`
	TestCommands        []string `json:"testCommands"`
	ApprovalRequiredFor []string `json:"approvalRequiredFor"`
}

// ---------- validation ----------

var (
	recordIDRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	shortWordRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	revisionRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,79}$`)
	// Obvious credentials. A record is read back by every admin tab and kept on
	// disk, so a pasted key is refused instead of stored.
	secretRE = regexp.MustCompile(`(?i)(sk-[a-z0-9_-]{16,}|gh[pousr]_[a-z0-9]{20,}|glpat-[a-z0-9_-]{16,}|AKIA[0-9A-Z]{16}|xox[baprs]-[a-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY|bearer\s+[a-z0-9._~+/=-]{20,}|(password|passwd|secret|api[_-]?key|token)=\S{6,}|"(password|passwd|secret|api[_-]?key|token)"\s*:\s*"[^"]{8,}")`)
)

func badRec(format string, a ...any) error { return ErrBadRequest(fmt.Sprintf(format, a...)) }

// recText checks one free text: length in runes, no control characters, no
// secret. oneLine also refuses line breaks.
func recText(name, s string, max int, required bool) error {
	if required && strings.TrimSpace(s) == "" {
		return badRec("%s is required", name)
	}
	if utf8.RuneCountInString(s) > max {
		return badRec("%s is longer than %d characters", name, max)
	}
	for _, r := range s {
		if r < 0x20 && r != '\n' && r != '\t' {
			return badRec("%s has a control character", name)
		}
	}
	if secretRE.MatchString(s) {
		return badRec("%s looks like it holds a secret; records never store secrets", name)
	}
	return nil
}

// recCommand checks a command line kept as text. It is never run by the
// server; the rule keeps it a single plain command anyway, so it cannot be
// copied into a shell as a chain.
func recCommand(name, s string, required bool) error {
	if err := recText(name, s, 300, required); err != nil {
		return err
	}
	if strings.ContainsAny(s, ";|&`$<>\n\r\\") {
		return badRec("%s must be one plain command (no ; | & ` $ < > or line breaks)", name)
	}
	return nil
}

func recList(name string, list []string, maxItems, maxLen int, item func(string) error) error {
	if len(list) > maxItems {
		return badRec("%s has more than %d items", name, maxItems)
	}
	for _, x := range list {
		if err := recText(name, x, maxLen, true); err != nil {
			return err
		}
		if item != nil {
			if err := item(x); err != nil {
				return err
			}
		}
	}
	return nil
}

func validRecordInput(in TaskRecordInput) error {
	if !recordIDRE.MatchString(in.TaskID) {
		return badRec("taskId must be 1-64 characters of a-z 0-9 . _ -")
	}
	if in.MissionID != "" && !recordIDRE.MatchString(in.MissionID) {
		return badRec("missionId must be 1-64 characters of a-z 0-9 . _ -")
	}
	if in.Workstream != "" && !shortWordRE.MatchString(in.Workstream) {
		return badRec("workstream must be a short word (up to 40 characters)")
	}
	if in.AssignedRole != "" && !shortWordRE.MatchString(in.AssignedRole) {
		return badRec("assignedRole must be a short word (up to 40 characters)")
	}
	if err := recText("goal", in.Goal, 500, true); err != nil {
		return err
	}
	if !slices.Contains(recordProviders, in.PreferredProvider) {
		return badRec("preferredProvider must be one of claudeCode, codex, antigravity, human")
	}
	if err := recList("dependencies", in.Dependencies, 20, 64, func(d string) error {
		if !recordIDRE.MatchString(d) || d == in.TaskID {
			return badRec("dependencies must be other taskIds")
		}
		return nil
	}); err != nil {
		return err
	}
	if err := recList("allowedPaths", in.AllowedPaths, 50, 200, func(p string) error {
		if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || slices.Contains(strings.Split(filepath.ToSlash(p), "/"), "..") {
			return badRec("allowedPaths must be relative paths inside the project")
		}
		return nil
	}); err != nil {
		return err
	}
	if err := recList("acceptanceCriteria", in.AcceptanceCriteria, 30, 500, nil); err != nil {
		return err
	}
	if len(in.TestCommands) > 20 {
		return badRec("testCommands has more than 20 items")
	}
	for _, c := range in.TestCommands {
		if err := recCommand("testCommands", c, true); err != nil {
			return err
		}
	}
	for _, a := range in.ApprovalRequiredFor {
		if !slices.Contains(recordApprovals, a) {
			return badRec("approvalRequiredFor has an unknown value")
		}
	}
	return nil
}

// normalEvidence validates one item against its record and settles its
// result: a test without an exit code is Unknown, never passed, and a result
// that contradicts the exit code is refused.
func normalEvidence(r TaskRecord, e EvidenceItem) (EvidenceItem, error) {
	if !slices.Contains(evidenceTypes, e.Type) {
		return e, badRec("evidence type must be one of %s", strings.Join(evidenceTypes, ", "))
	}
	if e.Result != "" && !slices.Contains(evidenceResults, e.Result) {
		return e, badRec("evidence result must be one of %s", strings.Join(evidenceResults, ", "))
	}
	if err := recText("evidence ref", e.Ref, 300, true); err != nil {
		return e, err
	}
	if strings.ContainsAny(e.Ref, "\n\r") {
		return e, badRec("evidence ref must be one line")
	}
	if e.Revision != "" && !revisionRE.MatchString(e.Revision) {
		return e, badRec("evidence revision must be a commit SHA, tag or build id")
	}
	if e.Command != "" {
		if err := recCommand("evidence command", e.Command, false); err != nil {
			return e, err
		}
	}
	if e.By != "" && !shortWordRE.MatchString(e.By) {
		return e, badRec("evidence by must be a short word (up to 40 characters)")
	}
	if e.ExitCode != nil && (*e.ExitCode < 0 || *e.ExitCode > 255) {
		return e, badRec("exitCode must be 0-255")
	}
	if e.Criterion == nil {
		if e.Type != "delivery" && e.Type != "deployment" {
			return e, badRec("evidence needs the acceptance criterion it speaks for")
		}
	} else if *e.Criterion < 0 || *e.Criterion >= len(r.AcceptanceCriteria) {
		return e, badRec("evidence names a criterion this task does not have")
	}
	switch {
	case e.ExitCode != nil:
		derived := "passed"
		if *e.ExitCode != 0 {
			derived = "failed"
		}
		if e.Result != "" && e.Result != derived {
			return e, badRec("result %s contradicts exit code %d", e.Result, *e.ExitCode)
		}
		e.Result = derived
	case e.Result == "":
		e.Result = "unknown"
	case e.Type == "test" && e.Result == "passed":
		e.Result = "unknown"
	}
	return e, nil
}

// unverified lists the criteria without a passed, revisioned evidence item.
func unverified(r TaskRecord) []int {
	var out []int
	for i := range r.AcceptanceCriteria {
		ok := false
		for _, e := range r.Evidence {
			if e.Criterion != nil && *e.Criterion == i && e.Result == "passed" && e.Revision != "" {
				ok = true
				break
			}
		}
		if !ok {
			out = append(out, i)
		}
	}
	return out
}

// ---------- store ----------

// The file is the truth, not the memory: the service and the local
// `aiagent records` command are two processes on one state directory. Every
// operation takes lock(), which reloads the file under an flock, so each sees
// the other's writes and a write never overwrites one it has not read.
type recordStore struct {
	path string
	mu   sync.Mutex
	recs []TaskRecord
}

// lock takes the store for one operation: the mutex for this process and an
// exclusive flock on <file>.lock for the other, then reloads the file. On an
// error the records stay as last seen and a writer must not go on; the
// returned func always releases what was taken.
func (rs *recordStore) lock() (func(), error) {
	rs.mu.Lock()
	if err := os.MkdirAll(filepath.Dir(rs.path), 0o700); err != nil {
		return rs.mu.Unlock, err
	}
	f, err := os.OpenFile(rs.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return rs.mu.Unlock, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return rs.mu.Unlock, err
	}
	release := func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		rs.mu.Unlock()
	}
	return release, rs.reload()
}

// reload reads the file into memory; the caller holds lock. A missing file
// is no records; a file that does not parse is an error, never an empty list
// that the next write would save over it.
func (rs *recordStore) reload() error {
	b, err := os.ReadFile(rs.path)
	if errors.Is(err, fs.ErrNotExist) {
		rs.recs = []TaskRecord{}
		return nil
	}
	if err != nil {
		return err
	}
	var recs []TaskRecord
	if err := json.Unmarshal(b, &recs); err != nil {
		return fmt.Errorf("%s is not valid JSON: %w", rs.path, err)
	}
	if recs == nil {
		recs = []TaskRecord{}
	}
	rs.recs = recs
	return nil
}

func recordsIO(err error) error {
	log.Printf("task records: %v", err)
	return &APIError{500, "AIAGENT_INTERNAL", "อ่านบันทึกงานไม่สำเร็จ"}
}

func newRecordStore(dir string) *recordStore {
	rs := &recordStore{path: filepath.Join(dir, taskRecordsFile), recs: []TaskRecord{}}
	b, err := os.ReadFile(rs.path)
	if err != nil {
		return rs
	}
	var recs []TaskRecord
	if err := json.Unmarshal(b, &recs); err != nil {
		// keep what was there for a person to look at, and start empty
		log.Printf("task records: %s is not valid JSON, moved to .corrupt: %v", rs.path, err)
		_ = os.Rename(rs.path, rs.path+".corrupt")
		return rs
	}
	rs.recs = recs
	return rs
}

// save writes the whole file; the caller holds lock.
func (rs *recordStore) save() error {
	b, err := json.MarshalIndent(rs.recs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(rs.path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(rs.path, append(b, '\n'), 0o600)
}

func (rs *recordStore) find(id string) int {
	return slices.IndexFunc(rs.recs, func(r TaskRecord) bool { return r.TaskID == id })
}

// commit stores r at i (or appends), saves, and rolls back when the write fails.
func (rs *recordStore) commit(i int, r TaskRecord) (TaskRecord, error) {
	r.UpdatedAt = recordsNow().UTC()
	var old *TaskRecord
	if i >= 0 {
		o := rs.recs[i]
		old = &o
		rs.recs[i] = r
	} else {
		rs.recs = append(rs.recs, r)
	}
	if err := rs.save(); err != nil {
		if old != nil {
			rs.recs[i] = *old
		} else {
			rs.recs = rs.recs[:len(rs.recs)-1]
		}
		log.Printf("task records: %v", err)
		return r, &APIError{500, "AIAGENT_INTERNAL", "บันทึกงานไม่สำเร็จ"}
	}
	return r, nil
}

func clone(r TaskRecord) TaskRecord {
	b, _ := json.Marshal(r)
	var out TaskRecord
	_ = json.Unmarshal(b, &out)
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}

// Create adds a record in the assigned state.
func (rs *recordStore) Create(in TaskRecordInput) (TaskRecord, error) {
	return rs.create(in, "api")
}

// create is Create with who opened the record in its first history line.
func (rs *recordStore) create(in TaskRecordInput, by string) (TaskRecord, error) {
	if err := validRecordInput(in); err != nil {
		return TaskRecord{}, err
	}
	unlock, lerr := rs.lock()
	defer unlock()
	if lerr != nil {
		return TaskRecord{}, recordsIO(lerr)
	}
	if rs.find(in.TaskID) >= 0 {
		return TaskRecord{}, ErrConflict("มี taskId นี้อยู่แล้ว")
	}
	if len(rs.recs) >= maxTaskRecords {
		return TaskRecord{}, ErrConflict("มีบันทึกงานครบจำนวนสูงสุดแล้ว")
	}
	now := recordsNow().UTC()
	r := TaskRecord{
		TaskID: in.TaskID, MissionID: in.MissionID, Workstream: in.Workstream, Goal: in.Goal,
		AssignedRole: in.AssignedRole, PreferredProvider: in.PreferredProvider,
		Dependencies: nonNil(in.Dependencies), AllowedPaths: nonNil(in.AllowedPaths),
		AcceptanceCriteria: nonNil(in.AcceptanceCriteria), TestCommands: nonNil(in.TestCommands),
		ApprovalRequiredFor: nonNil(in.ApprovalRequiredFor),
		Status:              recAssigned, Evidence: []EvidenceItem{}, CreatedAt: now,
		History: []RecordStep{{Status: recAssigned, At: now, By: by}},
	}
	out, err := rs.commit(-1, r)
	return clone(out), err
}

// List returns every record, oldest first.
func (rs *recordStore) List() []TaskRecord {
	unlock, _ := rs.lock() // on a read error: the records as last seen
	defer unlock()
	out := make([]TaskRecord, len(rs.recs))
	for i, r := range rs.recs {
		out[i] = clone(r)
	}
	return out
}

// Get returns one record.
func (rs *recordStore) Get(id string) (TaskRecord, bool) {
	unlock, _ := rs.lock() // on a read error: the records as last seen
	defer unlock()
	if i := rs.find(id); i >= 0 {
		return clone(rs.recs[i]), true
	}
	return TaskRecord{}, false
}

var errNoRecord = ErrNotFound("ไม่พบบันทึกงานนี้")

// SetStatus moves a record along recordMoves. Two moves carry a rule: into
// evidenceVerified every criterion needs passed evidence with a revision, and
// into delivered the task needs a passed delivery item.
func (rs *recordStore) SetStatus(id, to, by, note string) (TaskRecord, error) {
	if err := recText("note", note, 300, false); err != nil {
		return TaskRecord{}, err
	}
	if by != "" && !shortWordRE.MatchString(by) {
		return TaskRecord{}, badRec("by must be a short word (up to 40 characters)")
	}
	unlock, lerr := rs.lock()
	defer unlock()
	if lerr != nil {
		return TaskRecord{}, recordsIO(lerr)
	}
	i := rs.find(id)
	if i < 0 {
		return TaskRecord{}, errNoRecord
	}
	r := clone(rs.recs[i])
	if !slices.Contains(recordMoves[r.Status], to) {
		return r, ErrConflict(fmt.Sprintf("ย้ายจาก %s ไป %q ไม่ได้", r.Status, to))
	}
	switch to {
	case recEvidenceVerified:
		if len(r.AcceptanceCriteria) == 0 {
			return r, ErrConflict("งานที่ไม่มีเกณฑ์ตรวจรับ ยืนยันหลักฐานไม่ได้")
		}
		if miss := unverified(r); len(miss) > 0 {
			return r, ErrConflict(fmt.Sprintf("ยังไม่มีหลักฐานที่ผ่านพร้อม revision สำหรับเกณฑ์ข้อ %v", miss))
		}
	case recDelivered:
		if !slices.ContainsFunc(r.Evidence, func(e EvidenceItem) bool { return e.Type == "delivery" && e.Result == "passed" }) {
			return r, ErrConflict("ส่งมอบได้เมื่อมีหลักฐานการส่งมอบที่ผ่านแล้วเท่านั้น")
		}
	}
	now := recordsNow().UTC()
	switch to {
	case recRunning:
		if r.StartedAt == nil {
			r.StartedAt = &now
		}
		r.ReportedAt, r.VerifiedAt, r.AcceptedAt = nil, nil, nil
	case recReportedDone:
		r.ReportedAt = &now
	case recEvidenceVerified:
		r.VerifiedAt = &now
	case recHumanAccepted:
		r.AcceptedAt = &now
	case recDelivered:
		r.DeliveredAt = &now
	}
	if by == "" {
		by = "api"
	}
	r.Status = to
	r.History = append(r.History, RecordStep{Status: to, At: now, By: by, Note: note})
	if len(r.History) > maxRecordHistory {
		r.History = r.History[len(r.History)-maxRecordHistory:]
	}
	out, err := rs.commit(i, r)
	return clone(out), err
}

// AppendEvidence adds one proof to a record. It never changes the status.
func (rs *recordStore) AppendEvidence(id string, e EvidenceItem) (TaskRecord, error) {
	unlock, lerr := rs.lock()
	defer unlock()
	if lerr != nil {
		return TaskRecord{}, recordsIO(lerr)
	}
	i := rs.find(id)
	if i < 0 {
		return TaskRecord{}, errNoRecord
	}
	r := clone(rs.recs[i])
	if len(r.Evidence) >= maxEvidencePerRecord {
		return r, ErrConflict("มีหลักฐานครบจำนวนสูงสุดของงานนี้แล้ว")
	}
	e, err := normalEvidence(r, e)
	if err != nil {
		return r, err
	}
	if e.By == "" {
		e.By = "api"
	}
	e.RecordedAt = recordsNow().UTC()
	r.Evidence = append(r.Evidence, e)
	out, err := rs.commit(i, r)
	return clone(out), err
}

// SetMetrics records usage and human minutes. A nil argument leaves that part
// alone; a recorded zero stays zero and an untouched field stays Unknown.
func (rs *recordStore) SetMetrics(id string, u *RecordUsage, minutes *int) (TaskRecord, error) {
	if u != nil {
		for _, n := range []*int64{u.InputTokens, u.OutputTokens, u.CachedTokens} {
			if n != nil && (*n < 0 || *n > 1e12) {
				return TaskRecord{}, badRec("token counts must be between 0 and 1e12")
			}
		}
		if u.ActualCost != nil && (*u.ActualCost < 0 || *u.ActualCost > 1e9) {
			return TaskRecord{}, badRec("actualCost must be between 0 and 1e9")
		}
	}
	if minutes != nil && (*minutes < 0 || *minutes > 100000) {
		return TaskRecord{}, badRec("humanMinutes must be between 0 and 100000")
	}
	unlock, lerr := rs.lock()
	defer unlock()
	if lerr != nil {
		return TaskRecord{}, recordsIO(lerr)
	}
	i := rs.find(id)
	if i < 0 {
		return TaskRecord{}, errNoRecord
	}
	r := clone(rs.recs[i])
	if u != nil {
		if u.InputTokens != nil {
			r.Usage.InputTokens = u.InputTokens
		}
		if u.OutputTokens != nil {
			r.Usage.OutputTokens = u.OutputTokens
		}
		if u.CachedTokens != nil {
			r.Usage.CachedTokens = u.CachedTokens
		}
		if u.ActualCost != nil {
			r.Usage.ActualCost = u.ActualCost
		}
	}
	if minutes != nil {
		r.HumanMinutes = minutes
	}
	out, err := rs.commit(i, r)
	return clone(out), err
}
