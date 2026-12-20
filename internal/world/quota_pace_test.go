package world

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// paceAt builds a quota whose window resets minutesToReset after now.
func paceAt(now time.Time, used *float64, windowMinutes, minutesToReset int, confidence string) Quota {
	reset := now.Add(time.Duration(minutesToReset) * time.Minute)
	return Quota{
		ProviderID:    "anthropic",
		Confidence:    confidence,
		UsedPercent:   used,
		WindowMinutes: windowMinutes,
		ResetsAt:      &reset,
	}
}

func paceUsed(v float64) *float64 { return &v }

func TestQuotaPaceProjectsTheWindowAtTheCurrentPace(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name           string
		used           *float64
		windowMinutes  int
		minutesToReset int
		confidence     string
		wantNil        bool
		wantElapsed    float64
		wantProjected  float64
		wantToReset    int
		wantToExhaust  int
		wantState      string
	}{
		// 5-hour window, halfway through (150 of 300 minutes left).
		{name: "5h halfway 20% under", used: paceUsed(20), windowMinutes: 300, minutesToReset: 150, confidence: "actual",
			wantElapsed: 50, wantProjected: 40, wantToReset: 150, wantState: "under"},
		{name: "5h halfway 45% on", used: paceUsed(45), windowMinutes: 300, minutesToReset: 150, confidence: "actual",
			wantElapsed: 50, wantProjected: 90, wantToReset: 150, wantState: "on"},
		{name: "5h halfway 60% over", used: paceUsed(60), windowMinutes: 300, minutesToReset: 150, confidence: "actual",
			wantElapsed: 50, wantProjected: 120, wantToReset: 150, wantToExhaust: 100, wantState: "over"},
		{name: "5h already at 100 is over and exhausted now", used: paceUsed(100), windowMinutes: 300, minutesToReset: 150, confidence: "actual",
			wantElapsed: 50, wantProjected: 200, wantToReset: 150, wantToExhaust: 0, wantState: "over"},

		// 7-day window, halfway through (5040 of 10080 minutes left).
		{name: "7d halfway 20% under", used: paceUsed(20), windowMinutes: 10080, minutesToReset: 5040, confidence: "actual",
			wantElapsed: 50, wantProjected: 40, wantToReset: 5040, wantState: "under"},
		{name: "7d halfway 60% over", used: paceUsed(60), windowMinutes: 10080, minutesToReset: 5040, confidence: "actual",
			wantElapsed: 50, wantProjected: 120, wantToReset: 5040, wantToExhaust: 3360, wantState: "over"},

		// Too early to project: under 5% of the window has passed.
		{name: "2% elapsed is nil", used: paceUsed(1), windowMinutes: 300, minutesToReset: 294, confidence: "actual", wantNil: true},
		// Exactly 5% is allowed.
		{name: "5% elapsed is projected", used: paceUsed(4), windowMinutes: 300, minutesToReset: 285, confidence: "actual",
			wantElapsed: 5, wantProjected: 80, wantToReset: 285, wantState: "under"},

		{name: "stale is nil", used: paceUsed(20), windowMinutes: 300, minutesToReset: 150, confidence: "stale", wantNil: true},
		{name: "unknown is nil", used: paceUsed(20), windowMinutes: 300, minutesToReset: 150, confidence: "unknown", wantNil: true},
		{name: "window 0 is nil", used: paceUsed(20), windowMinutes: 0, minutesToReset: 150, confidence: "actual", wantNil: true},
		{name: "used nil is nil", used: nil, windowMinutes: 300, minutesToReset: 150, confidence: "actual", wantNil: true},

		// Reset not after now.
		{name: "reset in the past is nil", used: paceUsed(20), windowMinutes: 300, minutesToReset: -5, confidence: "actual", wantNil: true},
		{name: "reset exactly now is nil", used: paceUsed(20), windowMinutes: 300, minutesToReset: 0, confidence: "actual", wantNil: true},

		// Reset farther away than the window: clamped to the window, so elapsed is 0 and too early.
		{name: "reset beyond window is clamped, not negative", used: paceUsed(20), windowMinutes: 300, minutesToReset: 400, confidence: "actual", wantNil: true},

		// Very little window elapsed but high use: projection is capped at 999.
		{name: "tiny elapsed high use is capped at 999", used: paceUsed(90), windowMinutes: 300, minutesToReset: 280, confidence: "actual",
			wantElapsed: 20.0 / 3.0, wantProjected: 999, wantToReset: 280, wantToExhaust: 2, wantState: "over"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := paceAt(now, tc.used, tc.windowMinutes, tc.minutesToReset, tc.confidence)
			got := quotaPace(q, now)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("want nil pace, got %+v", *got)
				}
				return
			}
			if got == nil {
				t.Fatal("want pace, got nil")
			}
			if math.Abs(got.ElapsedPercent-tc.wantElapsed) > 0.01 {
				t.Errorf("elapsedPercent = %v, want %v", got.ElapsedPercent, tc.wantElapsed)
			}
			if math.Abs(got.ProjectedPercent-tc.wantProjected) > 0.01 {
				t.Errorf("projectedPercent = %v, want %v", got.ProjectedPercent, tc.wantProjected)
			}
			if got.MinutesToReset != tc.wantToReset {
				t.Errorf("minutesToReset = %d, want %d", got.MinutesToReset, tc.wantToReset)
			}
			if got.MinutesToExhaust != tc.wantToExhaust {
				t.Errorf("minutesToExhaust = %d, want %d", got.MinutesToExhaust, tc.wantToExhaust)
			}
			if got.State != tc.wantState {
				t.Errorf("state = %q, want %q", got.State, tc.wantState)
			}
		})
	}
}

