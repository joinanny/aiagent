// internal/world/policy.go
//
// Operator policy stored in policy.json:
//   - Admin-configured default models per provider/role (Defaults):
//     claudeAdmin, claudeNew, agy, codex.
//   - The top and small model of each provider (Tiers, modeltiers.go).
//   - Optional idle-ideas proposal prompt when an agent has been idle long
//     enough and plan quota has room (never switches models).
//   - Trusted folder roots for Claude Code (trust.go).
//
// No timer changes a model. A model raised above the session's default goes
// back only when the task is really finished (context cleared, or work handed
// in for review): modelrevert.go. The quota downgrade (quotadowngrade.go,
// back since the owner's decision of 2026-12-16, off unless the admin sets
// quotaDowngrade) lowers a RESTING Claude session to the small tier while the
// plan is tight; the legacy fields of the downgrade removed in v0.45.0
// (enabled, thresholdPct, claudeModel, codexModel) stay ignored.
package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/joinanny/aiagent/internal/audit"
)

const (
	DefaultClaudeAdminModel = "claude-sonnet-5-5"
	DefaultClaudeNewModel   = "claude-sonnet-5-5"
	DefaultAgyModel         = "gemini-4-hydrogen-medium"
	DefaultCodexModel       = "gpt-6.1-terra"
)

// roomDefaults is /run/aiagent-room/defaults.json: what the host admin's
// policy publishes to the rooms' own instances. Tiers is absent in a file
// written before v1.30.0.
type roomDefaults struct {
	ModelDefaults
	Tiers *ModelTiers `json:"tiers,omitempty"`
	// DeleteMergedBranches is the admin's switch; a room cannot turn it on itself.
	DeleteMergedBranches bool `json:"deleteMergedBranches,omitempty"`
}

// ModelDefaults holds the admin-configured default model IDs for new sessions.
type ModelDefaults struct {
	ClaudeAdmin string `json:"claudeAdmin"`
	ClaudeNew   string `json:"claudeNew"`
	Agy         string `json:"agy"`
	Codex       string `json:"codex"`
}

// Policy is the operator's stored settings in policy.json. Legacy auto-downgrade
// fields in older policy.json files are ignored on load.
type Policy struct {
	// Model is kept in sync with Defaults.ClaudeAdmin when explicitly set via
	// POST /policy/model or POST /policy/defaults; migrated on read.
	Model string `json:"model,omitempty"`
	// CodexDefaultModel is kept in sync with Defaults.Codex when explicitly set
	// via POST /codex/model or POST /policy/defaults; migrated on read.
	CodexDefaultModel string        `json:"codexDefaultModel,omitempty"`
	Defaults          ModelDefaults `json:"defaults"`
	// Tiers are the top and small model of each provider (modeltiers.go);
	// Defaults hold the mid one.
	Tiers     ModelTiers `json:"tiers"`
	ChangedAt *time.Time `json:"changedAt,omitempty"`

	// Idle ideas: when the target agent has been idle long enough and both
	// plans have room, ask it (once per cooldown) to PROPOSE improvements to
	// AI Agent World — it may consult Codex read-only — and file the result
	// as a review page. It must not change code until the operator approves.
	IdleIdeas    bool       `json:"idleIdeas"`
	IdleMinutes  int        `json:"idleMinutes"`
	IdleMaxQuota float64    `json:"idleMaxQuota"`
	IdleTarget   string     `json:"idleTarget"` // agcmd workspace name
	LastIdeaAt   *time.Time `json:"lastIdeaAt,omitempty"`

	// TrustedRoots are the folders under which Claude Code's folder-trust
	// question is answered Yes on the owner's behalf (trust.go). Set with
	// `aiagent trust-roots`; kept here so a policy save never drops it.
	TrustedRoots []string `json:"trustedRoots,omitempty"`

	// AutoApproveStart: every session aiagent starts begins in the CLI's own
	// safe auto-approve mode (autoapprove.go). Default true; false adds no
	// mode flag. Existing sessions are never touched.
	AutoApproveStart bool `json:"autoApproveStart"`

	// PMSession is the one session that is this machine's PM (pm_session.go).
	// Empty means the built-in PM only. Admin only.
	PMSession string `json:"pmSession,omitempty"`

	// DeleteMergedBranches: when a review's branch is seen merged, remove the
	// room's local worktree and branch and, if the forge's API allows it with
	// the vault token, the remote source branch (branchcleanup.go). Off by
	// default. Admin only; set it in policy.json or POST /policy/delete-merged-branches.
	DeleteMergedBranches bool `json:"deleteMergedBranches"`

	// QuotaDowngrade is the admin's switch for the automatic downgrade by plan
	// quota (quotadowngrade.go). Off by default. QuotaDowngradePct (0 = unset)
	// is an extra trigger: the Claude 7-day used percent at or above it.
	// Admin only; POST /policy/quota-downgrade or policy.json.
	// UseRelay: this host dials the relay Worker (--relay-noise) only while it is on. Off by default: a
	// self-hosted server that does not use our relay is free and unlimited. Admin only; POST /relay/enable
	// or policy.json (relay_switch.go).
	UseRelay bool `json:"useRelay"`

	QuotaDowngrade    bool    `json:"quotaDowngrade"`
	QuotaDowngradePct float64 `json:"quotaDowngradePct,omitempty"`
}

