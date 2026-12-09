package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"onelook/internal/ics"
	"onelook/internal/secret"
	"onelook/internal/store"
)

// TestAllDayOverrideSnapsToWholeDay pins the invariant the ICS writer relies on:
// an all-day occurrence is a whole-date range (DTEND exclusive). A 30-minute
// payload flagged all-day used to be stored verbatim and then failed the whole
// sync round with "all-day DTEND (X) must be after DTSTART (X)".
func TestAllDayOverrideSnapsToWholeDay(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	app := &App{st: st, vault: secret.NewMemory(), logger: secret.NewLogger(nil)}

	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	now := time.Now().In(loc)
	today := now.Format("2006-01-02")
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	created, err := app.CreateSeries(SeriesRequest{
		Title:     "月度复盘",
		RRule:     "FREQ=DAILY;INTERVAL=1",
		StartDate: today,
		AllDay:    true,
		Timezone:  "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	occurrences, err := app.GetOccurrences(dayStart.UnixMilli(), dayStart.AddDate(0, 0, 2).UnixMilli())
	if err != nil {
		t.Fatalf("GetOccurrences: %v", err)
	}
	if len(occurrences) == 0 {
		t.Fatal("no occurrence to override")
	}
	target := occurrences[0]

	// 13:00-13:30 flagged all-day: less than a day, mid-day start.
	payload := dayStart.Add(13 * time.Hour)
	moved, err := app.OverrideOccurrence(target.ID, OverrideRequest{
		StartMS: payload.UnixMilli(),
		EndMS:   payload.Add(30 * time.Minute).UnixMilli(),
		AllDay:  true,
	})
	if err != nil {
		t.Fatalf("OverrideOccurrence: %v", err)
	}
	wantStart := dayStart.UnixMilli()
	wantEnd := dayStart.AddDate(0, 0, 1).UnixMilli()
	if moved.StartMS != wantStart || moved.EndMS != wantEnd {
		t.Fatalf("all-day override = %d..%d; want local midnight..next midnight %d..%d",
			moved.StartMS, moved.EndMS, wantStart, wantEnd)
	}
	if !moved.AllDay {
		t.Fatal("the override must stay all-day")
	}

	// The stored row is exactly what the sync builds from: it must survive Build.
	row, err := st.GetOccurrence(context.Background(), target.ID)
	if err != nil {
		t.Fatalf("GetOccurrence: %v", err)
	}
	if row.StartMS == nil || row.EndMS == nil {
		t.Fatal("stored occurrence has no start/end")
	}
	body, err := ics.Build(ics.BuildInput{
		UID:     row.ICloudUID,
		Summary: created.Title,
		AllDay:  row.AllDay,
		Start:   time.UnixMilli(*row.StartMS),
		End:     time.UnixMilli(*row.EndMS),
		Zone:    loc,
	})
	if err != nil {
		t.Fatalf("ics.Build rejected the stored all-day row: %v", err)
	}
	startLine := "DTSTART;VALUE=DATE:" + dayStart.Format("20060102")
	endLine := "DTEND;VALUE=DATE:" + dayStart.AddDate(0, 0, 1).Format("20060102")
	if !strings.Contains(body, startLine) || !strings.Contains(body, endLine) {
		t.Fatalf("ICS body lacks %q/%q:\n%s", startLine, endLine, body)
	}
}

// TestOccurrenceBindingsRoundTrip exercises the occurrence bindings the week
// view calls: GetOccurrences -> OverrideOccurrence -> ResetOccurrence, plus
// GetSeries (the "编辑整个系列" dialog). No network, no CalDAV.
func TestOccurrenceBindingsRoundTrip(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	app := &App{st: st, vault: secret.NewMemory(), logger: secret.NewLogger(nil)}

	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	now := time.Now().In(loc)
	today := now.Format("2006-01-02")
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	created, err := app.CreateSeries(SeriesRequest{
		Title:           "更新净值",
		RRule:           "FREQ=DAILY;INTERVAL=1",
		StartDate:       today,
		DefaultTime:     "09:00",
		DurationMinutes: 30,
		Timezone:        "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	if created.ID == "" {
		t.Fatal("CreateSeries returned no id")
	}
	if len(created.Preview) != 3 {
		t.Fatalf("preview rows = %d; want the next 3 occurrences", len(created.Preview))
	}

	occurrences, err := app.GetOccurrences(dayStart.UnixMilli(), dayStart.AddDate(0, 0, 2).UnixMilli())
	if err != nil {
		t.Fatalf("GetOccurrences: %v", err)
	}
	if len(occurrences) != 2 {
		t.Fatalf("occurrences = %d; want 2 days of a daily rule", len(occurrences))
	}
	target := occurrences[0]
	if target.DefaultStartMS == 0 || target.DefaultEndMS == 0 {
		t.Fatal("OccurrenceView is missing the series default times the drag-back check needs")
	}
	if target.DefaultStartMS != target.StartMS {
		t.Fatalf("a fresh occurrence must sit on its default; start=%d default=%d",
			target.StartMS, target.DefaultStartMS)
	}

	// Move it: status becomes overridden, the slot date and default stay put.
	movedStart := dayStart.Add(14 * time.Hour)
	moved, err := app.OverrideOccurrence(target.ID, OverrideRequest{
		StartMS: movedStart.UnixMilli(),
		EndMS:   movedStart.Add(30 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("OverrideOccurrence: %v", err)
	}
	if moved.Status != store.StatusOverridden {
		t.Fatalf("status after a move = %q; want %q", moved.Status, store.StatusOverridden)
	}
	if moved.StartMS != movedStart.UnixMilli() || moved.SlotDate != target.SlotDate {
		t.Fatalf("a move must keep the slot date (%s) but change the time", target.SlotDate)
	}
	if moved.DefaultStartMS != target.DefaultStartMS {
		t.Fatal("a move must not change the series default")
	}

	// Drag it back: ResetOccurrence returns it to active on the default slot.
	reset, err := app.ResetOccurrence(target.ID)
	if err != nil {
		t.Fatalf("ResetOccurrence: %v", err)
	}
	if reset.Status != store.StatusActive {
		t.Fatalf("status after a reset = %q; want %q", reset.Status, store.StatusActive)
	}
	if reset.StartMS != target.DefaultStartMS || reset.EndMS != target.DefaultEndMS {
		t.Fatalf("reset times = %d..%d; want the series default %d..%d",
			reset.StartMS, reset.EndMS, target.DefaultStartMS, target.DefaultEndMS)
	}
	if reset.AllDay != target.AllDay {
		t.Fatalf("reset all-day = %v; want %v", reset.AllDay, target.AllDay)
	}

	// GetSeries feeds the "编辑整个系列" dialog.
	series, err := app.GetSeries(created.ID)
	if err != nil {
		t.Fatalf("GetSeries: %v", err)
	}
	if series.RRule != "FREQ=DAILY;INTERVAL=1" || series.Title != "更新净值" {
		t.Fatalf("GetSeries = %+v; want the stored definition", series)
	}
	if len(series.Preview) != 3 {
		t.Fatalf("GetSeries preview rows = %d; want 3", len(series.Preview))
	}
	if _, err := app.GetSeries("does-not-exist"); err == nil {
		t.Fatal("GetSeries must report an unknown id")
	}

	// A skipped occurrence is hidden from the week view and comes back on restore.
	if err := app.SkipOccurrence(target.ID); err != nil {
		t.Fatalf("SkipOccurrence: %v", err)
	}
	visible, err := app.GetOccurrences(dayStart.UnixMilli(), dayStart.AddDate(0, 0, 2).UnixMilli())
	if err != nil {
		t.Fatalf("GetOccurrences(after skip): %v", err)
	}
	if len(visible) != 1 {
		t.Fatalf("occurrences after skip = %d; want 1", len(visible))
	}
	if _, err := app.RestoreOccurrence(target.ID); err != nil {
		t.Fatalf("RestoreOccurrence: %v", err)
	}
	visible, err = app.GetOccurrences(dayStart.UnixMilli(), dayStart.AddDate(0, 0, 2).UnixMilli())
	if err != nil {
		t.Fatalf("GetOccurrences(after restore): %v", err)
	}
	if len(visible) != 2 {
		t.Fatalf("occurrences after restore = %d; want 2", len(visible))
	}
}
