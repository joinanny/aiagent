package world

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The service and the local `aiagent records` command are two processes on
// one state directory: each sees the other's writes and never overwrites them.
func TestRecordStoreSharesTheFileAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	service := newRecordStore(dir)
	if len(service.List()) != 0 {
		t.Fatal("a new store is not empty")
	}
	cli := newRecordStore(dir)
	if _, err := cli.Create(recIn("from-cli")); err != nil {
		t.Fatal(err)
	}
	if _, ok := service.Get("from-cli"); !ok {
		t.Fatal("the service does not see a record the command wrote")
	}
	if _, err := service.Create(recIn("from-web")); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SetStatus("from-web", recRunning, "pm", ""); err != nil {
		t.Fatalf("the command cannot move a record the service wrote: %v", err)
	}
	var ids []string
	for _, r := range newRecordStore(dir).List() {
		ids = append(ids, r.TaskID+":"+r.Status)
	}
	if strings.Join(ids, ",") != "from-cli:assigned,from-web:running" {
		t.Fatalf("file holds %v", ids)
	}
}

func recIn(id string, criteria ...string) TaskRecordInput {
	return TaskRecordInput{
		TaskID: id, MissionID: "v6-week01", Workstream: "landing", Goal: "Build a landing preview",
		AssignedRole: "developer", PreferredProvider: "claudeCode",
		AllowedPaths: []string{"web/"}, AcceptanceCriteria: criteria,
		TestCommands: []string{"go test ./web/ -count=1"},
	}
}

func newRecords(t *testing.T) (*recordStore, string) {
	t.Helper()
	dir := t.TempDir()
	return newRecordStore(dir), dir
}

func zero() *int { z := 0; return &z }
func one() *int  { o := 1; return &o }
func crit(i int) *int {
	return &i
}

func mustStatus(t *testing.T, rs *recordStore, id, to string) TaskRecord {
	t.Helper()
	r, err := rs.SetStatus(id, to, "pm", "")
	if err != nil {
		t.Fatalf("%s -> %s: %v", id, to, err)
	}
	return r
}

