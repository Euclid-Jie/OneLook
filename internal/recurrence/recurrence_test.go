package recurrence

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"onelook/internal/store"
)

var cst = time.FixedZone("Asia/Shanghai", 8*3600)

func testNow() time.Time {
	// Scenario: current date 2026-11-28 (Saturday).
	return time.Date(2026, 11, 28, 10, 30, 0, 0, cst)
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// weeklyTuesday is the fixture series ("更新净值", every Tuesday, all-day).
func weeklyTuesday(t *testing.T, st *store.Store, title string) store.Series {
	t.Helper()
	s, err := st.CreateSeries(context.Background(), store.Series{
		ID:        store.NewID(),
		Title:     title,
		RRule:     "FREQ=WEEKLY;INTERVAL=1;BYDAY=TU",
		StartDate: "2026-11-17",
		AllDay:    true,
		Timezone:  "Asia/Shanghai",
		IsActive:  true,
	})
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	return s
}

func slotsOf(t *testing.T, series store.Series, w Window) []string {
	t.Helper()
	slots, err := Slots(series, w)
	if err != nil {
		t.Fatalf("Slots: %v", err)
	}
	out := make([]string, 0, len(slots))
	for _, s := range slots {
		out = append(out, s.Date)
	}
	return out
}

func TestWindowBoundaryRightOpen(t *testing.T) {
	loc := cst
	w := ComputeWindow(testNow(), loc)
	if got, want := w.StartDate, "2026-11-28"; got != want {
		t.Fatalf("windowStart = %s; want %s", got, want)
	}
	if got, want := w.EndDateExclusive, "2026-12-13"; got != want {
		t.Fatalf("windowEndExclusive = %s; want %s (today + 15 days, right-open)", got, want)
	}

	series := store.Series{ID: "s", Title: "更新净值", RRule: "FREQ=WEEKLY;INTERVAL=1;BYDAY=TU",
		StartDate: "2026-11-17", AllDay: true, Timezone: "Asia/Shanghai", IsActive: true}
	if got := slotsOf(t, series, w); strings.Join(got, ",") != "2026-12-01,2026-12-08" {
		t.Fatalf("weekly Tuesday slots = %v; want 12-01 and 12-08 (12-15 is outside the window)", got)
	}

	daily := series
	daily.RRule = "FREQ=DAILY"
	got := slotsOf(t, daily, w)
	if got[0] != "2026-11-28" {
		t.Fatalf("daily window starts at %s; want 2026-11-28", got[0])
	}
	if got[len(got)-1] != "2026-12-12" {
		t.Fatalf("daily window ends at %s; want 2026-12-12 (12-13 must be excluded)", got[len(got)-1])
	}
	if len(got) != 15 {
		t.Fatalf("daily slots = %d; want 15 (today + 14)", len(got))
	}

	oneOff := series
	oneOff.RRule = ""
	oneOff.StartDate = "2026-12-12"
	if got := slotsOf(t, oneOff, w); len(got) != 1 {
		t.Fatalf("one-off inside window slots = %v; want exactly 1", got)
	}
	oneOff.StartDate = "2026-12-13"
	if got := slotsOf(t, oneOff, w); len(got) != 0 {
		t.Fatalf("one-off on the right boundary = %v; want none", got)
	}
	oneOff.StartDate = "2026-11-27"
	if got := slotsOf(t, oneOff, w); len(got) != 0 {
		t.Fatalf("one-off before the window = %v; want none", got)
	}
}

func TestWindowRollingAddsNextSlot(t *testing.T) {
	series := store.Series{ID: "s", Title: "更新净值", RRule: "FREQ=WEEKLY;INTERVAL=1;BYDAY=TU",
		StartDate: "2026-11-17", AllDay: true, Timezone: "Asia/Shanghai", IsActive: true}

	w1 := ComputeWindow(testNow(), cst)
	if got := slotsOf(t, series, w1); strings.Join(got, ",") != "2026-12-01,2026-12-08" {
		t.Fatalf("window @2026-11-28 = %v", got)
	}

	w2 := ComputeWindow(time.Date(2026, 12, 1, 9, 0, 0, 0, cst), cst)
	if got, want := w2.StartDate, "2026-12-01"; got != want {
		t.Fatalf("rolled windowStart = %s; want %s", got, want)
	}
	if got := slotsOf(t, series, w2); strings.Join(got, ",") != "2026-12-01,2026-12-08,2026-12-15" {
		t.Fatalf("rolled window slots = %v; want 12-01, 12-08, 12-15", got)
	}
}

func TestWindowSlotTimes(t *testing.T) {
	allDay := store.Series{ID: "s1", Title: "x", StartDate: "2026-12-01", AllDay: true,
		Timezone: "Asia/Shanghai"}
	slots, err := Slots(store.Series{ID: allDay.ID, Title: allDay.Title, StartDate: allDay.StartDate,
		AllDay: true, Timezone: allDay.Timezone}, ComputeWindow(testNow(), cst))
	if err != nil {
		t.Fatalf("Slots: %v", err)
	}
	if len(slots) != 1 {
		t.Fatalf("one-off slots = %d; want 1", len(slots))
	}
	wantStart := time.Date(2026, 12, 1, 0, 0, 0, 0, cst).UnixMilli()
	wantEnd := time.Date(2026, 12, 2, 0, 0, 0, 0, cst).UnixMilli()
	if slots[0].StartMS != wantStart || slots[0].EndMS != wantEnd {
		t.Fatalf("all-day slot = %d..%d; want %d..%d", slots[0].StartMS, slots[0].EndMS, wantStart, wantEnd)
	}
	if !slots[0].AllDay {
		t.Fatal("all-day slot must be flagged AllDay")
	}

	timed := store.Series{ID: "s2", Title: "x", StartDate: "2026-12-02",
		DefaultTime: "09:30", DefaultDurationMinutes: 45, Timezone: "Asia/Shanghai"}
	slots, err = Slots(timed, ComputeWindow(testNow(), cst))
	if err != nil {
		t.Fatalf("Slots timed: %v", err)
	}
	gotStart := time.Date(2026, 12, 2, 9, 30, 0, 0, cst)
	if slots[0].StartMS != gotStart.UnixMilli() || slots[0].EndMS != gotStart.Add(45*time.Minute).UnixMilli() {
		t.Fatalf("timed slot = %d..%d; want %s + 45m", slots[0].StartMS, slots[0].EndMS, gotStart)
	}
}

func TestAllDaySpanSnapsToWholeDays(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, cst) }
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, cst) }
	cases := []struct {
		name       string
		start, end time.Time
		wantStart  time.Time
		wantEnd    time.Time
	}{
		{name: "whole day stays", start: day(9), end: day(10), wantStart: day(9), wantEnd: day(10)},
		{name: "multi-day stays", start: day(9), end: day(12), wantStart: day(9), wantEnd: day(12)},
		{
			// The failure this guard exists for: a 30-minute block left flagged
			// all-day ("13:00-13:30 全天") would reach the ICS writer as DTSTART
			// == DTEND and abort the whole round.
			name: "sub-day span becomes one day", start: at(9, 13, 0), end: at(9, 13, 30),
			wantStart: day(9), wantEnd: day(10),
		},
		{
			name: "zero-length becomes one day", start: at(9, 13, 0), end: at(9, 13, 0),
			wantStart: day(9), wantEnd: day(10),
		},
		{
			name: "inverted becomes one day", start: at(9, 13, 0), end: at(9, 9, 0),
			wantStart: day(9), wantEnd: day(10),
		},
		{
			name: "partial trailing day is covered", start: at(9, 13, 0), end: at(10, 9, 0),
			wantStart: day(9), wantEnd: day(11),
		},
		{
			name: "start mid-day keeps its day", start: at(9, 23, 30), end: at(10, 1, 0),
			wantStart: day(9), wantEnd: day(11),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			startMS, endMS := AllDaySpan(tc.start.UnixMilli(), tc.end.UnixMilli(), cst)
			if startMS != tc.wantStart.UnixMilli() || endMS != tc.wantEnd.UnixMilli() {
				t.Fatalf("AllDaySpan = %s..%s; want %s..%s",
					time.UnixMilli(startMS).In(cst).Format(time.RFC3339),
					time.UnixMilli(endMS).In(cst).Format(time.RFC3339),
					tc.wantStart.Format(time.RFC3339), tc.wantEnd.Format(time.RFC3339))
			}
		})
	}
}

