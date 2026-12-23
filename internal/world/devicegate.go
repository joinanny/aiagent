// internal/world/devicegate.go
//
// What a paired phone's token (Identity.DeviceID != "") may call. A phone is
// the device most likely to be lost, so it gets the everyday routes only:
// watching and talking to agents, reviews, faces, its own push and devices.
// Managing the machine (root's vault, updates, CLIs, accounts, policy, rooms,
// environments) stays on the web with the admin's own token, so a stolen phone
// cannot leave anything behind that outlives its revoke. A new route is closed
// to phones until it is added here, as userRoutes closes it to users.
//
// An admin's phone may also manage user tokens, because every token it makes
// or reissues is tied to it (UserToken.CreatedByDevice) and ends when the
// phone is revoked (Store.RevokeDevice). A user's phone is held to userRoutes
// as well: the gate checks both.
package world

import (
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v3"
)

var deviceRoutes = map[string][]string{
	"GET": {
		`/me`, `/sow-template`, `/snapshot`, `/events`, `/models`, `/reviews`, `/guides/user-(manual|slides)`,
		`/sessions/[A-Za-z0-9-]+`, `/sessions/[A-Za-z0-9-]+/(messages|suggest|sent)`,
		`/uploads/[A-Za-z0-9.-]+`, `/reviews/[A-Za-z0-9._-]+/code`,
		`/faces`, `/faces/account`, `/faces/sessions/[A-Za-z0-9-]+`,
		`/connect/devices`, `/tokens`,
		// the Evening Brief is read-only and admin only (userRoutes leaves it
		// out); the task records behind it are written on the web
		`/brief`,
		// working with agents from a browser the phone signed in (owner,
		// 2026-12-03): the PM chat, the Job board, run logs and the header's
		// token count. Reading only; machine settings stay off phones.
		`/pm`, `/tasks`, `/tasks/[A-Za-z0-9._-]+`, `/tasks/[A-Za-z0-9._-]+/review`,
		`/runs/[A-Za-z0-9._-]+/log`, `/usage`,
		// the Dashboard is read-only; a user's phone gets its own sessions
		`/dashboard`,
		// rules (userrules.go): a user's own, an admin's inbox and editor
		`/rules/mine`, `/rules/requests`, `/tokens/[0-9a-f]{12}/rules`,
		// what rooms ask the admin to do next (admin_actions.go)
		`/admin-actions`,
	},
	"PUT":    {`/faces/(account|settings)`, `/faces/sessions/[A-Za-z0-9-]+`},
	"DELETE": {`/faces/account`, `/faces/sessions/[A-Za-z0-9-]+`},
	"POST": {
		`/events/ticket`, `/messages`, `/uploads`, `/preview/ticket`, `/push/devices`, `/push/devices/remove`,
		`/connect/pair/cancel`, `/connect/devices/[0-9a-f]{12}/revoke`,
		// the host signs the proof the push Worker's host bind asks for (an admin's
		// phone only: userRoutes does not list it, and the handler refuses a user
		// and any request that came through the relay)
		`/relay/bind-proof`,
		// keys: choosing an answer in an agent's menu; admin: the per-session
		// admin toggle (audited, a session setting, not a machine one)
		`/sessions/[A-Za-z0-9-]+/(message|stop|name|look|answer|model|mode|resume|restart|pending/cancel|keys|admin)`,
		`/sessions/[A-Za-z0-9-]+/sent/[mq][0-9-]+[0-9a-f]+/(edit|cancel)`,
		// the PM chat and its proposals, the Job board (not deleting tasks) and
		// agcmd runs: all of it is directing agents, which a phone already does
		`/pm/(messages|session|reset)`, `/pm/proposals/[A-Za-z0-9._-]+/(confirm|dismiss)`,
		`/tasks`, `/tasks/[A-Za-z0-9._-]+/(transition|dispatch|advisory)`,
		`/tasks/[A-Za-z0-9._-]+/attempts/[A-Za-z0-9._-]+/confirm`,
		`/runs/[A-Za-z0-9._-]+/(answer|approve|abort)`,
		// opening a new agent session or a tracked job: the app's New session
		// screen and the web composer of a browser the phone signed in. A
		// phone can already type into any session, so this adds no power;
		// userRoutes still keeps both admin only
		`/sessions`, `/missions`,
		`/reviews/[A-Za-z0-9._-]+/(view|compose|decision)`,
		// the second yes before a merge: an admin phone may give it (owner);
		// userRoutes lists none of these
		`/admin-actions`, `/admin-actions/session`, `/admin-actions/aa[0-9]{8}-[0-9]{6}-[0-9a-f]{8}/(approve|reject|retry)`,
		// tied to the phone: they end with it (devices.go RevokeDevice)
		`/tokens`, `/tokens/[0-9a-f]{12}/(revoke|reissue|duty)`, `/tokens/self/duty`,
		// a pairing code for a user token the phone just made or reissued:
		// the device it pairs is that token's, which ends with the phone
		`/tokens/[0-9a-f]{12}/pair`,
		// rules: a user's change request; an admin phone decides and edits,
		// as it already sets a room's duty
		`/rules/requests`, `/rules/requests/rq-[0-9a-f]{12}/(approve|reject)`, `/tokens/[0-9a-f]{12}/rules`,
		// signing a browser in: a phone's approval ties the browser to the
		// phone (loginqr.go parentId), so revoking the phone ends it too
		`/login-qr/[A-Za-z0-9_-]{22}/(info|approve)`,
	},
}

