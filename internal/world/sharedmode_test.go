package world

import (
	"strings"
	"testing"
)

// In shared mode (no --os-users) a user token works in the admin's own
// account, so a new user identity is refused with 409 AIAGENT_SHARED_MODE.
// Existing user tokens keep working; only the making of new ones stops.

func TestSharedModeRefusesNewUserTokens(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	code, _, raw := e.do(t, "POST", apiPrefix+"/tokens", admin, `{"name":"ทีมหนึ่ง","duty":""}`)
	if code != 409 || !strings.Contains(raw, "AIAGENT_SHARED_MODE") {
		t.Fatalf("admin create in shared mode = %d %s, want 409 AIAGENT_SHARED_MODE", code, raw)
	}
	if st, _ := e.store.Load(); len(st.Users) != 0 {
		t.Fatalf("a user token was made in shared mode: %d", len(st.Users))
	}
	_, user, _ := e.store.AddUser("คนที่หนึ่ง", "")
	if code, _, _ := e.do(t, "POST", apiPrefix+"/tokens", user, `{"name":"ทีมสอง","duty":""}`); code != 403 {
		t.Fatalf("user create = %d, want 403: user routes never reach it", code)
	}
	if st, _ := e.store.Load(); len(st.Users) != 1 {
		t.Fatalf("users = %d after a refused user create", len(st.Users))
	}
}

func TestSharedModeEscapeHatchAllowsNewUserTokens(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true
	admin, _ := e.store.Enable("test")
	if code, _, raw := e.do(t, "POST", apiPrefix+"/tokens", admin, `{"name":"ทีมหนึ่ง","duty":""}`); code != 200 {
		t.Fatalf("create with the escape hatch = %d %s", code, raw)
	}
	if st, _ := e.store.Load(); len(st.Users) != 1 {
		t.Fatalf("users = %d, want 1", len(st.Users))
	}
}

func TestOSUsersModeStillCreatesUserTokens(t *testing.T) {
	e, r, _ := osUserEnv(t)
	admin, _ := e.store.Enable("test")
	if code, _, raw := e.do(t, "POST", apiPrefix+"/tokens", admin, `{"name":"team-one","duty":""}`); code != 200 {
		t.Fatalf("create with --os-users = %d %s", code, raw)
	}
	if st, _ := e.store.Load(); len(st.Users) != 1 || st.Users[0].OSUser != "team-one" {
		t.Fatalf("users = %+v, want one team-one room", st.Users)
	}
	if len(r.calls) == 0 {
		t.Fatal("no OS user was added for the room")
	}
}

func TestSharedModeKeepsExistingUserTokensWorking(t *testing.T) {
	e := newEnv(t)
	e.store.Enable("test")
	_, user, _ := e.store.AddUser("ทีม", "")
	if code, _, raw := e.do(t, "GET", apiPrefix+"/me", user, ""); code != 200 || !strings.Contains(raw, `"role":"user"`) {
		t.Fatalf("existing user in shared mode: %d %s", code, raw)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/snapshot", user, ""); code != 200 {
		t.Fatalf("existing user snapshot = %d", code)
	}
}

func TestSharedModeRefusesReissueOfAUserToken(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	u, user, _ := e.store.AddUser("ทีม", "")
	if code, _, raw := e.do(t, "POST", apiPrefix+"/tokens/"+u.ID+"/reissue", admin, `{}`); code != 409 || !strings.Contains(raw, "AIAGENT_SHARED_MODE") {
		t.Fatalf("reissue in shared mode = %d %s", code, raw)
	}
	if _, ok := e.store.Identify(user); !ok {
		t.Fatal("a refused reissue still ended the old token")
	}
}

func TestSharedModeRefusesPairingCodeForAUserToken(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	u, user, _ := e.store.AddUser("ทีม", "")
	if code, raw := tokenPair(t, e, admin, u.ID, user); code != 409 || !strings.Contains(raw, "AIAGENT_SHARED_MODE") {
		t.Fatalf("admin pairs a user token in shared mode = %d %s", code, raw)
	}
}

func TestSharedModeRefusesRedeemOfAUserPairing(t *testing.T) {
	e := newEnv(t)
	e.store.Enable("test")
	_, user, _ := e.store.AddUser("ทีม", "")
	_, ticket := issuePair(t, e, user)
	code, _, body := redeem(t, e, ticket, "203.0.113.7")
	if code != 409 || !strings.Contains(body, "AIAGENT_SHARED_MODE") {
		t.Fatalf("redeem of a user pairing in shared mode = %d %s", code, body)
	}
	if st, _ := e.store.Load(); len(st.Devices) != 0 {
		t.Fatalf("a phone was paired in shared mode: %d devices", len(st.Devices))
	}
}

func TestSharedModeAdminPairingStaysAdmin(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, ticket := issuePair(t, e, admin)
	code, _, body := redeem(t, e, ticket, "203.0.113.8")
	if code != 200 {
		t.Fatalf("admin pairing in shared mode = %d %s", code, body)
	}
	id, ok := e.store.Identify(redeemedToken(t, body))
	if !ok || id.Role != RoleAdmin {
		t.Fatalf("phone = %+v %v, want admin", id, ok)
	}
}

func TestSharedModeWarningIsAdminOnly(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	e.store.AddUser("หนึ่ง", "")
	_, user, _ := e.store.AddUser("สอง", "")
	code, _, raw := e.do(t, "GET", apiPrefix+"/tokens", admin, "")
	if code != 200 || !strings.Contains(raw, `"sharedMode":true`) || !strings.Contains(raw, `"sharedUserTokens":2`) || !strings.Contains(raw, `"sharedAllowed":false`) {
		t.Fatalf("admin tokens in shared mode = %d %s", code, raw)
	}
	if code, _, raw := e.do(t, "GET", apiPrefix+"/tokens", user, ""); code != 403 || strings.Contains(raw, "shared") {
		t.Fatalf("user tokens view = %d %s, want 403 with no shared fields", code, raw)
	}
}

func TestSharedModeWarningIsOffWithOSUsers(t *testing.T) {
	e, _, _ := osUserEnv(t)
	admin, _ := e.store.Enable("test")
	_, _, raw := e.do(t, "GET", apiPrefix+"/tokens", admin, "")
	if !strings.Contains(raw, `"sharedMode":false`) || !strings.Contains(raw, `"sharedUserTokens":0`) {
		t.Fatalf("admin tokens with --os-users = %s", raw)
	}
}

func TestSharedUsersEnvSwitchIsExactlyOne(t *testing.T) {
	for val, want := range map[string]bool{"1": true, "": false, "0": false, "yes": false, "true": false} {
		t.Setenv(AllowSharedUsersEnv, val)
		if got := SharedUsersAllowedByEnv(); got != want {
			t.Errorf("%s=%q: allowed = %v, want %v", AllowSharedUsersEnv, val, got, want)
		}
	}
}
