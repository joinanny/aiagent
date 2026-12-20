// internal/world/apijobs_http.go
//
// The admin API of the research and review jobs billed to an Anthropic API key
// (internal/apijob, docs/API_KEY_JOBS.md). None of these routes is in
// userRoutes, so a user token gets 403 from the gate, and a phone is refused
// by deviceMay. The handlers also require the ROOT admin token: an admin-duty
// account is an admin in what it may do but must not read or set the key.
//
//	GET    /aiagent/api/api-jobs         key status (set, last4), settings, spend
//	POST   /aiagent/api/api-jobs/keys    {"provider","label","key"}  add (several per provider)
//	DELETE /aiagent/api/api-jobs/keys/:id            remove
//	PUT    /aiagent/api/api-jobs/keys/:id/active     the key jobs of its provider use
//	PUT    /aiagent/api/api-jobs/key     {"key"}  compatibility: replace the active Anthropic key
//	DELETE /aiagent/api/api-jobs/key     compatibility: remove the active Anthropic key
//	PUT    /aiagent/api/api-jobs/config  {"perJobUsd","dailyCapUsd","maxConcurrent","model"}
//	POST   /aiagent/api/api-jobs         {"workspace","subdir","prompt","model","budgetUsd","web","provider","keyId"}
//	                                     501 for a provider that has no runner
//	GET    /aiagent/api/api-jobs/:id     status and result text
//
// A room's instance mounts none of this: it never holds the key.
package world

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/hotkhwan/aiagent/internal/apijob"
)

var apiJobIDRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// rootAdmin is the root admin token itself: not a user, an admin-duty account
// or a phone.
func rootAdmin(id Identity) bool {
	return id.Role == RoleAdmin && id.UserID == "" && id.DeviceID == ""
}

// jobStore opens the store once. A room's instance has none.
func (s *Service) jobStore() *apijob.Store {
	s.apiOnce.Do(func() {
		if s.Collector != nil && s.Collector.IsUserRoom {
			return
		}
		st, err := apijob.Open(s.Store.dir, true)
		if err == nil {
			s.apiStore = st
		}
	})
	return s.apiStore
}

func (s *Service) mountAPIJobs(api fiber.Router) {
	if s.Collector != nil && s.Collector.IsUserRoom {
		return
	}
	s.jobStore() // makes the folder, so `aiagent research` knows this service has it
	api.Get("/api-jobs", s.apiJobsGuard(s.handleAPIJobsSummary))
	api.Post("/api-jobs/keys", s.apiJobsGuard(s.handleAPIKeyAdd))
	api.Delete("/api-jobs/keys/:id", s.apiJobsGuard(s.handleAPIKeyDelete))
	api.Put("/api-jobs/keys/:id/active", s.apiJobsGuard(s.handleAPIKeyActive))
	api.Put("/api-jobs/key", s.apiJobsGuard(s.handleAPIKeySet))
	api.Delete("/api-jobs/key", s.apiJobsGuard(s.handleAPIKeyRemove))
	api.Put("/api-jobs/config", s.apiJobsGuard(s.handleAPIJobsConfig))
	api.Post("/api-jobs", s.apiJobsGuard(s.handleAPIJobCreate))
	api.Get("/api-jobs/:id", s.apiJobsGuard(s.handleAPIJobGet))
}

func (s *Service) apiJobsGuard(h fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		if !rootAdmin(identity(c)) {
			return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin หลัก"))
		}
		if s.jobStore() == nil {
			return c.Status(fiber.StatusConflict).JSON(failEnv("AIAGENT_NO_API_JOBS", "เครื่องนี้ไม่มีที่เก็บ key สำหรับงานวิจัย"))
		}
		return h(c)
	}
}

func (s *Service) runner() *apijob.Runner {
	home, _ := os.UserHomeDir()
	return &apijob.Runner{Store: s.apiStore, Exec: s.apiExec, Home: home}
}

