// internal/world/sharedmode.go
//
// Shared mode is the service started without --os-users. Every user token
// then works in the admin's own account, so a user can type into the admin's
// sessions. New user identities are refused there (409 AIAGENT_SHARED_MODE).
// Tokens that already exist keep working: nobody is locked out on upgrade.
//
// AIAGENT_ALLOW_SHARED_USERS=1 is the one escape hatch for an operator who
// knowingly accepts that risk. It is read at start (cmd/aiagent) and logged.
package world

import "os"

// AllowSharedUsersEnv names the escape hatch; only the exact value "1" opens it.
const AllowSharedUsersEnv = "AIAGENT_ALLOW_SHARED_USERS"

// sharedModeMsg is shown to the admin for a refused user identity. The web
// app's SERVER_PARTS carries its English.
const sharedModeMsg = "โหมดใช้ร่วม: บัญชีที่เป็น user สั่งงาน session ของ admin ได้ จึงสร้างไม่ได้ เปิด --os-users เพื่อให้แต่ละคนมีห้องของตัวเอง (Linux, systemd: packaging/setup.sh ทำให้)"

// SharedUsersAllowedByEnv reports whether the escape hatch is set.
func SharedUsersAllowedByEnv() bool {
	return os.Getenv(AllowSharedUsersEnv) == "1"
}

// sharedRefusesUsers is true when a user identity may not be made: shared
// mode, without the escape hatch. With --os-users each user has a room.
func (s *Service) sharedRefusesUsers() bool {
	return s.OSUsers == nil && !s.AllowSharedUsers
}

// errSharedMode is the 409 for making a user identity in shared mode.
func errSharedMode() error {
	return &APIError{409, "AIAGENT_SHARED_MODE", sharedModeMsg}
}

// sharedUserTokens counts the user tokens that work in the admin's account:
// all active ones in shared mode, none with --os-users.
func (s *Service) sharedUserTokens(st State) int {
	if s.OSUsers != nil {
		return 0
	}
	n := 0
	for _, u := range st.Users {
		if u.Hash != "" {
			n++
		}
	}
	return n
}
