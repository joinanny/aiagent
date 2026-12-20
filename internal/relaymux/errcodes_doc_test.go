package relaymux

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The error-code table of the plan (docs/V6_RELAY_PHASE1.md 4.5, "Mux ERROR: `E_PROTO`=1, ...") is the one the
// code speaks: every name and number in the doc is a Code with that String, and every Code is in the doc.
func TestPlanErrorCodeTableMatchesTheCode(t *testing.T) {
	b, err := os.ReadFile("../../docs/V6_RELAY_PHASE1.md")
	if err != nil {
		t.Fatal(err)
	}
	var line string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "Mux ERROR:") {
			if line != "" {
				t.Fatal("more than one 'Mux ERROR:' line in the plan")
			}
			line = l
		}
	}
	pairs := regexp.MustCompile("`(E_[A-Z]+)`=([0-9]+)").FindAllStringSubmatch(line, -1)
	if len(pairs) == 0 {
		t.Fatal("no error-code table found in the plan")
	}
	seen := map[Code]bool{}
	for _, p := range pairs {
		n, _ := strconv.Atoi(p[2])
		c := Code(n)
		if c.String() != p[1] {
			t.Errorf("plan says %s=%d, code says %d is %s", p[1], n, n, c.String())
		}
		seen[c] = true
	}
	for c := CodeProto; c <= CodeInternal; c++ {
		if !seen[c] {
			t.Errorf("%s (%d) is not in the plan's table", c, c)
		}
	}
	if Code(CodeInternal+1).String() != "E_UNKNOWN" || len(pairs) != int(CodeInternal) {
		t.Errorf("the plan lists %d codes, the code has %d", len(pairs), CodeInternal)
	}
}