// SetDeleteMergedBranches stores the admin's deleteMergedBranches switch and
// publishes it to the rooms' instances.
func (s *Service) SetDeleteMergedBranches(on bool) (Policy, error) {
	policyMu.Lock()
	p := s.LoadPolicy()
	now := time.Now().UTC()
	p.DeleteMergedBranches, p.ChangedAt = on, &now
	err := s.savePolicy(p)
	policyMu.Unlock()
	if err == nil && s.OSUsers != nil {
		s.writeRoomModel(p.Defaults.ClaudeNew, p.Defaults)
	}
	return p, err
}

// SetAutoApproveStart stores the admin's autoApproveStart switch and publishes
// it to the room launchers (writeRoomAutoApprove).
func (s *Service) SetAutoApproveStart(on bool) (Policy, error) {
	policyMu.Lock()
	p := s.LoadPolicy()
	now := time.Now().UTC()
	p.AutoApproveStart, p.ChangedAt = on, &now
	err := s.savePolicy(p)
	policyMu.Unlock()
	if err == nil {
		s.writeRoomAutoApprove(on)
	}
	return p, err
}

const ideaCooldown = 6 * time.Hour

// IdeaBrief is the message typed into the idle agent.
const IdeaBrief = `[อัตโนมัติจาก AI Agent World · agent ว่างเกินเกณฑ์ และ quota ยังเหลือ] ` +
	`ใช้ช่วงว่างนี้ "เสนอ" การปรับปรุง AI Agent World — ห้ามแก้โค้ด ห้าม commit/push/deploy จนกว่าผู้ใช้จะอนุมัติ. ` +
	`ทำ: (1) ไอเดียให้เป็นเกมมากขึ้น สดใส สมจริง ไม่น่าเบื่อ (2) asset ที่ควรหาหรือขอเพิ่ม พร้อมเหตุผล (3) ช่องโหว่หรือจุดที่ช้า/หนักเครื่องที่เจอ. ` +
	`ปรึกษา Codex ได้แบบอ่านอย่างเดียว: codex exec --sandbox read-only "<คำถาม>". ` +
	`สรุปเป็นหน้า HTML สั้น ๆ แล้วส่งด้วย aiagent review --title "ข้อเสนอช่วงว่าง: <หัวข้อ>" page.html แล้วหยุดรอคำตอบในห้องทดสอบ ` +
	`(aiagent บันทึกผลตรวจให้เอง ห้ามใส่แผงบันทึก / คัดลอกผล / กู้คืนรหัสผลในหน้ารีวิว)`

var (
	claudeModelRE = regexp.MustCompile(`^(opus|sonnet|haiku|fable|claude-(opus|sonnet|haiku|fable)-[0-9]{1,2}(-[0-9]{1,2})?)$`)
	modelIDRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	// codexDefaultRE is kept as an alias for modelIDRE: no leading '-', no
	// whitespace, no shell characters.
	codexDefaultRE = modelIDRE
	codexModelKey  = regexp.MustCompile(`(?m)^model\s*=\s*"[^"\n]*"\s*$`)
	policyMu       sync.Mutex
)

// validModelName accepts an optional CLI model identifier matching modelIDRE,
// blocking flags (leading '-'), uppercase/colons, and shell/whitespace chars.
func validModelName(s string) bool {
	return s == "" || modelIDRE.MatchString(s)
}

func seedModelDefaults(d *ModelDefaults) {
	if d.ClaudeAdmin == "" {
		d.ClaudeAdmin = DefaultClaudeAdminModel
	}
	if d.ClaudeNew == "" {
		d.ClaudeNew = DefaultClaudeNewModel
	}
	if d.Agy == "" {
		d.Agy = DefaultAgyModel
	}
	if d.Codex == "" {
		d.Codex = DefaultCodexModel
	}
}

