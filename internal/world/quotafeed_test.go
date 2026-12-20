package world

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fp(v float64) *float64 { return &v }

func TestBudgetMode(t *testing.T) {
	fresh := time.Minute
	cases := []struct {
		name string
		in   budgetInput
		want string
	}{
		{"all low", budgetInput{FiveHour: fp(10), SevenDay: fp(20), Ahead: fp(0), Age: fresh}, "normal"},
		{"five stop", budgetInput{FiveHour: fp(95), SevenDay: fp(10), Ahead: fp(0), Age: fresh}, "stop"},
		{"seven stop", budgetInput{FiveHour: fp(10), SevenDay: fp(95), Ahead: fp(0), Age: fresh}, "stop"},
		{"five 94 is tight", budgetInput{FiveHour: fp(94), SevenDay: fp(10), Ahead: fp(0), Age: fresh}, "tight"},
		{"five 85 tight", budgetInput{FiveHour: fp(85), Ahead: fp(0), Age: fresh}, "tight"},
		{"seven 88 tight", budgetInput{SevenDay: fp(88), Ahead: fp(0), Age: fresh}, "tight"},
		{"ahead 20 tight", budgetInput{FiveHour: fp(10), SevenDay: fp(50), Ahead: fp(20), Age: fresh}, "tight"},
		{"five 84 careful", budgetInput{FiveHour: fp(84), Ahead: fp(0), Age: fresh}, "careful"},
		{"five 70 careful", budgetInput{FiveHour: fp(70), Ahead: fp(0), Age: fresh}, "careful"},
		{"seven 75 careful", budgetInput{SevenDay: fp(75), Ahead: fp(0), Age: fresh}, "careful"},
		{"ahead 10 careful", budgetInput{SevenDay: fp(30), Ahead: fp(10), Age: fresh}, "careful"},
		{"ahead 9.9 normal", budgetInput{SevenDay: fp(30), Ahead: fp(9.9), Age: fresh}, "normal"},
		{"negative ahead normal", budgetInput{SevenDay: fp(5), Ahead: fp(-40), Age: fresh}, "normal"},
		{"stale", budgetInput{FiveHour: fp(1), SevenDay: fp(1), Ahead: fp(0), Age: 31 * time.Minute}, "unknown"},
		{"stale even when high", budgetInput{FiveHour: fp(99), Age: time.Hour}, "unknown"},
		{"30 min still fresh", budgetInput{FiveHour: fp(1), Age: 30 * time.Minute}, "normal"},
		{"no numbers", budgetInput{Age: fresh}, "unknown"},
	}
	for _, c := range cases {
		if got := budgetMode(c.in); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func TestBuildQuotaFeed(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	obs := now.Add(-2 * time.Minute)
	r5, r7 := now.Add(2*time.Hour), now.Add(7*24*time.Hour/2) // half the week elapsed
	q := func(p string, min int, used float64, r time.Time) Quota {
		return Quota{ProviderID: p, WindowMinutes: min, Confidence: "actual", UsedPercent: fp(used), ResetsAt: &r, ObservedAt: &obs, Source: "secret-account@x.y"}
	}
	qs := []Quota{
		q("anthropic", 300, 40, r5), q("anthropic", 10080, 75, r7),
		{ProviderID: "openai", Confidence: "unknown"},
		{ProviderID: "google", WindowMinutes: 300, Confidence: "stale", ObservedAt: &obs},
	}
	feed := buildQuotaFeed(qs, now)
	if len(feed) != 1 {
		t.Fatalf("want only claude, got %v", feed)
	}
	c := feed["claude"]
	if c.Budget.PaceSevenDay != 50 || c.Budget.Ahead != 25 || c.Budget.Mode != "tight" {
		t.Errorf("budget %+v", c.Budget)
	}
	raw, _ := json.Marshal(feed)
	if s := string(raw); strings.Contains(s, "secret-account") || strings.Contains(s, "x.y") || strings.Contains(s, "source") {
		t.Errorf("feed leaks: %s", s)
	}
}

func TestWriteQuotaFeedFile(t *testing.T) {
	dir := t.TempDir()
	s := &Service{OSUsers: &OSUsers{ModelDir: dir}}
	now := time.Now()
	obs := now
	r := now.Add(time.Hour)
	s.writeQuotaFeed([]Quota{{ProviderID: "anthropic", WindowMinutes: 300, Confidence: "actual", UsedPercent: fp(10), ResetsAt: &r, ObservedAt: &obs}}, now)
	p := filepath.Join(dir, "quota.json")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode())
	}
	var got map[string]quotaFeedCLI
	b, _ := os.ReadFile(p)
	if err := json.Unmarshal(b, &got); err != nil || got["claude"].FiveHour == nil || got["claude"].Budget.Mode != "unknown" && got["claude"].Budget.Mode != "normal" {
		t.Errorf("file %s err %v", b, err)
	}
}
