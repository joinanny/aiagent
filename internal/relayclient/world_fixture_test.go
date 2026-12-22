package relayclient

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/audit"
	"github.com/joinanny/aiagent/internal/relaycrypto"
	"github.com/joinanny/aiagent/internal/world"
)

// failRunner answers every external command with an error: the snapshot is built from the fixture alone.
type failRunner struct{}

func (failRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	return nil, errors.New("no external commands in tests")
}

// worldFix is a real world.Service on a real fiber app, with a root admin token, an admin phone and a
// user's phone. Nothing is faked above the handler chain.
type worldFix struct {
	home     string
	stateDir string
	proc     string
	app      *fiber.App
	svc      *world.Service
	store    *world.Store
	rootTok  string
	adminDev world.DeviceToken
	adminTok string
	userDev  world.DeviceToken
	userTok  string
}

func newWorldFix(t *testing.T) *worldFix {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	col := &world.Collector{Homes: []string{home}, ProcRoot: filepath.Join(dir, "proc"), RunsDir: filepath.Join(dir, "runs"), AgcmdPath: "agcmd", TmuxPath: "tmux", Runner: failRunner{}, Now: func() time.Time { return time.Date(2026, 11, 4, 10, 20, 0, 0, time.UTC) }, ServiceHome: home, Sleep: func(time.Duration) {}, ClaudeEnv: func(string) string { return "" }}
	store := world.NewStore(filepath.Join(dir, "state"))
	au, err := audit.Open(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { au.Close() })
	svc := world.NewService(store, col, au)
	app := fiber.New(fiber.Config{Immutable: true, BodyLimit: world.MaxUploadBody}) // as cmd/aiagent
	svc.Mount(app)
	f := &worldFix{stateDir: filepath.Join(dir, "state"), home: home, proc: filepath.Join(dir, "proc"), app: app, svc: svc, store: store}
	if f.rootTok, err = store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	if f.adminDev, f.adminTok, err = store.AddDevice(world.Identity{Role: world.RoleAdmin}, world.DeviceInfo{Name: "AdminPhone"}); err != nil {
		t.Fatal(err)
	}
	u, _, err := store.AddUser("anna", "anna")
	if err != nil {
		t.Fatal(err)
	}
	if f.userDev, f.userTok, err = store.AddDevice(world.Identity{Role: world.RoleUser, Name: u.Name, OSUser: u.OSUser, UserID: u.ID}, world.DeviceInfo{Name: "AnnaPhone"}); err != nil {
		t.Fatal(err)
	}
	return f
}

// http does a normal request to the app, as the HTTP listener would.
func (f *worldFix) http(t *testing.T, path, tok string) (int, string, string) {
	t.Helper()
	r := httptest.NewRequest("GET", "/aiagent/api"+path, nil)
	if tok != "" {
		r.Header.Set(world.TokenHeader, tok)
	}
	resp, err := f.app.Test(r, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
}

// bind puts a world device token on the relay allowlist (store only) and returns its deviceHash.
func (f *worldFix) bind(t *testing.T, st *relaycrypto.DeviceStore, d world.DeviceToken) string {
	t.Helper()
	srv := relaycrypto.NewServer(mustID(t), relaycrypto.Options{Store: st})
	k, _ := relaycrypto.GenerateDeviceKey(nil)
	h, err := srv.AllowBoundDevice(k.Public, relaycrypto.DeviceBinding{DeviceID: d.ID, Name: d.Name, TokenHash: d.Hash})
	if err != nil {
		t.Fatal(err)
	}
	return h
}
