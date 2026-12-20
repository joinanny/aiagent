package world

import (
	"os"
	"testing"
)

// A helper shows the model it ran on (the last assistant line) and its input,
// output and cache-read tokens.
func TestSubAgentDetailModelAndTokens(t *testing.T) {
	f := newSubFixture(t, "11111111-1111-1111-1111-111111111111")
	p := f.agent("a1", "finder")
	appendSubLine(t, p, assistantLine("m1", "claude-haiku-5-5", 10, 5, 7, 100))
	appendSubLine(t, p, assistantLine("m2", "claude-sonnet-5-5", 20, 0, 3, 50))
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	c := &Collector{subs: map[string]*subAgentFile{}}
	sa := c.subAgentDetail(p, fi)
	if sa.Model != "claude-sonnet-5-5" {
		t.Fatalf("model = %q", sa.Model)
	}
	if sa.In != 35 || sa.Out != 10 || sa.Cache != 150 {
		t.Fatalf("in/out/cache = %d/%d/%d", sa.In, sa.Out, sa.Cache)
	}
}