func TestWindowInvalidRrule(t *testing.T) {
	series := store.Series{ID: "s", Title: "x", RRule: "FREQ=NOPE", StartDate: "2026-11-17",
		Timezone: "Asia/Shanghai", IsActive: true}
	if _, err := Slots(series, ComputeWindow(testNow(), cst)); err == nil {
		t.Fatal("invalid RRULE must return an error")
	}
	badDate := series
	badDate.RRule = "FREQ=WEEKLY"
	badDate.StartDate = "2026-13-01"
	if _, err := Slots(badDate, ComputeWindow(testNow(), cst)); err == nil {
		t.Fatal("invalid start_date must return an error")
	}
}

// loadOccurrences reloads every row of a series.
func loadOccurrences(t *testing.T, st *store.Store, seriesID string) []store.Occurrence {
	t.Helper()
	occs, err := st.ListOccurrencesBySeries(context.Background(), seriesID)
	if err != nil {
		t.Fatalf("ListOccurrencesBySeries: %v", err)
	}
	return occs
}

func findBySlot(t *testing.T, occs []store.Occurrence, slot string) store.Occurrence {
	t.Helper()
	for _, o := range occs {
		if o.SlotDate == slot {
			return o
		}
	}
	t.Fatalf("occurrence for slot %s not found in %v", slot, slotDates(occs))
	return store.Occurrence{}
}

