package gpunode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreUserTokenLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	tok, u, err := s.AddUser("lew")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok, "gpu_") || len(tok) < 40 {
		t.Fatalf("token %q: want gpu_ prefix and at least 40 chars", tok)
	}
	id, ok := s.Identify(tok)
	if !ok || id.Role != RoleUser || id.UserID != u.ID || id.Name != "lew" {
		t.Fatalf("Identify = %+v, %v; want user lew", id, ok)
	}
	if _, ok := s.Identify(tok + "x"); ok {
		t.Fatal("a wrong token was accepted")
	}

	// a fresh store on the same file knows the user, and the file holds no token
	s2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Identify(tok); !ok {
		t.Fatal("token not accepted after reload")
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), tok) {
		t.Fatal("state file contains the plain token")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode %v, want 0600", fi.Mode().Perm())
	}

	if err := s2.Revoke(u.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Identify(tok); ok {
		t.Fatal("revoked token still accepted")
	}
}

// The running server and the CLI each open the same file: a user the CLI adds
// must work at once, and neither side's write may drop the other's users.
func TestStoreSeesChangesFromAnotherProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	server, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	tokCLI, _, err := cli.AddUser("lew")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := server.Identify(tokCLI); !ok {
		t.Fatal("server does not see a user the CLI added")
	}
	tokSrv, _, err := server.AddUser("gon")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]string{"lew": tokCLI, "gon": tokSrv} {
		if _, ok := fresh.Identify(tok); !ok {
			t.Errorf("user %s lost after the other side wrote", name)
		}
	}
}

func TestStoreAdminToken(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	admin, err := s.InitAdmin()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(admin, "gpa_") {
		t.Fatalf("admin token %q: want gpa_ prefix", admin)
	}
	id, ok := s.Identify(admin)
	if !ok || id.Role != RoleAdmin {
		t.Fatalf("Identify(admin) = %+v, %v", id, ok)
	}
	if _, err := s.InitAdmin(); err == nil {
		t.Fatal("a second InitAdmin must fail instead of replacing the admin token")
	}
}

func TestStoreRejectsBadNames(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "a/b", strings.Repeat("x", 41), "lew;rm"} {
		if _, _, err := s.AddUser(name); err == nil {
			t.Errorf("AddUser(%q) accepted", name)
		}
	}
	if _, _, err := s.AddUser("lew"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddUser("lew"); err == nil {
		t.Error("duplicate active name accepted")
	}
}

func TestQuotaIsSetByAdminAndSharedThroughTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	a, _ := OpenStore(path)
	_, u, err := a.AddUser("netra")
	if err != nil {
		t.Fatal(err)
	}
	if q, ok := a.Quota(u.ID); !ok || q != (Quota{}) {
		t.Fatalf("new user quota %+v %v, want zero (no training until the admin sets one)", q, ok)
	}
	gm, vr := 600, 6000
	if _, err := a.SetQuota("netra", QuotaChange{GPUMinutes: &gm, VRAMMiB: &vr}); err != nil {
		t.Fatal(err)
	}
	b, _ := OpenStore(path) // the CLI and the server are separate processes
	q, ok := b.Quota(u.ID)
	if !ok || q.GPUMinutes != 600 || q.VRAMMiB != 6000 || q.Images != 0 {
		t.Fatalf("quota %+v", q)
	}
	paused := true
	if _, err := b.SetQuota(u.ID, QuotaChange{Paused: &paused}); err != nil { // by id too
		t.Fatal(err)
	}
	if q, _ := a.Quota(u.ID); !q.Paused || q.GPUMinutes != 600 {
		t.Fatalf("after pause %+v", q)
	}
	neg := -5
	if _, err := a.SetQuota(u.ID, QuotaChange{Images: &neg}); err == nil {
		t.Error("negative quota accepted")
	}
	if _, err := a.SetQuota("nobody", QuotaChange{GPUMinutes: &gm}); err == nil {
		t.Error("unknown user accepted")
	}
}

func TestRotateAdminReplacesTheTokenForEveryReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	server, err := OpenStore(path) // the running serve process
	if err != nil {
		t.Fatal(err)
	}
	// rotate works with no admin token yet, like init
	first, err := server.RotateAdmin()
	if err != nil || !strings.HasPrefix(first, "gpa_") {
		t.Fatalf("RotateAdmin with no admin = %q, %v", first, err)
	}
	_, u, err := server.AddUser("lew")
	if err != nil {
		t.Fatal(err)
	}
	cli, err := OpenStore(path) // the CLI, a second process
	if err != nil {
		t.Fatal(err)
	}
	second, err := cli.RotateAdmin()
	if err != nil || !strings.HasPrefix(second, "gpa_") || second == first {
		t.Fatalf("RotateAdmin = %q, %v", second, err)
	}
	if _, ok := server.Identify(first); ok {
		t.Fatal("the old admin token still works after rotate")
	}
	if id, ok := server.Identify(second); !ok || id.Role != RoleAdmin {
		t.Fatalf("Identify(new admin) = %+v, %v", id, ok)
	}
	if us := server.Users(); len(us) != 1 || us[0].ID != u.ID {
		t.Fatalf("rotate lost users: %+v", us)
	}
}
