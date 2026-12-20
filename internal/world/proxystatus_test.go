package world

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// Cloudflare in front of example-aiagent-host-2 puts its own page over an origin's 502,
// 504 and 520-527, and the web then showed only "HTTP 502" with no reason
// (owner, 2026-12-05: a message to "Example Project" failed with AIAGENT_NOT_SUBMITTED).
func TestProxySafeStatus(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{200, 200}, {400, 400}, {409, 409}, {429, 429}, {500, 500}, {503, 503}, {507, 507},
		{502, statusShown}, {504, statusShown}, {520, statusShown}, {527, statusShown}, {530, statusShown},
	} {
		if got := proxySafe(tc.in); got != tc.want {
			t.Errorf("proxySafe(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestNotSubmittedIsNotAGatewayStatus(t *testing.T) {
	for _, err := range []error{errNotSubmitted(), errNotSubmittedFor(&ErrNotSubmitted{Cleared: true})} {
		var ae *APIError
		if !errors.As(err, &ae) || ae.Code != "AIAGENT_NOT_SUBMITTED" || proxySafe(ae.Status) != ae.Status {
			t.Fatalf("not submitted = %#v, want a status a proxy passes through", err)
		}
	}
}

// No APIError in the source is built with a status a proxy rewrites.
func TestNoAPIErrorUsesAGatewayStatus(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	re := regexp.MustCompile(`APIError\{(50[24]|52[0-7]|530),|StatusBadGateway|StatusGatewayTimeout`)
	for _, f := range files {
		if filepath.Ext(f) != ".go" || len(f) > 8 && f[len(f)-8:] == "_test.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := re.Find(b); m != nil {
			t.Errorf("%s: %s", f, m)
		}
	}
}