func defaultPolicy() Policy {
	return Policy{IdleMinutes: 30, IdleMaxQuota: 50, IdleTarget: "", AutoApproveStart: true}
}

func (s *Service) policyPath() string { return filepath.Join(s.Store.dir, "policy.json") }

// LoadPolicy reads policy.json, migrating legacy model/codexDefaultModel keys
// and seeding any empty Defaults fields. Unknown legacy fields are ignored.
func (s *Service) LoadPolicy() Policy {
	p := defaultPolicy()
	if b, err := os.ReadFile(s.policyPath()); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	// The file is hand-editable: a value that is not a model id never reaches
	// argv (a leading dash would read as a flag). Dropped values are re-seeded.
	for _, v := range []*string{&p.Defaults.ClaudeAdmin, &p.Defaults.ClaudeNew, &p.Defaults.Agy, &p.Defaults.Codex, &p.Model, &p.CodexDefaultModel} {
		if !modelIDRE.MatchString(*v) {
			*v = ""
		}
	}
	if p.Defaults.ClaudeAdmin == "" && modelIDRE.MatchString(p.Model) {
		p.Defaults.ClaudeAdmin = p.Model
	}
	if p.Defaults.Codex == "" && modelIDRE.MatchString(p.CodexDefaultModel) {
		p.Defaults.Codex = p.CodexDefaultModel
	}
	// Inside a user's room instance, fall back to the host admin's published
	// defaults before seeding built-in values.
	if s.Collector != nil && s.Collector.IsUserRoom {
		if b, err := os.ReadFile("/run/aiagent-room/defaults.json"); err == nil {
			var host roomDefaults
			if json.Unmarshal(b, &host) == nil {
				hostDefs := host.ModelDefaults
				// the tiers are the host admin's
				if host.Tiers != nil {
					p.Tiers = *host.Tiers
				}
				p.DeleteMergedBranches = host.DeleteMergedBranches
				if p.Defaults.ClaudeAdmin == "" && modelIDRE.MatchString(hostDefs.ClaudeAdmin) {
					p.Defaults.ClaudeAdmin = hostDefs.ClaudeAdmin
				}
				if p.Defaults.ClaudeNew == "" && modelIDRE.MatchString(hostDefs.ClaudeNew) {
					p.Defaults.ClaudeNew = hostDefs.ClaudeNew
				}
				if p.Defaults.Agy == "" && modelIDRE.MatchString(hostDefs.Agy) {
					p.Defaults.Agy = hostDefs.Agy
				}
				if p.Defaults.Codex == "" && modelIDRE.MatchString(hostDefs.Codex) {
					p.Defaults.Codex = hostDefs.Codex
				}
			}
		}
	}
	seedModelDefaults(&p.Defaults)
	p.Tiers.clean()
	return p
}

func (s *Service) savePolicy(p Policy) error {
	seedModelDefaults(&p.Defaults)
	b, _ := json.MarshalIndent(p, "", "  ")
	if err := os.MkdirAll(s.Store.dir, 0o700); err != nil {
		return err
	}
	tmp := s.policyPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.policyPath())
}

// offeredClaudeModel is id when the installed Claude Code offers it, else the
// newest version it offers of the same family. A stored or built-in default
// outlives the version it names: each Claude Code release lists only the
// newest of a family.
func (c *Collector) offeredClaudeModel(id string) string {
	if c.ValidateModel("claude", id) == nil {
		return id
	}
	if family := claudeFamily(id); family != "" {
		for _, m := range c.ClaudeModelMenu() {
			if claudeFamily(m[0]) == family {
				return m[0]
			}
		}
	}
	return id
}

