package world

import (
	"os"
	"testing"
)

func TestModelTierOf(t *testing.T) {
	tiers := ModelTiers{ClaudeTop: "claude-opus-5-5", ClaudeSmall: "claude-haiku-5-5", CodexTop: "gpt-top", CodexSmall: "gpt-small"}
	defs := ModelDefaults{ClaudeAdmin: "claude-sonnet-5-5", ClaudeNew: "claude-sonnet-5-5", Codex: "gpt-mid"}
	for _, tc := range []struct{ model, want string }{
		{"claude-haiku-5-5", "small"},
		{"claude-haiku-5-5-20261201", "small"},
		{"claude-sonnet-5-5", "mid"},
		{"claude-sonnet-5-5[1m]", "mid"},
		{"claude-opus-5-5", "top"},
		{"opus", "top"},
		{"claude-fable-5-2", ""},
		{"<synthetic>", ""},
		{"", ""},
		{"gpt-small", "small"},
		{"gpt-mid", "mid"},
		{"gpt-top", "top"},
		{"gpt-unknown", ""},
		{"gemini-x", ""},
	} {
		if got := modelTierOf(tc.model, tiers, defs); got != tc.want {
			t.Errorf("modelTierOf(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}

func TestSubAgentModelEdgeCases(t *testing.T) {
	f := newSubFixture(t, "22222222-2222-2222-2222-222222222222")
	p := f.agent("a1", "finder")
	c := &Collector{subs: map[string]*subAgentFile{}}
	read := func() SubAgent {
		fi, _ := os.Stat(p)
		return c.subAgentDetail(p, fi)
	}
	// before its first reply: nothing, never a wrong value
	appendSubLine(t, p, `{"type":"user","isSidechain":true,"timestamp":"2026-12-02T17:00:00Z","message":{"role":"user","content":"go"}}`+"\n")
	if m := read().Model; m != "" {
		t.Fatalf("model before first reply = %q", m)
	}
	appendSubLine(t, p, assistantLine("m1", "claude-haiku-5-5-20261201", 1, 0, 1, 0))
	if m := read().Model; m != "claude-haiku-5-5-20261201" {
		t.Fatalf("model = %q", m)
	}
	// Claude Code writes <synthetic> for its own notices: not a model, hidden
	appendSubLine(t, p, assistantLine("m2", "<synthetic>", 0, 0, 0, 0))
	if m := read().Model; m != "claude-haiku-5-5-20261201" {
		t.Fatalf("synthetic replaced the model: %q", m)
	}
}

func TestSubAgentTierAndTally(t *testing.T) {
	f := newSubFixture(t, "33333333-3333-3333-3333-333333333333")
	for id, m := range map[string]string{"a1": "claude-haiku-5-5", "a2": "claude-haiku-5-5", "a3": "claude-sonnet-5-5", "a4": "claude-opus-5-5", "a5": "", "a6": "claude-fable-5-2"} {
		p := f.agent(id, "general-purpose")
		if m != "" {
			appendSubLine(t, p, assistantLine("m"+id, m, 1, 0, 1, 0))
		}
	}
	c := &Collector{subs: map[string]*subAgentFile{}, ModelTier: func(m string) string {
		return modelTierOf(m, ModelTiers{ClaudeTop: "claude-opus-5-5", ClaudeSmall: "claude-haiku-5-5"}, ModelDefaults{ClaudeAdmin: "claude-sonnet-5-5"})
	}}
	subs, tally := c.subAgents(f.parent, "33333333-3333-3333-3333-333333333333")
	if len(subs) != 6 || tally == nil || tally.Tiers == nil {
		t.Fatalf("subs=%d tally=%+v", len(subs), tally)
	}
	if *tally.Tiers != (SubAgentTiers{Small: 2, Mid: 1, Top: 1}) {
		t.Fatalf("tiers = %+v", *tally.Tiers)
	}
	for _, sa := range subs {
		want := map[string]string{"claude-haiku-5-5": "small", "claude-sonnet-5-5": "mid", "claude-opus-5-5": "top"}[sa.Model]
		if sa.ModelTier != want {
			t.Errorf("%s %q tier = %q, want %q", sa.ID, sa.Model, sa.ModelTier, want)
		}
	}
}
