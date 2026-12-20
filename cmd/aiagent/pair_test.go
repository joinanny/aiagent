package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testPairLink = "aiagent://pair?c=pair_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" + "&u=https://me.example.com"

// fakePairService answers POST /aiagent/api/connect/pair the way the real
// service does: it needs the admin token in the header and an origin in the body.
func fakePairService(t *testing.T, token string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/aiagent/api/connect/pair" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Aiagent-Token") != token {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "AIAGENT_FORBIDDEN", "message": "no"})
			return
		}
		var body struct {
			Origin string `json:"origin"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": "SUCCESS",
			"details": map[string]any{
				"code":      testPairLink,
				"expiresAt": "2026-12-02T10:10:00Z",
				"qr":        "data:image/png;base64,AAAA",
			},
		})
	}))
}

func TestEnablePairPrintsLinkAndQRAndNeverLogsIt(t *testing.T) {
	const token = "tok_admin_secret_value"
	srv := fakePairService(t, token)
	defer srv.Close()

	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)

	var out bytes.Buffer
	if err := pairAfterEnable(&out, srv.URL, token, "https://me.example.com"); err != nil {
		t.Fatalf("pairAfterEnable: %v", err)
	}
	if !strings.Contains(out.String(), testPairLink) {
		t.Errorf("the link is not printed:\n%s", out.String())
	}
	if !strings.ContainsAny(out.String(), "█▀▄") {
		t.Errorf("no QR printed:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "2026-12-02T10:10:00Z") {
		t.Errorf("the expiry is not printed:\n%s", out.String())
	}
	if strings.Contains(out.String(), token) {
		t.Error("the admin token is printed with the link")
	}
	if strings.Contains(logs.String(), "aiagent://pair") || strings.Contains(logs.String(), token) {
		t.Errorf("the link or token reached the log: %q", logs.String())
	}
}

func TestEnablePairServiceDownIsNotAnError(t *testing.T) {
	srv := fakePairService(t, "tok")
	base := srv.URL
	srv.Close() // nothing answers on that address now

	var out bytes.Buffer
	err := pairAfterEnable(&out, base, "tok", "https://me.example.com")
	if err == nil {
		t.Fatal("no error although nothing answered")
	}
	if !strings.Contains(err.Error(), "aiagent pair") {
		t.Errorf("the way to pair later is not explained: %v", err)
	}
	if strings.Contains(out.String()+err.Error(), "tok") {
		t.Error("the token leaked into the message")
	}
}

func TestEnablePairRefusedKeepsTokenOutOfTheError(t *testing.T) {
	srv := fakePairService(t, "the-real-token")
	defer srv.Close()

	var out bytes.Buffer
	err := pairAfterEnable(&out, srv.URL, "a-wrong-token", "https://me.example.com")
	if err == nil {
		t.Fatal("a refused pairing reported success")
	}
	if strings.Contains(err.Error()+out.String(), "a-wrong-token") {
		t.Errorf("the token leaked: %v / %q", err, out.String())
	}
}
