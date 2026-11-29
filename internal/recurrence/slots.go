package recurrence

import (
	"fmt"
	"sort"
	"time"

	"github.com/teambition/rrule-go"

	"onelook/internal/store"
)

// MaxSlotsPerWindow is a defensive bound against pathological rules (a
// MINUTELY rule would otherwise materialize thousands of events).
const MaxSlotsPerWindow = 500

// Slots expands one series into the slots that fall inside the window.
//
// RRULE expansion happens with naive wall-clock times so the result does not
// depend on the machine's DST rules; the absolute start/end is computed per slot
// afterwards with SlotTimes.
func Slots(series store.Series, w Window) ([]Slot, error) {
	loc, err := LocFor(series.Timezone)
	if err != nil {
		return nil, err
	}
	if _, err := time.ParseInLocation("2006-01-02", series.StartDate, loc); err != nil {
		return nil, fmt.Errorf("recurrence: series %q has bad start_date %q: %w",
			series.ID, series.StartDate, err)
	}

	if series.RRule == "" {
		// One-off plan: a single slot, and it only exists inside the window.
		if !w.ContainsSlot(series.StartDate) {
			return nil, nil
		}
		slot, err := buildSlot(series, series.StartDate, loc)
		if err != nil {
			return nil, err
		}
		return []Slot{slot}, nil
	}

	dtstart, err := naiveStart(series, loc)
	if err != nil {
		return nil, err
	}

	set, err := rrule.StrToRRuleSet(fmt.Sprintf("DTSTART:%s\nRRULE:%s",
		dtstart.Format("20060102T150405"), series.RRule))
	if err != nil {
		return nil, fmt.Errorf("recurrence: series %q has invalid rrule %q: %w",
			series.ID, series.RRule, err)
	}

	after := naiveFromLocal(w.Start, loc)
	before := naiveFromLocal(w.EndExclusive, loc)
	times := set.Between(after, before, true)

	var (
		out  []Slot
		seen = map[string]bool{}
	)
	for _, t := range times {
		// Between(inc=true) is inclusive on both ends; the window is right-open.
		if t.Before(after) || !t.Before(before) {
			continue
		}
		date := t.Format("2006-01-02")
		if seen[date] {
			continue
		}
		slot, err := buildSlot(series, date, loc)
		if err != nil {
			return nil, err
		}
		seen[date] = true
		out = append(out, slot)
		if len(out) > MaxSlotsPerWindow {
			return nil, fmt.Errorf("recurrence: series %q produces more than %d slots in the window",
				series.ID, MaxSlotsPerWindow)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}

func buildSlot(series store.Series, date string, loc *time.Location) (Slot, error) {
	startMS, endMS, err := SlotTimes(series.AllDay, series.DefaultTime,
		series.DefaultDurationMinutes, date, loc)
	if err != nil {
		return Slot{}, fmt.Errorf("recurrence: series %q: %w", series.ID, err)
	}
	return Slot{Date: date, StartMS: startMS, EndMS: endMS, AllDay: series.AllDay}, nil
}

// naiveStart builds the floating DTSTART of a series (wall clock, no zone).
func naiveStart(series store.Series, loc *time.Location) (time.Time, error) {
	day, err := time.ParseInLocation("2006-01-02", series.StartDate, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("recurrence: series %q has bad start_date %q: %w",
			series.ID, series.StartDate, err)
	}
	hour, minute := 0, 0
	if !series.AllDay {
		hour, minute, err = ParseClock(series.DefaultTime)
		if err != nil {
			return time.Time{}, fmt.Errorf("recurrence: series %q: %w", series.ID, err)
		}
	}
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, time.UTC), nil
}

// naiveFromLocal strips the zone off a local instant, keeping the wall clock.
func naiveFromLocal(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(),
		local.Hour(), local.Minute(), local.Second(), 0, time.UTC)
}
