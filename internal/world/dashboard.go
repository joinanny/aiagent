// internal/world/dashboard.go
//
// The Dashboard: how the team used its agent sessions over 1, 7 or 30 days.
// Tokens come from the usage ledger (a sub-agent's are added to the session
// that launched it, once), commands from the command ledger by channel, and
// reviews from the review pages. Nothing is estimated: a number that was not
// measured is null and the page shows Unknown. The admin sees every session
// and the task records; a user token sees its own sessions (usageVisibleTo).
package world

import (
	"sort"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
)

const dashboardSessionCap = 50

// DashboardSession is one session's row.
type DashboardSession struct {
	SID      string         `json:"sid"`
	Name     string         `json:"name"`
	Prov     string         `json:"prov,omitempty"`
	Model    string         `json:"model,omitempty"`
	Room     string         `json:"room,omitempty"`
	Title    string         `json:"title,omitempty"`
	Branch   string         `json:"branch,omitempty"`
	In       int64          `json:"in"`
	Out      int64          `json:"out"`
	Commands map[string]int `json:"commands"`
	Reviewed int            `json:"reviewed"`
	// SubAgents is how many sub-agents the session ran in the range; their
	// tokens are already in In and Out. A sub-agent is never a row.
	SubAgents int `json:"subAgents,omitempty"`
	// ChildSessions is how many sessions this one opened that worked in the
	// range (childsessions.go); their tokens, commands and reviews are
	// counted here. A child session is never a row.
	ChildSessions int    `json:"childSessions,omitempty"`
	LastAt        string `json:"lastAt,omitempty"`
	last          time.Time
	owner         string
}

func (s *Service) handleDashboard(c fiber.Ctx) error {
	days, _ := strconv.Atoi(c.Query("days"))
	if days != 1 && days != 30 {
		days = 7
	}
	who := identity(c)
	visible := func(usageRecord) bool { return true }
	if who.Role != RoleAdmin {
		visible = s.usageVisibleTo(c.Context(), who)
	}
	d := s.buildDashboard(c, days, visible)
	if who.Role == RoleAdmin {
		b := s.buildBrief(c)
		need, _ := b["needsDecision"].([]briefTask)
		if len(need) > 10 {
			need = need[:10]
		}
		d["records"] = fiber.Map{"missions": b["missions"], "needsDecision": need}
	}
	return c.JSON(okEnv(d))
}

