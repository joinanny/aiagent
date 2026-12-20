// internal/world/task_records_http.go
//
// The admin API of the task and evidence records, and the Evening Brief that
// reads them. None of these routes is in userRoutes, so a user token gets 403
// from the gate before any handler runs.
//
//	GET  /aiagent/api/task-records            every record
//	GET  /aiagent/api/task-records/:id        one record
//	POST /aiagent/api/task-records            create (assigned)
//	POST /aiagent/api/task-records/:id/status {"to","by","note"}
//	POST /aiagent/api/task-records/:id/evidence one evidence item
//	POST /aiagent/api/task-records/:id/metrics {"usage":{...},"humanMinutes":n}
//	GET  /aiagent/api/brief                   the Evening Brief
package world

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/gofiber/fiber/v3"
)

// records returns the store, opened on first use from the state directory.
func (s *Service) records() *recordStore {
	s.recsOnce.Do(func() { s.recs = newRecordStore(s.Store.dir) })
	return s.recs
}

func (s *Service) mountTaskRecords(api fiber.Router) {
	api.Get("/task-records", s.handleRecordList)
	api.Get("/task-records/:id", s.handleRecordGet)
	api.Post("/task-records", s.handleRecordCreate)
	api.Post("/task-records/:id/status", s.handleRecordStatus)
	api.Post("/task-records/:id/evidence", s.handleRecordEvidence)
	api.Post("/task-records/:id/metrics", s.handleRecordMetrics)
	api.Get("/brief", s.handleBrief)
}

// decodeStrict reads the body as one JSON object and refuses unknown fields,
// so a typo is an error and not a silently dropped value.
func decodeStrict(c fiber.Ctx, v any) error {
	dec := json.NewDecoder(bytes.NewReader(c.Body()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return ErrBadRequest("ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง หรือมีฟิลด์ที่ไม่รู้จัก")
	}
	if _, err := dec.Token(); err != io.EOF {
		return ErrBadRequest("ข้อมูลที่ส่งมามีมากกว่าหนึ่งก้อน")
	}
	return nil
}

func (s *Service) handleRecordList(c fiber.Ctx) error {
	return c.JSON(okEnv(fiber.Map{"tasks": s.records().List()}))
}

func (s *Service) handleRecordGet(c fiber.Ctx) error {
	r, ok := s.records().Get(c.Params("id"))
	if !ok {
		return s.fail(c, errNoRecord)
	}
	return c.JSON(okEnv(fiber.Map{"task": r}))
}

func (s *Service) handleRecordCreate(c fiber.Ctx) error {
	var in TaskRecordInput
	if err := decodeStrict(c, &in); err != nil {
		return s.fail(c, err)
	}
	return s.audited(c, "aiagent.taskRecordCreate", []string{in.TaskID}, func() (any, error) {
		r, err := s.records().Create(in)
		if err != nil {
			return nil, err
		}
		return fiber.Map{"task": r}, nil
	})
}

func (s *Service) handleRecordStatus(c fiber.Ctx) error {
	id := c.Params("id")
	var body struct {
		To   string `json:"to"`
		By   string `json:"by"`
		Note string `json:"note"`
	}
	if err := decodeStrict(c, &body); err != nil {
		return s.fail(c, err)
	}
	return s.audited(c, "aiagent.taskRecordStatus", []string{id, body.To}, func() (any, error) {
		r, err := s.records().SetStatus(id, body.To, body.By, body.Note)
		if err != nil {
			return nil, err
		}
		return fiber.Map{"task": r}, nil
	})
}

func (s *Service) handleRecordEvidence(c fiber.Ctx) error {
	id := c.Params("id")
	var e EvidenceItem
	if err := decodeStrict(c, &e); err != nil {
		return s.fail(c, err)
	}
	return s.audited(c, "aiagent.taskRecordEvidence", []string{id, e.Type, e.Revision}, func() (any, error) {
		r, err := s.records().AppendEvidence(id, e)
		if err != nil {
			return nil, err
		}
		return fiber.Map{"task": r}, nil
	})
}

func (s *Service) handleRecordMetrics(c fiber.Ctx) error {
	id := c.Params("id")
	var body struct {
		Usage        *RecordUsage `json:"usage"`
		HumanMinutes *int         `json:"humanMinutes"`
	}
	if err := decodeStrict(c, &body); err != nil {
		return s.fail(c, err)
	}
	return s.audited(c, "aiagent.taskRecordMetrics", []string{id}, func() (any, error) {
		r, err := s.records().SetMetrics(id, body.Usage, body.HumanMinutes)
		if err != nil {
			return nil, err
		}
		return fiber.Map{"task": r}, nil
	})
}