func slotDates(occs []store.Occurrence) []string {
	out := make([]string, 0, len(occs))
	for _, o := range occs {
		out = append(out, o.SlotDate)
	}
	return out
}

func TestOccurrenceStateMaterializeIsIdempotent(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	series := weeklyTuesday(t, st, "更新净值")

	first, err := Materialize(ctx, st, series.ID, testNow())
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	if first.Created != 2 || first.Updated != 0 {
		t.Fatalf("first pass = %+v; want 2 created", first)
	}
	occs := loadOccurrences(t, st, series.ID)
	if got := slotDates(occs); strings.Join(got, ",") != "2026-12-01,2026-12-08" {
		t.Fatalf("slots = %v", got)
	}
	for _, o := range occs {
		if o.Status != store.StatusActive {
			t.Fatalf("new row %s status = %q; want active", o.SlotDate, o.Status)
		}
		if !o.Dirty {
			t.Fatalf("new row %s must be dirty (pending PUT)", o.SlotDate)
		}
		wantUID := "onelook-" + series.ID + "-" + strings.ReplaceAll(o.SlotDate, "-", "") + "@local"
		if o.ICloudUID != wantUID {
			t.Fatalf("UID = %q; want %q", o.ICloudUID, wantUID)
		}
	}

	second, err := Materialize(ctx, st, series.ID, testNow())
	if err != nil {
		t.Fatalf("Materialize #2: %v", err)
	}
	if second.Created != 0 || second.Updated != 0 || second.Unchanged != 2 {
		t.Fatalf("second pass = %+v; want 0 created, 0 updated, 2 unchanged", second)
	}
	if n := len(loadOccurrences(t, st, series.ID)); n != 2 {
		t.Fatalf("rows after second pass = %d; want 2 (no duplicates)", n)
	}
}

func TestOccurrenceStateMoveKeepsSlotDateAndUID(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	series := weeklyTuesday(t, st, "更新净值")
	if _, err := Materialize(ctx, st, series.ID, testNow()); err != nil {
		t.Fatalf("Materialize: %v", err)
	}

	occs := loadOccurrences(t, st, series.ID)
	target := findBySlot(t, occs, "2026-12-01")
	uidBefore := target.ICloudUID

	// Drag 12-01 to 10:00-10:30 on the same day.
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, cst).UnixMilli()
	end := time.Date(2026, 12, 1, 10, 30, 0, 0, cst).UnixMilli()
	if err := Move(&target, start, end, false); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if target.SlotDate != "2026-12-01" {
		t.Fatalf("slot_date = %s; must stay 2026-12-01 after a move", target.SlotDate)
	}
	if target.ICloudUID != uidBefore {
		t.Fatalf("UID changed to %q; must stay %q", target.ICloudUID, uidBefore)
	}
	if target.Status != store.StatusOverridden {
		t.Fatalf("status = %q; want overridden", target.Status)
	}
	if err := st.SaveOccurrence(ctx, target); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}

	// A move across days must also keep slot_date and UID.
	cross := findBySlot(t, loadOccurrences(t, st, series.ID), "2026-12-08")
	uidCross := cross.ICloudUID
	crossStart := time.Date(2026, 12, 9, 8, 0, 0, 0, cst).UnixMilli()
	crossEnd := time.Date(2026, 12, 9, 8, 30, 0, 0, cst).UnixMilli()
	if err := Move(&cross, crossStart, crossEnd, false); err != nil {
		t.Fatalf("Move cross-day: %v", err)
	}
	if cross.SlotDate != "2026-12-08" || cross.ICloudUID != uidCross {
		t.Fatalf("cross-day move changed slot_date/UID: %s %s", cross.SlotDate, cross.ICloudUID)
	}
	if err := st.SaveOccurrence(ctx, cross); err != nil {
		t.Fatalf("SaveOccurrence cross: %v", err)
	}

	// Re-materializing must not resurrect the default time or add a second row.
	if _, err := Materialize(ctx, st, series.ID, testNow()); err != nil {
		t.Fatalf("Materialize after move: %v", err)
	}
	occs = loadOccurrences(t, st, series.ID)
	if len(occs) != 2 {
		t.Fatalf("rows = %d; want 2 (moved occurrence must not duplicate)", len(occs))
	}
	moved := findBySlot(t, occs, "2026-12-01")
	if moved.Status != store.StatusOverridden || moved.StartMS == nil || *moved.StartMS != start {
		t.Fatalf("materialize clobbered the override: %+v", moved)
	}
}

