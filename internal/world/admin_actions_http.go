// internal/world/admin_actions_http.go
//
// How a record of admin_actions.go is made, and who may see and answer it.
package world

import (
	"encoding/json"
	"errors"
	"regexp"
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

// forwardToRoom sends a request on to room. An admin's pass of a room's
// review page that the room accepts also makes a merge request waiting for
// approval. This is the only way one is made: what a room's files say about a
// page is never enough, as the room writes them.
func (s *Service) forwardToRoom(c fiber.Ctx, who Identity, room string) error {
	m := reviewDecisionPathRE.FindStringSubmatch(strings.TrimPrefix(c.Path(), apiPrefix))
	if m == nil || c.Method() != fiber.MethodPost || who.Role != RoleAdmin || s.actions == nil {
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
	note := s.requestMerge(c, room, page, pass.ExpectCommit)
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

// requestMerge records the passed page and says what the web shows: the new
// record's id, or why there is none. The pass stands either way.
func (s *Service) requestMerge(c fiber.Ctx, room string, page *Review, expect string) fiber.Map {
	switch {
	case page == nil:
		return fiber.Map{"reason": "อ่านหน้าตรวจจากห้องไม่ได้"}
	case page.Status != "open":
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
	a, err := s.actions.add(adminActionRequest{
		Room: room, SessionID: page.SessionID, ReviewID: page.ID,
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
