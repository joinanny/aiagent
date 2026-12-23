// internal/world/admin_actions.go
//
// Work a room asks the admin to do next: today a merge request, after the
// room's review page was passed by its own user or the admin. A record is made
// only by that press on the web (never from a room's own files, which its
// agents can write) and gives nothing until the admin approves it. The file is the main service's:
// <state>/admin-actions.json, 0600, read again under an flock for every
// operation. <state>/merge-repos.json, written by the admin, lists which
// repositories may be merged at all:
//
//	{"<repo folder name>": {"project": "group/name", "target": "develop", "rooms": ["gon"]}}
//
// rooms are the only rooms whose folder of that name may be merged: a folder
// name alone is anyone's to take.
package world

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	adminActionsFile = "admin-actions.json"
	mergeReposFile   = "merge-repos.json"

	adminActionMerge = "merge"

	// pending -> approved -> sent -> doing -> done | failed (an admin session
	// may start an approved one itself); any open one -> rejected;
	// pending -> superseded
	actionPending    = "pending"
	actionApproved   = "approved"
	actionSent       = "sent"
	actionDoing      = "doing"
	actionDone       = "done"
	actionFailed     = "failed"
	actionRejected   = "rejected"
	actionSuperseded = "superseded"

	adminActionMax         = 200
	adminActionRoomPending = 20
	adminActionReasonMax   = 500
	adminActionBranchMax   = 80
	adminActionRepoMax     = 1024
	adminActionKeep        = 30 * 24 * time.Hour
)

