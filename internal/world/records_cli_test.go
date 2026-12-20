package world

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hotkhwan/aiagent/internal/audit"
)

// `aiagent records` writes the records on this machine, with the same rules
// as the admin API, and the service reads them without a restart.
func TestRunRecordsWritesWhatTheServiceReads(t *testing.T) {
	dir := t.TempDir()
	service := newRecordStore(dir)
	lg, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	run := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		err := RunRecords(args, strings.NewReader(stdin), &out, dir, lg, "cli:pm")
		return out.String(), err
	}
	must := func(stdin string, args ...string) string {
		t.Helper()
		out, err := run(stdin, args...)
		if err != nil {
			t.Fatalf("records %v: %v", args, err)
		}
		return out
	}

	must(`{"taskId":"v6-c05","missionId":"v6-sprint","goal":"Measure the relay secret-goal-text","acceptanceCriteria":["p95 recorded"],"testCommands":["go test ./relayclient"]}`, "create")
	must("", "status", "--by", "pm", "v6-c05", "running")
	must(`{"type":"test","ref":"relay e2e","revision":"8344cbb","command":"go test ./relayclient","exitCode":0,"result":"passed","criterion":0}`, "evidence", "v6-c05")
	must(`{"humanMinutes":5}`, "metrics", "v6-c05")
	must("", "status", "--by", "pm", "--note", "n=100 p95 123.6 ms", "v6-c05", "reportedDone")
	must("", "status", "--by", "pm", "v6-c05", "evidenceVerified")

	r, ok := service.Get("v6-c05")
	if !ok {
		t.Fatal("the service does not see the record")
	}
	if r.Status != recEvidenceVerified || r.HumanMinutes == nil || *r.HumanMinutes != 5 || len(r.Evidence) != 1 {
		t.Fatalf("record = %s, minutes %v, %d evidence", r.Status, r.HumanMinutes, len(r.Evidence))
	}
	if first, last := r.History[0], r.History[len(r.History)-1]; first.By != "local" || last.By != "pm" {
		t.Fatalf("history by %q … %q, want local … pm", first.By, last.By)
	}
	if out := must("", "list"); !strings.Contains(out, "v6-c05") || !strings.Contains(out, recEvidenceVerified) {
		t.Fatalf("list printed %q", out)
	}

	for _, bad := range []struct {
		stdin string
		args  []string
	}{
		{`{"taskId":"x","goal":"g","bogus":1}`, []string{"create"}},
		{`{"taskId":"x","goal":"g"} {}`, []string{"create"}},
		{"", []string{"status", "nope", "running"}},
		{"", []string{"status", "v6-c05", "delivered"}},
		{"", []string{"status", "v6-c05"}},
		{`{"humanMinutes":-1}`, []string{"metrics", "v6-c05"}},
		{"", []string{"run", "v6-c05"}},
		{"", nil},
	} {
		if _, err := run(bad.stdin, bad.args...); err == nil {
			t.Errorf("records %v with %q was accepted", bad.args, bad.stdin)
		}
	}

	b, err := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(b)
	for _, want := range []string{`"rpc":"aiagent.taskRecordCreate"`, `"rpc":"aiagent.taskRecordStatus"`, `"rpc":"aiagent.taskRecordEvidence"`, `"rpc":"aiagent.taskRecordMetrics"`, `"adminSub":"cli:pm"`, `"result":"error"`} {
		if !strings.Contains(log, want) {
			t.Errorf("audit lacks %s", want)
		}
	}
	if strings.Contains(log, "secret-goal-text") {
		t.Error("the audit log holds record text; it keeps a hash only")
	}
}