func TestOccurrenceStateSkipIsNotRebuilt(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	series := weeklyTuesday(t, st, "更新净值")
	if _, err := Materialize(ctx, st, series.ID, testNow()); err != nil {
		t.Fatalf("Materialize: %v", err)
	}

	target := findBySlot(t, loadOccurrences(t, st, series.ID), "2026-12-08")
	uid := target.ICloudUID
	if err := Skip(&target, store.SkipReasonUser); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if target.SkipReason != store.SkipReasonUser {
		t.Fatalf("skip_reason = %q; want user", target.SkipReason)
	}
	if err := st.SaveOccurrence(ctx, target); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}

	for i := 0; i < 3; i++ {
		res, err := Materialize(ctx, st, series.ID, testNow())
		if err != nil {
			t.Fatalf("Materialize #%d: %v", i, err)
		}
		if res.Created != 0 {
			t.Fatalf("Materialize #%d created %d rows; a skipped occurrence must never be rebuilt", i, res.Created)
		}
	}

	occs := loadOccurrences(t, st, series.ID)
	if len(occs) != 2 {
		t.Fatalf("rows = %v; want 2", slotDates(occs))
	}
	skipped := findBySlot(t, occs, "2026-12-08")
	if skipped.Status != store.StatusSkipped || skipped.ICloudUID != uid {
		t.Fatalf("skipped row = %+v; want status skipped with unchanged UID", skipped)
	}
}

func TestOccurrenceStateRestoreKeepsOverride(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	series := weeklyTuesday(t, st, "更新净值")
	if _, err := Materialize(ctx, st, series.ID, testNow()); err != nil {
		t.Fatalf("Materialize: %v", err)
	}

	occs := loadOccurrences(t, st, series.ID)
	moved := findBySlot(t, occs, "2026-12-01")
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, cst).UnixMilli()
	end := time.Date(2026, 12, 1, 10, 30, 0, 0, cst).UnixMilli()
	if err := Move(&moved, start, end, false); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := Skip(&moved, store.SkipReasonUser); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	slot := Slot{Date: "2026-12-01", StartMS: time.Date(2026, 12, 1, 0, 0, 0, 0, cst).UnixMilli(),
		EndMS: time.Date(2026, 12, 2, 0, 0, 0, 0, cst).UnixMilli(), AllDay: true}

	if err := Restore(&moved, slot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if moved.Status != store.StatusOverridden {
		t.Fatalf("restored status = %q; want overridden (override must win)", moved.Status)
	}
	if moved.StartMS == nil || *moved.StartMS != start {
		t.Fatalf("restored start = %v; want the override %d", moved.StartMS, start)
	}

	// A skipped row without an override restores to the series default.
	plain := findBySlot(t, occs, "2026-12-08")
	if err := Skip(&plain, store.SkipReasonUser); err != nil {
		t.Fatalf("Skip plain: %v", err)
	}
	defaultSlot := Slot{Date: "2026-12-08", StartMS: time.Date(2026, 12, 8, 0, 0, 0, 0, cst).UnixMilli(),
		EndMS: time.Date(2026, 12, 9, 0, 0, 0, 0, cst).UnixMilli(), AllDay: true}
	if err := Restore(&plain, defaultSlot); err != nil {
		t.Fatalf("Restore plain: %v", err)
	}
	if plain.Status != store.StatusActive {
		t.Fatalf("plain restored status = %q; want active", plain.Status)
	}
	if plain.StartMS == nil || *plain.StartMS != defaultSlot.StartMS || !plain.AllDay {
		t.Fatalf("plain restored times = %v/%v allDay=%v; want series default", plain.StartMS, plain.EndMS, plain.AllDay)
	}

	// Restoring a non-skipped row is a programmer error, not silent success.
	active := plain
	if err := Restore(&active, defaultSlot); err == nil {
		t.Fatal("Restore on a non-skipped occurrence must fail")
	}
}

