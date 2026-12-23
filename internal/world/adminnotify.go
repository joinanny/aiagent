// internal/world/adminnotify.go
//
// Telling a room how its request ended: fixed words and checked values typed
// into the session that filed the page. Never the rejection reason, a title
// or anything the admin session wrote; the room's read-only list has the rest.
package world

import (
	"context"
	"encoding/json"
	"log"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joinanny/aiagent/internal/audit"
)

const (
	noticeDone     = "[aiagent] MR ของงานที่ส่งตรวจ merge แล้ว"
	noticeFailed   = "[aiagent] MR ของงานที่ส่งตรวจไม่สำเร็จ"
	noticeRejected = "[aiagent] เจ้าของไม่อนุมัติ MR ของงานที่ส่งตรวจ"
)

var repoNameRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// notice is what the room is told about a, or "" when there is nothing to
// tell: it has not ended, or only the service's own send failed (the admin's
// to retry).
func notice(a AdminAction) string {
	head := ""
	switch {
	case a.Status == actionDone:
		head = noticeDone
	case a.Status == actionRejected:
		head = noticeRejected
	case a.Status == actionFailed && slices.Contains(actionFailCodes, a.FailCode):
		head = noticeFailed
	default:
		return ""
	}
	repo := filepath.Base(a.Repo)
	if !repoNameRE.MatchString(repo) || !validBranch(a.Branch) || !reviewIDRE.MatchString(a.ReviewID) {
		return ""
	}
	lines := []string{head, "repo: " + repo, "branch: " + a.Branch, "review: " + a.ReviewID}
	if a.Status == actionDone && actionCommitRE.MatchString(a.MergeCommit) && (a.UAT == "pending" || a.UAT == "na" || a.UAT == "passed" || a.UAT == "failed") {
		lines = append(lines, "MR: !"+strconv.Itoa(a.MRIID), "merge commit: "+a.MergeCommit, "UAT: "+a.UAT)
	}
	if a.Status == actionDone && actionImageRE.MatchString(a.Image) {
		lines = append(lines, "image: "+a.Image)
	}
	return strings.Join(lines, "\n")
}

// refusedUntyped are a room's answers after which nothing was typed, so the
// notice may be tried again.
var refusedUntyped = []string{"AIAGENT_SLOW_DOWN", "AIAGENT_RELAY_NOT_READY", "AIAGENT_DIALOG", "AIAGENT_RELAY_DIALOG", "AIAGENT_RELAY_HELD"}

// notifyRooms tells each room once about its ended requests. A record is
// marked before the post, and unmarked only when nothing can have arrived.
func (s *Service) notifyRooms(ctx context.Context, list []AdminAction) {
	for _, a := range list {
		text := notice(a)
		if a.RoomNotifiedAt != nil || text == "" || !sessionIDRE.MatchString(a.SessionID) {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		s.notifyRoom(ctx, a, text)
		cancel()
	}
}

func (s *Service) notifyRoom(ctx context.Context, a AdminAction, text string) {
	// a room that is down is asked again later, before anything is marked
	if status, _, _, err := s.OSUsers.do(ctx, a.Room, "GET", apiPrefix+"/me", "", nil); err != nil || status != 200 {
		return
	}
	rec := audit.Record{Event: "intent", RPC: "aiagent.adminActionNotify", AdminSub: "admin-actions", ParamsHash: paramsHash(a.ID, a.Status)}
	if err := s.Auditor.Write(rec); err != nil {
		return
	}
	now := s.Collector.now().UTC()
	if err := s.actions.edit(a.ID, func(r *AdminAction) { r.RoomNotifiedAt = &now }); err != nil {
		return
	}
	body, _ := json.Marshal(map[string]string{"message": text, "sendId": a.ID + "-" + a.Status})
	status, _, b, err := s.OSUsers.do(ctx, a.Room, "POST", apiPrefix+"/sessions/"+url.PathEscape(a.SessionID)+"/message", "application/json", body)
	rec.Event, rec.Result = "result", "ok"
	if err != nil || status != 200 {
		var env struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(b, &env)
		rec.Result, rec.Err = "error", "HTTP "+strconv.Itoa(status)+" "+truncateRunes(env.Code, 60)
		if err == nil && slices.Contains(refusedUntyped, env.Code) {
			if err := s.actions.edit(a.ID, func(r *AdminAction) { r.RoomNotifiedAt = nil }); err != nil {
				log.Printf("admin actions: %s: %v", a.ID, err)
			}
		}
	}
	_ = s.Auditor.Write(rec)
}
