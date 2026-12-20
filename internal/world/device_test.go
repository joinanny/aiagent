package world

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// pairDevice pairs a phone through the page holding token and returns the
// token the phone received.
func pairDevice(t *testing.T, e *env, token string) string {
	t.Helper()
	_, ticket := issuePair(t, e, token)
	code, _, body := redeem(t, e, ticket, "")
	if code != 200 {
		t.Fatalf("redeem: %d %s", code, body)
	}
	return redeemedToken(t, body)
}

func idOf(t *testing.T, e *env, token string) (Identity, bool) {
	t.Helper()
	return e.store.Identify(token)
}

type deviceRow struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Owner     string `json:"owner"`
	Current   bool   `json:"current"`
	CreatedAt string `json:"createdAt"`
}

func listDevices(t *testing.T, e *env, token string) (int, []deviceRow) {
	t.Helper()
	code, _, raw := e.do(t, "GET", "/aiagent/api/connect/devices", token, "")
	var env struct {
		Details struct {
			Devices []deviceRow `json:"devices"`
		} `json:"details"`
	}
	_ = json.Unmarshal([]byte(raw), &env)
	return code, env.Details.Devices
}

// A phone gets a token of its own, never the page's: losing the phone then
// costs one revoke, not a rotation of the page's token. It has exactly the
// scope of the page that paired it.
func TestPairingGivesThePhoneItsOwnTokenWithThePagesScope(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	userID, _ := idOf(t, e, user)

	adminPhone := pairDevice(t, e, admin)
	userPhone := pairDevice(t, e, user)
	for _, c := range []struct {
		phone, page string
	}{{adminPhone, admin}, {userPhone, user}} {
		if c.phone == "" || c.phone == c.page {
			t.Fatal("the phone was given the page's own token")
		}
		if !strings.HasPrefix(c.phone, "kaw_") {
			t.Fatalf("device token shape: %q", c.phone[:4])
		}
	}
	if id, ok := idOf(t, e, adminPhone); !ok || id.Role != RoleAdmin || id.DeviceID == "" {
		t.Fatalf("admin phone = %+v %v", id, ok)
	}
	if id, ok := idOf(t, e, userPhone); !ok || id.Role != RoleUser || id.UserID != userID.UserID || id.Name != "nok" || id.DeviceID == "" {
		t.Fatalf("user phone = %+v %v", id, ok)
	}
	// only hashes are kept
	st, _ := e.store.Load()
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), adminPhone) || strings.Contains(string(b), userPhone) {
		t.Fatal("a device token was stored in clear")
	}
}

// The device list: the admin sees every phone, a room's user only theirs, and
// each sees which entry is the phone asking.
func TestDeviceListIsScoped(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	adminPhone := pairDevice(t, e, admin)
	pairDevice(t, e, user)

	if code, rows := listDevices(t, e, admin); code != 200 || len(rows) != 2 {
		t.Fatalf("admin sees %d %+v", code, rows)
	}
	code, rows := listDevices(t, e, user)
	if code != 200 || len(rows) != 1 || rows[0].Owner != "nok" {
		t.Fatalf("user sees %d %+v", code, rows)
	}
	_, rows = listDevices(t, e, adminPhone)
	current := 0
	for _, r := range rows {
		if r.Current {
			current++
			if r.Owner != "admin" {
				t.Fatalf("current row: %+v", r)
			}
		}
	}
	if current != 1 {
		t.Fatalf("the asking phone is marked %d times", current)
	}
	if code, _ := listDevices(t, e, ""); code == 200 {
		t.Fatal("the list was answered without a token")
	}
}