func TestOccurrenceStateResetToDefaultBecomesActive(t *testing.T) {
	occs := loadOccurrencesForStateTest(t)

	target := occs[0]
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, cst).UnixMilli()
	end := time.Date(2026, 12, 1, 10, 30, 0, 0, cst).UnixMilli()
	if err := Move(&target, start, end, false); err != nil {
		t.Fatalf("Move: %v", err)
	}
	slot := Slot{Date: "2026-12-01", StartMS: time.Date(2026, 12, 1, 0, 0, 0, 0, cst).UnixMilli(),
		EndMS: time.Date(2026, 12, 2, 0, 0, 0, 0, cst).UnixMilli(), AllDay: true}
	if err := ResetToDefault(&target, slot); err != nil {
		t.Fatalf("ResetToDefault: %v", err)
	}
	if target.Status != store.StatusActive {
		t.Fatalf("status = %q; dragging back to the default slot must become active", target.Status)
	}
	if target.OverrideStartMS != nil || target.OverrideEndMS != nil || target.OverrideAllDay {
		t.Fatalf("override fields not cleared: %+v", target)
	}
	if target.StartMS == nil || *target.StartMS != slot.StartMS || !target.AllDay {
		t.Fatalf("reset times = %v; want slot defaults", target.StartMS)
	}
}

func loadOccurrencesForStateTest(t *testing.T) []store.Occurrence {
	t.Helper()
	st := openStore(t)
	series := weeklyTuesday(t, st, "更新净值")
	if _, err := Materialize(context.Background(), st, series.ID, testNow()); err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	return loadOccurrences(t, st, series.ID)
}

func TestOccurrenceStateRuleChangeWarns(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	series := weeklyTuesday(t, st, "更新净值")
	if _, err := Materialize(ctx, st, series.ID, testNow()); err != nil {
		t.Fatalf("Materialize: %v", err)
	}

	occs := loadOccurrences(t, st, series.ID)
	moved := findBySlot(t, occs, "2026-12-01")
	if err := Move(&moved, time.Date(2026, 12, 1, 10, 0, 0, 0, cst).UnixMilli(),
		time.Date(2026, 12, 1, 10, 30, 0, 0, cst).UnixMilli(), false); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := st.SaveOccurrence(ctx, moved); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}
	skipped := findBySlot(t, occs, "2026-12-08")
	if err := Skip(&skipped, store.SkipReasonUser); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if err := st.SaveOccurrence(ctx, skipped); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}

	window := ComputeWindow(testNow(), cst)
	inWindow, err := store.ListOccurrencesInSlots(st.DB(), series.ID, window.StartDate, window.EndDateExclusive)
	if err != nil {
		t.Fatalf("ListOccurrencesInSlots: %v", err)
	}

	// Title-only change: no warning.
	titleOnly := series
	titleOnly.Title = "更新净值（新）"
	if w := RuleChangeWarnings(series, titleOnly, inWindow); len(w) != 0 {
		t.Fatalf("title-only change warned: %v", w)
	}

	// Rule change: must warn and mention both adjusted slots.
	changed := series
	changed.RRule = "FREQ=WEEKLY;INTERVAL=1;BYDAY=WE"
	warnings := RuleChangeWarnings(series, changed, inWindow)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v; want exactly 1", warnings)
	}
	for _, want := range []string{"2026-12-01", "2026-12-08", "已移动", "已跳过"} {
		if !strings.Contains(warnings[0], want) {
			t.Fatalf("warning %q does not mention %q", warnings[0], want)
		}
	}
}

