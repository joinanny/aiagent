package world

import "strings"

// SubAgentTiers counts the sub-agents of a session by the tier of the model
// each ran on (the admin's tiers, modeltiers.go); one that has not replied yet
// or runs on a model no tier names is in none of them.
type SubAgentTiers struct {
	Small int `json:"small"`
	Mid   int `json:"mid"`
	Top   int `json:"top"`
}

// cleanSubModel is the model id of a transcript line, "" for what is not one
// (Claude Code writes "<synthetic>" for its own notices).
func cleanSubModel(m string) string {
	m = strings.TrimSpace(m)
	if m == "" || strings.HasPrefix(m, "<") {
		return ""
	}
	return m
}

// subClaudeFamily is opus, sonnet, haiku or fable for an id or alias such as
// "claude-haiku-5-5-20261201" or "claude-opus-5-5[1m]"; "" for any other.
func subClaudeFamily(m string) string {
	if i := strings.IndexByte(m, '['); i >= 0 {
		m = m[:i]
	}
	m = strings.ToLower(strings.TrimPrefix(strings.ToLower(m), "claude-"))
	f := strings.Split(m, "-")[0]
	switch f {
	case "opus", "sonnet", "haiku", "fable":
		return f
	}
	return ""
}

// modelTierOf is "small", "mid" or "top" for the model id by the admin's
// tiers, "" for an id no tier names. A Claude model counts by its family, so
// a dated or bracketed id has its family's tier; other CLIs match the exact id.
func modelTierOf(model string, t ModelTiers, d ModelDefaults) string {
	model = cleanSubModel(model)
	if model == "" {
		return ""
	}
	if i := strings.IndexByte(model, '['); i >= 0 {
		model = model[:i]
	}
	type pick struct{ top, mid, small []string }
	var p pick
	same := func(a string) bool { return a != "" && a == model }
	if fam := subClaudeFamily(model); fam != "" {
		same = func(a string) bool { return a != "" && subClaudeFamily(a) == fam }
		p = pick{[]string{t.ClaudeTop}, []string{d.ClaudeAdmin, d.ClaudeNew}, []string{t.ClaudeSmall}}
	} else {
		p = pick{[]string{t.CodexTop, t.AgyTop}, []string{d.Codex, d.Agy}, []string{t.CodexSmall, t.AgySmall}}
	}
	for _, g := range []struct {
		name string
		ids  []string
	}{{"top", p.top}, {"mid", p.mid}, {"small", p.small}} {
		for _, id := range g.ids {
			if same(id) {
				return g.name
			}
		}
	}
	return ""
}
