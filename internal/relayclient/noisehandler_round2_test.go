package relayclient

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaycrypto"
)

type genGate struct {
	calls   atomic.Int32
	entered [2]chan struct{}
	release [2]chan struct{}
}

func (g *genGate) Read(p []byte) (int, error) {
	n := int(g.calls.Add(1)) - 1
	if n < 2 {
		close(g.entered[n])
		<-g.release[n]
	}
	return rand.Read(p)
}
func genWait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("barrier timed out")
	}
}

func TestNoiseHandlerOverlappingHandshakeGenerations(t *testing.T) {
	r := newHandlerRig(t)
	g := &genGate{}
	for i := range g.entered {
		g.entered[i] = make(chan struct{})
		g.release[i] = make(chan struct{})
	}
	r.srv = relaycrypto.NewServer(r.id, relaycrypto.Options{Rand: g})
	k, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.srv.AllowDevice(k.Public); err != nil {
		t.Fatal(err)
	}
	r.dev, err = relaycrypto.NewDevice(k, r.id.ServerID(), r.id.StaticPublic(), r.id.SigningPublic(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.h.Server = r.srv
	defer r.srv.Revoke(r.dev.Hash())
	_, m1, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	_, mNew, err := r.dev.StartReconnect()
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		b   []byte
		err error
	}
	oldDone, newDone := make(chan result, 1), make(chan result, 1)
	go func() { b, e := r.h.Serve(7, m1); oldDone <- result{b, e} }()
	genWait(t, g.entered[0])
	r.h.Closed(7)
	go func() { b, e := r.h.Serve(7, mNew); newDone <- result{b, e} }()
	genWait(t, g.entered[1])
	close(g.release[0])
	old := <-oldDone
	close(g.release[1])
	newer := <-newDone
	if old.err == nil || len(old.b) != 0 {
		t.Errorf("old generation returned %d bytes, err=%v", len(old.b), old.err)
	}
	if newer.err != nil {
		t.Errorf("legitimate replacement rejected: %v", newer.err)
	}
	r.h.Closed(7)
}

type genDelayedCloser struct {
	*NoiseHandler
	entered, release chan struct{}
	once             atomic.Bool
}

// gate blocks the first call, whichever Closed variant makes it.
func (h *genDelayedCloser) gate() {
	if h.once.CompareAndSwap(false, true) {
		close(h.entered)
		<-h.release
	}
}

func (h *genDelayedCloser) Closed(id uint32) {
	h.gate()
	h.NoiseHandler.Closed(id)
}

func (h *genDelayedCloser) ClosedGen(id, gen uint32) {
	h.gate()
	h.NoiseHandler.ClosedGen(id, gen)
}
func TestDropConnDelayedCloseCannotCloseReplacement(t *testing.T) {
	r := newHandlerRig(t)
	h := &genDelayedCloser{NoiseHandler: r.h, entered: make(chan struct{}), release: make(chan struct{})}
	c := &Client{Handler: h}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{c: c, conn: newFakeConn(), ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	s.open(7, 0)
	s.mu.Lock()
	old := s.conns[7]
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.dropConn(7, old, true); close(done) }()
	genWait(t, h.entered)
	// The replacement must not come up while the old teardown is running, so
	// open waits for it; the callback is released after a short pause.
	opened := make(chan struct{})
	go func() { s.open(7, 0); close(opened) }()
	select {
	case <-opened:
		t.Error("open installed a replacement while the old connection was still being torn down")
	case <-time.After(100 * time.Millisecond):
	}
	close(h.release)
	genWait(t, opened)
	afterOpen := len(s.conn.(*fakeConn).written())
	r.open(t, 7)
	replacement := r.h.conns[connRef{7, 0}]
	genWait(t, done)
	if r.h.conns[connRef{7, 0}] != replacement {
		t.Error("old drop callback removed replacement Noise session")
	}
	if _, err := replacement.Seal(nil); err != nil {
		t.Errorf("replacement closed: %v", err)
	}
	for _, f := range s.conn.(*fakeConn).written()[afterOpen:] {
		var m struct {
			Op   string `json:"op"`
			Conn uint32 `json:"conn"`
		}
		if f.t == Text && json.Unmarshal(f.b, &m) == nil && m.Op == "close" && m.Conn == 7 {
			t.Error("old drop sent relay close after replacement was installed")
		}
	}
	s.drop(7, false)
	cancel()
	s.wg.Wait()
}

// R2-3 / R3-5: the wrangler-backed e2e tests skip without wrangler, so CI must
// opt in to AIAGENT_REQUIRE_WRANGLER=1, install the Worker's dependencies and
// really run the Worker unit tests and the Go e2e tests inside the relay-e2e
// job, or a broken Worker start-up turns the suite silently green.
func TestCIRequiresWrangler(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	ci := string(b)
	i := strings.Index(ci, "\n  relay-e2e:")
	if i < 0 {
		t.Fatal("ci.yml has no relay-e2e job")
	}
	job := ci[i+1:]
	if j := strings.Index(job[1:], "\n  # "); j >= 0 { // the next job's comment
		job = job[:j+1]
	}
	for _, want := range []string{
		`AIAGENT_REQUIRE_WRANGLER: "1"`,
		"npm ci",
		"run: cd relay && npm test",
		"run: cd web/relay && npm ci --ignore-scripts",
		"run: cd web/relay && npm test",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("relay-e2e job lacks %q", want)
		}
	}

	// The job must run EVERY real-Worker test of this package, not just the
	// ones whose name happens to contain a fixed word (gap C1: `-run 'E2E'`
	// left Pair/SSE/Revoke/BridgeOverRealWorker out). Take the -run pattern of
	// the job's `go test ... ./internal/relayclient` line and check that it
	// matches every Test function in the non-tagged e2e_*_test.go files.
	runRe := regexp.MustCompile(`go test [^\n]*-run '([^']+)'[^\n]* \./internal/relayclient`)
	m := runRe.FindStringSubmatch(job)
	if m == nil {
		t.Fatal("relay-e2e job has no `go test -run '<pattern>' ./internal/relayclient` step")
	}
	pat, err := regexp.Compile(m[1])
	if err != nil {
		t.Fatalf("relay-e2e -run pattern %q: %v", m[1], err)
	}
	files, err := filepath.Glob("e2e_*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no e2e_*_test.go files found: %v", err)
	}
	decl := regexp.MustCompile(`(?m)^func (Test\w+)\(t \*testing\.T\)`)
	found := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "//go:build") {
			continue // tagged files (relaye2e) are not part of the default build
		}
		for _, d := range decl.FindAllStringSubmatch(string(src), -1) {
			found++
			if !pat.MatchString(d[1]) {
				t.Errorf("relay-e2e -run %q does not select %s (%s)", m[1], d[1], f)
			}
		}
	}
	if found < 5 {
		t.Errorf("expected at least 5 untagged e2e tests, found %d", found)
	}
	if strings.Contains(m[0], "-short") {
		t.Error("relay-e2e go test step must not use -short")
	}
}