func TestRecordCreateDefaultsToAssignedAndKeepsContractFields(t *testing.T) {
	rs, _ := newRecords(t)
	r, err := rs.Create(recIn("v6-landing-01", "page renders", "page is responsive"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "assigned" || r.TaskID != "v6-landing-01" || r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() {
		t.Errorf("bad new record: %+v", r)
	}
	if r.Evidence == nil || r.Dependencies == nil || len(r.Evidence) != 0 {
		t.Errorf("evidence and dependencies must be empty lists, not null: %+v", r)
	}
	if r.Usage.InputTokens != nil || r.Usage.ActualCost != nil || r.HumanMinutes != nil {
		t.Errorf("usage and human minutes start unknown (nil), never zero: %+v", r)
	}
	b, _ := json.Marshal(r)
	for _, k := range []string{`"taskId"`, `"missionId"`, `"workstream"`, `"goal"`, `"assignedRole"`, `"preferredProvider"`, `"dependencies"`,
		`"allowedPaths"`, `"acceptanceCriteria"`, `"testCommands"`, `"status"`, `"evidence"`, `"usage"`, `"inputTokens"`, `"outputTokens"`,
		`"cachedTokens"`, `"actualCost"`, `"humanMinutes"`, `"createdAt"`, `"updatedAt"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("JSON lacks %s: %s", k, b)
		}
	}
	if _, err := rs.Create(recIn("v6-landing-01", "x")); err == nil {
		t.Error("a duplicate taskId must be refused")
	}
}

func TestRecordCreateRejectsBadInput(t *testing.T) {
	rs, _ := newRecords(t)
	long := strings.Repeat("x", 600)
	bad := map[string]func(*TaskRecordInput){
		"id with slash":      func(i *TaskRecordInput) { i.TaskID = "a/b" },
		"id empty":           func(i *TaskRecordInput) { i.TaskID = "" },
		"id uppercase space": func(i *TaskRecordInput) { i.TaskID = "My Task" },
		"goal empty":         func(i *TaskRecordInput) { i.Goal = "" },
		"goal too long":      func(i *TaskRecordInput) { i.Goal = long },
		"unknown provider":   func(i *TaskRecordInput) { i.PreferredProvider = "skynet" },
		"parent path":        func(i *TaskRecordInput) { i.AllowedPaths = []string{"../etc"} },
		"absolute path":      func(i *TaskRecordInput) { i.AllowedPaths = []string{"/etc/passwd"} },
		"criterion too long": func(i *TaskRecordInput) { i.AcceptanceCriteria = []string{long} },
		"too many criteria": func(i *TaskRecordInput) {
			i.AcceptanceCriteria = make([]string, 31)
			for k := range i.AcceptanceCriteria {
				i.AcceptanceCriteria[k] = "c"
			}
		},
		"shell chain":          func(i *TaskRecordInput) { i.TestCommands = []string{"go test; rm -rf /"} },
		"shell substitution":   func(i *TaskRecordInput) { i.TestCommands = []string{"echo $(id)"} },
		"shell pipe":           func(i *TaskRecordInput) { i.TestCommands = []string{"cat x | sh"} },
		"newline command":      func(i *TaskRecordInput) { i.TestCommands = []string{"go test\nrm x"} },
		"secret in goal":       func(i *TaskRecordInput) { i.Goal = "use key sk-ABCDEFGHIJKLMNOPQRSTUV to call" },
		"secret in criterion":  func(i *TaskRecordInput) { i.AcceptanceCriteria = []string{"token ghp_ABCDEFGHIJKLMNOPQRSTUVWX"} },
		"bad approval enum":    func(i *TaskRecordInput) { i.ApprovalRequiredFor = []string{"launchMissiles"} },
		"self dependency":      func(i *TaskRecordInput) { i.Dependencies = []string{i.TaskID} },
		"bad dependency id":    func(i *TaskRecordInput) { i.Dependencies = []string{"A B"} },
		"private key in goal":  func(i *TaskRecordInput) { i.Goal = "-----BEGIN PRIVATE KEY----- abc" },
		"role has a space":     func(i *TaskRecordInput) { i.AssignedRole = "dev eloper!" },
		"workstream too long":  func(i *TaskRecordInput) { i.Workstream = strings.Repeat("w", 50) },
		"mission id with dots": func(i *TaskRecordInput) { i.MissionID = "../x" },
	}
	n := 0
	for name, mut := range bad {
		n++
		in := recIn("ok-"+strings.Repeat("a", 1)+string(rune('a'+n%26))+string(rune('a'+n/26)), "c1")
		mut(&in)
		if _, err := rs.Create(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if got := len(rs.List()); got != 0 {
		t.Errorf("rejected input left %d records", got)
	}
}

func TestRecordStatusMovesFollowTheTable(t *testing.T) {
	rs, _ := newRecords(t)
	if _, err := rs.Create(recIn("t1", "c1")); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"delivered", "humanAccepted", "evidenceVerified", "reportedDone", "bogus", ""} {
		if _, err := rs.SetStatus("t1", to, "pm", ""); err == nil {
			t.Errorf("assigned -> %q must be refused", to)
		}
	}
	r := mustStatus(t, rs, "t1", "running")
	if r.StartedAt == nil {
		t.Error("running must stamp startedAt")
	}
	r = mustStatus(t, rs, "t1", "blocked")
	if r.Status != "blocked" {
		t.Errorf("status %s", r.Status)
	}
	mustStatus(t, rs, "t1", "running")
	r = mustStatus(t, rs, "t1", "reportedDone")
	if r.ReportedAt == nil {
		t.Error("reportedDone must stamp reportedAt")
	}
	if _, err := rs.SetStatus("t1", "humanAccepted", "owner", ""); err == nil {
		t.Error("reportedDone -> humanAccepted skips verification")
	}
	if _, err := rs.SetStatus("nope", "running", "pm", ""); err == nil {
		t.Error("an unknown task must be refused")
	}
	mustStatus(t, rs, "t1", "needsChanges")
	mustStatus(t, rs, "t1", "running")
	mustStatus(t, rs, "t1", "failed")
	mustStatus(t, rs, "t1", "cancelled")
	for _, to := range []string{"running", "assigned", "delivered"} {
		if _, err := rs.SetStatus("t1", to, "pm", ""); err == nil {
			t.Errorf("cancelled is final, but cancelled -> %s was allowed", to)
		}
	}
}

func verifiableTask(t *testing.T, rs *recordStore, id string, criteria ...string) {
	t.Helper()
	if _, err := rs.Create(recIn(id, criteria...)); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, rs, id, "running")
	mustStatus(t, rs, id, "reportedDone")
}

func ev(typ, result string, criterion int) EvidenceItem {
	e := EvidenceItem{Type: typ, Ref: "abc1234", Revision: "abc1234", Result: result, By: "pm", Criterion: &criterion}
	if typ == "test" {
		e.Command = "go test ./web/ -count=1"
		e.ExitCode = zero()
	}
	return e
}

func TestRecordCannotBeVerifiedWithoutPassedEvidencePerCriterion(t *testing.T) {
	rs, _ := newRecords(t)
	verifiableTask(t, rs, "t1", "c0", "c1")
	if _, err := rs.SetStatus("t1", "evidenceVerified", "pm", ""); err == nil {
		t.Fatal("reportedDone alone must never count as verified")
	}
	if _, err := rs.AppendEvidence("t1", ev("test", "passed", 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SetStatus("t1", "evidenceVerified", "pm", ""); err == nil {
		t.Fatal("criterion 1 has no evidence yet")
	}
	// unknown, notRun and failed never satisfy a criterion
	for _, res := range []string{"unknown", "notRun", "failed"} {
		e := ev("code", res, 1)
		if res == "failed" {
			e = ev("research", res, 1)
		}
		if _, err := rs.AppendEvidence("t1", e); err != nil {
			t.Fatalf("%s: %v", res, err)
		}
		if _, err := rs.SetStatus("t1", "evidenceVerified", "pm", ""); err == nil {
			t.Fatalf("%s evidence must not verify criterion 1", res)
		}
	}
	// passed but no revision does not count
	noRev := ev("code", "passed", 1)
	noRev.Revision = ""
	if _, err := rs.AppendEvidence("t1", noRev); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SetStatus("t1", "evidenceVerified", "pm", ""); err == nil {
		t.Fatal("passed evidence without a revision must not verify")
	}
	if _, err := rs.AppendEvidence("t1", ev("code", "passed", 1)); err != nil {
		t.Fatal(err)
	}
	r := mustStatus(t, rs, "t1", "evidenceVerified")
	if r.VerifiedAt == nil {
		t.Error("evidenceVerified must stamp verifiedAt")
	}
}

func TestRecordWithoutCriteriaCannotBeVerified(t *testing.T) {
	rs, _ := newRecords(t)
	verifiableTask(t, rs, "t1")
	if _, err := rs.AppendEvidence("t1", ev("code", "passed", 0)); err == nil {
		// evidence for a criterion that does not exist is refused
		t.Error("evidence for a missing criterion must be refused")
	}
	if _, err := rs.SetStatus("t1", "evidenceVerified", "pm", ""); err == nil {
		t.Error("a task with no acceptance criteria has nothing to verify against")
	}
}

func TestEvidenceTestResultIsDerivedFromExitCode(t *testing.T) {
	rs, _ := newRecords(t)
	verifiableTask(t, rs, "t1", "c0")
	// claimed passed, no exit code: unknown, not passed
	e := ev("test", "passed", 0)
	e.ExitCode = nil
	r, err := rs.AppendEvidence("t1", e)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Evidence[0].Result; got != "unknown" {
		t.Errorf("test evidence without exitCode = %q, want unknown", got)
	}
	// exit code 0 and no result: passed
	e = ev("test", "", 0)
	r, _ = rs.AppendEvidence("t1", e)
	if got := r.Evidence[1].Result; got != "passed" {
		t.Errorf("exitCode 0 = %q, want passed", got)
	}
	// non-zero exit code: failed
	e = ev("test", "", 0)
	e.ExitCode = one()
	r, _ = rs.AppendEvidence("t1", e)
	if got := r.Evidence[2].Result; got != "failed" {
		t.Errorf("exitCode 1 = %q, want failed", got)
	}
	// claiming passed on a non-zero exit code is contradictory
	e = ev("test", "passed", 0)
	e.ExitCode = one()
	if _, err := rs.AppendEvidence("t1", e); err == nil {
		t.Error("passed with exitCode 1 must be refused")
	}
	// a test with an explicit notRun stays notRun
	e = ev("test", "notRun", 0)
	e.ExitCode = nil
	r, _ = rs.AppendEvidence("t1", e)
	if got := r.Evidence[3].Result; got != "notRun" {
		t.Errorf("notRun became %q", got)
	}
	// only the exit-code test passed? the unknown one must not verify alone
	if _, err := rs.SetStatus("t1", "evidenceVerified", "pm", ""); err != nil {
		t.Errorf("one passed test with a revision should verify: %v", err)
	}
}

func TestEvidenceValidation(t *testing.T) {
	rs, _ := newRecords(t)
	verifiableTask(t, rs, "t1", "c0")
	cases := map[string]func(*EvidenceItem){
		"bad type":       func(e *EvidenceItem) { e.Type = "vibes" },
		"bad result":     func(e *EvidenceItem) { e.Result = "great" },
		"empty ref":      func(e *EvidenceItem) { e.Ref = "" },
		"ref too long":   func(e *EvidenceItem) { e.Ref = strings.Repeat("r", 400) },
		"revision space": func(e *EvidenceItem) { e.Revision = "a b" },
		"shell command":  func(e *EvidenceItem) { e.Command = "go test && curl evil" },
		"secret in ref":  func(e *EvidenceItem) { e.Ref = "https://x.example/?token=ghp_ABCDEFGHIJKLMNOPQRSTUVWX" },
		"by too long":    func(e *EvidenceItem) { e.By = strings.Repeat("b", 80) },
		"exit code huge": func(e *EvidenceItem) { v := 100000; e.ExitCode = &v },
		"no criterion":   func(e *EvidenceItem) { e.Criterion = nil },
		"criterion 9":    func(e *EvidenceItem) { e.Criterion = crit(9) },
	}
	for name, mut := range cases {
		e := ev("code", "passed", 0)
		mut(&e)
		if _, err := rs.AppendEvidence("t1", e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if got, _ := rs.Get("t1"); len(got.Evidence) != 0 {
		t.Errorf("rejected evidence was stored: %+v", got.Evidence)
	}
	e := ev("code", "passed", 0)
	e.By = ""
	r, err := rs.AppendEvidence("t1", e)
	if err != nil || r.Evidence[0].RecordedAt.IsZero() {
		t.Errorf("recordedAt must be stamped by the server: %v %+v", err, r.Evidence)
	}
}

func TestDeliveredNeedsAcceptanceAndPassedDeliveryEvidence(t *testing.T) {
	rs, _ := newRecords(t)
	verifiableTask(t, rs, "t1", "c0")
	if _, err := rs.AppendEvidence("t1", ev("code", "passed", 0)); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, rs, "t1", "evidenceVerified")
	if _, err := rs.SetStatus("t1", "delivered", "pm", ""); err == nil {
		t.Error("verified is not accepted, and accepted is not delivered")
	}
	r := mustStatus(t, rs, "t1", "humanAccepted")
	if r.AcceptedAt == nil {
		t.Error("humanAccepted must stamp acceptedAt")
	}
	if _, err := rs.SetStatus("t1", "delivered", "pm", ""); err == nil {
		t.Error("delivered needs a passed delivery evidence item")
	}
	d := ev("delivery", "passed", 0)
	d.Ref = "https://example.test/preview"
	if _, err := rs.AppendEvidence("t1", d); err != nil {
		t.Fatal(err)
	}
	r = mustStatus(t, rs, "t1", "delivered")
	if r.DeliveredAt == nil {
		t.Error("delivered must stamp deliveredAt")
	}
}

func TestRecordMetricsKeepUnknownDistinctFromZero(t *testing.T) {
	rs, _ := newRecords(t)
	if _, err := rs.Create(recIn("t1", "c0")); err != nil {
		t.Fatal(err)
	}
	in := int64(1200)
	cost := 0.0
	r, err := rs.SetMetrics("t1", &RecordUsage{InputTokens: &in, ActualCost: &cost}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 1200 || r.Usage.OutputTokens != nil {
		t.Errorf("usage = %+v: output must stay unknown", r.Usage)
	}
	if r.Usage.ActualCost == nil || *r.Usage.ActualCost != 0 {
		t.Errorf("a recorded cost of 0 must stay 0, not unknown: %+v", r.Usage)
	}
	if r.HumanMinutes != nil {
		t.Error("human minutes must stay unknown until recorded")
	}
	neg := int64(-5)
	if _, err := rs.SetMetrics("t1", &RecordUsage{InputTokens: &neg}, nil); err == nil {
		t.Error("negative tokens must be refused")
	}
	m := -1
	if _, err := rs.SetMetrics("t1", nil, &m); err == nil {
		t.Error("negative minutes must be refused")
	}
	m = 25
	r, _ = rs.SetMetrics("t1", nil, &m)
	if r.HumanMinutes == nil || *r.HumanMinutes != 25 {
		t.Errorf("minutes = %v", r.HumanMinutes)
	}
}

func TestRecordsPersistAtomically0600AndSurviveCorruption(t *testing.T) {
	rs, dir := newRecords(t)
	verifiableTask(t, rs, "t1", "c0")
	if _, err := rs.AppendEvidence("t1", ev("code", "passed", 0)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, taskRecordsFile)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	again := newRecordStore(dir)
	r, ok := again.Get("t1")
	if !ok || r.Status != "reportedDone" || len(r.Evidence) != 1 {
		t.Fatalf("reloaded record = %+v ok=%v", r, ok)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".task-records*")); len(left) != 0 {
		t.Errorf("temp files left behind: %v", left)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := newRecordStore(dir)
	if len(broken.List()) != 0 {
		t.Error("a corrupt file starts empty")
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Errorf("the corrupt file must be kept for inspection: %v", err)
	}
	if _, err := broken.Create(recIn("t2", "c0")); err != nil {
		t.Fatalf("a corrupt file must not stop new records: %v", err)
	}
}

func TestRecordStoreLimits(t *testing.T) {
	rs, _ := newRecords(t)
	verifiableTask(t, rs, "t1", "c0")
	for i := 0; i < maxEvidencePerRecord; i++ {
		if _, err := rs.AppendEvidence("t1", ev("code", "unknown", 0)); err != nil {
			t.Fatalf("evidence %d: %v", i, err)
		}
	}
	if _, err := rs.AppendEvidence("t1", ev("code", "unknown", 0)); err == nil {
		t.Error("evidence beyond the cap must be refused")
	}
}

// ---------- routes ----------

func TestTaskRecordRoutesAreAdminOnly(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	_, user, _ := e.store.AddUser("anna", "")
	body := `{"taskId":"v6-landing-01","missionId":"v6-week01","workstream":"landing","goal":"Build it","assignedRole":"developer","preferredProvider":"claudeCode","acceptanceCriteria":["renders"],"testCommands":["go test ./web/"]}`
	if code, _, raw := e.do(t, "POST", apiPrefix+"/task-records", admin, body); code != 200 {
		t.Fatalf("create = %d: %s", code, raw)
	}
	for _, r := range [][3]string{
		{"GET", "/task-records", ""},
		{"GET", "/task-records/v6-landing-01", ""},
		{"POST", "/task-records", body},
		{"POST", "/task-records/v6-landing-01/status", `{"to":"running"}`},
		{"POST", "/task-records/v6-landing-01/evidence", `{"type":"code","ref":"abc","revision":"abc","result":"passed","criterion":0}`},
		{"POST", "/task-records/v6-landing-01/metrics", `{"humanMinutes":5}`},
		{"GET", "/brief", ""},
	} {
		if code, _, _ := e.do(t, r[0], apiPrefix+r[1], user, r[2]); code != 403 {
			t.Errorf("a user token got %d for %s %s", code, r[0], r[1])
		}
		if code, _, _ := e.do(t, r[0], apiPrefix+r[1], "", r[2]); code != 401 && code != 404 {
			t.Errorf("no token got %d for %s %s", code, r[0], r[1])
		}
	}
	for _, re := range append(userRoutes["GET"], userRoutes["POST"]...) {
		if re.MatchString("/task-records") || re.MatchString("/task-records/x/status") || re.MatchString("/brief") {
			t.Fatalf("userRoutes lets a user reach the task records: %s", re)
		}
	}
}

// The app's Evening Brief screen reads GET /brief with the phone's own token.
// An admin's phone may read it; the records themselves stay on the web, and a
// user's phone is still refused.
func TestBriefReadableFromAdminPhoneOnly(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	_, adminPhone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
	if err != nil {
		t.Fatal(err)
	}
	u, _, _ := e.store.AddUser("anna", "")
	_, userPhone, err := e.store.AddDevice(Identity{Role: RoleUser, Name: u.Name, OSUser: u.OSUser, UserID: u.ID}, DeviceInfo{Name: "AnnaPhone"})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"taskId":"t-phone","goal":"Goal","acceptanceCriteria":["a"],"testCommands":["go test ./x"]}`
	if code, _, raw := e.do(t, "POST", apiPrefix+"/task-records", admin, body); code != 200 {
		t.Fatalf("create = %d: %s", code, raw)
	}
	if code, _, raw := e.do(t, "GET", apiPrefix+"/brief", adminPhone, ""); code != 200 {
		t.Fatalf("admin phone GET /brief = %d: %s", code, raw)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/brief", userPhone, ""); code != 403 {
		t.Errorf("user phone GET /brief = %d, want 403", code)
	}
	for _, r := range [][3]string{
		{"GET", "/task-records", ""},
		{"GET", "/task-records/t-phone", ""},
		{"POST", "/task-records", body},
		{"POST", "/task-records/t-phone/status", `{"to":"running"}`},
		{"POST", "/task-records/t-phone/evidence", `{"type":"code","ref":"abc","revision":"abc","result":"passed","criterion":0}`},
		{"POST", "/task-records/t-phone/metrics", `{"humanMinutes":5}`},
	} {
		if code, _, _ := e.do(t, r[0], apiPrefix+r[1], adminPhone, r[2]); code != 403 {
			t.Errorf("admin phone got %d for %s %s, want 403", code, r[0], r[1])
		}
	}
}

func TestTaskRecordRoutesRoundTrip(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) (int, map[string]any) {
		code, m, raw := e.do(t, method, apiPrefix+path, admin, body)
		if code >= 500 {
			t.Fatalf("%s %s = %d %s", method, path, code, raw)
		}
		return code, m
	}
	create := `{"taskId":"t-one","missionId":"m1","goal":"Goal","acceptanceCriteria":["a"],"testCommands":["go test ./x"]}`
	if code, _ := do("POST", "/task-records", create); code != 200 {
		t.Fatalf("create = %d", code)
	}
	if code, m := do("POST", "/task-records", create); code != 409 {
		t.Errorf("duplicate = %d %v", code, m)
	}
	if code, _ := do("POST", "/task-records", `{"taskId":"bad id","goal":"g"}`); code != 400 {
		t.Errorf("bad id = %d", code)
	}
	if code, _ := do("POST", "/task-records/t-one/status", `{"to":"delivered"}`); code != 409 {
		t.Errorf("illegal move = %d, want 409", code)
	}
	if code, _ := do("POST", "/task-records/t-one/status", `{"to":"running"}`); code != 200 {
		t.Errorf("running = %d", code)
	}
	if code, _ := do("POST", "/task-records/t-one/status", `{"to":"reportedDone"}`); code != 200 {
		t.Errorf("reportedDone = %d", code)
	}
	if code, _ := do("POST", "/task-records/t-one/status", `{"to":"evidenceVerified"}`); code != 409 {
		t.Errorf("verify without evidence = %d, want 409", code)
	}
	if code, _ := do("POST", "/task-records/t-one/evidence", `{"type":"test","ref":"go test ./x","revision":"abc1234","command":"go test ./x","exitCode":0,"criterion":0,"by":"verifier"}`); code != 200 {
		t.Errorf("evidence = %d", code)
	}
	if code, _ := do("POST", "/task-records/t-one/evidence", `{"type":"test","ref":"x","revision":"abc","exitCode":0,"criterion":0,"surprise":1}`); code != 400 {
		t.Errorf("unknown field = %d, want 400", code)
	}
	if code, m := do("POST", "/task-records/t-one/status", `{"to":"evidenceVerified"}`); code != 200 {
		t.Errorf("verify = %d %v", code, m)
	}
	code, m := do("GET", "/task-records/t-one", "")
	d, _ := m["details"].(map[string]any)
	rec, _ := d["task"].(map[string]any)
	if code != 200 || rec["status"] != "evidenceVerified" {
		t.Errorf("get = %d %v", code, m)
	}
	code, m = do("GET", "/task-records", "")
	d, _ = m["details"].(map[string]any)
	if list, _ := d["tasks"].([]any); code != 200 || len(list) != 1 {
		t.Errorf("list = %d %v", code, m)
	}
	if code, _ := do("GET", "/task-records/missing", ""); code != 404 {
		t.Errorf("missing = %d", code)
	}
}

func TestBriefShapeAndUnknowns(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 2, 20, 0, 0, 0, time.Local)
	old := recordsNow
	recordsNow = func() time.Time { return now }
	defer func() { recordsNow = old }()
	fixedUsageClock(t, now)

	rs := e.svc.records()
	verifiableTask(t, rs, "done-1", "c0")
	if _, err := rs.AppendEvidence("done-1", ev("code", "passed", 0)); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, rs, "done-1", "evidenceVerified")
	verifiableTask(t, rs, "wait-1", "c0")
	if _, err := rs.Create(recIn("blk-1", "c0")); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, rs, "blk-1", "blocked")
	if _, err := rs.Create(recIn("next-1", "c0")); err != nil {
		t.Fatal(err)
	}

	code, body, raw := e.do(t, "GET", apiPrefix+"/brief", admin, "")
	if code != 200 {
		t.Fatalf("brief = %d %s", code, raw)
	}
	d, _ := body["details"].(map[string]any)
	for _, k := range []string{"generatedAt", "day", "missions", "changedToday", "verified", "needsDecision", "usage", "humanMinutes", "next"} {
		if _, ok := d[k]; !ok {
			t.Errorf("brief lacks %q: %s", k, raw)
		}
	}
	verified, _ := d["verified"].([]any)
	if len(verified) != 1 {
		t.Errorf("verified = %v", verified)
	}
	nd, _ := d["needsDecision"].([]any)
	got := map[string]string{}
	for _, x := range nd {
		m := x.(map[string]any)
		got[m["taskId"].(string)] = m["next"].(string)
	}
	if got["wait-1"] != "verify" || got["blk-1"] != "unblock" || got["done-1"] != "accept" {
		t.Errorf("needsDecision next = %v", got)
	}
	next, _ := d["next"].([]any)
	if len(next) != 1 {
		t.Errorf("next = %v, want only the assigned task", next)
	}
	hm, _ := d["humanMinutes"].(map[string]any)
	if hm["recorded"] != nil {
		t.Errorf("no minutes were recorded, so recorded must be null (Unknown): %v", hm)
	}
	u, _ := d["usage"].(map[string]any)
	cov, _ := u["notCounted"].([]any)
	if len(cov) == 0 || cov[0] != "antigravity" {
		t.Errorf("Antigravity tokens must be listed as not counted: %v", u)
	}
	for _, k := range []string{"totals", "quotas", "source"} {
		if _, ok := u[k]; !ok {
			t.Errorf("usage lacks %q: %v", k, u)
		}
	}
	// no percentage of progress anywhere
	if strings.Contains(strings.ToLower(raw), "progress") || strings.Contains(raw, "percentDone") {
		t.Errorf("the brief must not invent progress: %s", raw)
	}
}
