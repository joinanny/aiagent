package world

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/audit"
)

// The admin session started this one with AIAGENT_PARENT_SESSION=<short id>
// (the id `claude attach` and its tmux name use), while the list knows the
// parent by its full id. Seen 2026-12-06: such a helper stayed a row of the
// list. The short id names the parent.
func TestAParentNamedByItsShortIDFoldsItsChild(t *testing.T) {
	d := newDlgEnv(t)
	d.runner.parentPanes = "helper\t1765000000\t5003\n"
	d.runner.tmuxEnv = map[string]string{"=helper": ParentSessionEnv + "=" + dlgPM[:8]}
	checkFolded(t, d)
}

func postParent(t *testing.T, d *dlgEnv, tok, child, body string) (int, string) {
	t.Helper()
	d.svc.lastWrite = time.Time{} // one write a second
	code, _, out := d.do(t, "POST", "/aiagent/api/sessions/"+child+"/parent", tok, body)
	return code, out
}

// Sessions started before parents were recorded are put under one by the
// admin, from the web or the app; it is kept, and can be undone.
func TestAnAdminMovesASessionUnderAnotherAndBack(t *testing.T) {
	d := newDlgEnv(t)
	if code, out := postParent(t, d, d.tok, dlgWorker, `{"parent":"`+dlgPM+`"}`); code != 200 {
		t.Fatalf("adopt: %d %s", code, out)
	}
	checkFolded(t, d)

	if code, out := postParent(t, d, d.tok, dlgWorker, `{"parent":""}`); code != 200 {
		t.Fatalf("release: %d %s", code, out)
	}
	if _, shown := adminSnapshot(t, d)[dlgWorker]; !shown {
		t.Fatal("a session moved back is not in the list")
	}
}

// Moving back wins over the variable it was started with.
func TestASessionMovedBackStaysListedThoughStartedWithAParent(t *testing.T) {
	d := newDlgEnv(t)
	writeFile(t, filepath.Join(d.proc, "5003", "environ"), ParentSessionEnv+"="+dlgPM+"\x00")
	if code, out := postParent(t, d, d.tok, dlgWorker, `{"parent":""}`); code != 200 {
		t.Fatalf("release: %d %s", code, out)
	}
	if _, shown := adminSnapshot(t, d)[dlgWorker]; !shown {
		t.Fatal("moved back, yet still folded")
	}
}

func TestMovingASessionIsAdminOnlyAndChecked(t *testing.T) {
	d := newDlgEnv(t)
	_, userTok, err := d.store.AddUser("nok", "")
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := postParent(t, d, userTok, dlgWorker, `{"parent":"`+dlgPM+`"}`); code != 403 {
		t.Fatalf("user token: %d, want 403", code)
	}
	for name, body := range map[string]string{
		"itself":        `{"parent":"` + dlgWorker + `"}`,
		"unknown":       `{"parent":"dddd4444-0000-0000-0000-000000000004"}`,
		"bad id":        `{"parent":"x y"}`,
		"no parent key": `{}`,
	} {
		if code, _ := postParent(t, d, d.tok, dlgWorker, body); code != 400 && code != 404 && code != 409 {
			t.Errorf("%s: %d, want a refusal", name, code)
		}
	}
	// a parent that is itself folded under another cannot take children
	if code, _ := postParent(t, d, d.tok, dlgWorker, `{"parent":"`+dlgPM+`"}`); code != 200 {
		t.Fatal("adopt")
	}
	if code, _ := postParent(t, d, d.tok, dlgAdminOnly, `{"parent":"`+dlgWorker+`"}`); code != 409 {
		t.Fatalf("under a child: %d, want 409", code)
	}
	b, _ := os.ReadFile(d.auditFP)
	if !bytes.Contains(b, []byte(`"rpc":"aiagent.sessionParent"`)) {
		t.Fatal("not audited")
	}
}

// `aiagent adopt PARENT CHILD…` on the machine itself: same file, audited.
func TestTheAdoptCommandPutsSessionsUnderAParent(t *testing.T) {
	d := newDlgEnv(t)
	lg, err := audit.Open(filepath.Join(d.store.dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	var out bytes.Buffer
	if err := RunAdopt([]string{dlgPM[:8], dlgWorker}, &out, d.store.dir, lg, "cli:test"); err != nil {
		t.Fatal(err)
	}
	checkFolded(t, d)
	if err := RunAdopt([]string{"--release", dlgWorker}, &out, d.store.dir, lg, "cli:test"); err != nil {
		t.Fatal(err)
	}
	if _, shown := adminSnapshot(t, d)[dlgWorker]; !shown {
		t.Fatal("released, yet folded")
	}
	if err := RunAdopt([]string{"bad id!", dlgWorker}, &out, d.store.dir, lg, "cli:test"); err == nil {
		t.Fatal("a bad parent id was taken")
	}
	b, _ := os.ReadFile(filepath.Join(d.store.dir, "audit.jsonl"))
	if strings.Count(string(b), `"rpc":"aiagent.sessionParent"`) < 4 {
		t.Fatalf("not audited: %s", b)
	}
}
