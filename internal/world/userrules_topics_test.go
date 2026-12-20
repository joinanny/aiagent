package world

import (
	"strings"
	"testing"
)

// Topics split a room's rules into named sections; the old single text still works.
func TestRulesTopicsClean(t *testing.T) {
	ok, err := Rules{AllowNewSessions: true, Text: "base", Topics: []RuleTopic{{Name: "code-style", Text: " use gofmt "}, {Name: "api", Text: "REST"}}}.clean()
	if err != nil {
		t.Fatal(err)
	}
	if len(ok.Topics) != 2 || ok.Topics[0].Text != "use gofmt" || ok.Text != "base" {
		t.Fatalf("got %+v", ok)
	}
	many := make([]RuleTopic, 11)
	for i := range many {
		many[i] = RuleTopic{Name: "t" + string(rune('a'+i)), Text: "x"}
	}
	bad := map[string]Rules{
		"upper":     {Topics: []RuleTopic{{Name: "Code", Text: "x"}}},
		"empty":     {Topics: []RuleTopic{{Name: "", Text: "x"}}},
		"space":     {Topics: []RuleTopic{{Name: "a b", Text: "x"}}},
		"long name": {Topics: []RuleTopic{{Name: strings.Repeat("a", 41), Text: "x"}}},
		"dup":       {Topics: []RuleTopic{{Name: "a", Text: "x"}, {Name: "a", Text: "y"}}},
		"eleven":    {Topics: many},
		"empty txt": {Topics: []RuleTopic{{Name: "a", Text: "  "}}},
		"total":     {Text: strings.Repeat("a", 5000), Topics: []RuleTopic{{Name: "a", Text: strings.Repeat("b", 3001)}}},
	}
	for name, r := range bad {
		if _, err := r.clean(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := (Rules{Text: strings.Repeat("a", 5000), Topics: []RuleTopic{{Name: "a", Text: strings.Repeat("b", 3000)}}}).clean(); err != nil {
		t.Errorf("exactly at the cap refused: %v", err)
	}
}

func TestRulesTopicsAreNotDefault(t *testing.T) {
	r := defaultRules()
	r.Topics = []RuleTopic{{Name: "a", Text: "x"}}
	if r.isDefault() {
		t.Fatal("rules with topics counted as default")
	}
}

func TestRoomRulesTextHasTopicSections(t *testing.T) {
	r := defaultRules()
	r.Text = "base text"
	r.Topics = []RuleTopic{{Name: "testing", Text: "write tests first"}}
	got := roomRulesText(r)
	i, j := strings.Index(got, "base text"), strings.Index(got, "## testing\n\nwrite tests first")
	if i < 0 || j < i || strings.Index(got, "Enforced by aiagent") < j {
		t.Fatalf("order or headings wrong:\n%s", got)
	}
}

// API: POST stores topics, GET returns them (both token and /rules/mine); a change restarts the room.
func TestTopicsRoundTripAndRestart(t *testing.T) {
	e, root, _, vibe, _, vibeID := roomAdminEnv(t)
	rulesRooms(t, e)
	next(e)
	code, m, b := e.do(t, "POST", apiPrefix+"/tokens/"+vibeID+"/rules", root, `{"allowNewSessions":true,"topics":[{"name":"api","text":"REST only"}]}`)
	if code != 200 || m["details"].(map[string]any)["roomRestart"] != true {
		t.Fatalf("set = %d %s", code, b)
	}
	next(e)
	_, _, b = e.do(t, "GET", apiPrefix+"/tokens/"+vibeID+"/rules", root, "")
	if !strings.Contains(b, `"topics":[{"name":"api","text":"REST only"}]`) {
		t.Fatalf("token rules: %s", b)
	}
	next(e)
	_, _, b = e.do(t, "GET", apiPrefix+"/rules/mine", vibe, "")
	if !strings.Contains(b, `"name":"api"`) {
		t.Fatalf("mine: %s", b)
	}
	next(e)
	code, _, b = e.do(t, "POST", apiPrefix+"/tokens/"+vibeID+"/rules", root, `{"topics":[{"name":"Bad Name","text":"x"}]}`)
	if code != 400 {
		t.Fatalf("bad name = %d %s", code, b)
	}
}