// Revoking a phone ends its token at once and nothing else; a user cannot
// revoke a phone outside their room.
func TestRevokingADeviceEndsOnlyThatPhone(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	phone1 := pairDevice(t, e, admin)
	phone2 := pairDevice(t, e, admin)
	userPhone := pairDevice(t, e, user)
	_, rows := listDevices(t, e, phone1)
	var id1 string
	for _, r := range rows {
		if r.Current {
			id1 = r.ID
		}
	}
	if code, _, raw := e.do(t, "POST", "/aiagent/api/connect/devices/"+id1+"/revoke", user, "{}"); code == 200 {
		t.Fatalf("a user revoked the admin's phone: %s", raw)
	}
	e.svc.lastWrite = time.Time{} // writes are spaced a second apart
	if code, _, raw := e.do(t, "POST", "/aiagent/api/connect/devices/"+id1+"/revoke", admin, "{}"); code != 200 {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	if _, ok := idOf(t, e, phone1); ok {
		t.Fatal("a revoked phone still opens the service")
	}
	for _, tok := range []string{phone2, userPhone, admin, user} {
		if _, ok := idOf(t, e, tok); !ok {
			t.Fatal("revoking one phone ended another token")
		}
	}
}

// Replacing a token because it may have leaked must also end the phones that
// whoever held it could have paired.
func TestReplacingATokenEndsThePhonesPairedUnderIt(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	u, user, _ := e.store.AddUser("nok", "")
	_, other, _ := e.store.AddUser("som", "")
	adminPhone := pairDevice(t, e, admin)
	userPhone := pairDevice(t, e, user)
	otherPhone := pairDevice(t, e, other)

	if _, err := e.store.Enable("rotate"); err != nil {
		t.Fatal(err)
	}
	if _, ok := idOf(t, e, adminPhone); ok {
		t.Fatal("an admin phone survived rotate-token")
	}
	if _, ok := idOf(t, e, userPhone); !ok {
		t.Fatal("rotating the admin token ended a room's phone")
	}
	if _, _, err := e.store.ReissueUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := idOf(t, e, userPhone); ok {
		t.Fatal("a room's phone survived a reissue of its token")
	}
	if _, ok := idOf(t, e, otherPhone); !ok {
		t.Fatal("reissuing one room ended another room's phone")
	}
	o, _ := idOf(t, e, other)
	if err := e.store.RevokeUser(o.UserID); err != nil {
		t.Fatal(err)
	}
	if _, ok := idOf(t, e, otherPhone); ok {
		t.Fatal("a phone outlived its room")
	}
}

// A phone cannot pair further phones: a stolen phone must not be able to mint
// tokens that outlive its own revoke. Pairing is done from a page's token.
func TestAPhoneCannotPairAnotherPhone(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	phone := pairDevice(t, e, admin)
	code, _, body := pairCall(t, e, "/aiagent/api/connect/pair", phone, `{"origin":"https://aiagent.example.com"}`, "")
	if code == 200 {
		t.Fatalf("a phone drew a pairing code: %s", body)
	}
}

type deviceInfoRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Owner      string `json:"owner"`
	Platform   string `json:"platform"`
	Model      string `json:"model"`
	PairedFrom string `json:"pairedFrom"`
}

