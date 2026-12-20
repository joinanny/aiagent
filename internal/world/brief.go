// internal/world/brief.go
//
// The Evening Brief: what the day produced, read from the task records, the
// usage ledger and the provider quota readings. It only reports what was
// recorded. A number nobody recorded is null (the page shows Unknown), and
// there is no progress percentage anywhere.
package world

import (
	"sort"
	"time"

	"github.com/gofiber/fiber/v3"
)

// briefNext is the decision a record waits on, by status.
var briefNext = map[string]string{
	recReportedDone:     "verify",
	recEvidenceVerified: "accept",
	recBlocked:          "unblock",
	recFailed:           "retry",
	recNeedsChanges:     "rework",
}

type briefTask struct {
	TaskID    string         `json:"taskId"`
	MissionID string         `json:"missionId"`
	Goal      string         `json:"goal"`
	Status    string         `json:"status"`
	At        time.Time      `json:"at"`
	Next      string         `json:"next,omitempty"`
	Note      string         `json:"note,omitempty"`
	Evidence  []EvidenceItem `json:"evidence,omitempty"`
}

type briefMission struct {
	MissionID string         `json:"missionId"`
	Total     int            `json:"total"`
	Counts    map[string]int `json:"counts"`
}

func (s *Service) handleBrief(c fiber.Ctx) error {
	return c.JSON(okEnv(s.buildBrief(c)))
}

func isFinal(status string) bool {
	return status == recDelivered || status == recRejected || status == recCancelled
}

func (s *Service) buildBrief(c fiber.Ctx) fiber.Map {
	now := recordsNow()
	local := now.In(time.Local)
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
	recs := s.records().List()

	var changed, verified, needs, next []briefTask
	missions := map[string]*briefMission{}
	var minutes, withMinutes int
	var inTok, outTok int64
	var withIn, withOut int
	for _, r := range recs {
		bt := briefTask{TaskID: r.TaskID, MissionID: r.MissionID, Goal: r.Goal, Status: r.Status, At: r.UpdatedAt}
		if n := len(r.History); n > 0 {
			bt.Note = r.History[n-1].Note
		}
		today := !r.UpdatedAt.Before(dayStart)
		if today {
			changed = append(changed, bt)
		}
		if !isFinal(r.Status) || today {
			m := missions[r.MissionID]
			if m == nil {
				m = &briefMission{MissionID: r.MissionID, Counts: map[string]int{}}
				missions[r.MissionID] = m
			}
			m.Total++
			m.Counts[r.Status]++
		}
		switch r.Status {
		case recEvidenceVerified, recHumanAccepted, recDelivered:
			v := bt
			v.Evidence = r.Evidence
			if r.Status == recEvidenceVerified {
				v.Next = briefNext[r.Status]
			}
			verified = append(verified, v)
		case recAssigned:
			next = append(next, bt)
		}
		if n, ok := briefNext[r.Status]; ok {
			d := bt
			d.Next = n
			needs = append(needs, d)
		}
		if r.HumanMinutes != nil {
			minutes += *r.HumanMinutes
			withMinutes++
		}
		if r.Usage.InputTokens != nil {
			inTok += *r.Usage.InputTokens
			withIn++
		}
		if r.Usage.OutputTokens != nil {
			outTok += *r.Usage.OutputTokens
			withOut++
		}
	}
	newest := func(l []briefTask) {
		sort.SliceStable(l, func(i, j int) bool { return l[i].At.After(l[j].At) })
	}
	newest(changed)
	newest(verified)
	newest(needs)
	sort.SliceStable(next, func(i, j int) bool { return next[i].At.Before(next[j].At) })
	capList := func(l []briefTask, n int) []briefTask {
		if l == nil {
			return []briefTask{}
		}
		if len(l) > n {
			return l[:n]
		}
		return l
	}

	var mlist []briefMission
	for _, m := range missions {
		mlist = append(mlist, *m)
	}
	sort.Slice(mlist, func(i, j int) bool { return mlist[i].MissionID < mlist[j].MissionID })
	if mlist == nil {
		mlist = []briefMission{}
	}

	var recMinutes, recIn, recOut any // nil renders as null: Unknown
	if withMinutes > 0 {
		recMinutes = minutes
	}
	if withIn > 0 {
		recIn = inTok
	}
	if withOut > 0 {
		recOut = outTok
	}

	sum := s.usageSummary(1, nil)
	counted := []string{}
	for _, p := range sum.ByProvider {
		counted = append(counted, p.Prov)
	}
	quotas := []Quota{}
	if s.Collector != nil {
		quotas = s.Collector.Snapshot(c.Context()).Quotas
	}

	return fiber.Map{
		"generatedAt":   now.UTC().Format(time.RFC3339),
		"day":           dayStart.Format("2006-01-02"),
		"missions":      mlist,
		"changedToday":  capList(changed, 50),
		"verified":      capList(verified, 50),
		"needsDecision": capList(needs, 50),
		"next":          capList(next, 20),
		"humanMinutes":  fiber.Map{"recorded": recMinutes, "tasksWithMinutes": withMinutes, "tasksTotal": len(recs)},
		"usage": fiber.Map{
			"source":     "usage ledger (agent transcripts, not a bill) and provider-reported quota",
			"totals":     sum.Totals,
			"byProvider": sum.ByProvider,
			"counted":    counted,
			"notCounted": sum.NotCounted,
			"quotas":     quotas,
			"tasks": fiber.Map{
				"inputTokens": recIn, "outputTokens": recOut,
				"tasksWithInput": withIn, "tasksWithOutput": withOut, "tasksTotal": len(recs),
			},
		},
	}
}
