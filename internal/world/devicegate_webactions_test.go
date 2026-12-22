package world

import (
	"strings"
	"testing"
)

// A browser the owner signs in with his phone carries the phone's device
// identity. Every action the web offers for working with agents must pass the
// device gate (owner, 2026-12-03: choosing an answer in a session menu, Set as
// admin, Make PM, the Job board). Managing the machine stays off phones.
func TestAdminPhoneMayUseAgentActionsButNotMachineSettings(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	_, phone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
	if err != nil {
		t.Fatal(err)
	}
	allowed := [][3]string{
		{"POST", "/sessions/abc-1/keys", `{"keys":["Enter"]}`},
		{"POST", "/sessions/abc-1/admin", `{"on":true}`},
		{"GET", "/pm", ""},
		{"POST", "/pm/messages", `{"message":"hi"}`},
		{"POST", "/pm/session", `{"sessionId":"abc-1"}`},
		{"POST", "/pm/reset", `{}`},
		{"POST", "/pm/proposals/p1/confirm", `{}`},
		{"POST", "/pm/proposals/p1/dismiss", `{}`},
		{"GET", "/tasks", ""},
		{"GET", "/tasks/t1", ""},
		{"GET", "/tasks/t1/review", ""},
		{"POST", "/tasks", `{"title":"x"}`},
		{"POST", "/tasks/t1/transition", `{"to":"ready"}`},
		{"POST", "/tasks/t1/dispatch", `{}`},
		{"POST", "/tasks/t1/advisory", `{}`},
		{"POST", "/tasks/t1/attempts/a1/confirm", `{}`},
		{"GET", "/runs/ENG-1/log", ""},
		{"POST", "/runs/ENG-1/answer", `{"answer":"y"}`},
		{"POST", "/runs/ENG-1/approve", `{}`},
		{"POST", "/runs/ENG-1/abort", `{}`},
		{"GET", "/usage?days=1", ""},
		{"GET", "/admin-actions", ""},
		{"POST", "/admin-actions/aa20261222-100000-deadbeef/approve", `{}`},
		{"POST", "/admin-actions/aa20261222-100000-deadbeef/reject", `{}`},
		{"POST", "/admin-actions/aa20261222-100000-deadbeef/retry", `{}`},
	}
	for _, r := range allowed {
		if _, _, raw := e.do(t, r[0], apiPrefix+r[1], phone, r[2]); strings.Contains(raw, "AIAGENT_DEVICE_FORBIDDEN") {
			t.Errorf("admin phone %s %s refused by the device gate", r[0], r[1])
		}
	}
	refused := [][3]string{
		{"GET", "/vault", ""},
		{"POST", "/update", `{}`},
		{"GET", "/policy", ""},
		{"GET", "/accounts", ""},
		{"GET", "/environments", ""},
		{"GET", "/clis", ""},
		{"GET", "/rooms", ""},
		{"POST", "/connect/pair", `{"origin":"https://x.example"}`},
		{"POST", "/tasks/t1/delete", `{}`},
	}
	for _, r := range refused {
		if _, _, raw := e.do(t, r[0], apiPrefix+r[1], phone, r[2]); !strings.Contains(raw, "AIAGENT_DEVICE_FORBIDDEN") {
			t.Errorf("admin phone %s %s was let through; machine settings stay on the web", r[0], r[1])
		}
	}
}
