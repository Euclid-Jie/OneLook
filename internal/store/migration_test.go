package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestMigrationRollbackOnFailure proves that a failing migration leaves BOTH
// the schema and schema_version untouched. It reproduces the upgrade scenario: the
// FIRST ALTER of migration 2 applies, the SECOND one fails, and the whole step
// must roll back to version 1 with neither column and data untouched.
func TestMigrationRollbackOnFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migrate.db")

	// Baseline: version 1 only, with data that must survive the failed upgrade.
	base, err := openWithMigrations(path, migrationsV1())
	if err != nil {
		t.Fatalf("baseline open: %v", err)
	}
	ctx := context.Background()
	if v, err := base.SchemaVersion(); err != nil || v != 1 {
		t.Fatalf("baseline version = %d, %v; want 1", v, err)
	}
	// A v1 fixture has no project_id column yet, so the seed goes through raw SQL.
	if _, err := base.DB().Exec(`INSERT INTO series
			(id, title, start_date, timezone, is_active, created_at, updated_at)
		VALUES (?,?,?,?,1,?,?)`,
		"keep", "保留", "2026-11-17", DefaultTimezone, 1, 1); err != nil {
		t.Fatalf("seed series: %v", err)
	}
	// The v1 schema has no phone_deleted_at column: seed through raw SQL so the
	// fixture stays valid before the upgrade.
	if _, err := base.DB().Exec(`INSERT INTO occurrences
			(id, series_id, slot_date, status, icloud_uid, dirty)
		VALUES (?,?,?,?,?,1)`,
		"occ-keep", "keep", "2026-12-01", StatusActive, OccurrenceUID("keep", "2026-12-01")); err != nil {
		t.Fatalf("seed occurrence: %v", err)
	}
	if err := base.Close(); err != nil {
		t.Fatalf("close baseline: %v", err)
	}

	// Migration 2 with a broken SECOND ALTER: the first column is created, then
	// the step fails and must be rolled back as a whole.
	broken := append(migrationsV1(), migration{version: 2, stmts: []string{
		`ALTER TABLE occurrences ADD COLUMN phone_deleted_at INTEGER`,
		`ALTER TABLE sync_state ADD COLUMN`,
	}})

	// Opening with the broken migration list must fail...
	s, err := openWithMigrations(path, broken)
	if err == nil {
		_ = s.Close()
		t.Fatal("expected migration 2 to fail")
	}
	if s != nil {
		t.Fatal("failed open must not return a store")
	}
	if !strings.Contains(err.Error(), "migration 2") {
		t.Fatalf("error = %v; want it to name migration 2", err)
	}

	// ...and reopen clean (version 1 migrations only) must show no trace of it.
	again, err := openWithMigrations(path, migrationsV1())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer again.Close()

	if v, err := again.SchemaVersion(); err != nil || v != 1 {
		t.Fatalf("version after failed migration = %d, %v; want 1", v, err)
	}
	if columnsOf(t, again, "occurrences")["phone_deleted_at"] {
		t.Fatal("the first ALTER of the failed migration was not rolled back")
	}
	if columnsOf(t, again, "sync_state")["sync_token"] {
		t.Fatal("the second ALTER of the failed migration left a column behind")
	}
	seriesTitle, err := seriesTitleOnPartialSchema(ctx, again, "keep")
	if err != nil {
		t.Fatalf("pre-existing series lost after failed migration: %v", err)
	}
	if seriesTitle != "保留" {
		t.Fatalf("pre-existing series changed: title = %q", seriesTitle)
	}
	// The store queries read the v2 column list, so a v1 database is verified with
	// raw SQL: the row must still be there with the values it had.
	var (
		slot   string
		status string
	)
	if err := again.DB().QueryRow(`SELECT slot_date, status FROM occurrences WHERE id = ?`, "occ-keep").
		Scan(&slot, &status); err != nil {
		t.Fatalf("pre-existing occurrence lost after failed migration: %v", err)
	}
	if slot != "2026-12-01" || status != StatusActive {
		t.Fatalf("pre-existing occurrence changed: slot=%q status=%q", slot, status)
	}
}

// TestMigrationV2AddsColumnsAndKeepsData is the upgrade path: a version 1
// database with real rows upgrades to version 2, gains both columns, and every
// existing occurrence keeps phone_deleted_at NULL.
func TestMigrationV2AddsColumnsAndKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	ctx := context.Background()

	v1, err := openWithMigrations(path, migrationsV1())
	if err != nil {
		t.Fatalf("open v1: %v", err)
	}
	if _, err := v1.DB().Exec(`INSERT INTO series
			(id, title, rrule, start_date, all_day, timezone, is_active, created_at, updated_at)
		VALUES (?,?,?,?,1,?,1,?,?)`,
		"s1", "更新净值", "FREQ=WEEKLY;BYDAY=TU", "2026-11-17", DefaultTimezone, 1, 1); err != nil {
		t.Fatalf("seed series: %v", err)
	}
	// A v1 fixture: the v2/v3 column lists do not exist yet.
	if v, _ := v1.SchemaVersion(); v != 1 {
		t.Fatalf("fixture version = %d; want 1", v)
	}
	if _, err := v1.DB().Exec(`INSERT INTO occurrences
			(id, series_id, slot_date, status, icloud_uid, dirty)
		VALUES (?,?,?,?,?,1)`,
		"o1", "s1", "2026-12-01", StatusActive, OccurrenceUID("s1", "2026-12-01")); err != nil {
		t.Fatalf("seed occurrence: %v", err)
	}
	if err := v1.Close(); err != nil {
		t.Fatalf("close v1: %v", err)
	}

	upgraded, err := openWithMigrations(path, migrationsV2())
	if err != nil {
		t.Fatalf("upgrade to v2: %v", err)
	}
	defer upgraded.Close()
	if v, err := upgraded.SchemaVersion(); err != nil || v != 2 {
		t.Fatalf("version after upgrade = %d, %v; want 2", v, err)
	}
	if !columnsOf(t, upgraded, "occurrences")["phone_deleted_at"] {
		t.Fatal("occurrences.phone_deleted_at was not added")
	}
	if !columnsOf(t, upgraded, "sync_state")["sync_token"] {
		t.Fatal("sync_state.sync_token was not added")
	}

	// Existing rows are untouched and phone_deleted_at stays NULL.
	occ, err := upgraded.GetOccurrence(ctx, "o1")
	if err != nil {
		t.Fatalf("GetOccurrence after upgrade: %v", err)
	}
	if occ.PhoneDeletedAt != nil {
		t.Fatalf("existing occurrence phone_deleted_at = %v; want NULL", *occ.PhoneDeletedAt)
	}
	if occ.Status != StatusActive || !occ.Dirty || occ.SlotDate != "2026-12-01" {
		t.Fatalf("existing occurrence changed during the upgrade: %+v", occ)
	}
	var nonNull int
	if err := upgraded.DB().QueryRow(
		`SELECT count(*) FROM occurrences WHERE phone_deleted_at IS NOT NULL`).Scan(&nonNull); err != nil {
		t.Fatalf("count phone_deleted_at: %v", err)
	}
	if nonNull != 0 {
		t.Fatalf("rows with phone_deleted_at = %d; stock data must stay NULL", nonNull)
	}
}

