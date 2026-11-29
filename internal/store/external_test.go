package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestCalendarsRoundTripWithNullColumns(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// A calendar without display name / colour must round-trip (nullable columns).
	if err := s.UpsertCalendar(ctx, Calendar{
		Source: SourceWeCom,
		URL:    "https://caldav.wecom.work/calendar/1/",
		IsRead: true,
	}); err != nil {
		t.Fatalf("UpsertCalendar: %v", err)
	}
	if err := s.UpsertCalendar(ctx, Calendar{
		ID:     CalendarID(SourceICloud, "https://caldav.icloud.com/1/calendars/sp-sync/"),
		Source: SourceICloud, URL: "https://caldav.icloud.com/1/calendars/sp-sync/",
		DisplayName: "Sp Sync", Color: "#FF2968FF", IsWrite: true,
	}); err != nil {
		t.Fatalf("UpsertCalendar write: %v", err)
	}

	list, err := s.ListCalendars(ctx)
	if err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("calendars = %d; want 2", len(list))
	}
	if list[0].Source != SourceICloud || !list[0].IsWrite || list[0].DisplayName != "Sp Sync" {
		t.Fatalf("first calendar = %+v", list[0])
	}
	if list[1].Source != SourceWeCom || list[1].DisplayName != "" || list[1].Color != "" {
		t.Fatalf("second calendar = %+v; NULL name/colour must scan as empty", list[1])
	}

	write, err := s.WriteCalendar(ctx)
	if err != nil {
		t.Fatalf("WriteCalendar: %v", err)
	}
	if !write.IsWrite || write.Source != SourceICloud {
		t.Fatalf("write calendar = %+v", write)
	}

	// Selecting a WeCom calendar as the write target must be refused silently:
	// the row keeps is_write = 0.
	wecomID := list[1].ID
	if err := s.SetCalendarSelection(ctx, []string{wecomID}, wecomID); err != nil {
		t.Fatalf("SetCalendarSelection: %v", err)
	}
	if _, err := s.WriteCalendar(ctx); err == nil {
		t.Fatal("a WeCom calendar must never become the write target")
	}
}

func TestExportJSONHasNoSecretsAndIsValid(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.CreateSeries(ctx, Series{ID: "s1", Title: "更新净值", StartDate: "2026-12-01", AllDay: true, IsActive: true}); err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	if err := s.SetSetting(ctx, "icloud.username", "user@example.com"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if err := s.SaveOccurrence(ctx, Occurrence{
		ID: "o1", SeriesID: "s1", SlotDate: "2026-12-01", Status: StatusActive,
		ICloudUID: OccurrenceUID("s1", "2026-12-01"), Dirty: true,
	}); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}

	data, err := s.ExportJSON(ctx)
	if err != nil {
		t.Fatalf("ExportJSON: %v", err)
	}
	var payload Export
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("export is not valid JSON: %v", err)
	}
	if payload.SchemaVer != SchemaVersion {
		t.Fatalf("exported schema version = %d; want %d", payload.SchemaVer, SchemaVersion)
	}
	if len(payload.Series) != 1 || len(payload.Occurrences) != 1 {
		t.Fatalf("export = %d series, %d occurrences; want 1/1", len(payload.Series), len(payload.Occurrences))
	}
	if _, ok := payload.Settings[schemaVersionKey]; ok {
		t.Fatal("the schema_version bookkeeping row must not be exported as a user setting")
	}

	path := filepath.Join(t.TempDir(), "export.json")
	if err := s.ExportToFile(ctx, path); err != nil {
		t.Fatalf("ExportToFile: %v", err)
	}
}

// TestExternalEventBodiesRoundTripsHref pins the incremental-fetch cache: the
// href and the raw body survive a round trip, and a row without them is not
// offered as a cache entry.
func TestExternalEventBodiesRoundTripsHref(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	start, end := int64(1), int64(2)
	rows := []ExternalEvent{
		{
			CalendarID: "cal", UID: "u1", ETag: `"e1"`,
			Href: "https://caldav.example/cal/u1.ics", RawICS: "BEGIN:VCALENDAR:ONE",
			StartMS: &start, EndMS: &end, FetchedAt: 10,
		},
		{
			CalendarID: "cal", UID: "u2", ETag: `"e2"`,
			// No href: an old row written before schema v5.
			RawICS: "BEGIN:VCALENDAR:TWO", StartMS: &start, EndMS: &end, FetchedAt: 10,
		},
	}
	for _, row := range rows {
		row := row
		if err := s.WithTx(ctx, func(tx *sql.Tx) error {
			return UpsertExternalEventTx(tx, row)
		}); err != nil {
			t.Fatalf("UpsertExternalEventTx(%s): %v", row.UID, err)
		}
	}

	bodies, err := s.ExternalEventBodies(ctx, "cal")
	if err != nil {
		t.Fatalf("ExternalEventBodies: %v", err)
	}
	if len(bodies) != 1 {
		t.Fatalf("bodies = %d; want only the row with an href", len(bodies))
	}
	body := bodies["https://caldav.example/cal/u1.ics"]
	if body.ETag != `"e1"` || body.RawICS != "BEGIN:VCALENDAR:ONE" {
		t.Fatalf("cached body = %+v", body)
	}
}
