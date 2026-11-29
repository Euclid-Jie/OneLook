// Package ics parses and generates the iCalendar fragments OneLook needs.
//
// Scope:
//   - read: VEVENT masters with DTSTART / DTEND / DURATION, all-day DATE values,
//     UTC "Z" values and TZID values resolved through an embedded VTIMEZONE
//     (WeCom uses the non-standard TZID=TZ08). RRULE strings are passed through
//     untouched for in-memory expansion.
//   - write: one expanded VEVENT per occurrence, never RRULE/EXDATE/RECURRENCE-ID.
package ics

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Parsing errors are exported so callers (and tests) can assert on them.
var (
	ErrEmptyInput       = errors.New("ics: empty input")
	ErrNoCalendar       = errors.New("ics: missing VCALENDAR component")
	ErrNoEvent          = errors.New("ics: missing VEVENT component")
	ErrMissingUID       = errors.New("ics: VEVENT without UID")
	ErrMissingDTStart   = errors.New("ics: VEVENT without DTSTART")
	ErrDuplicateProp    = errors.New("ics: duplicate single-valued property")
	ErrBadDateValue     = errors.New("ics: malformed date/time value")
	ErrUnknownTimezone  = errors.New("ics: unknown TZID")
	ErrBadDuration      = errors.New("ics: malformed DURATION")
	ErrUnbalancedComp   = errors.New("ics: unbalanced BEGIN/END")
	ErrUnsupportedValue = errors.New("ics: unsupported property value")
)

// Event is one parsed VEVENT.
//
// Start/End are absolute instants in UTC. AllDay events keep the local calendar
// day they belong to, so callers can render "2026-12-01" without guessing.
type Event struct {
	UID          string
	RecurrenceID string
	Summary      string
	Description  string
	Location     string
	Start        time.Time
	End          time.Time
	AllDay       bool
	StartDate    string // YYYY-MM-DD in the calendar's display location
	EndDate      string // YYYY-MM-DD, exclusive for all-day events
	RRule        string
}

// property is a parsed content line.
type property struct {
	Name   string
	Params map[string]string
	Value  string
}

// param returns an upper-cased parameter value.
func (p property) param(name string) string {
	return strings.ToUpper(strings.TrimSpace(p.Params[strings.ToUpper(name)]))
}

// rawComponent is a BEGIN/END block with its property lines.
type rawComponent struct {
	Name  string
	Props []property
	Kids  []rawComponent
}

// ParseCalendar parses an iCalendar body and returns its VEVENTs.
//
// loc is the display location used for floating (no TZID/Z) times and for
// all-day dates; pass time.Local when unsure.
func ParseCalendar(raw string, loc *time.Location) ([]Event, error) {
	if loc == nil {
		loc = time.Local
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrEmptyInput
	}
	lines, err := unfold(raw)
	if err != nil {
		return nil, err
	}

	comps, err := buildComponents(lines)
	if err != nil {
		return nil, err
	}

	var (
		events   []Event
		seenCal  bool
		parseErr error
	)
	for _, c := range comps {
		switch strings.ToUpper(c.Name) {
		case "VCALENDAR":
			seenCal = true
			zones := buildZoneRegistry(c)
			for _, kid := range c.Kids {
				if !strings.EqualFold(kid.Name, "VEVENT") {
					continue
				}
				ev, err := parseEvent(kid, zones, loc)
				if err != nil {
					if parseErr == nil {
						parseErr = err
					}
					continue
				}
				events = append(events, ev)
			}
		default:
			// Tolerate stray components such as a top-level VTIMEZONE but never
			// treat them as events.
		}
	}
	if !seenCal {
		return nil, ErrNoCalendar
	}
	if parseErr != nil {
		return nil, parseErr
	}
	if len(events) == 0 {
		return nil, ErrNoEvent
	}
	return events, nil
}

// unfold splits the body into logical lines, joining RFC 5545 folded
// continuations (CRLF followed by a single space or tab).
func unfold(raw string) ([]string, error) {
	raw = strings.TrimPrefix(raw, "\ufeff")
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	if strings.TrimSpace(raw) == "" {
		return nil, ErrEmptyInput
	}
	physical := strings.Split(raw, "\n")
	out := make([]string, 0, len(physical))
	for _, line := range physical {
		if line == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if len(out) == 0 {
				return nil, fmt.Errorf("%w: continuation line without a predecessor", ErrUnbalancedComp)
			}
			out[len(out)-1] += line[1:]
			continue
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return nil, ErrEmptyInput
	}
	return out, nil
}

