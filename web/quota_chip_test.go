package web

import (
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// The header's quota chips (restored in v1.32.4): one compact chip per CLI
// with an actual reading, the higher of its 5-hour and 7-day share used, the
// colour from the same thresholds as quotafeed.go budgetMode.

type chipOut struct {
	CLI     string  `json:"cli"`
	Pct     int     `json:"pct"`
	Level   string  `json:"level"`
	Windows []chipW `json:"windows"`
}

type chipW struct {
	Label string `json:"label"`
	Pct   int    `json:"pct"`
	Level string `json:"level"`
	Reset string `json:"resetsAt"`
}

func runQuotaChips(t *testing.T, quotasJSON string) []chipOut {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	app := readWebFile(t, "app.js")
	var src strings.Builder
	for _, c := range []string{"QUOTA_CLI", "QUOTA_CLI_ORDER"} {
		i := strings.Index(app, "const "+c+" =")
		if i < 0 {
			t.Fatalf("app.js has no const %s", c)
		}
		src.WriteString(app[i : i+strings.Index(app[i:], "\n")+1])
	}
	for _, fn := range []string{"quotaWindowKind", "quotaWindowLevel", "quotaCliChips"} {
		src.WriteString(jsFunc(t, app, fn))
		src.WriteString("\n}\n")
	}
	src.WriteString("console.log(JSON.stringify(quotaCliChips(" + quotasJSON + ")))")
	raw, err := exec.Command("node", "-e", src.String()).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	var out []chipOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &out); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, raw)
	}
	return out
}

func quotaRow(provider string, mins int, used float64, reset string) string {
	b, _ := json.Marshal(map[string]interface{}{"providerId": provider, "mode": "normal", "confidence": "actual", "usedPercent": used, "windowMinutes": mins, "resetsAt": reset})
	return string(b)
}

func TestQuotaChipShowsTheHigherWindowAndTheThreeStates(t *testing.T) {
	cases := []struct {
		name        string
		h5, d7      float64
		wantPct     int
		wantLevel   string
		wantWindows int
	}{
		{"normal", 40, 20, 40, "normal", 2},
		{"7d is the higher one", 10, 60, 60, "normal", 2},
		{"careful at 70% of 5h", 70, 10, 70, "careful", 2},
		{"careful at 75% of 7d", 10, 75, 75, "careful", 2},
		{"7d at 74% is still normal", 10, 74, 74, "normal", 2},
		{"tight at 85% of 5h", 85, 10, 85, "tight", 2},
		{"tight at 88% of 7d", 10, 88, 88, "tight", 2},
		{"7d at 87% is careful", 10, 87, 87, "careful", 2},
		{"stop level reads as tight", 96, 10, 96, "tight", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q := "[" + quotaRow("anthropic", 300, c.h5, "2026-12-10T07:00:00Z") + "," + quotaRow("anthropic", 10080, c.d7, "2026-12-15T07:00:00Z") + "]"
			got := runQuotaChips(t, q)
			if len(got) != 1 || got[0].CLI != "claude" {
				t.Fatalf("want one claude chip, got %+v", got)
			}
			if got[0].Pct != c.wantPct || got[0].Level != c.wantLevel || len(got[0].Windows) != c.wantWindows {
				t.Fatalf("got %+v, want pct %d level %s", got[0], c.wantPct, c.wantLevel)
			}
			if got[0].Windows[0].Label != "5h" || got[0].Windows[1].Label != "7d" || got[0].Windows[1].Reset == "" {
				t.Fatalf("the popover needs 5h then 7d with a reset time: %+v", got[0].Windows)
			}
		})
	}
}

func TestQuotaChipsPerCLIInOrderAndSkipWhatIsNotActual(t *testing.T) {
	q := "[" + quotaRow("google", 300, 5, "") + "," +
		quotaRow("openai", 300, 90, "2026-12-10T07:00:00Z") + "," +
		quotaRow("anthropic", 300, 30, "2026-12-10T07:00:00Z") + "," +
		`{"providerId":"anthropic","confidence":"stale","windowMinutes":10080,"usedPercent":99}` + "," +
		`{"providerId":"other","confidence":"actual","usedPercent":99,"windowMinutes":300}]`
	got := runQuotaChips(t, q)
	var order []string
	for _, c := range got {
		order = append(order, c.CLI)
	}
	if strings.Join(order, ",") != "claude,codex,agy" {
		t.Fatalf("order = %v, want claude,codex,agy (unknown providers and no-reading CLIs left out)", order)
	}
	if got[0].Pct != 30 || got[0].Level != "normal" || len(got[0].Windows) != 1 {
		t.Errorf("a stale window must not count: %+v", got[0])
	}
	if got[1].Level != "tight" {
		t.Errorf("codex at 90%% must be tight: %+v", got[1])
	}
	if len(runQuotaChips(t, "[]")) != 0 {
		t.Error("no readings, no chips")
	}
}

func TestHeaderDrawsAQuotaChipPerCLIWithAGameIcon(t *testing.T) {
	app := readWebFile(t, "app.js")
	energy := jsFunc(t, app, "renderEnergy")
	for _, want := range []string{"quotaCliChips(", "qCli", "qSum", "icon('quota-s')", "qPop"} {
		if !strings.Contains(energy, want) {
			t.Errorf("renderEnergy lost %q", want)
		}
	}
	if !strings.Contains(energy, "tokenChipNode(") {
		t.Error("the token chip stays beside the quota chips")
	}
	html := readWebFile(t, "index.html")
	top := html[strings.Index(html, `<header class="top">`):]
	top = top[:strings.Index(top, "</header>")]
	if !strings.Contains(top, `id="energy"`) {
		t.Error("the header lost #energy, the quota chips' home")
	}
	if !strings.Contains(html, `id="ic-quota-s"`) {
		t.Error("the sprite lost the quota icon")
	}
}

func TestQuotaChipsCollapseOnANarrowHeaderWithoutOverflow(t *testing.T) {
	css := readWebFile(t, "styles.css")
	narrow := regexp.MustCompile(`(?s)/\* quota chips narrow \*/\s*@media \(max-width: 700px\) \{(.*?)\n\}`).FindStringSubmatch(css)
	if narrow == nil {
		t.Fatal("styles.css has no `quota chips narrow` rule for 700px")
	}
	for _, want := range []string{".qCli", ".qSum", ".tokChip"} {
		if !strings.Contains(narrow[1], want) {
			t.Errorf("the narrow rule must handle %s", want)
		}
	}
	if !regexp.MustCompile(`\.qSum\s*\{[^}]*display:\s*none`).MatchString(css) {
		t.Error("the summary chip is for narrow screens only; hide it on wide ones")
	}
	for _, c := range []string{"normal", "careful", "tight"} {
		if !strings.Contains(css, ".qBadge."+c) {
			t.Errorf("no colour for the %s state", c)
		}
	}
}
