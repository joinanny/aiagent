// internal/world/pm_session.go
//
// The PM session: one session on this machine that the admin makes the
// working PM. It reads a brief and sends work to the workers listed there;
// the built-in PM (pm.go) is unchanged and is used when no session is set.
//
//	POST /aiagent/api/pm/session   admin — {sessionId, on} → the PM slot, audited
//
// Only one session holds the slot. Turning on a session replaces the old one.
// A protected session (the guard's list, or a protected workspace) is refused,
// so it can never be a worker target nor a PM. A user token never reaches the
// route (it is not in userRoutes) and never sees the flag (markPM is admin only).
//
// The brief is written to <state dir>/pm/brief.md, capped at pmBriefMax, and
// lists the workers by name, provider, model and live status. It carries no
// paths of key files, no tokens and no secrets.
package world

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// pmBriefMax is the size cap on the brief file the PM session reads.
const pmBriefMax = 4096

// pmRules is the fixed head of the brief: the protocol in short form. The
// neutral base skill (packaging/skills/pm-base) has the long version.
const pmRules = `# PM brief

You are the PM for this machine. The workers below are the only places to send work.

Rules:
- Each task gets its own git worktree and branch from main. Workers never push to main.
- A worker reports done by writing its done marker file. Check it before you move on.
- A worker whose quota is low pushes its commit back to its branch; you continue the work elsewhere.
- Anything that leaves this machine (push, deploy, release, a message outside) needs the admin's approval first.
- Report progress and blockers to the admin, briefly.
- Do not spawn sub-agents of your own.

## Workers

`

// pmSessionIntro is the one message the PM session is typed. The brief holds the detail.
func pmSessionIntro(briefPath string) string {
	return "You are now the PM for this machine. Read the brief at " + briefPath +
		" and follow it. Do not spawn sub-agents: send work to the workers listed there with " +
		"`agcmd dispatch <workspace> \"<task>\"`, follow each one, and report to the admin."
}

func (s *Service) pmBriefPath() string { return filepath.Join(s.Store.dir, "pm", "brief.md") }

// handlePMSession sets or clears the PM session. Admin only; the change is
// audited like every other write.
func (s *Service) handlePMSession(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	var body struct {
		SessionID string `json:"sessionId"`
		On        *bool  `json:"on"`
	}
	if err := c.Bind().Body(&body); err != nil || body.On == nil {
		return s.fail(c, ErrBadRequest(`ต้องส่ง {"sessionId": "...", "on": true|false}`))
	}
	id, on := strings.TrimSpace(body.SessionID), *body.On
	if id == "" || !sessionIDRE.MatchString(id) {
		return s.fail(c, ErrBadRequest("session id ไม่ถูกต้อง"))
	}
	return s.mutate(c, "aiagent.pmSession", []string{id, strconv.FormatBool(on)}, func() (any, error) {
		ctx := c.Context()
		if on {
			if err := s.checkPMTarget(ctx, id); err != nil {
				return nil, err
			}
		}
		if err := s.writePMBrief(ctx); err != nil {
			return nil, err
		}
		p, err := s.setPMSession(id, on)
		if err != nil {
			return nil, err
		}
		out := fiber.Map{"sessionId": id, "on": on, "pm": p.PMSession, "delivered": false}
		if on {
			if err := s.deliverPM(ctx, id, pmSessionIntro(s.pmBriefPath())); err != nil {
				out["deliveryError"] = err.Error()
			} else {
				out["delivered"] = true
			}
		}
		return out, nil
	})
}

// pmRoomRefusal is the room check on its own: a session that lives in a room
// user's account can never be the PM. owner is the lookup (roomOwner in
// production), so the rule is testable without OS-user sockets.
func pmRoomRefusal(ctx context.Context, owner func(context.Context, string) string, id string) error {
	if owner(ctx, id) != "" {
		return ErrConflict("session นี้อยู่ในบัญชีของผู้ใช้ห้อง PM ต้องเป็น session ของ admin เอง จึงตั้งไม่ได้")
	}
	return nil
}

// roomOwner names the room account a session lives in, "" for the admin's own.
func (s *Service) roomOwner(ctx context.Context, id string) string {
	if s.pmRoomOf != nil {
		return s.pmRoomOf(ctx, id)
	}
	if s.OSUsers == nil {
		return ""
	}
	return s.teammateOf(ctx, "", id)
}