func listDeviceInfo(t *testing.T, e *env, token string) []deviceInfoRow {
	t.Helper()
	code, _, raw := e.do(t, "GET", "/aiagent/api/connect/devices", token, "")
	if code != 200 {
		t.Fatalf("list: %d %s", code, raw)
	}
	var env struct {
		Details struct {
			Devices []deviceInfoRow `json:"devices"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatal(err)
	}
	return env.Details.Devices
}

// pairWith redeems a fresh code of token with the given redeem body (the
// code is filled in) and returns the phone's token.
func pairWith(t *testing.T, e *env, token string, fields map[string]any) string {
	t.Helper()
	_, ticket := issuePair(t, e, token)
	body := map[string]any{"code": ticket}
	for k, v := range fields {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	code, _, raw := pairCall(t, e, "/aiagent/pair", "", string(b), "")
	if code != 200 {
		t.Fatalf("redeem: %d %s", code, raw)
	}
	return redeemedToken(t, raw)
}

// The device list tells the owner which phone is which, so they revoke the
// right one: the app sends its name, platform and model when it pairs, and
// the server keeps where the pairing came from.
func TestPairedPhonesAreNamedByWhatTheAppSends(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	ios := pairWith(t, e, admin, map[string]any{"name": "Nok's iPhone", "platform": "ios", "model": "iPhone 15 Pro"})
	pairWith(t, e, admin, map[string]any{"name": "", "platform": "android", "model": "SM-N986B Galaxy Note20 Ultra"})
	pairWith(t, e, admin, nil) // an older app: the code alone

	rows := listDeviceInfo(t, e, admin)
	if len(rows) != 3 {
		t.Fatalf("rows: %+v", rows)
	}
	want := []deviceInfoRow{
		{Name: "Nok's iPhone", Platform: "ios", Model: "iPhone 15 Pro"},
		{Name: "SM-N986B Galaxy Note20 Ultra", Platform: "android", Model: "SM-N986B Galaxy Note20 Ultra"},
		{Name: "Phone"},
	}
	for i, w := range want {
		r := rows[i]
		if r.Name != w.Name || r.Platform != w.Platform || r.Model != w.Model || r.Owner != "admin" {
			t.Errorf("row %d = %+v; want %+v", i, r, w)
		}
		if r.PairedFrom == "" {
			t.Errorf("row %d has no pairedFrom", i)
		}
	}
	if id, ok := idOf(t, e, ios); !ok || id.Role != RoleAdmin {
		t.Fatalf("the named phone = %+v %v", id, ok)
	}
}

// What an app sends is text another person reads: it is cut to size, and
// nothing in it can hide or reorder what is shown (control characters, bidi
// overrides). A platform outside the list is dropped, not stored.
func TestDeviceInfoIsSanitized(t *testing.T) {
	long := strings.Repeat("ก", 50)
	tests := []struct {
		name string
		in   DeviceInfo
		want DeviceInfo
	}{
		{"trimmed", DeviceInfo{Name: "  Pixel 8  ", Platform: "android", Model: " Pixel 8 "}, DeviceInfo{Name: "Pixel 8", Platform: "android", Model: "Pixel 8"}},
		{"control chars", DeviceInfo{Name: "a\x00b\nc\td\x7f", Model: "m\r\nx"}, DeviceInfo{Name: "abcd", Model: "mx"}},
		{"bidi overrides", DeviceInfo{Name: "evil\u202egnp.exe\u2066\u2069\u200f\u061c\u202a\u200e"}, DeviceInfo{Name: "evilgnp.exe"}},
		{"line separators", DeviceInfo{Name: "a\u2028b\u2029c"}, DeviceInfo{Name: "abc"}},
		{"invalid utf-8", DeviceInfo{Name: "ok\xffname"}, DeviceInfo{Name: "okname"}},
		{"name cut to 40 runes", DeviceInfo{Name: long}, DeviceInfo{Name: strings.Repeat("ก", 40)}},
		{"model cut to 60 runes", DeviceInfo{Model: strings.Repeat("m", 70)}, DeviceInfo{Name: strings.Repeat("m", 40), Model: strings.Repeat("m", 60)}},
		{"platform allowlist", DeviceInfo{Name: "x", Platform: "windows"}, DeviceInfo{Name: "x"}},
		{"platform case", DeviceInfo{Name: "x", Platform: "iOS"}, DeviceInfo{Name: "x", Platform: "ios"}},
		{"web platform from the app", DeviceInfo{Name: "x", Platform: "web"}, DeviceInfo{Name: "x"}},
		{"empty name falls back to model", DeviceInfo{Model: "iPad Air"}, DeviceInfo{Name: "iPad Air", Model: "iPad Air"}},
		{"only junk falls back to Phone", DeviceInfo{Name: "\u202e\x00 ", Model: "\u2066"}, DeviceInfo{Name: "Phone"}},
		{"emoji and Thai kept", DeviceInfo{Name: "มือถือของนก 📱"}, DeviceInfo{Name: "มือถือของนก 📱"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			_, _ = e.store.Enable("test")
			d, _, err := e.store.AddDevice(Identity{Role: RoleAdmin}, tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if d.Name != tt.want.Name || d.Platform != tt.want.Platform || d.Model != tt.want.Model {
				t.Fatalf("got name %q platform %q model %q; want %q %q %q", d.Name, d.Platform, d.Model, tt.want.Name, tt.want.Platform, tt.want.Model)
			}
		})
	}
}

// A state.json written before devices carried a platform, model and address
// still loads, and its phones list with those fields empty.
func TestOldDeviceRecordsStillLoad(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	st, err := e.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(st)
	var raw map[string]any
	_ = json.Unmarshal(b, &raw)
	raw["devices"] = []any{map[string]any{"id": "0123456789ab", "name": "Phone", "hash": strings.Repeat("0", 64), "createdAt": "2026-11-01T00:00:00Z"}}
	b, _ = json.Marshal(raw)
	var old State
	if err := json.Unmarshal(b, &old); err != nil {
		t.Fatal(err)
	}
	if err := e.store.write(old); err != nil {
		t.Fatal(err)
	}
	rows := listDeviceInfo(t, e, admin)
	if len(rows) != 1 || rows[0].Name != "Phone" || rows[0].Platform != "" || rows[0].Model != "" || rows[0].PairedFrom != "" {
		t.Fatalf("old record lists as %+v", rows)
	}
}

// The new fields keep to the list's scope: a room's user sees only the
// phones of their room, the admin every phone.
func TestDeviceInfoKeepsToTheListScope(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	pairWith(t, e, admin, map[string]any{"name": "Boss phone", "platform": "ios", "model": "iPhone 15 Pro"})
	pairWith(t, e, user, map[string]any{"name": "Nok phone", "platform": "android", "model": "Pixel 8"})

	if rows := listDeviceInfo(t, e, admin); len(rows) != 2 {
		t.Fatalf("admin sees %+v", rows)
	}
	rows := listDeviceInfo(t, e, user)
	if len(rows) != 1 || rows[0].Name != "Nok phone" || rows[0].Owner != "nok" || rows[0].Platform != "android" || rows[0].Model != "Pixel 8" {
		t.Fatalf("user sees %+v", rows)
	}
}
