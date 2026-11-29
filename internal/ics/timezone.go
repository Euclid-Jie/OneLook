package ics

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// zoneRegistry holds the observances declared by the VTIMEZONE blocks of one
// VCALENDAR. WeCom publishes TZID=TZ08 with such a block; there is no such IANA
// zone, so for those TZIDs the offset MUST come from the embedded block.
type zoneRegistry struct {
	// observances are keyed by the upper-cased TZID.
	observances map[string][]observance
	// ianaNames maps an upper-cased TZID to its X-LIC-LOCATION, i.e. the IANA
	// name the publisher had in mind (Apple always writes one).
	ianaNames map[string]string
}

type observance struct {
	start      time.Time // naive wall-clock start of this observance
	offsetFrom time.Duration
	offsetTo   time.Duration
}

// offsetFor resolves the UTC offset that applies at the given wall clock time.
//
// A TZID the tz database knows wins over its embedded VTIMEZONE. Apple ships the
// complete historic observance list for Asia/Shanghai (the DAYLIGHT blocks end in
// 1991), and reading those blocks without expanding their RDATE/RRULE onsets
// keeps handing back the 1987 DAYLIGHT onset — 09:00 Shanghai would be read as
// +09:00 and displayed one hour early. The embedded block stays authoritative for
// TZIDs no tz database knows (WeCom's TZ08), with X-LIC-LOCATION as the last
// resort when that block carries no usable STANDARD/DAYLIGHT entry.
func (z zoneRegistry) offsetFor(tzid string, naive time.Time) (time.Duration, error) {
	if offset, ok := ianaOffset(tzid, naive); ok {
		return offset, nil
	}
	key := strings.ToUpper(tzid)
	if obs := z.observances[key]; len(obs) > 0 {
		best := obs[0]
		for _, o := range obs {
			if !o.start.After(naive) && !o.start.Before(best.start) {
				best = o
			}
		}
		return best.offsetTo, nil
	}
	if name := z.ianaNames[key]; name != "" {
		if offset, ok := ianaOffset(name, naive); ok {
			return offset, nil
		}
	}
	return 0, fmt.Errorf("%w: %q (no embedded VTIMEZONE and not an IANA zone)", ErrUnknownTimezone, tzid)
}

// ianaOffset resolves the offset of an IANA zone at a WALL CLOCK time. The
// instant is not what the ICS line carries: "20261202T090000" is the clock on
// the wall, so the zone has to be asked about that same wall clock.
func ianaOffset(name string, naive time.Time) (time.Duration, bool) {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return 0, false
	}
	_, offset := time.Date(naive.Year(), naive.Month(), naive.Day(),
		naive.Hour(), naive.Minute(), naive.Second(), 0, loc).Zone()
	return time.Duration(offset) * time.Second, true
}

// buildZoneRegistry collects VTIMEZONE blocks of one VCALENDAR.
func buildZoneRegistry(cal rawComponent) zoneRegistry {
	reg := zoneRegistry{
		observances: map[string][]observance{},
		ianaNames:   map[string]string{},
	}
	for _, kid := range cal.Kids {
		if !strings.EqualFold(kid.Name, "VTIMEZONE") {
			continue
		}
		var tzid, ianaName string
		for _, p := range kid.Props {
			switch strings.ToUpper(p.Name) {
			case "TZID":
				tzid = strings.ToUpper(strings.TrimSpace(p.Value))
			case "X-LIC-LOCATION":
				ianaName = strings.TrimSpace(p.Value)
			}
		}
		if tzid == "" {
			continue
		}
		if ianaName != "" {
			reg.ianaNames[tzid] = ianaName
		}
		for _, sub := range kid.Kids {
			switch strings.ToUpper(sub.Name) {
			case "STANDARD", "DAYLIGHT":
				obs, ok := observanceFrom(sub)
				if ok {
					reg.observances[tzid] = append(reg.observances[tzid], obs)
				}
			}
		}
	}
	return reg
}

func observanceFrom(c rawComponent) (observance, bool) {
	var (
		obs      observance
		hasStart bool
		hasTo    bool
	)
	for _, p := range c.Props {
		switch strings.ToUpper(p.Name) {
		case "DTSTART":
			naive, err := parseNaive(strings.TrimSpace(p.Value))
			if err != nil {
				return observance{}, false
			}
			obs.start, hasStart = naive, true
		case "TZOFFSETFROM":
			d, err := parseOffset(p.Value)
			if err != nil {
				return observance{}, false
			}
			obs.offsetFrom = d
		case "TZOFFSETTO":
			d, err := parseOffset(p.Value)
			if err != nil {
				return observance{}, false
			}
			obs.offsetTo, hasTo = d, true
		}
	}
	if !hasStart || !hasTo {
		return observance{}, false
	}
	return obs, true
}

// parseNaive parses a wall-clock timestamp into a naive UTC marker.
func parseNaive(value string) (time.Time, error) {
	v := strings.TrimSpace(value)
	if strings.HasSuffix(strings.ToUpper(v), "Z") {
		v = v[:len(v)-1]
	}
	for _, layout := range []string{"20060102T150405", "20060102T1504"} {
		if t, err := time.ParseInLocation(layout, v, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%w: %q", ErrBadDateValue, value)
}

// parseOffset parses ±HHMM / ±HHMMSS / ±HH:MM into a duration.
func parseOffset(value string) (time.Duration, error) {
	v := strings.TrimSpace(value)
	v = strings.ReplaceAll(v, ":", "")
	if v == "" {
		return 0, fmt.Errorf("%w: empty UTC offset", ErrBadDateValue)
	}
	sign := time.Duration(1)
	switch v[0] {
	case '+':
		v = v[1:]
	case '-':
		sign = -1
		v = v[1:]
	}
	switch len(v) {
	case 4:
		v += "00"
	case 6:
	default:
		return 0, fmt.Errorf("%w: UTC offset %q", ErrBadDateValue, value)
	}
	hours, err := strconv.Atoi(v[0:2])
	if err != nil {
		return 0, fmt.Errorf("%w: UTC offset %q", ErrBadDateValue, value)
	}
	minutes, err := strconv.Atoi(v[2:4])
	if err != nil {
		return 0, fmt.Errorf("%w: UTC offset %q", ErrBadDateValue, value)
	}
	seconds, err := strconv.Atoi(v[4:6])
	if err != nil {
		return 0, fmt.Errorf("%w: UTC offset %q", ErrBadDateValue, value)
	}
	if hours > 23 || minutes > 59 || seconds > 59 {
		return 0, fmt.Errorf("%w: UTC offset %q out of range", ErrBadDateValue, value)
	}
	return sign * (time.Duration(hours)*time.Hour +
		time.Duration(minutes)*time.Minute +
		time.Duration(seconds)*time.Second), nil
}
