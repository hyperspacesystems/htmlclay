package versions

import (
	"fmt"
	"time"
)

// retentionTier keeps one version per slot, among the versions young enough to
// fall inside it. An empty slot function keeps every version inside the window.
type retentionTier struct {
	within time.Duration
	slot   func(time.Time) string
}

// Each tier keeps the newest version of its slot. Hours nest in days and days in
// weeks and months, so the newest version of a day is also the newest of its hour.
// ISO weeks do not nest in months, but the month tier has no time limit, so a
// version one pass drops is never one a later pass would have kept. That is what
// makes thinning safe to run again and again.
var retentionTiers = []retentionTier{
	{within: 48 * time.Hour},
	{within: 14 * 24 * time.Hour, slot: func(t time.Time) string { return t.Format("2006-01-02T15") }},
	{within: 90 * 24 * time.Hour, slot: func(t time.Time) string { return t.Format("2006-01-02") }},
	{within: 365 * 24 * time.Hour, slot: func(t time.Time) string {
		year, week := t.ISOWeek()
		return fmt.Sprintf("%d-W%02d", year, week)
	}},
	{slot: func(t time.Time) string { return t.Format("2006-01") }},
}

// Retained reports which versions, written at times oldest first, the tiered
// schedule keeps at now: all from the last 48 hours, then the newest per hour for
// 14 days, per day for 90 days, per ISO week for 365 days and per month for ever,
// with slots read in loc.
func Retained(times []time.Time, now time.Time, loc *time.Location) []bool {
	keep := make([]bool, len(times))
	for _, tier := range retentionTiers {
		newest := make(map[string]int)
		for i, t := range times {
			if tier.within > 0 && now.Sub(t) > tier.within {
				continue
			}
			if tier.slot == nil {
				keep[i] = true
				continue
			}
			newest[tier.slot(t.In(loc))] = i
		}
		for _, i := range newest {
			keep[i] = true
		}
	}
	return keep
}