// migrationsV1 returns the schema-1 prefix of the migration list.
func migrationsV1() []migration {
	return migrationsUpTo(1)
}

// migrationsV2 returns the schema-2 prefix of the migration list, so the v1→v2
// step can still be tested without also running the v3 projects migration.
func migrationsV2() []migration {
	return migrationsUpTo(2)
}

// TestMigrationV6AddsFeedValidators is the ICS-subscription upgrade path: a
// version 5 database gains the two feed validator columns, every existing
// calendar keeps NULL (no CalDAV calendar has a feed), and its rows survive.
func TestMigrationV6AddsFeedValidators(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.db")
	ctx := context.Background()

	v5, err := openWithMigrations(path, migrationsUpTo(5))
	if err != nil {
		t.Fatalf("open v5: %v", err)
	}
	if v, err := v5.SchemaVersion(); err != nil || v != 5 {
		t.Fatalf("fixture version = %d, %v; want 5", v, err)
	}
	if _, err := v5.DB().Exec(`INSERT INTO calendars (id, source, url, display_name, is_read, is_write)
		VALUES (?,?,?,?,1,0)`, "cal-1", SourceWeCom, "https://caldav.wecom.example/calendar/1/", "企微"); err != nil {
		t.Fatalf("seed calendar: %v", err)
	}
	if err := v5.Close(); err != nil {
		t.Fatalf("close v5: %v", err)
	}

	upgraded, err := openWithMigrations(path, migrations)
	if err != nil {
		t.Fatalf("upgrade to v6: %v", err)
	}
	defer upgraded.Close()

	if v, err := upgraded.SchemaVersion(); err != nil || v != SchemaVersion {
		t.Fatalf("version after upgrade = %d, %v; want %d", v, err, SchemaVersion)
	}
	columns := columnsOf(t, upgraded, "calendars")
	for _, column := range []string{"feed_etag", "feed_last_modified"} {
		if !columns[column] {
			t.Fatalf("calendars.%s was not added by migration 6", column)
		}
	}
	var nonNull int
	if err := upgraded.DB().QueryRow(
		`SELECT count(*) FROM calendars WHERE feed_etag IS NOT NULL OR feed_last_modified IS NOT NULL`).
		Scan(&nonNull); err != nil {
		t.Fatalf("count feed validators: %v", err)
	}
	if nonNull != 0 {
		t.Fatalf("rows with a feed validator = %d; stock calendars must stay NULL", nonNull)
	}

	cals, err := upgraded.ListCalendars(ctx)
	if err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	if len(cals) != 1 || cals[0].DisplayName != "企微" || !cals[0].IsRead || cals[0].FeedETag != "" {
		t.Fatalf("calendar after upgrade = %+v", cals)
	}
}

func migrationsUpTo(version int) []migration {
	out := make([]migration, 0, version)
	for _, m := range migrations {
		if m.version <= version {
			out = append(out, m)
		}
	}
	return out
}

// seriesTitleOnPartialSchema reads one series title with raw SQL, so a fixture
// can be verified while the database is still on an older schema revision.
func seriesTitleOnPartialSchema(ctx context.Context, s *Store, id string) (string, error) {
	var title string
	err := s.DB().QueryRowContext(ctx, `SELECT title FROM series WHERE id = ?`, id).Scan(&title)
	return title, err
}

// TestMigrationIdempotentOnRestart proves repeated startup does not re-run or
// damage anything.
func TestMigrationIdempotentOnRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idempotent.db")
	for i := 0; i < 3; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if v, err := s.SchemaVersion(); err != nil || v != SchemaVersion {
			t.Fatalf("open %d version = %d, %v", i, v, err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
	}
}

// TestMigrationStepsAreOrdered guards the append-only contract of the list.
func TestMigrationStepsAreOrdered(t *testing.T) {
	prev := 0
	for _, m := range migrations {
		if m.version != prev+1 {
			t.Fatalf("migration versions must be contiguous from 1, got %d after %d", m.version, prev)
		}
		prev = m.version
	}
	if last := migrations[len(migrations)-1].version; last != SchemaVersion {
		t.Fatalf("last migration version = %d, SchemaVersion = %d", last, SchemaVersion)
	}
}
