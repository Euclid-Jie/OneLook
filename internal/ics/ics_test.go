package ics

import (
	"errors"
	"strings"
	"testing"
	"time"
	// Tests resolve TZIDs through the tz database; the embedded copy keeps them
	// independent of the machine they run on.
	_ "time/tzdata"
)

var cst = time.FixedZone("Asia/Shanghai", 8*3600)

const tz08Calendar = `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Tencent//WeCom CalDAV//EN
BEGIN:VTIMEZONE
TZID:TZ08
X-LIC-LOCATION:Asia/Shanghai
BEGIN:STANDARD
TZOFFSETFROM:+0800
TZOFFSETTO:+0800
TZNAME:CST
DTSTART:19700101T000000
END:STANDARD
END:VTIMEZONE
BEGIN:VEVENT
UID:wecom-1
SUMMARY:周会
DTSTART;TZID=TZ08:20261201T090000
DTEND;TZID=TZ08:20261201T100000
DTSTAMP:20261201T010000Z
END:VEVENT
END:VCALENDAR`

func TestICSParseAllDay(t *testing.T) {
	raw := `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:onelook-s1-20261201@local
SUMMARY:更新净值
DTSTART;VALUE=DATE:20261201
DTEND;VALUE=DATE:20261202
END:VEVENT
END:VCALENDAR`

	events, err := ParseCalendar(raw, cst)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %d; want 1", len(events))
	}
	ev := events[0]
	if !ev.AllDay {
		t.Fatal("AllDay = false; want true")
	}
	if ev.StartDate != "2026-12-01" || ev.EndDate != "2026-12-02" {
		t.Fatalf("dates = %s..%s; want 2026-12-01..2026-12-02", ev.StartDate, ev.EndDate)
	}
	if got := ev.End.Sub(ev.Start); got != 24*time.Hour {
		t.Fatalf("duration = %v; want 24h (DTEND is the next day)", got)
	}

	// All-day without DTEND lasts exactly one day.
	rawNoEnd := strings.Replace(raw, "DTEND;VALUE=DATE:20261202\n", "", 1)
	events, err = ParseCalendar(rawNoEnd, cst)
	if err != nil {
		t.Fatalf("ParseCalendar without DTEND: %v", err)
	}
	if got := events[0].End.Sub(events[0].Start); got != 24*time.Hour {
		t.Fatalf("no-DTEND duration = %v; want 24h", got)
	}
}

func TestICSParseTimedUTC(t *testing.T) {
	raw := `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:evt-utc
SUMMARY:utc item
DTSTART:20261201T020000Z
DTEND:20261201T023000Z
END:VEVENT
END:VCALENDAR`

	events, err := ParseCalendar(raw, cst)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	ev := events[0]
	if ev.AllDay {
		t.Fatal("AllDay = true; want false")
	}
	want := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	if !ev.Start.Equal(want) {
		t.Fatalf("Start = %s; want %s", ev.Start, want)
	}
	if got := ev.End.Sub(ev.Start); got != 30*time.Minute {
		t.Fatalf("duration = %v; want 30m", got)
	}
}

func TestICSParseTZ08EmbeddedOffset(t *testing.T) {
	events, err := ParseCalendar(tz08Calendar, cst)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	ev := events[0]
	want := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC) // 09:00 +0800
	if !ev.Start.Equal(want) {
		t.Fatalf("Start = %s; want %s (embedded TZOFFSETTO +0800)", ev.Start.UTC(), want)
	}
	if got := ev.End.Sub(ev.Start); got != time.Hour {
		t.Fatalf("duration = %v; want 1h", got)
	}
}

func TestICSParseTZ08PicksLatestObservance(t *testing.T) {
	// A VTIMEZONE with two observances must resolve against the one in effect.
	raw := `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VTIMEZONE
TZID:TZD
BEGIN:STANDARD
TZOFFSETFROM:+0900
TZOFFSETTO:+0900
DTSTART:19700101T000000
END:STANDARD
BEGIN:DAYLIGHT
TZOFFSETFROM:+0900
TZOFFSETTO:+1000
DTSTART:20261001T000000
END:DAYLIGHT
END:VTIMEZONE
BEGIN:VEVENT
UID:evt-dst
SUMMARY:dst item
DTSTART;TZID=TZD:20261101T120000
END:VEVENT
END:VCALENDAR`

	events, err := ParseCalendar(raw, cst)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	want := time.Date(2026, 11, 1, 2, 0, 0, 0, time.UTC) // 12:00 +1000
	if !events[0].Start.Equal(want) {
		t.Fatalf("Start = %s; want %s (latest observance +1000)", events[0].Start.UTC(), want)
	}
}

