// internal/world/admin_actions_http.go
//
// How a record of admin_actions.go is made, and who may see and answer it.
package world

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/joinanny/aiagent/internal/audit"
)

var reviewDecisionPathRE = regexp.MustCompile(`^/reviews/(r[0-9]{8}-[0-9]{6}-[0-9a-f]{8})/decision$`)

// reviewPass is what a decision request says about the verdict.
type reviewPass struct {
	Decision string       `json:"decision"`
	Items    []ReviewItem `json:"items"`
	Resend   bool         `json:"resend"`
	// ExpectCommit is the commit the page showed when the button was pressed.
	ExpectCommit string `json:"expectCommit"`
}

// approves reports a pass of r, judged as the room judges it: by the
// sections when there are any.
func (p reviewPass) approves(r *Review) bool {
	if p.Resend {
		return false
	}
	if len(p.Items) == 0 {
		return p.Decision == "approve"
	}
	decision, _, err := composeItems(r, p.Items, "")
	return err == nil && decision == "approve"
}

// forwardToRoom sends a request on to room. A pass of a room's review page, by
// the admin or the room's own user, that the room accepts also makes a merge
// request waiting for the admin's approval. This is the only way one is made: what a room's files say about a
// page is never enough, as the room writes them.
func (s *Service) forwardToRoom(c fiber.Ctx, who Identity, room string) error {
	m := reviewDecisionPathRE.FindStringSubmatch(strings.TrimPrefix(c.Path(), apiPrefix))
	if m == nil || c.Method() != fiber.MethodPost || (who.Role != RoleAdmin && who.OSUser != room) || s.actions == nil {
		return s.forwardAudited(c, room)
	}
	id := strings.Clone(m[1])
	var pass reviewPass
	if json.Unmarshal(c.Body(), &pass) != nil {
		return s.forwardAudited(c, room) // the room answers a bad body
	}
	// one decision at a time per page, so the state read here is the one the
	// room decides on: an answered page accepts a second request and changes
	// nothing, and that must not count as a pass
	defer s.Collector.lockSend("adminAction:" + id)()
	// the page as it is now, before the answer changes it
	s.forgetRoomReviews()
	list, owner := s.roomReviews(c.Context())
	var page *Review
	for _, r := range list {
		if r.ID == id && owner[id] == room {
			page = &r
		}
	}
	if err := s.forwardAudited(c, room); err != nil {
		return err
	}
	var env struct {
		Code    string                     `json:"code"`
		Details map[string]json.RawMessage `json:"details"`
	}
	if c.Response().StatusCode() != fiber.StatusOK || json.Unmarshal(c.Response().Body(), &env) != nil ||
		env.Code != "SUCCESS" || env.Details == nil {
		return nil
	}
	judged := page
	if judged == nil {
		judged = &Review{}
	}
	if !pass.approves(judged) {
		return nil
	}
	note := s.requestMerge(c, room, page, "open", pass.ExpectCommit)
	b, err := json.Marshal(note)
	if err != nil {
		return nil
	}
	env.Details["adminAction"] = b
	if b, err = json.Marshal(okEnv(env.Details)); err == nil {
		c.Response().SetBody(b)
	}
	return nil
}

