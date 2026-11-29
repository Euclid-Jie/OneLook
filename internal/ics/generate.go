package ics

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// BuildInput describes one expanded occurrence to push into Sp Sync.
type BuildInput struct {
	UID         string
	Summary     string
	Description string
	Location    string
	AllDay      bool
	// Start/End are absolute instants. For all-day events they must be local
	// midnight of the slot day and of the following day (DTEND is exclusive).
	Start    time.Time
	End      time.Time
	Sequence int
	// Now stamps DTSTAMP/LAST-MODIFIED; defaults to time.Now().UTC().
	Now time.Time
	// Zone renders all-day dates; defaults to time.Local.
	Zone *time.Location
}

// Build renders a single-VEVENT VCALENDAR body for one occurrence.
//
// It never emits RRULE, EXDATE or RECURRENCE-ID: recurrence lives in the local
// store and iCloud only ever sees expanded instances (PLAN 1 / 5.2).
func Build(in BuildInput) (string, error) {
	uid := strings.TrimSpace(in.UID)
	if uid == "" {
		return "", fmt.Errorf("ics: build: empty UID")
	}
	if strings.ContainsAny(uid, "\r\n") {
		return "", fmt.Errorf("ics: build: UID must not contain line breaks")
	}
	if in.Summary == "" {
		return "", fmt.Errorf("ics: build: empty SUMMARY")
	}
	if in.Start.IsZero() || in.End.IsZero() {
		return "", fmt.Errorf("ics: build: DTSTART/DTEND required")
	}
	zone := in.Zone
	if zone == nil {
		zone = time.Local
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()

	var lines []string
	lines = append(lines,
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//OneLook//Sp Sync//EN",
		"CALSCALE:GREGORIAN",
		"BEGIN:VEVENT",
		"UID:"+uid,
		"DTSTAMP:"+now.Format("20060102T150405Z"),
		"LAST-MODIFIED:"+now.Format("20060102T150405Z"),
		fmt.Sprintf("SEQUENCE:%d", maxInt(in.Sequence, 0)),
	)

	if in.AllDay {
		// DTSTART;VALUE=DATE:<day>, DTEND;VALUE=DATE:<next day> (exclusive).
		startDay := in.Start.In(zone)
		endDay := in.End.In(zone)
		startMidnight := time.Date(startDay.Year(), startDay.Month(), startDay.Day(), 0, 0, 0, 0, zone)
		endMidnight := time.Date(endDay.Year(), endDay.Month(), endDay.Day(), 0, 0, 0, 0, zone)
		if !endMidnight.After(startMidnight) {
			return "", fmt.Errorf("ics: build: all-day DTEND (%s) must be after DTSTART (%s)",
				endMidnight.Format("2006-01-02"), startMidnight.Format("2006-01-02"))
		}
		lines = append(lines,
			"DTSTART;VALUE=DATE:"+startMidnight.Format("20060102"),
			"DTEND;VALUE=DATE:"+endMidnight.Format("20060102"),
		)
	} else {
		if !in.End.After(in.Start) {
			return "", fmt.Errorf("ics: build: timed DTEND must be after DTSTART")
		}
		lines = append(lines,
			"DTSTART:"+in.Start.UTC().Format("20060102T150405Z"),
			"DTEND:"+in.End.UTC().Format("20060102T150405Z"),
		)
	}

	lines = append(lines, "SUMMARY:"+escapeText(in.Summary))
	if in.Description != "" {
		lines = append(lines, "DESCRIPTION:"+escapeText(in.Description))
	}
	if in.Location != "" {
		lines = append(lines, "LOCATION:"+escapeText(in.Location))
	}
	lines = append(lines, "END:VEVENT", "END:VCALENDAR", "")

	var b strings.Builder
	for _, line := range lines {
		b.WriteString(foldLine(line))
		b.WriteString("\r\n")
	}
	body := b.String()

	// Belt and braces: the generated body must never carry recurrence fields.
	upper := strings.ToUpper(body)
	for _, forbidden := range []string{"\r\nRRULE", "\r\nEXDATE", "\r\nEXRULE", "\r\nRECURRENCE-ID"} {
		if strings.Contains(upper, forbidden) {
			return "", fmt.Errorf("ics: build: generated body unexpectedly contains %q", strings.TrimSpace(forbidden))
		}
	}
	return body, nil
}

// Fingerprint hashes an ICS body ignoring DTSTAMP and LAST-MODIFIED, so an
// unchanged occurrence is not PUT again (PLAN 5.3).
func Fingerprint(body string) string {
	cleaned := StripVolatileLines(body)
	sum := sha256.Sum256([]byte(cleaned))
	return hex.EncodeToString(sum[:])
}

// StripVolatileLines removes DTSTAMP/LAST-MODIFIED content lines together with
// their folded continuations.
func StripVolatileLines(body string) string {
	normalised := strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(normalised, "\n")
	kept := make([]string, 0, len(lines))
	skipping := false
	for _, line := range lines {
		if line == "" {
			continue
		}
		continuation := line[0] == ' ' || line[0] == '\t'
		upper := strings.ToUpper(strings.TrimSpace(line))
		if !continuation {
			skipping = strings.HasPrefix(upper, "DTSTAMP") || strings.HasPrefix(upper, "LAST-MODIFIED")
		}
		if skipping {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// foldLine folds a content line at 75 octets without splitting a UTF-8 rune.
func foldLine(line string) string {
	const limit = 75
	if len(line) <= limit {
		return line
	}
	var (
		out   strings.Builder
		count int
	)
	for _, r := range line {
		size := len(string(r))
		if count+size > limit {
			out.WriteString("\r\n ")
			count = 1 // the leading space counts towards the octet limit
		}
		out.WriteRune(r)
		count += size
	}
	return out.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
