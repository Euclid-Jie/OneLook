package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// seedSubscription registers one ICS feed and one cached event under it.
func seedSubscription(t *testing.T, s *Store) Calendar {
	t.Helper()
	ctx := context.Background()
	cal := Calendar{
		ID:          CalendarID(SourceICS, "https://feeds.example.com/holidays.ics"),
		Source:      SourceICS,
		URL:         "https://feeds.example.com/holidays.ics",
		DisplayName: "节假日",
		IsRead:      true,
	}
	if err := s.UpsertCalendar(ctx, cal); err != nil {
		t.Fatalf("UpsertCalendar: %v", err)
	}
	start := int64(1_764_000_000_000)
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		return UpsertExternalEventTx(tx, ExternalEvent{
			CalendarID: cal.ID, UID: "holiday-1", Summary: "元旦",
			StartMS: &start, EndMS: &start, AllDay: true, FetchedAt: start,
		})
	})
	if err != nil {
		t.Fatalf("seed cached event: %v", err)
	}
	return cal
}

func TestCalendarFeedStateRoundTrip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	cal := seedSubscription(t, s)

	if err := s.SetCalendarFeedState(ctx, cal.ID, `"v1"`, "Thu, 01 Jan 2026 00:00:00 GMT"); err != nil {
		t.Fatalf("SetCalendarFeedState: %v", err)
	}
	reloaded := mustCalendar(t, s, cal.ID)
	if reloaded.FeedETag != `"v1"` || reloaded.FeedLastModified != "Thu, 01 Jan 2026 00:00:00 GMT" {
		t.Fatalf("validators = %q / %q; want them stored", reloaded.FeedETag, reloaded.FeedLastModified)
	}

	// Re-registering the feed (the user edits its name) must not wipe the
	// validators: discovery-style upserts only touch the descriptive columns.
	reloaded.DisplayName = "节假日（新）"
	if err := s.UpsertCalendar(ctx, reloaded); err != nil {
		t.Fatalf("second UpsertCalendar: %v", err)
	}
	again := mustCalendar(t, s, cal.ID)
	if again.FeedETag != `"v1"` {
		t.Fatalf("feed_etag = %q; an upsert must keep the validators", again.FeedETag)
	}
	if again.DisplayName != "节假日（新）" {
		t.Fatalf("display_name = %q; the new name must win", again.DisplayName)
	}

	// Clearing the colour override must not disturb them either.
	if err := s.SetCalendarColor(ctx, cal.ID, "#2f6fed"); err != nil {
		t.Fatalf("SetCalendarColor: %v", err)
	}
	if got := mustCalendar(t, s, cal.ID); got.ColorOverride != "#2f6fed" || got.FeedETag != `"v1"` {
		t.Fatalf("calendar = %+v; the override and the validator are independent", got)
	}
}

func TestDeleteCalendarDropsCacheAndState(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	cal := seedSubscription(t, s)
	if err := s.SetCalendarFeedState(ctx, cal.ID, `"v1"`, ""); err != nil {
		t.Fatalf("SetCalendarFeedState: %v", err)
	}
	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		return SetSyncStateTx(tx, SyncState{CalendarID: cal.ID})
	}); err != nil {
		t.Fatalf("SetSyncStateTx: %v", err)
	}

	if err := s.DeleteCalendar(ctx, cal.ID); err != nil {
		t.Fatalf("DeleteCalendar: %v", err)
	}
	if _, err := s.ListCalendars(ctx); err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	if n, err := s.CountExternalEvents(ctx, cal.ID); err != nil || n != 0 {
		t.Fatalf("cached events = %d, %v; want 0", n, err)
	}
	var rows int
	if err := s.DB().QueryRow(`SELECT count(*) FROM sync_state WHERE calendar_id = ?`, cal.ID).
		Scan(&rows); err != nil {
		t.Fatalf("count sync_state: %v", err)
	}
	if rows != 0 {
		t.Fatalf("sync_state rows = %d; want 0", rows)
	}

	// Deleting twice is a not-found, not a silent success.
	if err := s.DeleteCalendar(ctx, cal.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteCalendar = %v; want ErrNotFound", err)
	}
}

// TestDeleteCalendarRefusesWriteTarget: the write calendar is the projection
// target of the local plans, so its registration can never be deleted here.
func TestDeleteCalendarRefusesWriteTarget(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	write := Calendar{
		ID:     CalendarID(SourceICloud, "https://caldav.icloud.com/1/calendars/sp-sync/"),
		Source: SourceICloud, URL: "https://caldav.icloud.com/1/calendars/sp-sync/",
		DisplayName: "Sp Sync", IsWrite: true,
	}
	if err := s.UpsertCalendar(ctx, write); err != nil {
		t.Fatalf("UpsertCalendar: %v", err)
	}
	if err := s.DeleteCalendar(ctx, write.ID); !errors.Is(err, ErrWriteTarget) {
		t.Fatalf("DeleteCalendar(write) = %v; want ErrWriteTarget", err)
	}
	if got := mustCalendar(t, s, write.ID); !got.IsWrite {
		t.Fatalf("write calendar = %+v; it must still exist", got)
	}
}

// mustCalendar loads one registration or fails the test.
func mustCalendar(t *testing.T, s *Store, id string) Calendar {
	t.Helper()
	list, err := s.ListCalendars(context.Background())
	if err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	for _, cal := range list {
		if cal.ID == id {
			return cal
		}
	}
	t.Fatalf("calendar %q not found", id)
	return Calendar{}
}