// icloudShanghaiCalendar is a real iPhone (iOS 27) event: 2026-12-02 09:00-10:00
// Asia/Shanghai. Apple ships the complete historic observance list for the zone,
// and its last DAYLIGHT rule ended in 1991 — resolving the block with the plain
// "latest DTSTART wins" rule read this event as 08:00 (TZOFFSETTO +0900).
const icloudShanghaiCalendar = `BEGIN:VCALENDAR
CALSCALE:GREGORIAN
PRODID:-//Apple Inc.//iPhone OS 27.2.1//EN
VERSION:2.0
BEGIN:VEVENT
CREATED:20261127T085402Z
DTEND;TZID=Asia/Shanghai:20261202T100000
DTSTAMP:20261127T085436Z
DTSTART;TZID=Asia/Shanghai:20261202T090000
LAST-MODIFIED:20261127T085435Z
SEQUENCE:0
SUMMARY:交子大道晨会
UID:19151057-6A05-47BB-AC09-29443879D660
TRANSP:OPAQUE
END:VEVENT
BEGIN:VTIMEZONE
TZID:Asia/Shanghai
X-LIC-LOCATION:Asia/Shanghai
BEGIN:STANDARD
DTSTART:19010101T000000
RDATE:19010101T000000
TZNAME:CST
TZOFFSETFROM:+080543
TZOFFSETTO:+0800
END:STANDARD
BEGIN:DAYLIGHT
DTSTART:19400601T000000
RDATE:19400601T000000
RDATE:19410315T000000
RDATE:19420131T000000
RDATE:19460515T000000
RDATE:19470415T000000
RDATE:19860504T020000
TZNAME:CDT
TZOFFSETFROM:+0800
TZOFFSETTO:+0900
END:DAYLIGHT
BEGIN:STANDARD
DTSTART:19401012T235959
RDATE:19401012T235959
RDATE:19411101T235959
RDATE:19450901T235959
RDATE:19460930T235959
RDATE:19471031T235959
RDATE:19480930T235959
RDATE:19490528T000000
TZNAME:CST
TZOFFSETFROM:+0900
TZOFFSETTO:+0800
END:STANDARD
BEGIN:DAYLIGHT
DTSTART:19480501T000000
RRULE:FREQ=YEARLY;UNTIL=19490430T160000Z;BYMONTH=5
TZNAME:CDT
TZOFFSETFROM:+0800
TZOFFSETTO:+0900
END:DAYLIGHT
BEGIN:STANDARD
DTSTART:19860914T020000
RRULE:FREQ=YEARLY;UNTIL=19910914T170000Z;BYMONTH=9;BYMONTHDAY=11,12,13,14,15,16,17;BYDAY=SU
TZNAME:CST
TZOFFSETFROM:+0900
TZOFFSETTO:+0800
END:STANDARD
BEGIN:DAYLIGHT
DTSTART:19870412T020000
RRULE:FREQ=YEARLY;UNTIL=19910413T180000Z;BYMONTH=4;BYMONTHDAY=11,12,13,14,15,16,17;BYDAY=SU
TZNAME:CDT
TZOFFSETFROM:+0800
TZOFFSETTO:+0900
END:DAYLIGHT
END:VTIMEZONE
END:VCALENDAR`

func TestICSParseICloudHistoricTimezone(t *testing.T) {
	events, err := ParseCalendar(icloudShanghaiCalendar, cst)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	ev := events[0]
	want := time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC) // 09:00 +0800
	if !ev.Start.Equal(want) {
		t.Fatalf("Start = %s; want %s (Asia/Shanghai is +0800 in 2026)", ev.Start.UTC(), want)
	}
	if got := ev.StartDate; got != "2026-12-02" {
		t.Fatalf("StartDate = %s; want 2026-12-02", got)
	}
	if got := ev.End.Sub(ev.Start); got != time.Hour {
		t.Fatalf("duration = %v; want 1h", got)
	}
}