// R3-4: every action is pinned to a full commit SHA (version as a trailing
// comment, or an explicit TODO when it could not be resolved), checkout never
// persists the token, and the workflow stays read-only.
func TestCIActionsPinnedAndCheckoutKeepsNoToken(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	pinned := regexp.MustCompile(`^\s*(- )?uses: [A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40} # v\d+(\.\d+)*\s*$`)
	uses, checkouts := 0, 0
	for i, l := range lines {
		if !strings.Contains(l, "uses:") || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		uses++
		if !pinned.MatchString(l) {
			t.Errorf("ci.yml:%d not pinned to a full SHA with a version comment: %s", i+1, strings.TrimSpace(l))
		}
		if strings.Contains(l, "actions/checkout@") {
			checkouts++
			end := len(lines)
			for k := i + 1; k < len(lines); k++ { // this step's own keys, up to the next step
				if strings.HasPrefix(strings.TrimSpace(lines[k]), "- ") {
					end = k
					break
				}
			}
			if !strings.Contains(strings.Join(lines[i:end], "\n"), "persist-credentials: false") {
				t.Errorf("ci.yml:%d checkout without persist-credentials: false", i+1)
			}
		}
	}
	if uses == 0 || checkouts == 0 {
		t.Fatalf("found %d uses and %d checkouts: the test lost track of the workflow", uses, checkouts)
	}
	if !regexp.MustCompile(`(?m)^permissions:\n  contents: read$`).MatchString(string(b)) {
		t.Error("ci.yml lost top-level permissions: contents: read")
	}
}

// R2-1: generations must be distinct values, never zero-size pointers (which
// Go may make equal).
func TestHandshakeGenerationsNeverEqual(t *testing.T) {
	h := &NoiseHandler{}
	seen := map[uint64]bool{}
	for i := 0; i < 1000; i++ {
		h.mu.Lock()
		g := h.nextGenLocked()
		h.mu.Unlock()
		if seen[g] {
			t.Fatalf("generation %d issued twice", g)
		}
		seen[g] = true
	}
}

// slowCloser records Closed callbacks that are still running.
type slowCloser struct {
	NoiseHandler
	inflight atomic.Int32
}

func (h *slowCloser) Closed(id uint32) {
	h.inflight.Add(1)
	defer h.inflight.Add(-1)
	time.Sleep(200 * time.Microsecond)
	h.NoiseHandler.Closed(id)
}

func (h *slowCloser) ClosedGen(id, gen uint32) {
	h.inflight.Add(1)
	defer h.inflight.Add(-1)
	time.Sleep(200 * time.Microsecond)
	h.NoiseHandler.ClosedGen(id, gen)
}

// R2-2: with a reused id, no teardown of the old connection may still be
// running (or send its relay close) once the replacement is installed.
func TestDropConnReusedIDRace(t *testing.T) {
	h := &slowCloser{}
	c := &Client{Handler: h}
	c.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{c: c, conn: newFakeConn(), ctx: ctx, cancel: cancel, conns: map[uint32]*connState{}}
	for i := 0; i < 250; i++ {
		s.open(9, 0)
		s.mu.Lock()
		old := s.conns[9]
		s.mu.Unlock()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); s.dropConn(9, old, true) }()
		deadline := time.Now().Add(3 * time.Second)
		for h.inflight.Load() == 0 { // the old teardown is inside Closed
			if time.Now().After(deadline) {
				t.Fatalf("iteration %d: the old teardown never reached Closed", i)
			}
			runtime.Gosched()
		}
		s.open(9, 0)
		if n := h.inflight.Load(); n != 0 {
			t.Fatalf("iteration %d: %d teardown(s) of the old connection still running after the replacement was installed", i, n)
		}
		before := len(s.conn.(*fakeConn).written())
		wg.Wait()
		if after := len(s.conn.(*fakeConn).written()); after != before {
			t.Fatalf("iteration %d: stale relay close sent after the replacement was installed", i)
		}
		s.drop(9, false)
	}
	cancel()
	s.wg.Wait()
}
