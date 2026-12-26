// internal/world/night_queue.go
//
// The night queue (off until the admin turns it on): short bug tasks the admin
// approves in the evening, typed one at a time into the one session the admin
// chose, when that session is at rest. The session reproduces the bug with a
// failing test, fixes it and files a review page; the admin checks it in the
// morning. The service never merges or pushes. See docs/NIGHT_QUEUE.md.
//
// The file is the main service's: <state>/night-queue.json, 0600, read again
// under an flock for every change. Nothing a room writes feeds it.
package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

const (
	nightQueueFile = "night-queue.json"

	// pending -> approved -> running -> review | failed; pending, approved or
	// running -> cancelled
	nightPending   = "pending"
	nightApproved  = "approved"
	nightRunning   = "running"
	nightReview    = "review"
	nightFailed    = "failed"
	nightCancelled = "cancelled"

	nightTitleMax = 120
	nightBugMax   = 4000
	nightOpenMax  = 50  // pending, approved and running together
	nightEndedMax = 100 // older ended tasks are dropped
)

var (
	nightIDRE    = regexp.MustCompile(`^nq-[0-9]{4,9}$`)
	errNightTask = ErrNotFound("ไม่พบงานนี้ในคิวกลางคืน")
)

// NightTask is one bug the admin wants worked on overnight.
type NightTask struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Bug        string     `json:"bug"`
	Status     string     `json:"status"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
	ApprovedAt *time.Time `json:"approvedAt,omitempty"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	EndedAt    *time.Time `json:"endedAt,omitempty"`
	SessionID  string     `json:"sessionId,omitempty"`
	MessageID  string     `json:"messageId,omitempty"`
	ReviewID   string     `json:"reviewId,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	// Waiting is why an approved task has not been typed yet.
	Waiting string `json:"waiting,omitempty"`
	// Proc is the process the task was typed into: it outlives a /clear.
	Proc string `json:"proc,omitempty"`
}

func (t NightTask) open() bool {
	return t.Status == nightPending || t.Status == nightApproved || t.Status == nightRunning
}

// NightQueue is the whole file.
type NightQueue struct {
	Enabled bool `json:"enabled"`
	// SessionID is the session the admin chose. SessionNow is the id its
	// conversation runs under since a /clear or a resume (adminlist.go), and
	// SessionProc the process it was last seen in.
	SessionID   string      `json:"sessionId"`
	SessionNow  string      `json:"sessionNow,omitempty"`
	SessionProc string      `json:"sessionProc,omitempty"`
	LastID      int         `json:"lastId,omitempty"`
	Tasks       []NightTask `json:"tasks"`
}

func (q *NightQueue) task(id string) *NightTask {
	for i := range q.Tasks {
		if q.Tasks[i].ID == id {
			return &q.Tasks[i]
		}
	}
	return nil
}

type nightStore struct {
	dir string
	mu  sync.Mutex
}

func (st *nightStore) read() (NightQueue, error) {
	q := NightQueue{Tasks: []NightTask{}}
	b, err := os.ReadFile(filepath.Join(st.dir, nightQueueFile))
	if errors.Is(err, fs.ErrNotExist) {
		return q, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &q)
	}
	if err != nil {
		return NightQueue{}, nightIO(err)
	}
	return q, nil
}

// update runs one read-change-write under the process's and the file's lock.
// A file that does not parse is an error, never an empty queue to save over it.
func (st *nightStore) update(fn func(*NightQueue) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := os.MkdirAll(st.dir, 0o700); err != nil {
		return nightIO(err)
	}
	path := filepath.Join(st.dir, nightQueueFile)
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nightIO(err)
	}
	defer lock.Close() // closing releases the flock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nightIO(err)
	}
	q, err := st.read()
	if err != nil {
		return err
	}
	if err := fn(&q); err != nil {
		return err
	}
	ended := 0
	for i := len(q.Tasks) - 1; i >= 0; i-- {
		if !q.Tasks[i].open() {
			if ended++; ended > nightEndedMax {
				q.Tasks = slices.Delete(q.Tasks, i, i+1)
			}
		}
	}
	b, err := json.MarshalIndent(q, "", "  ")
	if err != nil {
		return nightIO(err)
	}
	if err := writeFileAtomic(path, append(b, '\n'), 0o600); err != nil {
		return nightIO(err)
	}
	return nil
}

func nightIO(err error) error {
	log.Printf("night queue: %v", err)
	return &APIError{500, "AIAGENT_INTERNAL", "อ่านหรือบันทึกคิวกลางคืนไม่สำเร็จ"}
}

// nightText normalises line ends and refuses what is not text a person typed:
// nothing is silently dropped from what the admin will approve.
func nightText(s string, max int, lines bool) (string, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	n := utf8.RuneCountInString(s)
	bad := strings.ContainsFunc(s, func(r rune) bool {
		if r == '\n' || r == '\t' {
			return !lines
		}
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	})
	return s, !bad && n > 0 && n <= max && utf8.ValidString(s)
}

func (st *nightStore) add(title, bug string, now time.Time) (NightTask, error) {
	var out NightTask
	title, okTitle := nightText(title, nightTitleMax, false)
	bug, okBug := nightText(bug, nightBugMax, true)
	if !okTitle {
		return out, ErrBadRequest("หัวข้อต้องมี 1 ถึง 120 ตัวอักษร บรรทัดเดียว")
	}
	if !okBug {
		return out, ErrBadRequest("รายละเอียดบั๊กต้องมี 1 ถึง 4000 ตัวอักษร และไม่มีอักขระควบคุม")
	}
	err := st.update(func(q *NightQueue) error {
		open := 0
		for _, t := range q.Tasks {
			if t.open() {
				open++
			}
		}
		if open >= nightOpenMax {
			return ErrConflict("คิวกลางคืนมีงานที่ยังไม่จบเต็มแล้ว (50)")
		}
		q.LastID++
		out = NightTask{ID: fmt.Sprintf("nq-%04d", q.LastID), Title: title, Bug: bug, Status: nightPending, CreatedAt: &now}
		q.Tasks = append(q.Tasks, out)
		return nil
	})
	return out, err
}

// move changes one task from a status in from to status to.
func (st *nightStore) move(id, to string, from []string, fn func(*NightTask)) (NightTask, error) {
	var out NightTask
	err := st.update(func(q *NightQueue) error {
		t := q.task(id)
		if t == nil {
			return errNightTask
		}
		if !slices.Contains(from, t.Status) {
			return ErrConflict("งานนี้อยู่ในสถานะ " + t.Status)
		}
		t.Status = to
		if fn != nil {
			fn(t)
		}
		out = *t
		return nil
	})
	return out, err
}

func (st *nightStore) settings(enabled bool, sessionID string) (NightQueue, error) {
	var out NightQueue
	if (enabled || sessionID != "") && !sessionUUIDRE.MatchString(sessionID) {
		return out, ErrBadRequest("เลือก session ให้ถูกต้องก่อนเปิดคิวกลางคืน")
	}
	err := st.update(func(q *NightQueue) error {
		if q.SessionID != sessionID {
			q.SessionNow, q.SessionProc = "", ""
		}
		q.Enabled, q.SessionID = enabled, sessionID
		out = *q
		return nil
	})
	return out, err
}

// ---------- HTTP: the admin only; a phone's token has none of these routes ----------

func nightAdminOnly(c fiber.Ctx) error {
	return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
}

func (s *Service) handleNightQueue(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return nightAdminOnly(c)
	}
	q, err := s.night.read()
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(q))
}

func (s *Service) handleNightQueueAdd(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return nightAdminOnly(c)
	}
	var body struct {
		Title string `json:"title"`
		Bug   string `json:"bug"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return badActionBody(c)
	}
	// no params: the task's text stays out of the audit log
	return s.mutate(c, "aiagent.nightQueueAdd", nil, func() (any, error) {
		t, err := s.night.add(body.Title, body.Bug, s.Collector.now().UTC())
		return fiber.Map{"task": t}, err
	})
}