// ValidateModel checks id against ^[a-z0-9][a-z0-9._-]{0,63}$ and against the
// provider's available model list when that list is non-empty.
func (c *Collector) ValidateModel(provider, id string) error {
	id = strings.TrimSpace(id)
	if !modelIDRE.MatchString(id) {
		return &APIError{400, "AIAGENT_BAD_MODEL", "ชื่อโมเดลไม่ถูกต้อง"}
	}
	switch provider {
	case "claude":
		if c != nil {
			if menu := c.ClaudeModelMenu(); len(menu) > len(claudeAliasMenu) {
				for _, m := range menu {
					if m[0] == id {
						return nil
					}
				}
				return &APIError{400, "AIAGENT_BAD_MODEL", "ไม่รู้จักโมเดล Claude นี้"}
			}
		}
		if !claudeModelRE.MatchString(id) {
			return &APIError{400, "AIAGENT_BAD_MODEL", "ไม่รู้จักโมเดล Claude นี้"}
		}
		return nil
	case "agy", "gemini":
		if claudeModelRE.MatchString(id) {
			return &APIError{400, "AIAGENT_BAD_MODEL", "ไม่รู้จักโมเดล Antigravity นี้"}
		}
		if c != nil {
			if list := c.AgyModels(); len(list) > 0 {
				for _, m := range list {
					if m.ID == id {
						return nil
					}
				}
				return &APIError{400, "AIAGENT_BAD_MODEL", "ไม่รู้จักโมเดล Antigravity นี้"}
			}
		}
		return nil
	case "codex":
		if claudeModelRE.MatchString(id) {
			return &APIError{400, "AIAGENT_BAD_MODEL", "ไม่รู้จักโมเดล Codex นี้"}
		}
		if c != nil {
			if list := c.CodexModels(); len(list) > 0 {
				for _, m := range list {
					if m.ID == id {
						return nil
					}
				}
				return &APIError{400, "AIAGENT_BAD_MODEL", "ไม่รู้จักโมเดล Codex นี้"}
			}
		}
		return nil
	default:
		return &APIError{400, "AIAGENT_BAD_PROVIDER", "provider ต้องเป็น claude, codex หรือ agy"}
	}
}

func (s *Service) validateModel(provider, id string) error {
	if s.Collector != nil {
		return s.Collector.ValidateModel(provider, id)
	}
	var bare *Collector
	return bare.ValidateModel(provider, id)
}

// SetModelDefaults validates and persists all four default models.
func (s *Service) SetModelDefaults(d ModelDefaults) (Policy, error) {
	d.ClaudeAdmin = strings.TrimSpace(d.ClaudeAdmin)
	d.ClaudeNew = strings.TrimSpace(d.ClaudeNew)
	d.Agy = strings.TrimSpace(d.Agy)
	d.Codex = strings.TrimSpace(d.Codex)
	if err := s.validateModel("claude", d.ClaudeAdmin); err != nil {
		return Policy{}, err
	}
	if err := s.validateModel("claude", d.ClaudeNew); err != nil {
		return Policy{}, err
	}
	if err := s.validateModel("agy", d.Agy); err != nil {
		return Policy{}, err
	}
	if err := s.validateModel("codex", d.Codex); err != nil {
		return Policy{}, err
	}
	policyMu.Lock()
	p := s.LoadPolicy()
	now := time.Now().UTC()
	p.Defaults = d
	p.Model = d.ClaudeAdmin
	p.CodexDefaultModel = d.Codex
	p.ChangedAt = &now
	err := s.savePolicy(p)
	policyMu.Unlock()
	if err == nil {
		s.writeRoomModel(d.ClaudeNew, d)
	}
	return p, err
}

// SetMainModel validates and stores the admin's main Claude model (claudeAdmin)
// in policy.json. Empty string clears the legacy "model" override back to the
// seeded default.
func (s *Service) SetMainModel(model string) (Policy, error) {
	model = strings.TrimSpace(model)
	if model != "" {
		if err := s.validateModel("claude", model); err != nil {
			return Policy{}, err
		}
	}
	policyMu.Lock()
	defer policyMu.Unlock()
	p := s.LoadPolicy()
	now := time.Now().UTC()
	p.Model = model
	if model == "" {
		p.Defaults.ClaudeAdmin = DefaultClaudeAdminModel
	} else {
		p.Defaults.ClaudeAdmin = model
	}
	p.ChangedAt = &now
	return p, s.savePolicy(p)
}

// SetCodexDefault stores the Codex model new sessions started by aiagent use.
// It never touches ~/.codex (the service's unit keeps that read-only); it
// returns the policy as it was before, so the caller can report the previous
// choice.
func (s *Service) SetCodexDefault(model string) (Policy, error) {
	model = strings.TrimSpace(model)
	if err := s.validateModel("codex", model); err != nil {
		return Policy{}, err
	}
	policyMu.Lock()
	p := s.LoadPolicy()
	prev := p
	now := time.Now().UTC()
	p.CodexDefaultModel = model
	p.Defaults.Codex = model
	p.ChangedAt = &now
	err := s.savePolicy(p)
	policyMu.Unlock()
	if err == nil {
		s.writeRoomModel(p.Defaults.ClaudeNew, p.Defaults)
	}
	return prev, err
}

func worstUsed(qs []Quota, provider string) (float64, bool) {
	worst, ok := 0.0, false
	for _, q := range qs {
		if q.ProviderID == provider && q.Confidence == "actual" && q.UsedPercent != nil {
			if !ok || *q.UsedPercent > worst {
				worst = *q.UsedPercent
			}
			ok = true
		}
	}
	return worst, ok
}