func apiJobsView(sum apijob.Summary) fiber.Map {
	last4 := ""
	if sum.KeySet {
		last4 = "…" + sum.Last4
	}
	keys := make([]fiber.Map, 0, len(sum.Keys))
	for _, k := range sum.Keys {
		keys = append(keys, fiber.Map{"id": k.ID, "provider": k.Provider, "label": k.Label, "last4": "…" + k.Last4,
			"addedAt": k.AddedAt, "active": k.Active, "spentMonth": k.SpentMonth})
	}
	return fiber.Map{"keySet": sum.KeySet, "last4": last4, "keys": keys, "providers": sum.Providers, "config": sum.Config,
		"spentToday": sum.SpentToday, "spentMonth": sum.SpentMonth, "running": sum.Running,
		"hardMaxJobUsd": sum.HardMaxJob, "hardMaxDailyUsd": sum.HardMaxDay}
}

func (s *Service) handleAPIJobsSummary(c fiber.Ctx) error {
	return c.JSON(okEnv(apiJobsView(s.apiStore.Summary(time.Now()))))
}

func (s *Service) handleAPIKeySet(c fiber.Ctx) error {
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeStrict(c, &in); err != nil {
		return s.fail(c, err)
	}
	key := strings.TrimSpace(in.Key)
	in.Key = ""
	if err := apijob.ValidateKey(key); err != nil {
		return s.fail(c, ErrBadRequest("ไม่ใช่ Anthropic API key ที่ถูกต้อง: "+err.Error()))
	}
	// the key is not a parameter: the audit holds the operation, never the value
	return s.mutate(c, "aiagent.apiKey", []string{"anthropic", "set"}, func() (any, error) {
		if err := s.apiStore.SetKey(key); err != nil {
			return nil, &APIError{statusShown, "AIAGENT_API_KEY_FAILED", "บันทึกไม่สำเร็จ"}
		}
		return apiJobsView(s.apiStore.Summary(time.Now())), nil
	})
}

func (s *Service) handleAPIKeyAdd(c fiber.Ctx) error {
	var in struct {
		Provider string `json:"provider"`
		Label    string `json:"label"`
		Key      string `json:"key"`
	}
	if err := decodeStrict(c, &in); err != nil {
		return s.fail(c, err)
	}
	key := strings.TrimSpace(in.Key)
	in.Key = ""
	if !apijob.ValidProvider(in.Provider) {
		return s.fail(c, ErrBadRequest("ไม่รู้จักผู้ให้บริการนี้"))
	}
	label, err := apijob.ValidateLabel(in.Label)
	if err != nil {
		return s.fail(c, ErrBadRequest(err.Error()))
	}
	if err := apijob.ValidateProviderKey(in.Provider, key); err != nil {
		return s.fail(c, ErrBadRequest("key ไม่ถูกต้อง: "+err.Error()))
	}
	// parameters: provider only; the label is free text and the key a secret
	return s.mutate(c, "aiagent.apiKey", []string{in.Provider, "add"}, func() (any, error) {
		if _, err := s.apiStore.AddKey(in.Provider, label, key); err != nil {
			return nil, ErrBadRequest(err.Error())
		}
		return apiJobsView(s.apiStore.Summary(time.Now())), nil
	})
}

func (s *Service) handleAPIKeyDelete(c fiber.Ctx) error {
	id := c.Params("id")
	return s.mutate(c, "aiagent.apiKey", []string{"remove", id}, func() (any, error) {
		switch err := s.apiStore.RemoveKeyByID(id); err {
		case nil:
		case apijob.ErrKeyNotFound:
			return nil, ErrNotFound("ไม่พบ key นี้")
		default:
			return nil, &APIError{statusShown, "AIAGENT_API_KEY_FAILED", "ลบไม่สำเร็จ"}
		}
		return apiJobsView(s.apiStore.Summary(time.Now())), nil
	})
}

func (s *Service) handleAPIKeyActive(c fiber.Ctx) error {
	id := c.Params("id")
	return s.mutate(c, "aiagent.apiKey", []string{"active", id}, func() (any, error) {
		switch err := s.apiStore.SetActive(id); err {
		case nil:
		case apijob.ErrKeyNotFound:
			return nil, ErrNotFound("ไม่พบ key นี้")
		default:
			return nil, &APIError{statusShown, "AIAGENT_API_KEY_FAILED", "บันทึกไม่สำเร็จ"}
		}
		return apiJobsView(s.apiStore.Summary(time.Now())), nil
	})
}

