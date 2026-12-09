package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func columnsOf(t *testing.T, s *Store, table string) map[string]bool {
	t.Helper()
	rows, err := s.DB().Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatalf("pragma_table_info(%s): %v", table, err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan column: %v", err)
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("columns rows: %v", err)
	}
	return out
}

func TestSchemaVersionAndTables(t *testing.T) {
	s := openTestStore(t)

	if v, err := s.SchemaVersion(); err != nil || v != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, %v; want %d, nil", v, err, SchemaVersion)
	}

	var names []string
	rows, err := s.DB().Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan table: %v", err)
		}
		names = append(names, n)
	}
	want := append([]string(nil), schemaTables...)
	sort.Strings(want)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tables = %v; want %v", names, want)
	}

	// Every table of the schema (plus the v3 projects table) must carry its
	// documented columns.
	expected := map[string][]string{
		"settings":        {"key", "value"},
		"calendars":       {"id", "source", "url", "display_name", "color", "color_override", "is_read", "is_write", "last_sync_at", "last_error", "feed_etag", "feed_last_modified"},
		"external_events": {"id", "calendar_id", "uid", "recurrence_id", "summary", "description", "location", "start_ms", "end_ms", "all_day", "rrule", "etag", "href", "raw_ics", "fetched_at"},
		"series":          {"id", "title", "notes", "category", "project_id", "rrule", "start_date", "default_time", "default_duration_minutes", "all_day", "timezone", "is_active", "created_at", "updated_at"},
		"projects":        {"id", "name", "color", "sort_order", "is_archived", "created_at", "updated_at"},
		"occurrences": {"id", "series_id", "slot_date", "start_ms", "end_ms", "all_day", "status",
			"override_start_ms", "override_end_ms", "override_all_day", "icloud_uid", "icloud_href",
			"etag", "sequence", "fingerprint", "dirty", "synced_at", "last_seen_at", "skip_reason",
			"phone_deleted_at"},
		"pending_deletes": {"icloud_uid", "icloud_href", "etag", "retry_count", "created_at"},
		"sync_state":      {"calendar_id", "last_sync_at", "last_error", "sync_token"},
	}
	for table, cols := range expected {
		have := columnsOf(t, s, table)
		for _, c := range cols {
			if !have[c] {
				t.Errorf("%s is missing column %q (have %v)", table, c, sortedKeys(have))
			}
		}
	}

	// Schema version 2: the two migration columns exist.
	if !columnsOf(t, s, "occurrences")["phone_deleted_at"] {
		t.Error("occurrences.phone_deleted_at is missing after migration 2")
	}
	if !columnsOf(t, s, "sync_state")["sync_token"] {
		t.Error("sync_state.sync_token is missing after migration 2")
	}

	// Schema version 3: projects + the series.project_id reference. The column
	// must carry the ON DELETE SET NULL foreign key, not just a plain TEXT.
	if !columnsOf(t, s, "series")["project_id"] {
		t.Error("series.project_id is missing after migration 3")
	}
	var ddl string
	if err := s.DB().QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='series'`).Scan(&ddl); err != nil {
		t.Fatalf("read series DDL: %v", err)
	}
	if !strings.Contains(ddl, "REFERENCES projects(id) ON DELETE SET NULL") {
		t.Fatalf("series.project_id has no ON DELETE SET NULL foreign key:\n%s", ddl)
	}
	if v, err := s.SchemaVersion(); err != nil || v != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, %v; want %d", v, err, SchemaVersion)
	}

	// Schema version 4: the user's calendar-colour override.
	if !columnsOf(t, s, "calendars")["color_override"] {
		t.Error("calendars.color_override is missing after migration 4")
	}
	// Schema version 5: the cached DAV href used by the incremental fetch.
	if !columnsOf(t, s, "external_events")["href"] {
		t.Error("external_events.href is missing after migration 5")
	}
	// Schema version 6: the HTTP validators of a subscribed ICS feed. They live on
	// the calendars row (one feed = one resource), not on external_events.
	calendarsColumns := columnsOf(t, s, "calendars")
	for _, column := range []string{"feed_etag", "feed_last_modified"} {
		if !calendarsColumns[column] {
			t.Errorf("calendars.%s is missing after migration 6", column)
		}
	}
}

func TestSchemaUniqueConstraints(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// occurrences: UNIQUE(series_id, slot_date)
	occ := Occurrence{ID: "o1", SeriesID: "s1", SlotDate: "2026-12-01", Status: StatusActive,
		ICloudUID: OccurrenceUID("s1", "2026-12-01"), Dirty: true}
	if err := s.SaveOccurrence(ctx, occ); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}
	dup := occ
	dup.ID = "o2"
	dup.ICloudUID = "another"
	if err := s.SaveOccurrence(ctx, dup); err == nil {
		t.Fatal("expected UNIQUE(series_id, slot_date) violation, got nil")
	}

	// external_events: the NULL recurrence_id of master events must still dedupe.
	now := int64(1_700_000_000_000)
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		return UpsertExternalEventTx(tx, ExternalEvent{
			CalendarID: "cal", UID: "evt-1", Summary: "first", FetchedAt: now})
	})
	if err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	err = s.WithTx(ctx, func(tx *sql.Tx) error {
		return UpsertExternalEventTx(tx, ExternalEvent{
			CalendarID: "cal", UID: "evt-1", Summary: "second", FetchedAt: now + 1})
	})
	if err != nil {
		t.Fatalf("second upsert (NULL recurrence_id): %v", err)
	}
	if n, err := s.CountExternalEvents(ctx, "cal"); err != nil || n != 1 {
		t.Fatalf("external_events rows = %d, %v; want 1 (NULL recurrence_id must not duplicate)", n, err)
	}
	var summary string
	if err := s.DB().QueryRow(`SELECT summary FROM external_events WHERE calendar_id='cal'`).Scan(&summary); err != nil {
		t.Fatalf("read summary: %v", err)
	}
	if summary != "second" {
		t.Fatalf("summary = %q; want the latest upsert to win", summary)
	}

	// A real RECURRENCE-ID must be a distinct row from the master.
	err = s.WithTx(ctx, func(tx *sql.Tx) error {
		return UpsertExternalEventTx(tx, ExternalEvent{
			CalendarID: "cal", UID: "evt-1", RecurrenceID: "2026-12-01T00:00:00Z",
			Summary: "override", FetchedAt: now + 2})
	})
	if err != nil {
		t.Fatalf("recurrence override upsert: %v", err)
	}
	if n, err := s.CountExternalEvents(ctx, "cal"); err != nil || n != 2 {
		t.Fatalf("rows after recurrence override = %d, %v; want 2", n, err)
	}

	// calendars: at most one write calendar.
	if err := s.UpsertCalendar(ctx, Calendar{ID: "c1", Source: SourceICloud, URL: "https://x/1", IsWrite: true}); err != nil {
		t.Fatalf("upsert calendar c1: %v", err)
	}
	if err := s.UpsertCalendar(ctx, Calendar{ID: "c2", Source: SourceICloud, URL: "https://x/2", IsWrite: true}); err == nil {
		t.Fatal("expected single-write-calendar invariant violation, got nil")
	}
}

func TestSchemaReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "onelook.db")

	first, err := Open(path)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	ctx := context.Background()
	series := Series{ID: "s1", Title: "更新净值", RRule: "FREQ=WEEKLY;BYDAY=TU",
		StartDate: "2026-11-17", AllDay: true, IsActive: true}
	if _, err := first.CreateSeries(ctx, series); err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	if err := first.SaveOccurrence(ctx, Occurrence{ID: "o1", SeriesID: "s1", SlotDate: "2026-12-01",
		Status: StatusActive, ICloudUID: OccurrenceUID("s1", "2026-12-01"), Dirty: true}); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Restart twice: migrations must be a no-op and data untouched.
	for i := 0; i < 2; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("reopen %d: %v", i, err)
		}
		if v, err := s.SchemaVersion(); err != nil || v != SchemaVersion {
			t.Fatalf("reopen %d version = %d, %v", i, v, err)
		}
		list, err := s.ListSeries(ctx)
		if err != nil {
			t.Fatalf("reopen %d ListSeries: %v", i, err)
		}
		if len(list) != 1 || list[0].Title != "更新净值" || list[0].RRule != "FREQ=WEEKLY;BYDAY=TU" {
			t.Fatalf("reopen %d series = %+v", i, list)
		}
		occs, err := s.ListOccurrencesBySeries(ctx, "s1")
		if err != nil || len(occs) != 1 {
			t.Fatalf("reopen %d occurrences = %d, %v", i, len(occs), err)
		}
		_ = s.Close()
	}
}

func TestSchemaOccurrenceStatusDomain(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, st := range occurrenceStatuses {
		o := Occurrence{ID: "id-" + st, SeriesID: "s-" + st, SlotDate: "2026-12-01",
			Status: st, ICloudUID: "u-" + st}
		if err := s.SaveOccurrence(ctx, o); err != nil {
			t.Fatalf("status %q rejected: %v", st, err)
		}
	}
	if got := strings.Join(occurrenceStatuses, ","); got != "active,overridden,skipped,deleted" {
		t.Fatalf("status list = %q; the state machine depends on this order/labels", got)
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
