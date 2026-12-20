package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// POST /pm/sow hands an SOW / master plan to the PM: admin only, saved as
// <state>/pm/SOW.md, named in the brief.
func TestPMSOWIsAdminOnlyAndWritesFile(t *testing.T) {
	e, admin, user := newPMSessionEnv(t)
	next(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/pm/sow", user, `{"text":"# SOW"}`); code != 403 && code != 404 {
		t.Fatalf("user: %d", code)
	}
	next(e)
	code, _, b := e.do(t, "POST", apiPrefix+"/pm/sow", admin, `{"text":"# SOW\n\nGoal: x"}`)
	if code != 200 {
		t.Fatalf("admin: %d %s", code, b)
	}
	p := filepath.Join(filepath.Dir(e.svc.pmBriefPath()), "SOW.md")
	got, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(got), "Goal: x") {
		t.Fatalf("file: %v %q", err, got)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	brief, _ := os.ReadFile(e.svc.pmBriefPath())
	if !strings.Contains(string(brief), p) {
		t.Errorf("brief does not name the SOW:\n%s", brief)
	}
}

func TestPMSOWRefusesEmptyAndTooBig(t *testing.T) {
	e, admin, _ := newPMSessionEnv(t)
	for name, body := range map[string]string{"empty": `{"text":"  "}`, "big": `{"text":"` + strings.Repeat("a", pmSOWMax+1) + `"}`} {
		next(e)
		if code, _, _ := e.do(t, "POST", apiPrefix+"/pm/sow", admin, body); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
}

// A file dropped in the PM state folder by hand is named in the brief too.
func TestPMBriefNamesADroppedSOW(t *testing.T) {
	e, _, _ := newPMSessionEnv(t)
	p := filepath.Join(filepath.Dir(e.svc.pmBriefPath()), "SOW.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(p, []byte("# SOW"), 0o600)
	if err := e.svc.writePMBrief(t.Context()); err != nil {
		t.Fatal(err)
	}
	brief, _ := os.ReadFile(e.svc.pmBriefPath())
	if !strings.Contains(string(brief), "SOW.md") || len(brief) > pmBriefMax {
		t.Fatalf("brief %d bytes:\n%s", len(brief), brief)
	}
}
