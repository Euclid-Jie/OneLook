package recurrence

import (
	"fmt"
	"sort"
	"time"

	"github.com/teambition/rrule-go"
)

// ExpandRule expands an external read-only master event into start instants
// inside [from, to).
//
// External events are cached as master rows only; expansion happens in memory
// when a view is rendered (PLAN 6.2) and never touches the database.
func ExpandRule(startMS, durationMS int64, rule string, loc *time.Location, from, to time.Time) ([]int64, error) {
	if loc == nil {
		loc = time.Local
	}
	if durationMS < 0 {
		durationMS = 0
	}
	if rule == "" {
		if startMS >= from.UnixMilli() && startMS < to.UnixMilli() {
			return []int64{startMS}, nil
		}
		return nil, nil
	}

	start := time.UnixMilli(startMS).In(loc)
	naiveDTStart := time.Date(start.Year(), start.Month(), start.Day(),
		start.Hour(), start.Minute(), start.Second(), 0, time.UTC)
	set, err := rrule.StrToRRuleSet(fmt.Sprintf("DTSTART:%s\nRRULE:%s",
		naiveDTStart.Format("20060102T150405"), rule))
	if err != nil {
		return nil, fmt.Errorf("recurrence: invalid external rrule %q: %w", rule, err)
	}

	fromNaive := naiveFromLocal(from.In(loc), loc)
	toNaive := naiveFromLocal(to.In(loc), loc)
	times := set.Between(fromNaive, toNaive, true)

	out := make([]int64, 0, len(times))
	for _, t := range times {
		if t.Before(fromNaive) || !t.Before(toNaive) {
			continue
		}
		local := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc)
		out = append(out, local.UnixMilli())
		if len(out) > MaxSlotsPerWindow {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}
