package world

import (
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func sowTemplateOnDisk(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/SOW_TEMPLATE.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The route serves docs/SOW_TEMPLATE.md as a download, to every token role.
func TestSOWTemplateRoute(t *testing.T) {
	e, root, _, vibe, _, _ := roomAdminEnv(t)
	want := sowTemplateOnDisk(t)
	for name, tok := range map[string]string{"admin": root, "user": vibe} {
		next(e)
		req := httptest.NewRequest("GET", apiPrefix+"/sow-template", nil)
		req.Header.Set(TokenHeader, tok)
		resp, err := e.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		b := string(raw)
		if resp.StatusCode != 200 || b != want {
			t.Fatalf("%s: %d, %d bytes (want %d)", name, resp.StatusCode, len(b), len(want))
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
			t.Errorf("%s content type %q", name, ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="SOW_TEMPLATE.md"` {
			t.Errorf("%s disposition %q", name, cd)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s cache %q", name, resp.Header.Get("Cache-Control"))
		}
	}
	next(e)
	if code, _, _ := e.do(t, "GET", apiPrefix+"/sow-template", "", ""); code != 401 && code != 403 && code != 404 {
		t.Errorf("no token: %d", code)
	}
}

// A paired phone may read it too (the app adds the button later).
func TestSOWTemplateIsOnThePhoneList(t *testing.T) {
	for _, re := range deviceRouteRE["GET"] {
		if re.MatchString("/sow-template") {
			return
		}
	}
	t.Fatal("GET /sow-template is not in deviceRoutes")
}