// PolicyTick runs the periodic policy check. It never changes or restores any
// session's model; only the optional idle-ideas proposal prompt may run.
func (s *Service) PolicyTick(ctx context.Context) []string {
	policyMu.Lock()
	defer policyMu.Unlock()
	p := s.LoadPolicy()
	snap := s.Collector.Snapshot(ctx)
	if msg := s.idleIdeas(ctx, &p, snap); msg != "" {
		_ = s.savePolicy(p)
		return []string{msg}
	}
	return nil
}

// SetIdlePolicy stores the idle-ideas settings.
func (s *Service) SetIdlePolicy(enabled bool, minutes int, maxQuota float64, target string) (Policy, error) {
	if minutes < 10 || minutes > 24*60 {
		return Policy{}, &APIError{400, "AIAGENT_BAD_IDLE", "เวลาว่างต้องเป็น 10–1440 นาที"}
	}
	if maxQuota < 5 || maxQuota > 95 {
		return Policy{}, &APIError{400, "AIAGENT_BAD_IDLE", "เพดาน quota ต้องเป็น 5–95%"}
	}
	if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`).MatchString(target) {
		return Policy{}, &APIError{400, "AIAGENT_BAD_IDLE", "ไม่รู้จัก workspace นี้"}
	}
	policyMu.Lock()
	defer policyMu.Unlock()
	p := s.LoadPolicy()
	now := time.Now().UTC()
	p.IdleIdeas, p.IdleMinutes, p.IdleMaxQuota, p.IdleTarget, p.ChangedAt = enabled, minutes, maxQuota, target, &now
	return p, s.savePolicy(p)
}

// idleIdeas sends the brief when every condition holds; returns a note.
func (s *Service) idleIdeas(ctx context.Context, p *Policy, snap Snapshot) string {
	if !p.IdleIdeas || p.IdleTarget == "" {
		return ""
	}
	now := time.Now()
	if p.LastIdeaAt != nil && now.Sub(*p.LastIdeaAt) < ideaCooldown {
		return ""
	}
	cl, ok := worstUsed(snap.Quotas, "anthropic")
	if !ok || cl >= p.IdleMaxQuota {
		return "" // never on a guess: no actual Claude reading → no idle work
	}
	if cx, ok := worstUsed(snap.Quotas, "openai"); ok && cx >= p.IdleMaxQuota {
		return ""
	}
	for _, ss := range snap.Sessions {
		if !ss.Live || ss.DispatchVia != p.IdleTarget || ss.MessageVia == "" || ss.RuntimeType != "claudeCode" {
			continue
		}
		if ss.Status != StatusIdle && ss.Status != "completed" {
			return ""
		}
		if ss.LastEventAt == nil || now.Sub(*ss.LastEventAt) < time.Duration(p.IdleMinutes)*time.Minute {
			return ""
		}
		for _, r := range s.Collector.Reviews() {
			if r.Status == "open" && r.SessionID != "" && strings.HasPrefix(ss.SessionID, r.SessionID[:min(8, len(r.SessionID))]) {
				return "" // an earlier proposal is still waiting for the operator
			}
		}
		_, err := s.Collector.SendToSession(ctx, ss.SessionID, strings.ReplaceAll(IdeaBrief, "aiagent review", reviewBin()+" review"))
		res, errText := "ok", ""
		if err != nil {
			res, errText = "error", err.Error()
		}
		if s.Auditor != nil {
			_ = s.Auditor.Write(audit.Record{Event: "result", RPC: "aiagent.idleIdeas", AdminSub: "policy", ParamsHash: paramsHash(ss.SessionID), Result: res, Err: errText})
		}
		if err != nil {
			return ""
		}
		t := now.UTC()
		p.LastIdeaAt = &t
		return "ส่งงานช่วงว่างให้ " + ss.DisplayName + " (เสนอก่อน รออนุมัติ)"
	}
	return ""
}

// StartPolicy runs PolicyTick every minute while the feature is enabled.
func (s *Service) StartPolicy(ctx context.Context) {
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.Store.Enabled() {
					s.PolicyTick(ctx)
				}
			}
		}
	}()
}

// reviewBin is the command an agent is told to run to hand a review page
// back. The `review` subcommand belongs to this binary now, not to a separate
// host tool, so the running executable is the right answer: $AIAGENT_BIN when
// the operator has a reason to override it, else os.Executable(), else
// "aiagent" on PATH.
func reviewBin() string {
	if v := os.Getenv("AIAGENT_BIN"); v != "" {
		return v
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return exe
	}
	return "aiagent"
}