// handleAdminActionRequest makes the request of a page that was passed before
// (its pass made none), for the admin or the room's own user. It is the same
// act as the pass: only the admin's approval that follows gives anything.
func (s *Service) handleAdminActionRequest(c fiber.Ctx) error {
	who := identity(c)
	var body struct {
		ReviewID string `json:"reviewId"`
		Commit   string `json:"commit"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return badActionBody(c)
	}
	return s.mutate(c, "aiagent.adminActionRequest", []string{body.ReviewID, body.Commit}, func() (any, error) {
		defer s.Collector.lockSend("adminAction:" + body.ReviewID)()
		s.forgetRoomReviews()
		list, owner := s.roomReviews(c.Context())
		if who.Role != RoleAdmin && (who.OSUser == "" || owner[body.ReviewID] != who.OSUser) {
			return nil, errActionNotFound
		}
		var page *Review
		for _, r := range list {
			if r.ID == body.ReviewID {
				page = &r
			}
		}
		note := s.requestMerge(c, owner[body.ReviewID], page, "approved", body.Commit)
		if why, ok := note["reason"].(string); ok {
			return nil, ErrConflict(why)
		}
		return note, nil
	})
}

// requestMerge records the passed page and says what the web shows: the new
// record's id, or why there is none. The pass stands either way.
func (s *Service) requestMerge(c fiber.Ctx, room string, page *Review, status, expect string) fiber.Map {
	switch {
	case page == nil:
		return fiber.Map{"reason": "อ่านหน้าตรวจจากห้องไม่ได้"}
	case page.Status != status && status == "approved":
		return fiber.Map{"reason": "หน้านี้ยังไม่ผ่านการตรวจ"}
	case page.Status != status:
		return fiber.Map{"reason": "หน้านี้ถูกตอบไปก่อนแล้ว"}
	case page.Code == nil:
		return fiber.Map{"reason": "หน้านี้ไม่ได้ผูกกับ commit (agent ส่งโดยไม่มี --repo)"}
	case expect != page.Code.Commit:
		return fiber.Map{"reason": "commit บนจอไม่ตรงกับของหน้าตรวจ"}
	}
	rec := audit.Record{Event: "intent", RPC: "aiagent.adminActionCreate", AdminSub: subject(c), ParamsHash: paramsHash(room, page.ID, expect)}
	if err := s.Auditor.Write(rec); err != nil {
		return fiber.Map{"reason": "เขียนบันทึก audit ไม่ได้"}
	}
	by := "admin"
	if identity(c).Role != RoleAdmin {
		by = "room"
	}
	a, err := s.actions.add(adminActionRequest{
		PassedBy: by,
		Room:     room, SessionID: page.SessionID, ReviewID: page.ID,
		Repo: page.Code.Repo, Branch: page.Code.Branch, Commit: page.Code.Commit, Base: page.Code.Base,
	})
	rec.Event, rec.Result = "result", "ok"
	if err != nil {
		rec.Result, rec.Err = "error", err.Error()
	}
	_ = s.Auditor.Write(rec)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			return fiber.Map{"reason": ae.Msg}
		}
		return fiber.Map{"reason": "สร้างรายการไม่สำเร็จ"}
	}
	return fiber.Map{"id": a.ID}
}

// handleAdminActions lists the records: all for an admin; for a room's user
// its own room's, without who decided or which session got them.
func (s *Service) handleAdminActions(c fiber.Ctx) error {
	list, err := s.actions.list()
	if err != nil {
		return s.fail(c, err)
	}
	if who := identity(c); who.Role != RoleAdmin {
		list = slices.DeleteFunc(list, func(a AdminAction) bool { return who.OSUser == "" || a.Room != who.OSUser })
		for i := range list {
			list[i].DecidedBy, list[i].AdminSessionID, list[i].MessageID = "", "", ""
		}
	}
	return c.JSON(okEnv(fiber.Map{"actions": list}))
}

// answerAction runs an admin's write on one record. userRoutes already keeps
// users out; the role is checked here again.
func (s *Service) answerAction(c fiber.Ctx, rpc string, params []string, fn func(id string) (AdminAction, error)) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	id := strings.Clone(c.Params("id"))
	if !adminActionIDRE.MatchString(id) {
		return s.fail(c, errActionNotFound)
	}
	return s.mutate(c, rpc, append([]string{id}, params...), func() (any, error) {
		a, err := fn(id)
		return fiber.Map{"action": a}, err
	})
}

func badActionBody(c fiber.Ctx) error {
	return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
}

func (s *Service) handleAdminActionApprove(c fiber.Ctx) error {
	var body struct {
		Commit string `json:"commit"`
		UAT    bool   `json:"uat"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return badActionBody(c)
	}
	return s.answerAction(c, "aiagent.adminActionApprove", []string{body.Commit, strconv.FormatBool(body.UAT)}, func(id string) (AdminAction, error) {
		return s.actions.approve(id, body.Commit, subject(c), body.UAT)
	})
}

func (s *Service) handleAdminActionReject(c fiber.Ctx) error {
	var body struct {
		Reason string `json:"reason"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return badActionBody(c)
	}
	return s.answerAction(c, "aiagent.adminActionReject", []string{body.Reason}, func(id string) (AdminAction, error) {
		return s.actions.reject(id, body.Reason, subject(c))
	})
}

// retry puts it back in line; the next tick sends it (adminsend.go).
func (s *Service) handleAdminActionRetry(c fiber.Ctx) error {
	return s.answerAction(c, "aiagent.adminActionRetry", nil, s.actions.retry)
}