func TestQuotaPaceJSONUsesTheContractNames(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	withPace := paceAt(now, paceUsed(60), 300, 150, "actual")
	withPace.Pace = quotaPace(withPace, now)
	b, err := json.Marshal(withPace)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Pace map[string]any `json:"pace"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Pace == nil {
		t.Fatalf("pace key missing: %s", b)
	}
	for _, k := range []string{"elapsedPercent", "projectedPercent", "minutesToReset", "minutesToExhaust", "state"} {
		if _, ok := got.Pace[k]; !ok {
			t.Errorf("pace.%s missing: %s", k, b)
		}
	}
	if got.Pace["state"] != "over" {
		t.Errorf("pace.state = %v, want over", got.Pace["state"])
	}

	noPace := paceAt(now, paceUsed(60), 300, 150, "stale")
	b, err = json.Marshal(noPace)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["pace"]; ok {
		t.Errorf("pace key must be absent when there is no projection: %s", b)
	}
}

func TestCollectorAttachesQuotaPace(t *testing.T) {
	e := newEnv(t)
	e.now = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	if err := os.MkdirAll(filepath.Dir(e.col.agyTokenPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(e.col.agyTokenPath(), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(e.col.serviceHome(), ".gemini", usageFile), []byte(`{"observedAt":"2026-01-01T23:00:00Z","fiveHour":{"usedPercent":12,"resetsAt":"2026-01-01T23:30:00Z"},"sevenDay":{"usedPercent":34,"resetsAt":"2026-01-05T00:00:00Z"}}`), 0o600)

	snap := e.col.Snapshot(context.Background())
	var found bool
	for _, q := range snap.Quotas {
		if q.Confidence != "actual" {
			if q.Pace != nil {
				t.Errorf("%s: non-actual quota got a pace", q.ProviderID)
			}
			continue
		}
		if q.Pace == nil {
			t.Fatalf("actual quota %s/%d has no pace", q.ProviderID, q.WindowMinutes)
		}
		found = true
	}
	if !found {
		t.Fatalf("no actual quota in snapshot: %+v", snap.Quotas)
	}
}