func (s *Service) buildDashboard(c fiber.Ctx, days int, visible func(usageRecord) bool) fiber.Map {
	ctx := c.Context()
	sum := s.usageSummary(days, visible)
	now := usageNow()
	today := now.In(time.Local)
	start := time.Date(today.Year(), today.Month(), today.Day()-(days-1), 0, 0, 0, 0, time.Local)

	rows := map[string]*DashboardSession{}
	row := func(sid string) *DashboardSession {
		r := rows[sid]
		if r == nil {
			r = &DashboardSession{SID: sid, Commands: map[string]int{}}
			rows[sid] = r
		}
		return r
	}
	inRange := func(t string) (time.Time, bool) {
		at, err := time.Parse(time.RFC3339, t)
		return at, err == nil && !at.Before(start)
	}

	// a session another session opened is counted under the session at the
	// top of its parents
	parents := s.Collector.SessionParents()
	live := s.Collector.Snapshot(ctx).Sessions
	childSeen := map[string]bool{}
	up := func(sid string) string {
		if p, child := topOf(live, parents, sid); child {
			if !childSeen[sid] {
				childSeen[sid] = true
				row(p).ChildSessions++
			}
			return p
		}
		return sid
	}

	// tokens, a sub-agent's under its parent; the ledger also says whose
	// room a session is, which the command ledger does not repeat
	where := map[string]usageRecord{}
	subSeen := map[string]bool{}
	for _, u := range readUsageLedger(usageLedgerPath(s.Store.dir)) {
		sid := u.SID
		if u.Parent != "" {
			sid = u.Parent
		}
		if _, ok := where[sid]; !ok || u.Parent == "" {
			where[sid] = usageRecord{SID: sid, Owner: u.Owner, Room: u.Room}
		}
		at, ok := inRange(u.T)
		if !ok || !visible(u) {
			continue
		}
		r := row(up(sid))
		r.In += u.In
		r.Out += u.Out
		if u.Parent != "" && !subSeen[u.SID] {
			subSeen[u.SID] = true
			r.SubAgents++
		}
		if u.Parent == "" && r.SID == sid && !at.Before(r.last) {
			r.last, r.Name, r.Prov, r.Model, r.Room, r.owner = at, u.Name, u.Prov, u.Model, u.Room, u.Owner
		}
	}

	snap := live
	bySID := make(map[string]Session, len(snap))
	for _, ss := range snap {
		bySID[ss.SessionID] = ss
		if _, ok := where[ss.SessionID]; !ok {
			where[ss.SessionID] = usageRecord{SID: ss.SessionID, Owner: ss.Owner, Room: ss.Room}
		}
	}

	commands := map[string]int{}
	for _, ch := range commandChannels {
		commands[ch] = 0
	}
	led := s.commands()
	for _, cr := range led.read() {
		at, ok := inRange(cr.T)
		if !ok {
			continue
		}
		w, known := where[cr.SID]
		if cr.Room != "" {
			w = usageRecord{SID: cr.SID, Owner: cr.Room, Room: cr.Room}
		} else if !known {
			w = usageRecord{SID: cr.SID}
		}
		if !visible(w) {
			continue
		}
		commands[cr.Ch]++
		r := row(up(cr.SID))
		r.Commands[cr.Ch]++
		if r.Room == "" {
			r.Room = w.Room
		}
		if at.After(r.last) {
			r.last = at
		}
	}

	reviews := map[string]int{"approved": 0, "revise": 0, "open": 0}
	for _, rv := range s.reviewListFor(ctx, identity(c)) {
		// the same cut as the sessions: a review counts where its session does
		w, ok := where[rv.SessionID]
		if !ok {
			w = usageRecord{SID: rv.SessionID}
		}
		if rv.Owner != "" {
			w.Owner, w.Room = rv.Owner, rv.Owner
		}
		if !visible(w) {
			continue
		}
		switch {
		case rv.Status == "open":
			reviews["open"]++
		case rv.DecidedAt != nil && !rv.DecidedAt.Before(start):
			reviews[rv.Status]++
			if rv.SessionID != "" {
				row(up(rv.SessionID)).Reviewed++
			}
		}
	}

	list := make([]DashboardSession, 0, len(rows))
	active := 0
	for _, r := range rows {
		if ss, ok := bySID[r.SID]; ok {
			r.Name, r.Title, r.Branch = ss.DisplayName, ss.Title, ss.GitBranch
			if r.Prov == "" {
				r.Prov, r.Model = ss.ProviderID, ss.Model
			}
			if ss.Protected && !visible(usageRecord{SID: r.SID}) {
				continue
			}
		}
		if r.Name == "" {
			r.Name = r.SID
		}
		if !r.last.IsZero() {
			r.LastAt = r.last.UTC().Format(time.RFC3339)
		}
		n := 0
		for _, v := range r.Commands {
			n += v
		}
		if r.In+r.Out > 0 || n > 0 {
			active++
		}
		list = append(list, *r)
	}
	total := func(r DashboardSession) (int64, int) {
		n := 0
		for _, v := range r.Commands {
			n += v
		}
		return r.In + r.Out, n
	}
	sort.Slice(list, func(i, j int) bool {
		ti, ni := total(list[i])
		tj, nj := total(list[j])
		if ti != tj {
			return ti > tj
		}
		if ni != nj {
			return ni > nj
		}
		return list[i].SID < list[j].SID
	})
	if len(list) > dashboardSessionCap {
		list = list[:dashboardSessionCap]
	}

	var since any // null: never started (no store)
	if led != nil {
		since = led.since.Format(time.RFC3339)
	}
	return fiber.Map{
		"days":           days,
		"generatedAt":    now.UTC().Format(time.RFC3339),
		"rangeStart":     start.UTC().Format(time.RFC3339),
		"totals":         sum.Totals,
		"byDay":          sum.ByDay,
		"notCounted":     sum.NotCounted,
		"sessionsActive": active,
		"commands":       commands,
		"commandsSince":  since,
		// a prompt typed in the CLI's own terminal is not measured
		"terminal": nil,
		"reviews":  reviews,
		"sessions": list,
	}
}
