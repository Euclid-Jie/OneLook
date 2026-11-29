package ics

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// zoneRegistry maps TZID to the observances declared by an embedded VTIMEZONE.
//
// WeCom publishes TZID=TZ08 with a VTIMEZONE block; there is no such IANA zone,
// so the offset MUST come from the embedded block (PLAN 6.1).
type zoneRegistry map[string][]observance

type observance struct {
	start      time.Time // naive wall-clock start of this observance
	offsetFrom time.Duration
	offsetTo   time.Duration
}

// offsetFor resolves the UTC offset that applies at the given wall clock time.
func (z zoneRegistry) offsetFor(tzid string, naive time.Time) (time.Duration, error) {
	obs, ok := z[strings.ToUpper(tzid)]
	if !ok || len(obs) == 0 {
		// Fall back to the system tz database for ordinary IANA names.
		if loc, err := time.LoadLocation(tzid); err == nil {
			_, offset := naive.In(loc).Zone()
			return time.Duration(offset) * time.Second, nil
		}
		return 0, fmt.Errorf("%w: %q (no embedded VTIMEZONE and not an IANA zone)", ErrUnknownTimezone, tzid)
	}
	best := obs[0]
	for _, o := range obs {
		if !o.start.After(naive) && !o.start.Before(best.start) {
			best = o
		}
	}
	return best.offsetTo, nil
}

// buildZoneRegistry collects VTIMEZONE blocks of one VCALENDAR.
func buildZoneRegistry(cal rawComponent) zoneRegistry {
	reg := zoneRegistry{}
	for _, kid := range cal.Kids {
		if !strings.EqualFold(kid.Name, "VTIMEZONE") {
			continue
		}
		var tzid string
		for _, p := range kid.Props {
			if strings.EqualFold(p.Name, "TZID") {
				tzid = strings.ToUpper(strings.TrimSpace(p.Value))
			}
		}
		if tzid == "" {
			continue
		}
		for _, sub := range kid.Kids {
			switch strings.ToUpper(sub.Name) {
			case "STANDARD", "DAYLIGHT":
				obs, ok := observanceFrom(sub)
				if ok {
					reg[tzid] = append(reg[tzid], obs)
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