// A non-IANA TZID whose block only carries X-LIC-LOCATION still resolves, and it
// resolves by WALL CLOCK: New York is -04:00 in July and -05:00 in December.
func TestICSParseXLicLocationFallback(t *testing.T) {
	raw := `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VTIMEZONE
TZID:My/Opaque Zone
X-LIC-LOCATION:America/New_York
END:VTIMEZONE
BEGIN:VEVENT
UID:evt-ny
SUMMARY:ny item
DTSTART;TZID=My/Opaque Zone:20261202T090000
DTEND;TZID=My/Opaque Zone:20261202T100000
END:VEVENT
END:VCALENDAR`

	events, err := ParseCalendar(raw, cst)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	want := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC) // 09:00 -0500
	if !events[0].Start.Equal(want) {
		t.Fatalf("Start = %s; want %s", events[0].Start.UTC(), want)
	}

	summer := strings.ReplaceAll(raw, "20261202T", "20260701T")
	events, err = ParseCalendar(summer, cst)
	if err != nil {
		t.Fatalf("ParseCalendar (summer): %v", err)
	}
	want = time.Date(2026, 7, 1, 13, 0, 0, 0, time.UTC) // 09:00 -0400
	if !events[0].Start.Equal(want) {
		t.Fatalf("summer Start = %s; want %s", events[0].Start.UTC(), want)
	}
}

func TestICSParseFoldedAndEscaped(t *testing.T) {
	raw := "BEGIN:VCALENDAR\r\n" +
		"BEGIN:VEVENT\r\n" +
		"UID:evt-fold\r\n" +
		"SUMMARY:更新净值（新\r\n" +
		" 版）\r\n" +
		"DESCRIPTION:第一行\\n第二行\\, 逗号\\; 分号\r\n" +
		"DTSTART;VALUE=DATE:20261201\r\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=TU\r\n" +
		"END:VEVENT\r\n" +
		"END:VCALENDAR\r\n"

	events, err := ParseCalendar(raw, cst)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	ev := events[0]
	if ev.Summary != "更新净值（新版）" {
		t.Fatalf("Summary = %q; folded line was not unfolded", ev.Summary)
	}
	if ev.Description != "第一行\n第二行, 逗号; 分号" {
		t.Fatalf("Description = %q; TEXT escaping not reversed", ev.Description)
	}
	if ev.RRule != "FREQ=WEEKLY;BYDAY=TU" {
		t.Fatalf("RRule = %q; must be kept verbatim for in-memory expansion", ev.RRule)
	}
}