// answerNight runs an admin's write on one task.
func (s *Service) answerNight(c fiber.Ctx, rpc, to string, from []string, fn func(*NightTask, time.Time)) error {
	if identity(c).Role != RoleAdmin {
		return nightAdminOnly(c)
	}
	id := strings.Clone(c.Params("id"))
	if !nightIDRE.MatchString(id) {
		return s.fail(c, errNightTask)
	}
	return s.mutate(c, rpc, []string{id}, func() (any, error) {
		now := s.Collector.now().UTC()
		t, err := s.night.move(id, to, from, func(t *NightTask) { fn(t, now) })
		return fiber.Map{"task": t}, err
	})
}

func (s *Service) handleNightQueueApprove(c fiber.Ctx) error {
	return s.answerNight(c, "aiagent.nightQueueApprove", nightApproved, []string{nightPending},
		func(t *NightTask, now time.Time) { t.ApprovedAt = &now })
}

// cancel of a running task only stops the service waiting for it: nothing is
// typed into the session.
func (s *Service) handleNightQueueCancel(c fiber.Ctx) error {
	return s.answerNight(c, "aiagent.nightQueueCancel", nightCancelled, []string{nightPending, nightApproved, nightRunning},
		func(t *NightTask, now time.Time) { t.EndedAt, t.Waiting = &now, "" })
}

func (s *Service) handleNightQueueSettings(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return nightAdminOnly(c)
	}
	var body struct {
		Enabled   bool   `json:"enabled"`
		SessionID string `json:"sessionId"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return badActionBody(c)
	}
	return s.mutate(c, "aiagent.nightQueueSettings", []string{strconv.FormatBool(body.Enabled), body.SessionID}, func() (any, error) {
		q, err := s.night.settings(body.Enabled, body.SessionID)
		return fiber.Map{"enabled": q.Enabled, "sessionId": q.SessionID}, err
	})
}
