// internal/world/devices.go
//
// Phone tokens. Pairing a phone (pair.go) mints a token for that phone alone
// instead of handing over the page's own, so a lost phone costs one revoke,
// not a rotation. A device token carries exactly the scope of the token that
// paired it: the admin's, or one room's. Only its SHA-256 is kept.
//
//	GET  /aiagent/api/connect/devices             token — the phones in the caller's scope
//	POST /aiagent/api/connect/devices/:id/revoke  token — end one of them
package world

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

// Phones are capped per scope, so one room's phones never use up the
// admin's slots or another room's.
const (
	maxDevices        = 100 // the admin's
	maxDevicesPerUser = 20  // each room's
)

var deviceIDRE = regexp.MustCompile(`^[0-9a-f]{12}$`)

// DeviceToken is a paired phone. UserID names the room whose scope it has;
// empty is the admin's.
type DeviceToken struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Hash   string `json:"hash"`
	UserID string `json:"userId,omitempty"`
	// Platform, Model and PairedFrom tell the owner which phone this is:
	// what the app said when it paired (sanitized, deviceInfo) and the
	// client address it paired from. Records older than these have none.
	Platform   string `json:"platform,omitempty"`
	Model      string `json:"model,omitempty"`
	PairedFrom string `json:"pairedFrom,omitempty"`
	// ParentID is the phone that signed this one in (a browser approved by
	// QR, loginqr.go). It works only while that phone does.
	ParentID  string    `json:"parentId,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// identifyDevice names the holder of a device token. A device of a room that
// is gone, or whose token is being removed, matches nothing.
func identifyDevice(st State, sum [32]byte) (Identity, bool) {
	for _, d := range st.Devices {
		if !hashMatches(d.Hash, sum) {
			continue
		}
		if d.ParentID != "" && !hasDevice(st.Devices, d.ParentID) {
			return Identity{}, false
		}
		if d.UserID == "" {
			return Identity{Role: RoleAdmin, DeviceID: d.ID}, true
		}
		for _, u := range st.Users {
			if u.ID == d.UserID && u.Hash != "" {
				return Identity{Role: RoleUser, Name: u.Name, OSUser: u.OSUser, UserID: u.ID, DeviceID: d.ID}, true
			}
		}
		return Identity{}, false
	}
	return Identity{}, false
}

func hasDevice(ds []DeviceToken, id string) bool {
	for _, d := range ds {
		if d.ID == id {
			return true
		}
	}
	return false
}

// DeviceInfo is what a device says about itself when it pairs, and where
// from. It is free text from the caller: AddDevice cleans it before it is
// kept or shown.
type DeviceInfo struct {
	Name, Platform, Model, PairedFrom string
}

const (
	maxDeviceName  = 40 // runes
	maxDeviceModel = 60
	maxDeviceAddr  = 64
)

// devicePlatforms are the platforms a device may name; "web" is set only by
// this server (a browser signed in by QR, loginqr.go).
var devicePlatforms = map[string]bool{"ios": true, "android": true}

// deviceText makes caller text safe to show another person as plain text:
// no control characters, no bidi controls that could reorder or hide what
// is shown, no line breaks, valid UTF-8, trimmed and at most max runes.
func deviceText(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r == utf8.RuneError || unicode.IsControl(r) || isBidiControl(r) || r == '\u2028' || r == '\u2029' {
			continue
		}
		if n == max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

func isBidiControl(r rune) bool {
	switch {
	case r == '\u061c', r == '\u200e', r == '\u200f':
		return true
	case r >= '\u202a' && r <= '\u202e':
		return true
	case r >= '\u2066' && r <= '\u2069':
		return true
	}
	return false
}

// clean is info as it may be kept: sanitized, the platform from the list or
// none, and a name always there (the model, else "Phone").
func (info DeviceInfo) clean(platforms map[string]bool) DeviceInfo {
	out := DeviceInfo{
		Name:       deviceText(info.Name, maxDeviceName),
		Model:      deviceText(info.Model, maxDeviceModel),
		PairedFrom: deviceText(info.PairedFrom, maxDeviceAddr),
	}
	if p := strings.ToLower(strings.TrimSpace(info.Platform)); platforms[p] {
		out.Platform = p
	}
	if out.Name == "" {
		out.Name = deviceText(out.Model, maxDeviceName)
	}
	if out.Name == "" {
		out.Name = "Phone"
	}
	return out
}

// AddDevice mints a token for a phone with the scope of id and returns it once.
// When id is itself a device, the new one is tied to it (to the phone at the
// root, so a chain never grows): revoking that phone ends this one too.
func (s *Store) AddDevice(id Identity, info DeviceInfo) (DeviceToken, string, error) {
	return s.addDevice(id, info.clean(devicePlatforms))
}

// addWebDevice is AddDevice for a browser this server signed in: its
// platform is "web", which no app may claim.
func (s *Store) addWebDevice(id Identity, info DeviceInfo) (DeviceToken, string, error) {
	info.Platform = "web"
	return s.addDevice(id, info.clean(map[string]bool{"web": true}))
}

func (s *Store) addDevice(id Identity, info DeviceInfo) (DeviceToken, string, error) {
	tokensMu.Lock()
	defer tokensMu.Unlock()
	st, err := s.Load()
	if err != nil || !st.Enabled {
		return DeviceToken{}, "", ErrConflict("บริการยังไม่เปิดใช้งาน")
	}
	// an admin-duty account's phones are its own, as a user's are: they must
	// not become the root admin's (devices with no UserID)
	scope, limit := "", maxDevices
	if id.UserID != "" {
		scope, limit = id.UserID, maxDevicesPerUser
	}
	n := 0
	for _, d := range st.Devices {
		if d.UserID == scope {
			n++
		}
	}
	if n >= limit {
		return DeviceToken{}, "", ErrConflict("อุปกรณ์ที่จับคู่เต็มแล้ว เพิกถอนบางเครื่องก่อน")
	}
	token, err := newToken()
	if err != nil {
		return DeviceToken{}, "", err
	}
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return DeviceToken{}, "", err
	}
	sum := sha256.Sum256([]byte(token))
	d := DeviceToken{
		ID: hex.EncodeToString(raw[:]), Name: info.Name, Hash: hex.EncodeToString(sum[:]), CreatedAt: time.Now().UTC(),
		Platform: info.Platform, Model: info.Model, PairedFrom: info.PairedFrom,
	}
	d.UserID = scope
	if id.DeviceID != "" {
		parent := DeviceToken{}
		for _, p := range st.Devices {
			if p.ID == id.DeviceID {
				parent = p
			}
		}
		if parent.ID == "" {
			return DeviceToken{}, "", ErrConflict("อุปกรณ์ที่อนุมัติถูกเพิกถอนแล้ว")
		}
		d.ParentID = parent.ID
		if parent.ParentID != "" {
			d.ParentID = parent.ParentID
		}
	}
	// a fresh slice: Load's result shares its array with the cache
	st.Devices = append(append([]DeviceToken{}, st.Devices...), d)
	return d, token, s.write(st)
}

// RevokeDevice ends one phone's token, if it is in the scope of by, and every
// user token that phone made or reissued (UserToken.CreatedByDevice), with the
// phones paired under those. Their rows stay, with a hash no one holds, so the
// admin can reissue them from the web; the rooms behind them are untouched.
func (s *Store) RevokeDevice(by Identity, deviceID string) error {
	removed, err := s.revokeDevice(by, deviceID)
	if err == nil {
		s.notifyDevicesRevoked(removed)
	}
	return err
}

// notifyDevicesRevoked calls OnDevicesRevoked with the ids of devices a write removed. It is a no-op for
// none, and must run after the state is written and the tokens lock is released.
func (s *Store) notifyDevicesRevoked(ids []string) {
	if len(ids) > 0 && s.OnDevicesRevoked != nil {
		s.OnDevicesRevoked(ids)
	}
}

// devicesGone lists the ids in before that are not in after.
func devicesGone(before, after []DeviceToken) []string {
	left := map[string]bool{}
	for _, d := range after {
		left[d.ID] = true
	}
	gone := []string{}
	for _, d := range before {
		if !left[d.ID] {
			gone = append(gone, d.ID)
		}
	}
	return gone
}

// revokeDevice does the revoke under the tokens lock and returns the ids of the devices that are gone.
func (s *Store) revokeDevice(by Identity, deviceID string) ([]string, error) {
	tokensMu.Lock()
	defer tokensMu.Unlock()
	st, err := s.Load()
	if err != nil {
		return nil, err
	}
	before := st.Devices
	kept := []DeviceToken{}
	found := false
	for _, d := range st.Devices {
		if d.ID == deviceID && inDeviceScope(by, d) {
			found = true
			continue
		}
		kept = append(kept, d)
	}
	if !found {
		return nil, ErrNotFound("ไม่พบอุปกรณ์นี้")
	}
	// the browsers this phone signed in go with it
	children := kept
	kept = []DeviceToken{}
	for _, d := range children {
		if d.ParentID != deviceID {
			kept = append(kept, d)
		}
	}
	st.Devices = kept
	if err := endTokensOf(&st, map[string]bool{deviceID: true}); err != nil {
		return nil, err
	}
	if err := s.write(st); err != nil {
		return nil, err
	}
	return devicesGone(before, st.Devices), nil
}

// endTokensOf ends the user tokens the given phones made or reissued, and the
// phones paired under those: each gets a hash no one holds.
func endTokensOf(st *State, phones map[string]bool) error {
	users := append([]UserToken{}, st.Users...)
	for i := range users {
		if users[i].CreatedByDevice == "" || !phones[users[i].CreatedByDevice] {
			continue
		}
		users[i].CreatedByDevice = ""
		if users[i].Hash == "" {
			continue // being removed already
		}
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return err
		}
		sum := sha256.Sum256(raw[:])
		users[i].Hash = hex.EncodeToString(sum[:])
		st.Devices = devicesWithout(st.Devices, users[i].ID)
	}
	st.Users = users
	return nil
}

// inDeviceScope is who may revoke a phone. The root admin: any. An
// admin-duty account: its own and every user's, never the root admin's, so
// it cannot lock the root admin out of its phones. A user: its own.
func inDeviceScope(by Identity, d DeviceToken) bool {
	switch {
	case by.RoomAdmin():
		return d.UserID != ""
	case by.Role == RoleAdmin:
		return true
	}
	return by.Role == RoleUser && by.UserID != "" && d.UserID == by.UserID
}

// inDeviceList is what the phone list shows: an admin-duty account sees its
// own phones, or with all (?scope=all) every one it may revoke.
func inDeviceList(by Identity, d DeviceToken, all bool) bool {
	if by.RoomAdmin() && !all {
		return d.UserID == by.UserID
	}
	return inDeviceScope(by, d)
}

// devicesWithout drops the phones paired under userID ("" is the admin's).
func devicesWithout(ds []DeviceToken, userID string) []DeviceToken {
	kept := []DeviceToken{}
	for _, d := range ds {
		if d.UserID != userID {
			kept = append(kept, d)
		}
	}
	return kept
}

func (s *Service) handleDeviceList(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	me := identity(c)
	st, err := s.Store.Load()
	if err != nil {
		return s.fail(c, err)
	}
	names := map[string]string{}
	for _, u := range st.Users {
		names[u.ID] = u.Name
	}
	rows := []fiber.Map{}
	all := c.Query("scope") == "all"
	for _, d := range st.Devices {
		if !inDeviceList(me, d, all) {
			continue
		}
		owner := "admin"
		if d.UserID != "" {
			owner = names[d.UserID]
		}
		row := fiber.Map{
			"id": d.ID, "name": d.Name, "owner": owner, "createdAt": d.CreatedAt.UTC().Format(time.RFC3339), "current": d.ID == me.DeviceID,
			"platform": d.Platform, "model": d.Model, "pairedFrom": d.PairedFrom,
		}
		if d.ParentID != "" {
			row["via"] = d.ParentID
		}
		rows = append(rows, row)
	}
	return c.JSON(okEnv(fiber.Map{"devices": rows}))
}

func (s *Service) handleDeviceRevoke(c fiber.Ctx) error {
	id := strings.Clone(c.Params("id"))
	if !deviceIDRE.MatchString(id) {
		return s.fail(c, ErrNotFound("ไม่พบอุปกรณ์นี้"))
	}
	me := identity(c)
	return s.mutate(c, "aiagent.deviceRevoke", []string{id}, func() (any, error) {
		return fiber.Map{"id": id}, s.Store.RevokeDevice(me, id)
	})
}
