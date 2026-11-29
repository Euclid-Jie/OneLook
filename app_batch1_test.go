package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"onelook/internal/secret"
	"onelook/internal/store"
)

// newBindingTestApp opens a throw-away store wired like startup (minus window,
// tray, network and autostart).
func newBindingTestApp(t *testing.T) *App {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &App{st: st, vault: secret.NewMemory(), logger: secret.NewLogger(nil)}
}

func shanghai(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	return loc
}

// TestSelectedExternalCalendars is AC-8 at the binding level: one cache holds an
// unselected calendar, a selected read-only calendar and the write calendar;
// GetOccurrences shows only the selected one, toggling the selection takes
// effect without any sync, and local occurrences are always there.
func TestSelectedExternalCalendars(t *testing.T) {
	app := newBindingTestApp(t)
	ctx := context.Background()
	loc := shanghai(t)
	now := time.Now().In(loc)
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	from, to := dayStart.UnixMilli(), dayStart.AddDate(0, 0, 2).UnixMilli()

	calendars := []store.Calendar{
		{ID: "cal-unselected", Source: store.SourceWeCom, URL: "https://wecom.example/a/", DisplayName: "未选"},
		{ID: "cal-selected", Source: store.SourceICloud, URL: "https://icloud.example/b/", DisplayName: "work", IsRead: true},
		{ID: "cal-write", Source: store.SourceICloud, URL: "https://icloud.example/sp-sync/", DisplayName: "Sp Sync", IsWrite: true},
	}
	for _, cal := range calendars {
		if err := app.st.UpsertCalendar(ctx, cal); err != nil {
			t.Fatalf("register %s: %v", cal.ID, err)
		}
		start := dayStart.Add(time.Hour).UnixMilli()
		end := dayStart.Add(2 * time.Hour).UnixMilli()
		err := app.st.WithTx(ctx, func(tx *sql.Tx) error {
			return store.UpsertExternalEventTx(tx, store.ExternalEvent{
				CalendarID: cal.ID, UID: "uid-" + cal.ID, Summary: cal.DisplayName,
				StartMS: &start, EndMS: &end, FetchedAt: now.UnixMilli(),
			})
		})
		if err != nil {
			t.Fatalf("cache event of %s: %v", cal.ID, err)
		}
	}

	created, err := app.CreateSeries(SeriesRequest{
		Title: "本地计划", RRule: "FREQ=DAILY;INTERVAL=1",
		StartDate: dayStart.Format("2006-01-02"), DefaultTime: "08:00",
		DurationMinutes: 30, Timezone: "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}

	counts := func() (local, external int, calendars []string) {
		views, err := app.GetOccurrences(from, to)
		if err != nil {
			t.Fatalf("GetOccurrences: %v", err)
		}
		for _, v := range views {
			if v.Source == "local" {
				local++
				continue
			}
			external++
			calendars = append(calendars, v.CalendarID)
		}
		return local, external, calendars
	}

	local, external, visible := counts()
	if local != 2 {
		t.Fatalf("local occurrences = %d; want 2 (they are always shown)", local)
	}
	if external != 1 || visible[0] != "cal-selected" {
		t.Fatalf("external occurrences = %v; want only cal-selected", visible)
	}
	for _, id := range visible {
		if id == "cal-write" {
			t.Fatal("the write calendar (Sp Sync) must never be a display source")
		}
	}

	// Ticking the unselected calendar must work with no sync at all: the cache
	// already holds its rows, so SaveSettings alone flips the view.
	if err := app.SaveSettings(Settings{ReadCalendarIDs: []string{"cal-unselected", "cal-selected"}}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if _, external, visible = counts(); external != 2 {
		t.Fatalf("after ticking, external occurrences = %v; want 2 (no sync needed)", visible)
	}

	// Unticking hides it again, and the cache row survives.
	if err := app.SaveSettings(Settings{ReadCalendarIDs: []string{"cal-selected"}}); err != nil {
		t.Fatalf("SaveSettings(untick): %v", err)
	}
	if _, external, visible = counts(); external != 1 || visible[0] != "cal-selected" {
		t.Fatalf("after unticking, external occurrences = %v; want only cal-selected", visible)
	}
	if n, err := app.st.CountExternalEvents(ctx, "cal-unselected"); err != nil || n != 1 {
		t.Fatalf("cache rows of the unticked calendar = %d, %v; the filter must not delete them", n, err)
	}

	// The local rows never depend on the selection.
	occs, err := app.st.ListOccurrencesBySeries(ctx, created.ID)
	if err != nil {
		t.Fatalf("ListOccurrencesBySeries: %v", err)
	}
	if len(occs) < 2 {
		t.Fatalf("local occurrences = %d; the materialized window must stay intact", len(occs))
	}
	for _, o := range occs {
		if o.Status != store.StatusActive {
			t.Fatalf("local occurrence %s status = %q; the calendar filter must not touch them", o.SlotDate, o.Status)
		}
	}
}

// TestSkippedList is AC-1: a skipped occurrence stays hidden from the week view
// but shows up in the dedicated list with its reason and phone-deletion stamp,
// and restoring clears the phone bookkeeping and the stale remote link.
func TestSkippedList(t *testing.T) {
	app := newBindingTestApp(t)
	loc := shanghai(t)
	now := time.Now().In(loc)
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	from, to := dayStart.UnixMilli(), dayStart.AddDate(0, 0, 2).UnixMilli()

	created, err := app.CreateSeries(SeriesRequest{
		Title: "更新净值", RRule: "FREQ=DAILY;INTERVAL=1",
		StartDate: dayStart.Format("2006-01-02"), DefaultTime: "09:00",
		DurationMinutes: 30, Timezone: "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	views, err := app.GetOccurrences(from, to)
	if err != nil {
		t.Fatalf("GetOccurrences: %v", err)
	}
	if len(views) != 2 {
		t.Fatalf("occurrences = %d; want 2", len(views))
	}
	target := views[0]

	// Nothing skipped yet: the list is empty, not nil.
	if list, err := app.GetSkippedOccurrences(from, to); err != nil || len(list) != 0 {
		t.Fatalf("empty skipped list = %+v, %v; want an empty slice", list, err)
	}

	if err := app.SkipOccurrence(target.ID); err != nil {
		t.Fatalf("SkipOccurrence: %v", err)
	}
	views, err = app.GetOccurrences(from, to)
	if err != nil {
		t.Fatalf("GetOccurrences(after skip): %v", err)
	}
	if len(views) != 1 {
		t.Fatalf("week view after skip = %d rows; a skipped occurrence stays hidden", len(views))
	}
	list, err := app.GetSkippedOccurrences(from, to)
	if err != nil {
		t.Fatalf("GetSkippedOccurrences: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("skipped list = %d rows; want 1", len(list))
	}
	if list[0].ID != target.ID || list[0].Status != store.StatusSkipped {
		t.Fatalf("skipped row = %+v; want %s/skipped", list[0], target.ID)
	}
	if list[0].SkipReason != store.SkipReasonUser {
		t.Fatalf("skipReason = %q; want %q", list[0].SkipReason, store.SkipReasonUser)
	}
	if list[0].PhoneDeletedAt != 0 {
		t.Fatalf("phoneDeletedAt = %d; a user skip is not a phone deletion", list[0].PhoneDeletedAt)
	}

	// A phone deletion carries its timestamp into the view.
	phoneDeletedAt := now.UnixMilli() - 60000
	err = app.st.WithTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE occurrences SET skip_reason = ?, phone_deleted_at = ?,
			icloud_href = ?, etag = ? WHERE id = ?`,
			store.SkipReasonPhoneDeleted, phoneDeletedAt, "https://icloud.example/x.ics", `"stale"`, target.ID)
		return err
	})
	if err != nil {
		t.Fatalf("simulate phone deletion: %v", err)
	}
	list, err = app.GetSkippedOccurrences(from, to)
	if err != nil {
		t.Fatalf("GetSkippedOccurrences(phone): %v", err)
	}
	if len(list) != 1 || list[0].PhoneDeletedAt != phoneDeletedAt || list[0].SkipReason != store.SkipReasonPhoneDeleted {
		t.Fatalf("phone-deleted row = %+v; want phoneDeletedAt %d", list, phoneDeletedAt)
	}

	// Restore: same row comes back, the phone bookkeeping and the stale remote
	// link are gone so the next PUT is a safe create under the same UID.
	restored, err := app.RestoreOccurrence(target.ID)
	if err != nil {
		t.Fatalf("RestoreOccurrence: %v", err)
	}
	if restored.Status != store.StatusActive || restored.PhoneDeletedAt != 0 {
		t.Fatalf("restored view = %+v; want active with phoneDeletedAt 0", restored)
	}
	row, err := app.st.GetOccurrence(context.Background(), target.ID)
	if err != nil {
		t.Fatalf("GetOccurrence: %v", err)
	}
	if row.PhoneDeletedAt != nil {
		t.Fatalf("phone_deleted_at = %d after restore; want NULL", *row.PhoneDeletedAt)
	}
	if row.ICloudHref != "" || row.ETag != "" {
		t.Fatalf("stale remote link survived the restore: href=%q etag=%q", row.ICloudHref, row.ETag)
	}
	if row.ICloudUID != store.OccurrenceUID(created.ID, target.SlotDate) {
		t.Fatalf("restore changed the UID to %q; it must stay stable", row.ICloudUID)
	}
	if !row.Dirty {
		t.Fatal("a restored occurrence must be dirty so the next round writes it")
	}
	if list, err = app.GetSkippedOccurrences(from, to); err != nil || len(list) != 0 {
		t.Fatalf("skipped list after restore = %+v, %v; want empty", list, err)
	}
	if views, err = app.GetOccurrences(from, to); err != nil || len(views) != 2 {
		t.Fatalf("week view after restore = %d, %v; want 2", len(views), err)
	}
}

// TestBindingInputMatrix is AC-9's input half: nil stores, empty collections and
// illegal ranges must be answered deterministically instead of panicking.
func TestBindingInputMatrix(t *testing.T) {
	empty := &App{}
	cases := []struct {
		name string
		app  *App
		from int64
		to   int64
	}{
		{"nil-store", empty, 0, 1},
		{"zero-range", newBindingTestApp(t), 0, 0},
		{"inverted-range", newBindingTestApp(t), 1_700_000_000_000, 1_600_000_000_000},
		{"negative-range", newBindingTestApp(t), -5, -10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if views, err := tc.app.GetSkippedOccurrences(tc.from, tc.to); err == nil {
				t.Fatalf("GetSkippedOccurrences(%d,%d) = %+v; want an error", tc.from, tc.to, views)
			}
			if _, err := tc.app.GetOccurrences(tc.from, tc.to); err == nil {
				t.Fatalf("GetOccurrences(%d,%d) must share the same range rule", tc.from, tc.to)
			}
		})
	}

	// An empty but legal range is a valid query, not an error.
	app := newBindingTestApp(t)
	views, err := app.GetSkippedOccurrences(1_700_000_000_000, 1_700_000_000_001)
	if err != nil {
		t.Fatalf("empty legal range: %v", err)
	}
	if views == nil || len(views) != 0 {
		t.Fatalf("empty legal range = %+v; want an empty non-nil slice", views)
	}

	// A nil store must fail the import instead of touching anything.
	if _, err := empty.ImportSPRules(); err == nil {
		t.Fatal("ImportSPRules without a store must fail")
	}
}
