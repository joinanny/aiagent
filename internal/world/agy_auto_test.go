package world

import (
	"context"
	"sync"
	"testing"
	"time"
)

// fakeAgyPane is a stateful agy screen: mode is the footer shown now ("" means
// no footer), and next says where one BTab takes it.
type fakeAgyPane struct {
	mode string
	next map[string]string
	keys []string
}

func (p *fakeAgyPane) read(context.Context) (string, error) {
	if p.mode == "" {
		return "starting agy\n", nil
	}
	return "some chat text\n" + p.mode + " · gemini-4-hydrogen-medium · high\n", nil
}

func (p *fakeAgyPane) send(_ context.Context, key string) error {
	p.keys = append(p.keys, key)
	if n, ok := p.next[p.mode]; ok {
		p.mode = n
	}
	return nil
}

func (p *fakeAgyPane) run() bool {
	return enableAgyAutoMode(context.Background(), p.read, p.send, func(time.Duration) {}, func(string) {})
}

// recRunner records every tmux call and answers capture-pane with a fixed screen.
type recRunner struct {
	mu     sync.Mutex
	screen string
	calls  [][]string
}

func (r *recRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string(nil), args...))
	if len(args) > 0 && args[0] == "capture-pane" {
		return []byte(r.screen), nil
	}
	return nil, nil
}

// panicRunner stands in for a tmux runner that fails in the middle of the check.
type panicRunner struct{}

func (panicRunner) Run(context.Context, string, ...string) ([]byte, error) {
	panic("tmux runner broke")
}

// syncAgyAuto runs the check inline, so a hook test sees its tmux calls at once.
func syncAgyAuto(f func()) { f() }

func TestAgyFooterModeReadsTheModeWord(t *testing.T) {
	cases := map[string]string{
		"accept-edits · gemini-4-hydrogen-medium · high": "accept-edits",
		"auto · gemini-4-hydrogen-medium · high":         "auto",
		"plan · gemini-4-hydrogen-medium · high":         "plan",
		"edits & safe commands auto-approved":            "",
		"":                                               "",
	}
	for line, want := range cases {
		if got := agyFooterMode("chat\n" + line + "\n"); got != want {
			t.Errorf("agyFooterMode(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestAgyAutoAcceptsAutoAfterOneBTab(t *testing.T) {
	p := &fakeAgyPane{mode: "accept-edits", next: map[string]string{"accept-edits": "auto", "auto": "plan", "plan": "accept-edits"}}
	if !p.run() {
		t.Fatal("enableAgyAutoMode = false, want true when one BTab reaches auto")
	}
	if len(p.keys) != 1 || p.keys[0] != "BTab" {
		t.Fatalf("keys = %v, want exactly [BTab]", p.keys)
	}
	if p.mode != "auto" {
		t.Fatalf("final mode = %q, want auto", p.mode)
	}
}

func TestAgyAutoSendsNoKeyWhenFooterNeverAppears(t *testing.T) {
	p := &fakeAgyPane{mode: "", next: map[string]string{}}
	if p.run() {
		t.Fatal("enableAgyAutoMode = true without a footer")
	}
	if len(p.keys) != 0 {
		t.Fatalf("keys = %v, want none", p.keys)
	}
}

func TestAgyAutoCorrectsALandingOnPlanBackToAcceptEdits(t *testing.T) {
	p := &fakeAgyPane{mode: "accept-edits", next: map[string]string{"accept-edits": "plan", "plan": "accept-edits"}}
	if p.run() {
		t.Fatal("enableAgyAutoMode = true, want false when the screen lands on plan")
	}
	if len(p.keys) != 2 {
		t.Fatalf("keys = %v, want two BTab (to plan, then back)", p.keys)
	}
	if p.mode == "plan" || p.mode != "accept-edits" {
		t.Fatalf("final mode = %q, want accept-edits, never plan", p.mode)
	}
}

func TestAgyAutoSpawnHookDoesNothingWhenPolicyOff(t *testing.T) {
	r := &recRunner{screen: "accept-edits · gemini-4-hydrogen-medium · high\n"}
	c := &Collector{TmuxPath: "tmux", Runner: r, Sleep: func(time.Duration) {}, AutoApprove: func() bool { return false }, agyAutoRunner: syncAgyAuto}
	c.enableAgyAutoAfterSpawn("aiagent-ws-test")
	if len(r.calls) != 0 {
		t.Fatalf("tmux calls with autoApproveStart off = %v, want none", r.calls)
	}
}

func TestAgyAutoSpawnHookSendsNoKeyWithoutFooter(t *testing.T) {
	r := &recRunner{screen: "starting agy\n"}
	c := &Collector{TmuxPath: "tmux", Runner: r, Sleep: func(time.Duration) {}, AutoApprove: func() bool { return true }, agyAutoRunner: syncAgyAuto}
	c.enableAgyAutoAfterSpawn("aiagent-ws-test")
	for _, call := range r.calls {
		if len(call) == 0 || call[0] != "capture-pane" {
			t.Fatalf("tmux call %v, want only capture-pane while no footer shows", call)
		}
	}
	if len(r.calls) == 0 {
		t.Fatal("no capture-pane call with autoApproveStart on")
	}
}

// The wait must not hold managedMu: while agy never shows a footer, another
// user of the managed-sessions lock still gets it at once.
func TestAgyAutoWaitDoesNotHoldManagedLock(t *testing.T) {
	r := &recRunner{screen: "starting agy\n"}
	release := make(chan struct{})
	defer close(release)
	c := &Collector{TmuxPath: "tmux", Runner: r, Sleep: func(time.Duration) { <-release }, AutoApprove: func() bool { return true }}

	c.managedMu.Lock()
	returned := make(chan struct{})
	go func() {
		c.enableAgyAutoAfterSpawn("aiagent-ws-test")
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("enableAgyAutoAfterSpawn blocked the caller instead of returning")
	}
	c.managedMu.Unlock()

	taken := make(chan struct{})
	go func() {
		c.managedMu.Lock()
		c.managedMu.Unlock()
		close(taken)
	}()
	select {
	case <-taken:
	case <-time.After(2 * time.Second):
		t.Fatal("managedMu held while agy waits for its footer")
	}
}

// A failure inside the check is contained: the caller never panics.
func TestAgyAutoPanicIsContained(t *testing.T) {
	c := &Collector{TmuxPath: "tmux", Runner: panicRunner{}, Sleep: func(time.Duration) {}, AutoApprove: func() bool { return true }, agyAutoRunner: syncAgyAuto}
	c.enableAgyAutoAfterSpawn("aiagent-ws-test")
}
