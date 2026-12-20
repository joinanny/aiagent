package world

import (
	"math"
	"time"
)

// QuotaPace is the honest projection of one quota window: a straight line from
// the window start to now, extended to the reset. It is "at the current pace",
// not a forecast.
type QuotaPace struct {
	ElapsedPercent   float64 `json:"elapsedPercent"`             // how much of the window has passed, 0..100
	ProjectedPercent float64 `json:"projectedPercent"`           // used% extrapolated to the reset, capped at 999
	MinutesToReset   int     `json:"minutesToReset"`             // whole minutes, >= 0
	MinutesToExhaust int     `json:"minutesToExhaust,omitempty"` // only when State is "over": minutes from now until used% reaches 100 at this pace
	State            string  `json:"state"`                      // "under" | "on" | "over"
}

// paceMinElapsedPercent is the least of the window that must have passed before
// a projection is shown; earlier than this the line says nothing useful.
const paceMinElapsedPercent = 5

// paceProjectionCap keeps a wildly extrapolated early reading readable.
const paceProjectionCap = 999

// quotaPace returns the pace of q at now, or nil (field omitted) when there is
// no honest projection to show.
func quotaPace(q Quota, now time.Time) *QuotaPace {
	if q.Confidence != "actual" || q.UsedPercent == nil || q.WindowMinutes <= 0 || q.ResetsAt == nil || !q.ResetsAt.After(now) {
		return nil
	}
	window := q.WindowMinutes
	used := *q.UsedPercent

	toReset := int(math.Ceil(q.ResetsAt.Sub(now).Minutes()))
	toReset = max(0, min(toReset, window))
	elapsedMinutes := window - toReset
	elapsedPercent := float64(elapsedMinutes) / float64(window) * 100
	if elapsedPercent < paceMinElapsedPercent {
		return nil
	}

	projected := min(used/(elapsedPercent/100), paceProjectionCap)
	pace := &QuotaPace{
		ElapsedPercent:   elapsedPercent,
		ProjectedPercent: projected,
		MinutesToReset:   toReset,
		State:            "under",
	}
	switch {
	case projected >= 100:
		pace.State = "over"
		pace.MinutesToExhaust = paceMinutesToExhaust(used, elapsedMinutes)
	case projected >= 85:
		pace.State = "on"
	}
	return pace
}

// paceMinutesToExhaust is the minutes from now until used reaches 100 at the
// rate used so far. Zero when it is already there.
func paceMinutesToExhaust(used float64, elapsedMinutes int) int {
	if used >= 100 || elapsedMinutes <= 0 || used <= 0 {
		return 0
	}
	rate := used / float64(elapsedMinutes) // used% per elapsed minute
	return int(math.Round((100 - used) / rate))
}
