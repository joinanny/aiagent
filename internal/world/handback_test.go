package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const hbTask = "t0123456789ab"

func hbSetup(t *testing.T) (*Exchange, string) {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "worker")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	return &Exchange{Root: filepath.Join(base, "handback")}, work
}

func hbWrite(t *testing.T, dir, name, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHandbackAddThenListIsVerifiedAndNotExecutable(t *testing.T) {
	x, work := hbSetup(t)
	p := hbWrite(t, work, "pic.png", "PNGDATA", 0o755)
	hf, err := x.Add(hbTask, p, []string{work}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if hf.Size != 7 || len(hf.SHA256) != 64 || hf.AssetID == "" {
		t.Fatalf("entry %+v", hf)
	}
	l, _ := x.List(hbTask)
	if len(l.Delivered) != 1 || len(l.NotDelivered) != 0 || l.Delivered[0].Name != "pic.png" {
		t.Fatalf("list %+v", l)
	}
	fi, _ := os.Stat(l.Delivered[0].Path)
	if fi.Mode().Perm()&0o111 != 0 {
		t.Fatalf("mode %v has an exec bit", fi.Mode())
	}
	if _, err := os.Stat(filepath.Join(x.Root, hbTask, manifestFile)); err != nil {
		t.Fatal("no manifest.json")
	}
}

func TestHandbackRefusesWhatIsNotTheWorkersOwnPlainFile(t *testing.T) {
	x, work := hbSetup(t)
	outside := hbWrite(t, filepath.Dir(work), "secret.txt", "s", 0o600)
	inside := hbWrite(t, work, "ok.txt", "ok", 0o600)
	if err := os.Symlink(outside, filepath.Join(work, "link.txt")); err != nil {
		t.Fatal(err)
	}
	realDir := filepath.Join(work, "real")
	_ = os.Mkdir(realDir, 0o755)
	hbWrite(t, realDir, "f.txt", "x", 0o600)
	if err := os.Symlink(realDir, filepath.Join(work, "dirlink")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"outside the folder":    outside,
		"traversal":             work + "/../secret.txt",
		"symlink file":          filepath.Join(work, "link.txt"),
		"symlink parent folder": filepath.Join(work, "dirlink", "f.txt"),
		"a folder":              realDir,
		"relative":              "ok.txt",
		"missing":               filepath.Join(work, "nope"),
	}
	for name, p := range cases {
		if _, err := x.Add(hbTask, p, []string{work}, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := x.Add("../etc", inside, []string{work}, nil); err == nil {
		t.Error("a task id with a path was accepted")
	}
	if _, err := x.Add(hbTask, inside, []string{"/"}, nil); err == nil {
		t.Error("root / accepted as the worker's folder")
	}
	if _, err := x.Add(hbTask, inside, []string{work}, nil); err != nil {
		t.Errorf("plain file refused: %v", err)
	}
}

func TestHandbackRefusesAFileOfAnotherUser(t *testing.T) {
	x, work := hbSetup(t)
	p := hbWrite(t, work, "a.txt", "a", 0o600)
	calls := 0
	x.uidOf = func(os.FileInfo) (int, bool) { calls++; return calls, true } // root uid 1, file uid 2
	if _, err := x.Add(hbTask, p, []string{work}, nil); err == nil || !strings.Contains(err.Error(), "own user") {
		t.Fatalf("err = %v", err)
	}
}

func TestHandbackCaps(t *testing.T) {
	x, work := hbSetup(t)
	for i := 0; i < handbackMaxFiles; i++ {
		p := hbWrite(t, work, "f"+string(rune('a'+i%26))+string(rune('a'+i/26))+".txt", "x", 0o600)
		if _, err := x.Add(hbTask, p, []string{work}, nil); err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
	}
	p := hbWrite(t, work, "extra.txt", "x", 0o600)
	if _, err := x.Add(hbTask, p, []string{work}, nil); err == nil {
		t.Fatal("51st file accepted")
	}
	x2, work2 := hbSetup(t)
	big := filepath.Join(work2, "big.bin")
	f, _ := os.Create(big)
	_ = f.Truncate(handbackMaxBytes + 1)
	f.Close()
	if _, err := x2.Add(hbTask, big, []string{work2}, nil); err == nil {
		t.Fatal("file over 100 MB accepted")
	}
}

func TestHandbackTamperedOrMissingFileIsNotDelivered(t *testing.T) {
	x, work := hbSetup(t)
	a, _ := x.Add(hbTask, hbWrite(t, work, "a.txt", "aaaa", 0o600), []string{work}, nil)
	b, _ := x.Add(hbTask, hbWrite(t, work, "b.txt", "bbbb", 0o600), []string{work}, nil)
	c, _ := x.Add(hbTask, hbWrite(t, work, "c.txt", "cccc", 0o600), []string{work}, nil)
	dir := filepath.Join(x.Root, hbTask)
	_ = os.WriteFile(filepath.Join(dir, a.AssetID+"-a.txt"), []byte("evil"), 0o600) // same size, other content
	_ = os.Remove(filepath.Join(dir, b.AssetID+"-b.txt"))
	l, _ := x.List(hbTask)
	if len(l.Delivered) != 1 || l.Delivered[0].AssetID != c.AssetID || len(l.NotDelivered) != 2 {
		t.Fatalf("list %+v", l)
	}
	if !strings.Contains(l.summary(), "NOT delivered") {
		t.Fatal("summary does not say NOT delivered")
	}
}

func TestHandbackNothingHandedBackListsEmptyAndExpires(t *testing.T) {
	x, work := hbSetup(t)
	l, err := x.List(hbTask)
	if err != nil || len(l.Delivered) != 0 {
		t.Fatalf("%+v %v", l, err)
	}
	now := time.Now()
	x.Now = func() time.Time { return now }
	_, _ = x.Add(hbTask, hbWrite(t, work, "a.txt", "a", 0o600), []string{work}, nil)
	x.Now = func() time.Time { return now.Add(25 * time.Hour) }
	if l, _ := x.List(hbTask); len(l.Delivered) != 0 {
		t.Fatal("expired exchange still delivers")
	}
	if n := x.Sweep(); n != 1 {
		t.Fatalf("swept %d", n)
	}
	if _, err := os.Stat(filepath.Join(x.Root, hbTask)); !os.IsNotExist(err) {
		t.Fatal("expired folder remains")
	}
}

func TestHandbackGrantsOnlyTheTwoPartiesAndFailsClosed(t *testing.T) {
	x, work := hbSetup(t)
	var got [][]string
	x.Grant = func(p string, users []string, perm string) error {
		got = append(got, append([]string{filepath.Base(p), perm}, users...))
		return nil
	}
	if _, err := x.Add(hbTask, hbWrite(t, work, "a.txt", "a", 0o600), []string{work}, []string{"room-a", "room-b"}); err != nil {
		t.Fatal(err)
	}
	if len(got) < 3 || got[0][1] != "rx" || got[1][1] != "r" || got[0][2] != "room-a" || got[0][3] != "room-b" {
		t.Fatalf("grants %v", got)
	}
	x2, work2 := hbSetup(t)
	x2.Grant = func(string, []string, string) error { return ErrConflict("setfacl failed") }
	if _, err := x2.Add(hbTask, hbWrite(t, work2, "a.txt", "a", 0o600), []string{work2}, []string{"room-a"}); err == nil {
		t.Fatal("add succeeded though the ACL could not be set")
	}
}

// The worker's session folder in dlgEnv is /home/dev/api, which does not
// exist here: point the worker at a real one.
func TestHandbackThroughTheServiceOnlyTheTwoPartiesAndReportSaysNotDelivered(t *testing.T) {
	d := newDlgEnv(t)
	work := t.TempDir()
	writeFile(t, filepath.Join(d.home, ".claude", "sessions", "5003.json"), `{"pid":5003,"sessionId":"`+dlgWorker+`","cwd":"`+work+`","procStart":"52","kind":"interactive","status":"idle"}`)
	_, m := d.call(t, "6001", "delegate", `{"session":"`+dlgWorker+`","task":"make a file"}`)
	tid := dlgDetails(m)["taskId"].(string)
	p := hbWrite(t, work, "out.txt", "hello", 0o644)

	if code, _ := d.call(t, "6001", "handback/add", `{"taskId":"`+tid+`","path":"`+p+`"}`); code != 404 {
		t.Fatalf("the orderer added a file: %d", code)
	}
	if code, _ := d.call(t, "6003", "handback/list", `{"taskId":"`+tid+`"}`); code != 404 {
		t.Fatalf("a stranger listed: %d", code)
	}
	if code, m := d.call(t, "6002", "handback/add", `{"taskId":"`+tid+`","path":"/etc/hosts"}`); code != 400 {
		t.Fatalf("a file outside the worker's folder: %d %v", code, m)
	}
	time.Sleep(1100 * time.Millisecond) // one audited write a second
	if code, m := d.call(t, "6002", "handback/add", `{"taskId":"`+tid+`","path":"`+p+`"}`); code != 200 {
		t.Fatalf("add: %d %v", code, m)
	}
	code, m := d.call(t, "6001", "handback/list", `{"taskId":"`+tid+`"}`)
	del := dlgDetails(m)["delivered"].([]any)
	if code != 200 || len(del) != 1 || !strings.HasPrefix(del[0].(map[string]any)["path"].(string), d.store.dir) {
		t.Fatalf("list %d %v", code, m)
	}
	time.Sleep(1100 * time.Millisecond)
	d.call(t, "6002", "report", `{"taskId":"`+tid+`","text":"done","files":["/home/room-b/x.png"]}`)
	var told string
	for _, s := range d.messages() {
		if s.sid == dlgPM && strings.Contains(s.text, "answered") {
			told = s.text
		}
	}
	if !strings.Contains(told, "NOT delivered") || !strings.Contains(told, "delivered: ") || !strings.Contains(told, "sha256") {
		t.Fatalf("report to the orderer: %q", told)
	}
}