// buildComponents turns flat content lines into the BEGIN/END tree.
func buildComponents(lines []string) ([]rawComponent, error) {
	var roots []rawComponent
	stack := []rawComponent{}
	for _, line := range lines {
		prop, err := parseProperty(line)
		if err != nil {
			return nil, err
		}
		switch strings.ToUpper(prop.Name) {
		case "BEGIN":
			stack = append(stack, rawComponent{Name: strings.TrimSpace(prop.Value)})
		case "END":
			if len(stack) == 0 {
				return nil, fmt.Errorf("%w: END:%s without BEGIN", ErrUnbalancedComp, prop.Value)
			}
			top := stack[len(stack)-1]
			if !strings.EqualFold(top.Name, strings.TrimSpace(prop.Value)) {
				return nil, fmt.Errorf("%w: END:%s closes BEGIN:%s", ErrUnbalancedComp, prop.Value, top.Name)
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				roots = append(roots, top)
			} else {
				parent := &stack[len(stack)-1]
				parent.Kids = append(parent.Kids, top)
			}
		default:
			if len(stack) == 0 {
				// Property outside any component: ignore, real files sometimes
				// carry stray PRODID lines.
				continue
			}
			top := &stack[len(stack)-1]
			top.Props = append(top.Props, prop)
		}
	}
	if len(stack) != 0 {
		return nil, fmt.Errorf("%w: %d unterminated component(s)", ErrUnbalancedComp, len(stack))
	}
	if len(roots) == 0 {
		return nil, ErrNoCalendar
	}
	return roots, nil
}

// parseProperty splits NAME;PARAM=VALUE;...:value handling quoted parameters.
func parseProperty(line string) (property, error) {
	p := property{Params: map[string]string{}}
	colon := -1
	quoted := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			quoted = !quoted
		case ':':
			if !quoted {
				colon = i
			}
		}
		if colon >= 0 {
			break
		}
	}
	if colon < 0 {
		return p, fmt.Errorf("%w: content line %q has no ':'", ErrBadDateValue, truncate(line))
	}
	head := line[:colon]
	p.Value = line[colon+1:]

	segments := splitUnquoted(head, ';')
	if len(segments) == 0 || segments[0] == "" {
		return p, fmt.Errorf("%w: content line %q has no property name", ErrBadDateValue, truncate(line))
	}
	p.Name = strings.ToUpper(strings.TrimSpace(segments[0]))
	for _, seg := range segments[1:] {
		if seg == "" {
			continue
		}
		eq := strings.Index(seg, "=")
		if eq <= 0 {
			continue // bare parameter, tolerated
		}
		key := strings.ToUpper(strings.TrimSpace(seg[:eq]))
		val := strings.Trim(strings.TrimSpace(seg[eq+1:]), `"`)
		p.Params[key] = val
	}
	return p, nil
}

func splitUnquoted(s string, sep byte) []string {
	var (
		out    []string
		buf    strings.Builder
		quoted bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			quoted = !quoted
			buf.WriteByte(c)
		case sep:
			if quoted {
				buf.WriteByte(c)
				continue
			}
			out = append(out, buf.String())
			buf.Reset()
		default:
			buf.WriteByte(c)
		}
	}
	out = append(out, buf.String())
	return out
}

func truncate(s string) string {
	if len(s) > 60 {
		return s[:60] + "..."
	}
	return s
}

// parseEvent converts one VEVENT component into an Event.
func parseEvent(c rawComponent, zones zoneRegistry, loc *time.Location) (Event, error) {
	var ev Event
	seen := map[string]bool{}
	var dtstart, dtend property
	var hasStart, hasEnd bool
	var duration string

	for _, p := range c.Props {
		name := strings.ToUpper(p.Name)
		switch name {
		case "UID", "DTSTART", "DTEND", "RRULE":
			if seen[name] {
				return Event{}, fmt.Errorf("%w: %s repeated in VEVENT", ErrDuplicateProp, name)
			}
			seen[name] = true
		}
		switch name {
		case "UID":
			ev.UID = strings.TrimSpace(p.Value)
		case "RECURRENCE-ID":
			ev.RecurrenceID = strings.TrimSpace(p.Value)
		case "SUMMARY":
			ev.Summary = unescapeText(p.Value)
		case "DESCRIPTION":
			ev.Description = unescapeText(p.Value)
		case "LOCATION":
			ev.Location = unescapeText(p.Value)
		case "DTSTART":
			dtstart, hasStart = p, true
		case "DTEND":
			dtend, hasEnd = p, true
		case "DURATION":
			duration = strings.TrimSpace(p.Value)
		case "RRULE":
			ev.RRule = strings.TrimSpace(p.Value)
		}
	}

	if ev.UID == "" {
		return Event{}, ErrMissingUID
	}
	if !hasStart {
		return Event{}, fmt.Errorf("%w: uid=%s", ErrMissingDTStart, ev.UID)
	}

	start, allDay, startDate, err := resolveDateTime(dtstart, zones, loc)
	if err != nil {
		return Event{}, fmt.Errorf("ics: %s DTSTART: %w", ev.UID, err)
	}
	ev.Start = start
	ev.AllDay = allDay
	ev.StartDate = startDate

	switch {
	case hasEnd:
		end, endAllDay, endDate, err := resolveDateTime(dtend, zones, loc)
		if err != nil {
			return Event{}, fmt.Errorf("ics: %s DTEND: %w", ev.UID, err)
		}
		if endAllDay != allDay {
			return Event{}, fmt.Errorf("%w: %s mixes DTSTART/DTEND value types", ErrUnsupportedValue, ev.UID)
		}
		if end.Before(start) {
			return Event{}, fmt.Errorf("%w: %s DTEND before DTSTART", ErrBadDateValue, ev.UID)
		}
		ev.End = end
		ev.EndDate = endDate
	case duration != "":
		d, err := parseDuration(duration)
		if err != nil {
			return Event{}, fmt.Errorf("ics: %s: %w", ev.UID, err)
		}
		ev.End = start.Add(d)
		ev.EndDate = start.Add(d).In(loc).Format("2006-01-02")
	default:
		// No end information: all-day events last one day, timed events are
		// treated as zero-length (WeCom omits DTEND for some tasks).
		if allDay {
			ev.End = start.AddDate(0, 0, 1)
			ev.EndDate = ev.End.In(loc).Format("2006-01-02")
		} else {
			ev.End = start
			ev.EndDate = ev.StartDate
		}
	}
	return ev, nil
}