func TestICSBuildAllDay(t *testing.T) {
	body, err := Build(BuildInput{
		UID:     "onelook-s1-20261201@local",
		Summary: "更新净值",
		AllDay:  true,
		Start:   time.Date(2026, 12, 1, 0, 0, 0, 0, cst),
		End:     time.Date(2026, 12, 2, 0, 0, 0, 0, cst),
		Now:     time.Date(2026, 11, 28, 3, 4, 5, 0, time.UTC),
		Zone:    cst,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, want := range []string{
		"DTSTART;VALUE=DATE:20261201\r\n",
		"DTEND;VALUE=DATE:20261202\r\n",
		"UID:onelook-s1-20261201@local\r\n",
		"SUMMARY:更新净值\r\n",
		"DTSTAMP:20261128T030405Z\r\n",
		"LAST-MODIFIED:20261128T030405Z\r\n",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q:\n%s", want, body)
		}
	}
	if strings.Count(body, "BEGIN:VEVENT") != 1 {
		t.Fatalf("expected exactly one VEVENT:\n%s", body)
	}
}

func TestICSBuildTimedUTC(t *testing.T) {
	body, err := Build(BuildInput{
		UID:      "onelook-s1-20261201@local",
		Summary:  "更新净值",
		Start:    time.Date(2026, 12, 1, 10, 0, 0, 0, cst),
		End:      time.Date(2026, 12, 1, 10, 30, 0, 0, cst),
		Sequence: 2,
		Now:      time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
		Zone:     cst,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.Contains(body, "DTSTART:20261201T020000Z\r\n") {
		t.Fatalf("DTSTART is not UTC Z:\n%s", body)
	}
	if !strings.Contains(body, "DTEND:20261201T023000Z\r\n") {
		t.Fatalf("DTEND is not UTC Z:\n%s", body)
	}
	if !strings.Contains(body, "SEQUENCE:2\r\n") {
		t.Fatalf("SEQUENCE not rendered:\n%s", body)
	}
}

func TestICSBuildHasNoRecurrenceFields(t *testing.T) {
	body, err := Build(BuildInput{
		UID:         "onelook-s1-20261201@local",
		Summary:     "每周复盘",
		Description: "line1\nline2",
		Location:    "线上",
		Start:       time.Date(2026, 12, 1, 10, 0, 0, 0, cst),
		End:         time.Date(2026, 12, 1, 11, 0, 0, 0, cst),
		Now:         time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
		Zone:        cst,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	upper := strings.ToUpper(body)
	for _, forbidden := range []string{"RRULE", "EXDATE", "EXRULE", "RECURRENCE-ID"} {
		if strings.Contains(upper, forbidden) {
			t.Fatalf("generated body contains %s:\n%s", forbidden, body)
		}
	}
	if !strings.Contains(body, "DESCRIPTION:line1\\nline2\r\n") {
		t.Fatalf("DESCRIPTION not escaped:\n%s", body)
	}
	if !strings.Contains(body, "LOCATION:线上\r\n") {
		t.Fatalf("LOCATION missing:\n%s", body)
	}

	// Guard rails.
	if _, err := Build(BuildInput{UID: "", Summary: "x", Start: time.Now(), End: time.Now().Add(time.Hour)}); err == nil {
		t.Fatal("empty UID must be rejected")
	}
	if _, err := Build(BuildInput{UID: "u", Summary: "", Start: time.Now(), End: time.Now().Add(time.Hour)}); err == nil {
		t.Fatal("empty SUMMARY must be rejected")
	}
	if _, err := Build(BuildInput{UID: "u", Summary: "x",
		Start: time.Date(2026, 12, 1, 0, 0, 0, 0, cst),
		End:   time.Date(2026, 12, 1, 0, 0, 0, 0, cst), Zone: cst}); err == nil {
		t.Fatal("zero-length timed event must be rejected")
	}
	if _, err := Build(BuildInput{UID: "u", Summary: "x", AllDay: true,
		Start: time.Date(2026, 12, 1, 0, 0, 0, 0, cst),
		End:   time.Date(2026, 12, 1, 0, 0, 0, 0, cst), Zone: cst}); err == nil {
		t.Fatal("all-day DTEND equal to DTSTART must be rejected")
	}
}

func TestICSFingerprintIgnoresVolatileLines(t *testing.T) {
	base := BuildInput{
		UID:     "onelook-s1-20261201@local",
		Summary: "更新净值",
		AllDay:  true,
		Start:   time.Date(2026, 12, 1, 0, 0, 0, 0, cst),
		End:     time.Date(2026, 12, 2, 0, 0, 0, 0, cst),
		Zone:    cst,
	}
	first, err := Build(withNow(base, time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("Build #1: %v", err)
	}
	second, err := Build(withNow(base, time.Date(2026, 11, 29, 5, 6, 7, 0, time.UTC)))
	if err != nil {
		t.Fatalf("Build #2: %v", err)
	}
	if Fingerprint(first) != Fingerprint(second) {
		t.Fatal("fingerprint changed although only DTSTAMP/LAST-MODIFIED differ")
	}
	if strings.Contains(StripVolatileLines(first), "DTSTAMP") || strings.Contains(StripVolatileLines(first), "LAST-MODIFIED") {
		t.Fatal("StripVolatileLines left volatile lines behind")
	}

	changed := base
	changed.Summary = "更新净值（新）"
	third, err := Build(withNow(changed, time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("Build #3: %v", err)
	}
	if Fingerprint(first) == Fingerprint(third) {
		t.Fatal("fingerprint must change when the content changes")
	}
}

func TestICSBuildFoldsLongLines(t *testing.T) {
	long := strings.Repeat("每周更新的净值计划", 12) // >75 octets, multi-byte
	body, err := Build(BuildInput{
		UID:     "onelook-s1-20261201@local",
		Summary: long,
		AllDay:  true,
		Start:   time.Date(2026, 12, 1, 0, 0, 0, 0, cst),
		End:     time.Date(2026, 12, 2, 0, 0, 0, 0, cst),
		Now:     time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
		Zone:    cst,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, physical := range strings.Split(body, "\r\n") {
		if len(physical) > 75 {
			t.Fatalf("physical line is %d octets (>75): %q", len(physical), physical)
		}
	}
	events, err := ParseCalendar(body, cst)
	if err != nil {
		t.Fatalf("round-trip parse: %v", err)
	}
	if events[0].Summary != long {
		t.Fatalf("summary did not survive folding: %q", events[0].Summary)
	}
}

func withNow(in BuildInput, now time.Time) BuildInput {
	in.Now = now
	return in
}

func TestInputMatrix(t *testing.T) {
	okCalendar := `BEGIN:VCALENDAR
BEGIN:VEVENT
UID:ok-1
SUMMARY:ok
DTSTART:20261201T020000Z
END:VEVENT
END:VCALENDAR`

	cases := []struct {
		name      string
		input     string
		wantErr   error // nil => must parse
		wantEvent int
	}{
		{name: "empty", input: "", wantErr: ErrEmptyInput},
		{name: "only-spaces", input: "   \r\n\r\n", wantErr: ErrEmptyInput},
		{name: "garbage-no-colon", input: "hello world", wantErr: ErrBadDateValue},
		{name: "binary", input: "\x00\x01\x02\x03", wantErr: ErrBadDateValue},
		{name: "no-vevent", input: "BEGIN:VCALENDAR\nVERSION:2.0\nEND:VCALENDAR", wantErr: ErrNoEvent},
		{name: "no-calendar", input: "BEGIN:VEVENT\nUID:x\nDTSTART:20261201T020000Z\nEND:VEVENT", wantErr: ErrNoCalendar},
		{name: "missing-uid", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nDTSTART:20261201T020000Z\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrMissingUID},
		{name: "missing-dtstart", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nSUMMARY:y\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrMissingDTStart},
		{name: "duplicate-dtstart", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART:20261201T020000Z\nDTSTART:20261202T020000Z\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrDuplicateProp},
		{name: "unbalanced-end", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nEND:VCALENDAR", wantErr: ErrUnbalancedComp},
		{name: "unterminated", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART:20261201T020000Z", wantErr: ErrUnbalancedComp},
		{name: "leading-continuation", input: " BEGIN:VCALENDAR", wantErr: ErrUnbalancedComp},
		{name: "bad-date", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART:2026-12-01\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrBadDateValue},
		{name: "bad-date-month-13", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART:20261301T020000Z\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrBadDateValue},
		{name: "unknown-tzid", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART;TZID=Nowhere/Zone:20261201T020000\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrUnknownTimezone},
		{name: "bad-duration", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART:20261201T020000Z\nDURATION:PXYZ\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrBadDuration},
		{name: "mixed-value-types", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART;VALUE=DATE:20261201\nDTEND:20261202T000000Z\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrUnsupportedValue},
		{name: "end-before-start", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART:20261201T020000Z\nDTEND:20261201T010000Z\nEND:VEVENT\nEND:VCALENDAR", wantErr: ErrBadDateValue},
		{name: "property-outside-component", input: "PRODID:-//stray//EN\n" + okCalendar, wantEvent: 1},
		{name: "two-events", input: okCalendar + "\n" + strings.Replace(okCalendar, "ok-1", "ok-2", 1), wantEvent: 2},
		{name: "lone-cr-line-endings", input: strings.ReplaceAll(okCalendar, "\n", "\r"), wantEvent: 1},
		{name: "bom", input: "\ufeff" + okCalendar, wantEvent: 1},
		{name: "quoted-param", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nSUMMARY;ALTREP=\"cid:part1.0001@example.org\":ok\nDTSTART:20261201T020000Z\nEND:VEVENT\nEND:VCALENDAR", wantEvent: 1},
		{name: "very-long-line", input: "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:" + strings.Repeat("a", 20000) + "\nDTSTART:20261201T020000Z\nEND:VEVENT\nEND:VCALENDAR", wantEvent: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("ParseCalendar panicked: %v", r)
				}
			}()
			events, err := ParseCalendar(tc.input, cst)
			if tc.wantErr != nil {
				if err == nil {
					t.Fatalf("expected error %v, got %d event(s)", tc.wantErr, len(events))
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("error = %v; want errors.Is(%v)", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(events) != tc.wantEvent {
				t.Fatalf("events = %d; want %d", len(events), tc.wantEvent)
			}
		})
	}
}

func TestInputMatrixBuildRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		in   BuildInput
	}{
		{name: "empty-uid", in: BuildInput{Summary: "x", Start: time.Unix(0, 0), End: time.Unix(1, 0)}},
		{name: "newline-uid", in: BuildInput{UID: "a\r\nb", Summary: "x", Start: time.Unix(0, 0), End: time.Unix(1, 0)}},
		{name: "empty-summary", in: BuildInput{UID: "u", Start: time.Unix(0, 0), End: time.Unix(1, 0)}},
		{name: "zero-start", in: BuildInput{UID: "u", Summary: "x", End: time.Unix(1, 0)}},
		{name: "end-before-start", in: BuildInput{UID: "u", Summary: "x", Start: time.Unix(10, 0), End: time.Unix(9, 0)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("Build panicked: %v", r)
				}
			}()
			if body, err := Build(tc.in); err == nil {
				t.Fatalf("expected error, got body:\n%s", body)
			}
		})
	}
}
