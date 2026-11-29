// Package recurrence turns a series definition into the concrete occurrences of
// the materialization window and owns the occurrence state machine
// (active / overridden / skipped / deleted).
//
// PLAN 4.2 window definition:
//
//	windowStart       = local today 00:00
//	windowEndExclusive = windowStart + 15 days   (today + 14 following days)
//
// Only slots inside that half-open window are materialized; rows outside it are
// history and must never be touched.
package recurrence

import (
	"fmt"
	"time"
)

// WindowDays is the configurable materialization horizon (PLAN 4.2).
const WindowDays = 14

// DefaultDurationMinutes is used when a timed series forgot its duration.
const DefaultDurationMinutes = 30

// Window is the half-open materialization window, expressed both as instants
// and as YYYY-MM-DD strings for slot_date comparisons.
type Window struct {
	Start            time.Time
	EndExclusive     time.Time
	StartDate        string
	EndDateExclusive string
}

// ComputeWindow derives the materialization window for "now" in loc.
func ComputeWindow(now time.Time, loc *time.Location) Window {
	return WindowFrom(now, WindowDays, loc)
}

// WindowFrom builds a window of `days` days (plus the leading day) starting at
// local midnight of start. windowEndExclusive = start midnight + days + 1.
func WindowFrom(start time.Time, days int, loc *time.Location) Window {
	if loc == nil {
		loc = time.Local
	}
	if days <= 0 {
		days = WindowDays
	}
	local := start.In(loc)
	begin := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	end := begin.AddDate(0, 0, days+1) // right-open: today + days following days
	return Window{
		Start:            begin,
		EndExclusive:     end,
		StartDate:        begin.Format("2006-01-02"),
		EndDateExclusive: end.Format("2006-01-02"),
	}
}

// ContainsSlot reports whether a slot date (YYYY-MM-DD) is inside the window.
func (w Window) ContainsSlot(slotDate string) bool {
	return slotDate >= w.StartDate && slotDate < w.EndDateExclusive
}

// LocFor resolves a series timezone, falling back to a fixed +08:00 zone when
// the platform has no tzdata for the name.
func LocFor(name string) (*time.Location, error) {
	if name == "" {
		name = "Asia/Shanghai"
	}
	if loc, err := time.LoadLocation(name); err == nil {
		return loc, nil
	}
	if name == "Asia/Shanghai" || name == "Asia/Chongqing" || name == "CST" {
		return time.FixedZone(name, 8*3600), nil
	}
	return nil, fmt.Errorf("recurrence: unknown timezone %q", name)
}

// Slot is one recurrence slot with its effective (series default) times.
type Slot struct {
	Date    string // YYYY-MM-DD, the slot date; never changes when moved
	StartMS int64
	EndMS   int64
	AllDay  bool
}

// SlotTimes computes the effective start/end of a slot date for a series.
func SlotTimes(allDay bool, defaultTime string, durationMinutes int, slotDate string, loc *time.Location) (startMS, endMS int64, err error) {
	day, err := time.ParseInLocation("2006-01-02", slotDate, loc)
	if err != nil {
		return 0, 0, fmt.Errorf("recurrence: bad slot date %q: %w", slotDate, err)
	}
	if allDay {
		start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
		return start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli(), nil
	}
	hour, minute, err := ParseClock(defaultTime)
	if err != nil {
		return 0, 0, err
	}
	if durationMinutes <= 0 {
		durationMinutes = DefaultDurationMinutes
	}
	start := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, loc)
	end := start.Add(time.Duration(durationMinutes) * time.Minute)
	return start.UnixMilli(), end.UnixMilli(), nil
}

// ParseClock parses "HH:MM" (24h).
func ParseClock(value string) (hour, minute int, err error) {
	if len(value) != 5 || value[2] != ':' {
		return 0, 0, fmt.Errorf("recurrence: bad time %q (want HH:MM)", value)
	}
	hour = int(value[0]-'0')*10 + int(value[1]-'0')
	minute = int(value[3]-'0')*10 + int(value[4]-'0')
	if value[0] < '0' || value[0] > '9' || value[1] < '0' || value[1] > '9' ||
		value[3] < '0' || value[3] > '9' || value[4] < '0' || value[4] > '9' ||
		hour > 23 || minute > 59 {
		return 0, 0, fmt.Errorf("recurrence: bad time %q (want HH:MM)", value)
	}
	return hour, minute, nil
}

// FormatClock renders hour/minute as HH:MM.
func FormatClock(hour, minute int) string {
	return fmt.Sprintf("%02d:%02d", hour, minute)
}