var deviceRouteRE = func() map[string][]*regexp.Regexp {
	out := map[string][]*regexp.Regexp{}
	for m, ps := range deviceRoutes {
		out[m] = compileAll(ps...)
	}
	return out
}()

// deviceMay decides a phone token's request before any handler runs.
func deviceMay(c fiber.Ctx) bool {
	path, ok := strings.CutPrefix(c.Path(), apiPrefix)
	if !ok {
		return false
	}
	for _, re := range deviceRouteRE[c.Method()] {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

var accountsPathRE = regexp.MustCompile(`^/accounts(/own|/(claude|codex|agy)/(login|code|cancel|logout))?$`)

// deviceRoomAccounts lets a phone or a QR-signed browser sign a room's own
// AI accounts in and out, as that room's web token may: a user's device its
// own room (route sends it nowhere else), an admin-duty account's device its
// home room, an admin device a room it names. Never the main service's own
// accounts: those stay on the web with the admin's token. The request is
// forwarded, so it is audited as aiagent.forward; /accounts/own, the room's
// switch, is the main service's own (handleOwnAccounts decides the room).
func (s *Service) deviceRoomAccounts(c fiber.Ctx, who Identity) bool {
	path, ok := strings.CutPrefix(c.Path(), apiPrefix)
	if !ok || s.OSUsers == nil || !accountsPathRE.MatchString(path) || (c.Method() == "GET") != (path == "/accounts") {
		return false
	}
	switch {
	case who.Role == RoleUser:
		return who.OSUser != ""
	case who.RoomAdmin():
		return true
	}
	return c.Get(AsHeader) != ""
}

// deviceRoomVault lets a phone or a QR-signed browser manage a room's own
// vault, as that room's web token may (v1.29.1): a user's device its own room,
// an admin device a room it names (X-Aiagent-As). Root's own vault stays on
// the web with the admin's token, so a device whose request would be answered
// here is refused. Values are write-only either way (vault.go).
func (s *Service) deviceRoomVault(c fiber.Ctx, who Identity) bool {
	path, ok := strings.CutPrefix(c.Path(), apiPrefix)
	if !ok || s.OSUsers == nil || !userVaultPath(c.Method(), path) {
		return false
	}
	if who.Role == RoleUser {
		return who.OSUser != ""
	}
	return c.Get(AsHeader) != ""
}
