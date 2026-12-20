package world

import (
	"os"
	"strings"
	"testing"
)

// The security policy is what a reporter follows, so its links must point at
// the real repository and relay. A search-and-replace once rewrote the
// account name inside them.
func TestSecurityDocLinksPointAtTheRealProject(t *testing.T) {
	b, err := os.ReadFile("../../docs/SECURITY.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	if strings.Contains(doc, "hotroom-a") {
		t.Fatal("docs/SECURITY.md names a repository or host that does not exist")
	}
	for _, want := range []string{
		"https://github.com/hotkhwan/aiagent/security/advisories/new",
		DefaultPushRelay,
		"bubblewrap",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/SECURITY.md does not contain %q", want)
		}
	}
	if strings.Contains(doc, "bubbroom") {
		t.Error("docs/SECURITY.md misspells bubblewrap")
	}
}