// resolveDateTime turns a DTSTART/DTEND property into an absolute instant.
func resolveDateTime(p property, zones zoneRegistry, loc *time.Location) (t time.Time, allDay bool, date string, err error) {
	value := strings.TrimSpace(p.Value)
	if value == "" {
		return time.Time{}, false, "", fmt.Errorf("%w: empty value", ErrBadDateValue)
	}

	if p.param("VALUE") == "DATE" || (!strings.Contains(value, "T") && len(value) == 8) {
		day, err := time.ParseInLocation("20060102", value, loc)
		if err != nil {
			return time.Time{}, false, "", fmt.Errorf("%w: %q is not YYYYMMDD", ErrBadDateValue, value)
		}
		return day, true, day.Format("2006-01-02"), nil
	}

	layout := "20060102T150405"
	naive, parseErr := time.ParseInLocation(layout, strings.TrimSuffix(value, "Z"), time.UTC)
	if parseErr != nil {
		// Some servers emit a date-time without seconds.
		layout = "20060102T1504"
		naive, parseErr = time.ParseInLocation(layout, strings.TrimSuffix(value, "Z"), time.UTC)
	}
	if parseErr != nil {
		return time.Time{}, false, "", fmt.Errorf("%w: %q", ErrBadDateValue, value)
	}

	if strings.HasSuffix(strings.ToUpper(value), "Z") {
		utc := naive.In(time.UTC)
		return utc, false, utc.In(loc).Format("2006-01-02"), nil
	}

	// TZID keeps its original case here: IANA names are case-sensitive, and an
	// upper-cased "ASIA/SHANGHAI" is not a zone the tz database knows.
	if tzid := strings.TrimSpace(p.Params["TZID"]); tzid != "" {
		offset, err := zones.offsetFor(tzid, naive)
		if err != nil {
			return time.Time{}, false, "", err
		}
		utc := naive.Add(-offset).In(time.UTC)
		return utc, false, utc.In(loc).Format("2006-01-02"), nil
	}

	// Floating time: interpret in the display location.
	local := time.Date(naive.Year(), naive.Month(), naive.Day(), naive.Hour(), naive.Minute(), naive.Second(), 0, loc)
	return local.UTC(), false, local.Format("2006-01-02"), nil
}

// parseDuration parses the subset of ISO-8601 durations used by calendars.
func parseDuration(raw string) (time.Duration, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" || s[0] != 'P' {
		return 0, fmt.Errorf("%w: %q", ErrBadDuration, raw)
	}
	s = s[1:]
	var (
		total time.Duration
		num   strings.Builder
		inTim bool
	)
	flush := func(unit byte) error {
		if num.Len() == 0 {
			return fmt.Errorf("%w: %q has no number before %q", ErrBadDuration, raw, string(unit))
		}
		n, err := strconv.Atoi(num.String())
		if err != nil {
			return fmt.Errorf("%w: %q", ErrBadDuration, raw)
		}
		num.Reset()
		switch unit {
		case 'W':
			total += time.Duration(n) * 7 * 24 * time.Hour
		case 'D':
			total += time.Duration(n) * 24 * time.Hour
		case 'H':
			total += time.Duration(n) * time.Hour
		case 'M':
			if inTim {
				total += time.Duration(n) * time.Minute
			} else {
				// Months are not a fixed duration; calendars use them rarely and
				// OneLook only needs day/hour/minute precision.
				return fmt.Errorf("%w: %q uses months", ErrBadDuration, raw)
			}
		case 'S':
			total += time.Duration(n) * time.Second
		default:
			return fmt.Errorf("%w: %q has unit %q", ErrBadDuration, raw, string(unit))
		}
		return nil
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == 'T':
			inTim = true
		case c >= '0' && c <= '9':
			num.WriteByte(c)
		default:
			if err := flush(c); err != nil {
				return 0, err
			}
		}
	}
	if num.Len() != 0 {
		return 0, fmt.Errorf("%w: %q ends with a bare number", ErrBadDuration, raw)
	}
	return total, nil
}

// unescapeText reverses the TEXT escaping of RFC 5545.
func unescapeText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		case '\\', ';', ',':
			b.WriteByte(s[i])
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// escapeText applies RFC 5545 TEXT escaping and normalises line breaks.
func escapeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	replacer := strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`)
	return replacer.Replace(s)
}