var (
	adminActionIDRE   = regexp.MustCompile(`^aa[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)
	actionCommitRE    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	actionBranchRE    = regexp.MustCompile(`^(feat|fix|chore|hotfix|refactor|docs)/`)
	gitlabProjectRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
	errActionNotFound = ErrNotFound("ไม่พบรายการนี้")
)

// AdminAction is one request waiting for, or done by, the admin.
type AdminAction struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Room      string `json:"room"`
	SessionID string `json:"sessionId,omitempty"`
	ReviewID  string `json:"reviewId"`
	Repo      string `json:"repo"`
	Project   string `json:"project"`
	Branch    string `json:"branch"`
	Commit    string `json:"commit"`
	Base      string `json:"base,omitempty"`
	Target    string `json:"target"`
	Status    string `json:"status"`
	// PassedBy is who passed the review: the admin, or "room" for its own user.
	PassedBy       string     `json:"passedBy,omitempty"`
	Reason         string     `json:"reason,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
	DecidedAt      *time.Time `json:"decidedAt,omitempty"`
	DecidedBy      string     `json:"decidedBy,omitempty"`
	SentAt         *time.Time `json:"sentAt,omitempty"`
	MessageID      string     `json:"messageId,omitempty"`
	AdminSessionID string     `json:"adminSessionId,omitempty"`
	MRIID          int        `json:"mrIid,omitempty"`
	MergeCommit    string     `json:"mergeCommit,omitempty"`
	// Image is what the admin session says it deployed.
	Image     string     `json:"image,omitempty"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
	UAT       string     `json:"uat"` // na | pending | passed | failed
	// DeployUAT: the admin asked for a UAT deploy after the merge.
	DeployUAT      bool       `json:"deployUat,omitempty"`
	FailCode       string     `json:"failCode,omitempty"`
	ResultAt       *time.Time `json:"resultAt,omitempty"`
	RoomNotifiedAt *time.Time `json:"roomNotifiedAt,omitempty"`
	// Waiting is why an approved action has not been sent yet.
	Waiting string `json:"waiting,omitempty"`
	// Retries counts the admin's retries after a failure: the message then
	// says to look for an existing branch and MR first.
	Retries int `json:"retries,omitempty"`
}

// finishedAt is when a finished record ended; zero while it is still open.
func (a AdminAction) finishedAt() time.Time {
	switch a.Status {
	case actionDone, actionFailed, actionRejected, actionSuperseded:
		if a.ResultAt != nil {
			return *a.ResultAt
		}
		if a.DecidedAt != nil {
			return *a.DecidedAt
		}
		return a.CreatedAt
	}
	return time.Time{}
}

// adminActionRequest is what a passed review says about the work.
type adminActionRequest struct {
	Room, SessionID, ReviewID  string
	Repo, Branch, Commit, Base string
	PassedBy                   string
}

type mergeRepo struct {
	Project string   `json:"project"`
	Target  string   `json:"target"`
	Rooms   []string `json:"rooms"`
}

type adminActionStore struct {
	dir string
	now func() time.Time
	mu  sync.Mutex
}

func actionRefused(msg string) error { return &APIError{400, "AIAGENT_ACTION_NOT_ELIGIBLE", msg} }

// allowedRepo looks repo's folder name up in the admin's merge-repos.json,
// for one of the rooms listed for it.
// Anything unreadable or malformed allows nothing.
func (st *adminActionStore) allowedRepo(room, repo string) (mergeRepo, error) {
	var repos map[string]mergeRepo
	b, err := os.ReadFile(filepath.Join(st.dir, mergeReposFile))
	if err == nil {
		err = json.Unmarshal(b, &repos)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("admin actions: %s: %v", mergeReposFile, err)
	}
	r, ok := repos[filepath.Base(repo)]
	if !ok || !slices.Contains(r.Rooms, room) || !gitlabProjectRE.MatchString(r.Project) || !validBranch(r.Target) {
		return mergeRepo{}, actionRefused("repo นี้ไม่อยู่ในรายการที่อนุญาตให้ห้องนี้ merge (" + mergeReposFile + ")")
	}
	return r, nil
}

// update runs one read-change-write under the process's and the file's lock.
// A file that does not parse is an error, never an empty list to save over it.
func (st *adminActionStore) update(fn func([]AdminAction) ([]AdminAction, error)) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := os.MkdirAll(st.dir, 0o700); err != nil {
		return actionIO(err)
	}
	path := filepath.Join(st.dir, adminActionsFile)
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return actionIO(err)
	}
	defer lock.Close() // closing releases the flock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return actionIO(err)
	}
	list, err := readAdminActions(path)
	if err != nil {
		return actionIO(err)
	}
	next, err := fn(list)
	if err != nil || next == nil {
		return err
	}
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return actionIO(err)
	}
	if err := writeFileAtomic(path, append(b, '\n'), 0o600); err != nil {
		return actionIO(err)
	}
	return nil
}

func readAdminActions(path string) ([]AdminAction, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return []AdminAction{}, nil
	}
	if err != nil {
		return nil, err
	}
	list := []AdminAction{}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	return list, nil
}

func actionIO(err error) error {
	log.Printf("admin actions: %v", err)
	return &APIError{500, "AIAGENT_INTERNAL", "อ่านหรือบันทึกรายการของ admin ไม่สำเร็จ"}
}

// list returns every record, newest first.
func (st *adminActionStore) list() ([]AdminAction, error) {
	list, err := readAdminActions(filepath.Join(st.dir, adminActionsFile))
	if err != nil {
		return nil, actionIO(err)
	}
	slices.Reverse(list) // the file is in the order they were made
	return list, nil
}

func (st *adminActionStore) prune(list []AdminAction) []AdminAction {
	cut := st.now().Add(-adminActionKeep)
	return slices.DeleteFunc(list, func(a AdminAction) bool {
		at := a.finishedAt()
		return !at.IsZero() && at.Before(cut)
	})
}

// add makes a pending record. An older pending one of the same room, repo and
// branch is superseded. A review that already has a record gets it back with
// a conflict.
func (st *adminActionStore) add(req adminActionRequest) (AdminAction, error) {
	var out AdminAction
	if req.Room == "" || !reviewIDRE.MatchString(req.ReviewID) {
		return out, actionRefused("หน้าตรวจนี้ไม่ได้มาจากห้อง")
	}
	if !actionCommitRE.MatchString(req.Commit) {
		return out, actionRefused("commit ต้องเป็น SHA ครบ 40 หลัก")
	}
	if !validBranch(req.Branch) || !actionBranchRE.MatchString(req.Branch) || len(req.Branch) > adminActionBranchMax {
		return out, actionRefused("branch ต้องขึ้นต้นด้วย feat/ fix/ chore/ hotfix/ refactor/ docs/ และยาวไม่เกิน 80 ตัว")
	}
	// the room writes these: keep only what has the shape it claims
	if !filepath.IsAbs(req.Repo) || len(req.Repo) > adminActionRepoMax || (req.Base != "" && !actionCommitRE.MatchString(req.Base)) {
		return out, actionRefused("ข้อมูล repo ของหน้าตรวจไม่ถูกต้อง")
	}
	repo, err := st.allowedRepo(req.Room, req.Repo)
	if err != nil {
		return out, err
	}
	err = st.update(func(list []AdminAction) ([]AdminAction, error) {
		list = st.prune(list)
		now := st.now().UTC()
		pending := 0
		for i := range list {
			a := &list[i]
			if a.Room != req.Room {
				continue
			}
			if a.ReviewID == req.ReviewID {
				out = *a
				return nil, ErrConflict("หน้าตรวจนี้มีรายการอยู่แล้ว (" + a.Status + ")")
			}
			if a.Status != actionPending {
				continue
			}
			if a.Repo == req.Repo && a.Branch == req.Branch {
				a.Status, a.DecidedAt = actionSuperseded, &now
				continue
			}
			pending++
		}
		if pending >= adminActionRoomPending {
			return nil, ErrConflict("ห้องนี้มีรายการรออนุมัติเต็มแล้ว (20) ให้อนุมัติหรือปฏิเสธของเดิมก่อน")
		}
		for len(list) >= adminActionMax {
			// the oldest finished one makes room; an open one never does
			i := slices.IndexFunc(list, func(a AdminAction) bool { return !a.finishedAt().IsZero() })
			if i < 0 {
				return nil, ErrConflict("รายการของ admin เต็มแล้ว (200)")
			}
			list = slices.Delete(list, i, i+1)
		}
		var rb [4]byte
		_, _ = rand.Read(rb[:])
		out = AdminAction{
			ID: "aa" + now.Format("20060102-150405") + "-" + hex.EncodeToString(rb[:]), Kind: adminActionMerge,
			Room: req.Room, SessionID: truncateRunes(req.SessionID, 80), ReviewID: req.ReviewID,
			Repo: req.Repo, Project: repo.Project, Branch: req.Branch, Commit: req.Commit, Base: req.Base, Target: repo.Target,
			Status: actionPending, PassedBy: req.PassedBy, CreatedAt: now, UAT: "na",
		}
		return append(list, out), nil
	})
	return out, err
}

// move changes one record from a status in from to status to; fn, when
// given, sets the fields that go with it.
func (st *adminActionStore) move(id, to string, from []string, fn func(*AdminAction)) (AdminAction, error) {
	return st.change(id, from, func(a *AdminAction, _ time.Time) error {
		if fn != nil {
			fn(a)
		}
		a.Status = to
		return nil
	})
}

// edit changes a record's fields, whatever its status.
func (st *adminActionStore) edit(id string, fn func(*AdminAction)) error {
	_, err := st.change(id, nil, func(a *AdminAction, _ time.Time) error {
		fn(a)
		return nil
	})
	return err
}

// change runs fn on one record and saves it; from, when given, is the
// statuses it may be in.
func (st *adminActionStore) change(id string, from []string, fn func(*AdminAction, time.Time) error) (AdminAction, error) {
	var out AdminAction
	err := st.update(func(list []AdminAction) ([]AdminAction, error) {
		list = st.prune(list)
		i := slices.IndexFunc(list, func(a AdminAction) bool { return a.ID == id })
		if i < 0 {
			return nil, errActionNotFound
		}
		a := list[i]
		if from != nil && !slices.Contains(from, a.Status) {
			return nil, ErrConflict("รายการนี้อยู่ในสถานะ " + a.Status)
		}
		if err := fn(&a, st.now().UTC()); err != nil {
			return nil, err
		}
		list[i], out = a, a
		return list, nil
	})
	return out, err
}

// approve takes the commit the admin saw, so what is approved is what was shown.
func (st *adminActionStore) approve(id, commit, by string, uat ...bool) (AdminAction, error) {
	return st.change(id, []string{actionPending}, func(a *AdminAction, now time.Time) error {
		if commit != a.Commit {
			return &APIError{409, "AIAGENT_ACTION_COMMIT", "commit ไม่ตรงกับรายการ โหลดหน้าใหม่แล้วตรวจอีกครั้ง"}
		}
		a.Status, a.DecidedAt, a.DecidedBy, a.DeployUAT = actionApproved, &now, by, len(uat) > 0 && uat[0]
		return nil
	})
}

// reject refuses a waiting request, or closes one that was approved but will
// not be finished: the admin did it by hand, or its session never reported.
func (st *adminActionStore) reject(id, reason, by string) (AdminAction, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > adminActionReasonMax {
		return AdminAction{}, ErrBadRequest("ต้องใส่เหตุผล ไม่เกิน 500 ตัวอักษร")
	}
	return st.change(id, []string{actionPending, actionApproved, actionSent, actionDoing, actionFailed}, func(a *AdminAction, now time.Time) error {
		a.Status, a.Reason, a.DecidedAt, a.DecidedBy = actionRejected, Redact(reason), &now, by
		a.Waiting, a.ResultAt, a.RoomNotifiedAt = "", nil, nil
		return nil
	})
}

// retry puts a record that was not sent, failed, or was sent and never
// reported back to approved. The approval itself stands.
func (st *adminActionStore) retry(id string) (AdminAction, error) {
	return st.change(id, []string{actionApproved, actionSent, actionDoing, actionFailed}, func(a *AdminAction, _ time.Time) error {
		if a.Status == actionSent && a.MessageID == "" {
			return ErrConflict("กำลังส่งให้ session admin อยู่ รอสักครู่")
		}
		if a.Status != actionApproved {
			a.Retries++
		}
		a.Status, a.SentAt, a.StartedAt, a.MessageID, a.AdminSessionID, a.FailCode, a.ResultAt, a.RoomNotifiedAt = actionApproved, nil, nil, "", "", "", nil, nil
		return nil
	})
}