func (s *Service) handleAPIKeyRemove(c fiber.Ctx) error {
	return s.mutate(c, "aiagent.apiKey", []string{"anthropic", "remove"}, func() (any, error) {
		if err := s.apiStore.RemoveKey(); err != nil {
			return nil, &APIError{statusShown, "AIAGENT_API_KEY_FAILED", "ลบไม่สำเร็จ"}
		}
		return apiJobsView(s.apiStore.Summary(time.Now())), nil
	})
}

func (s *Service) handleAPIJobsConfig(c fiber.Ctx) error {
	var in apijob.Config
	if err := decodeStrict(c, &in); err != nil {
		return s.fail(c, err)
	}
	return s.mutate(c, "aiagent.apiJobsConfig", []string{in.Model}, func() (any, error) {
		if err := s.apiStore.SetConfig(in); err != nil {
			return nil, ErrBadRequest(err.Error())
		}
		return apiJobsView(s.apiStore.Summary(time.Now())), nil
	})
}

func (s *Service) handleAPIJobCreate(c fiber.Ctx) error {
	var in struct {
		Workspace string  `json:"workspace"`
		Subdir    string  `json:"subdir"`
		Prompt    string  `json:"prompt"`
		Model     string  `json:"model"`
		BudgetUSD float64 `json:"budgetUsd"`
		Web       *bool   `json:"web"`
		Provider  string  `json:"provider"`
		KeyID     string  `json:"keyId"`
	}
	if err := decodeStrict(c, &in); err != nil {
		return s.fail(c, err)
	}
	root := ""
	if s.Collector != nil {
		for _, w := range s.Collector.Workspaces {
			if w.name == in.Workspace {
				root = w.dir
			}
		}
	}
	if root == "" {
		return s.fail(c, ErrBadRequest("ไม่มี workspace ชื่อนี้"))
	}
	job := apijob.Job{Root: root, Dir: filepath.Join(root, in.Subdir), Prompt: in.Prompt, Model: in.Model, BudgetUSD: in.BudgetUSD, Web: in.Web == nil || *in.Web, Provider: in.Provider, KeyID: in.KeyID}
	return s.mutate(c, "aiagent.apiJobStart", []string{in.Workspace, in.Subdir, in.Model, in.Provider}, func() (any, error) {
		p, err := s.runner().Prepare(job)
		if err != nil {
			code := "AIAGENT_BAD_REQUEST"
			status := 400
			switch err {
			case apijob.ErrNoRunner:
				code, status = "AIAGENT_API_NO_RUNNER", 501
			case apijob.ErrKeyNotFound:
				code, status = "AIAGENT_NOT_FOUND", 404
			case apijob.ErrDailyCap, apijob.ErrBusy:
				code, status = "AIAGENT_API_JOB_LIMIT", 429
			}
			return nil, &APIError{status, code, err.Error()}
		}
		go p.Run(context.Background())
		return fiber.Map{"id": p.ID}, nil
	})
}

func (s *Service) handleAPIJobGet(c fiber.Ctx) error {
	id := c.Params("id")
	if !apiJobIDRE.MatchString(id) {
		return s.fail(c, ErrNotFound("ไม่พบงานนี้"))
	}
	e, ok := s.apiStore.Job(id)
	if !ok {
		return s.fail(c, ErrNotFound("ไม่พบงานนี้"))
	}
	out := fiber.Map{"id": e.ID, "status": e.Status, "costUsd": e.CostUSD, "billed": e.Billed, "provider": e.Provider, "keyId": e.KeyID, "model": e.Model}
	if e.Status != "running" {
		out["resultPath"] = filepath.Join(e.Dir, "result.json")
		out["text"], out["error"] = apijob.ReadResult(e.Dir), e.Err
	}
	return c.JSON(okEnv(out))
}