func TestOccurrenceStateRuleChangeRebuildsWindow(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	series := weeklyTuesday(t, st, "更新净值")
	if _, err := Materialize(ctx, st, series.ID, testNow()); err != nil {
		t.Fatalf("Materialize: %v", err)
	}

	// Simulate a successful first push so the old rows own a remote resource.
	for _, o := range loadOccurrences(t, st, series.ID) {
		o.ICloudHref = "/cal/" + o.ICloudUID + ".ics"
		o.ETag = `"etag-` + o.SlotDate + `"`
		now := testNow().UnixMilli()
		o.SyncedAt = &now
		o.Dirty = false
		if err := st.SaveOccurrence(ctx, o); err != nil {
			t.Fatalf("SaveOccurrence: %v", err)
		}
	}

	changed := series
	changed.RRule = "FREQ=WEEKLY;INTERVAL=1;BYDAY=WE"
	if _, err := st.UpdateSeries(ctx, changed); err != nil {
		t.Fatalf("UpdateSeries: %v", err)
	}
	res, err := Materialize(ctx, st, series.ID, testNow())
	if err != nil {
		t.Fatalf("Materialize after rule change: %v", err)
	}
	if got := slotDates(loadOccurrences(t, st, series.ID)); strings.Join(got, ",") != "2026-12-02,2026-12-09" {
		t.Fatalf("slots after switching to Wednesday = %v; want 12-02, 12-09", got)
	}
	if res.Created != 2 || res.Deleted != 2 {
		t.Fatalf("rule change result = %+v; want 2 created, 2 deleted", res)
	}
	pending, err := st.ListPendingDeletes(ctx)
	if err != nil {
		t.Fatalf("ListPendingDeletes: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("pending deletes = %d; want 2 (old Tuesday events must be removed remotely)", len(pending))
	}
	for _, p := range pending {
		if !strings.HasPrefix(p.ICloudUID, "onelook-") || p.ICloudHref == "" {
			t.Fatalf("pending delete = %+v; want onelook UID with href", p)
		}
	}
}

func TestOccurrenceStateHistoryOutsideWindowUntouched(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	series := weeklyTuesday(t, st, "更新净值")

	// A historical row from before the window (2026-11-17 / 11-24).
	history := store.Occurrence{
		ID:         store.NewID(),
		SeriesID:   series.ID,
		SlotDate:   "2026-11-17",
		Status:     store.StatusActive,
		ICloudUID:  store.OccurrenceUID(series.ID, "2026-11-17"),
		ICloudHref: "/cal/history.ics",
		ETag:       `"hist"`,
		Dirty:      false,
	}
	old := time.Date(2026, 11, 17, 9, 0, 0, 0, cst).UnixMilli()
	history.StartMS = &old
	history.SyncedAt = &old
	if err := st.SaveOccurrence(ctx, history); err != nil {
		t.Fatalf("SaveOccurrence history: %v", err)
	}
	// A skipped historical row must survive too (no row deletion).
	skippedHist := history
	skippedHist.ID = store.NewID()
	skippedHist.SlotDate = "2026-11-24"
	skippedHist.ICloudUID = store.OccurrenceUID(series.ID, "2026-11-24")
	skippedHist.Status = store.StatusSkipped
	skippedHist.SkipReason = store.SkipReasonUser
	if err := st.SaveOccurrence(ctx, skippedHist); err != nil {
		t.Fatalf("SaveOccurrence skipped history: %v", err)
	}

	for i := 0; i < 2; i++ {
		if _, err := Materialize(ctx, st, series.ID, testNow()); err != nil {
			t.Fatalf("Materialize #%d: %v", i, err)
		}
	}

	occs := loadOccurrences(t, st, series.ID)
	if got := slotDates(occs); strings.Join(got, ",") != "2026-11-17,2026-11-24,2026-12-01,2026-12-08" {
		t.Fatalf("slots = %v; history rows must stay put", got)
	}
	stillThere := findBySlot(t, occs, "2026-11-17")
	if stillThere.Dirty || stillThere.ICloudHref != "/cal/history.ics" || stillThere.Status != store.StatusActive {
		t.Fatalf("history row was modified: %+v", stillThere)
	}
	if skipped := findBySlot(t, occs, "2026-11-24"); skipped.Status != store.StatusSkipped {
		t.Fatalf("historical skipped row status = %q; want skipped", skipped.Status)
	}
	if pending, err := st.ListPendingDeletes(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("pending deletes = %v, %v; history outside the window must not be deleted", pending, err)
	}
}