// checkPMTarget refuses a session that is not running here, or that sits in a
// protected workspace or on the guard's list, or that lives in a room user's account.
func (s *Service) checkPMTarget(ctx context.Context, id string) error {
	if err := pmRoomRefusal(ctx, s.roomOwner, id); err != nil {
		return err
	}
	snap := s.Collector.Snapshot(ctx).Sessions
	var found *Session
	for i := range snap {
		if snap[i].SessionID == id {
			found = &snap[i]
			break
		}
	}
	if found == nil {
		return ErrNotFound("ไม่พบ session นี้")
	}
	if s.protectionsFor(snap).covers(id) || s.inProtectedWorkspace(found) {
		return ErrConflict("session นี้อยู่ใน workspace ที่ป้องกันไว้ หรือเป็นของ admin จึงตั้งเป็น PM ไม่ได้")
	}
	return nil
}

func (s *Service) inProtectedWorkspace(ss *Session) bool {
	for _, name := range []string{ss.Workspace, ss.DispatchVia} {
		if w, ok := s.Collector.lookupWorkspace(name); ok && w.protected {
			return true
		}
	}
	return false
}

// setPMSession stores the one PM slot. Turning off clears it only when id is
// the PM, so a stale request for another session changes nothing.
func (s *Service) setPMSession(id string, on bool) (Policy, error) {
	policyMu.Lock()
	defer policyMu.Unlock()
	p := s.LoadPolicy()
	switch {
	case on:
		p.PMSession = id
	case p.PMSession == id:
		p.PMSession = ""
	default:
		return p, nil
	}
	now := time.Now().UTC()
	p.ChangedAt = &now
	return p, s.savePolicy(p)
}

// isPMSession says whether id is the PM session right now.
func (s *Service) isPMSession(id string) bool {
	pm := s.LoadPolicy().PMSession
	return pm != "" && pm == id
}

// markPM sets the PM flag on an admin's copy of the session list. Callers
// use it only for an admin; a user's list never carries the flag.
func (s *Service) markPM(sessions []Session) {
	pm := s.LoadPolicy().PMSession
	if pm == "" {
		return
	}
	for i := range sessions {
		sessions[i].PM = sessions[i].SessionID == pm
	}
}

// writePMBrief rewrites the brief from what aiagent already knows: the
// configured workers (protected ones left out), their provider and model, and
// whether each one is running now.
func (s *Service) writePMBrief(ctx context.Context) error {
	ready := s.Collector.workspaceReady(ctx)
	models := map[string]string{}
	for _, ss := range s.Collector.Snapshot(ctx).Sessions {
		if ss.DispatchVia != "" && ss.Model != "" {
			models[ss.DispatchVia] = ss.Model
		}
	}
	var lines []string
	for _, w := range s.Collector.Workspaces {
		if w.protected {
			continue
		}
		model := models[w.name]
		if model == "" {
			model = w.model
		}
		if model == "" {
			model = "default"
		}
		provider := w.provider
		if provider == "" {
			provider = "any"
		}
		status := "not running"
		if ready(w) {
			status = "ready"
		}
		lines = append(lines, fmt.Sprintf("- %s · %s · model %s · %s", w.name, provider, model, status))
	}

	sowNote := ""
	if fi, err := os.Stat(s.pmSOWPath()); err == nil && fi.Mode().IsRegular() {
		sowNote = "\n## SOW\n\nThe admin gave you a SOW (scope of work / master plan): " + s.pmSOWPath() +
			". It is the single source: derive PLAN.md from it and follow pm-base.\n"
	}
	var b strings.Builder
	b.WriteString(pmRules)
	if len(lines) == 0 {
		b.WriteString("(no workers are configured)\n")
	}
	// keep room for the note about workers left out, so the cap always holds
	for i, line := range lines {
		if b.Len()+len(line)+1+len(sowNote) > pmBriefMax-80 {
			fmt.Fprintf(&b, "- ... %d more workers not listed\n", len(lines)-i)
			break
		}
		b.WriteString(line + "\n")
	}

	dir := filepath.Dir(s.pmBriefPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b.WriteString(sowNote)
	tmp := s.pmBriefPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.pmBriefPath())
}

// deliverPM types text into a session through the same path the web uses to
// message one. A session that is mid-task gets the text held in the outbox,
// as the web does. Tests replace the whole step with pmDeliver.
func (s *Service) deliverPM(ctx context.Context, id, text string) error {
	if s.pmDeliver != nil {
		return s.pmDeliver(ctx, id, text)
	}
	_, err := s.sendTracked(ctx, outgoing{SessionID: id, Text: text, Sender: senderPM, Source: SourcePM},
		func(ctx context.Context) (string, string, error) {
			via, err := s.Collector.SendToSession(ctx, id, text)
			return id, via, err
		})
	return err
}
