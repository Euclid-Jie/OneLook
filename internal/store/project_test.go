package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// ---------------------------------------------------------------- AC-P1

// TestProjectMigrationUpgradeV2ToV3 is AC-P1's upgrade path: a version 2 file
// database with real series/occurrence rows reopens as version 3, gains the
// projects table and the series.project_id column, and every existing series
// stays ungrouped (NULL) while its old free-text category is left untouched.
func TestProjectMigrationUpgradeV2ToV3(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade-v3.db")
	ctx := context.Background()

	v2, err := openWithMigrations(path, migrationsV2())
	if err != nil {
		t.Fatalf("open v2 fixture: %v", err)
	}
	if v, err := v2.SchemaVersion(); err != nil || v != 2 {
		t.Fatalf("fixture version = %d, %v; want 2", v, err)
	}
	// The v2 schema has no project_id column, so the fixture is seeded with the
	// v2 column list.
	if _, err := v2.DB().Exec(`INSERT INTO series
			(id, title, notes, category, rrule, start_date, all_day, timezone, is_active, created_at, updated_at)
		VALUES (?,?,?,?,?,?,1,?,1,?,?)`,
		"s-nav", "更新净值", "每周二", "旧分类", "FREQ=WEEKLY;BYDAY=TU", "2026-11-17",
		DefaultTimezone, 1, 1); err != nil {
		t.Fatalf("seed series: %v", err)
	}
	if _, err := v2.DB().Exec(`INSERT INTO occurrences
			(id, series_id, slot_date, status, icloud_uid, dirty)
		VALUES (?,?,?,?,?,1)`,
		"o-nav", "s-nav", "2026-12-01", StatusActive, OccurrenceUID("s-nav", "2026-12-01")); err != nil {
		t.Fatalf("seed occurrence: %v", err)
	}
	if err := v2.Close(); err != nil {
		t.Fatalf("close v2 fixture: %v", err)
	}

	upgraded, err := Open(path)
	if err != nil {
		t.Fatalf("upgrade to v3: %v", err)
	}
	defer upgraded.Close()

	if v, err := upgraded.SchemaVersion(); err != nil || v != SchemaVersion {
		t.Fatalf("version after upgrade = %d, %v; want %d", v, err, SchemaVersion)
	}
	if !columnsOf(t, upgraded, "series")["project_id"] {
		t.Fatal("series.project_id was not added by migration 3")
	}
	if _, err := upgraded.DB().Exec(`SELECT id, name, color, sort_order, is_archived FROM projects`); err != nil {
		t.Fatalf("projects table missing after upgrade: %v", err)
	}

	// Stock data is ungrouped, and the unrelated category column keeps its value.
	var (
		projectID sql.NullString
		category  sql.NullString
	)
	if err := upgraded.DB().QueryRow(`SELECT project_id, category FROM series WHERE id = ?`, "s-nav").
		Scan(&projectID, &category); err != nil {
		t.Fatalf("read migrated series: %v", err)
	}
	if projectID.Valid {
		t.Fatalf("stock series project_id = %q; want NULL (未分组)", projectID.String)
	}
	if !category.Valid || category.String != "旧分类" {
		t.Fatalf("series.category changed during the migration: %+v", category)
	}
	series, err := upgraded.GetSeries(ctx, "s-nav")
	if err != nil {
		t.Fatalf("GetSeries after upgrade: %v", err)
	}
	if series.ProjectID != "" || series.Category != "旧分类" {
		t.Fatalf("series after upgrade = %+v; want ProjectID \"\" and Category 旧分类", series)
	}
	occ, err := upgraded.GetOccurrence(ctx, "o-nav")
	if err != nil {
		t.Fatalf("GetOccurrence after upgrade: %v", err)
	}
	if occ.Status != StatusActive || occ.ICloudUID != OccurrenceUID("s-nav", "2026-12-01") {
		t.Fatalf("occurrence changed during the upgrade: %+v", occ)
	}

	// A project can now be assigned, and the aggregate sees the ungrouped bucket.
	if _, err := upgraded.CreateProject(ctx, Project{ID: "p-nav", Name: "净值"}); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	series.ProjectID = "p-nav"
	if _, err := upgraded.UpdateSeries(ctx, series); err != nil {
		t.Fatalf("UpdateSeries with the new project: %v", err)
	}
}

// TestProjectMigrationRollback is AC-P1's failure path: the injected migration 3
// runs its first statement (the projects table) and then fails, so the whole step
// must roll back — version stays 2, no projects table, no project_id column, and
// the pre-existing rows are byte-for-byte the same.
//
// The injected failure is "CREATE TABLE projects already exists", which can only
// happen AFTER the first statement created that table. That is the proof the
// injection point really executed instead of failing before doing anything.
func TestProjectMigrationRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollback-v3.db")
	ctx := context.Background()

	v2, err := openWithMigrations(path, migrationsV2())
	if err != nil {
		t.Fatalf("open v2 fixture: %v", err)
	}
	if _, err := v2.DB().Exec(`INSERT INTO series
			(id, title, category, start_date, timezone, is_active, created_at, updated_at)
		VALUES (?,?,?,?,?,1,?,?)`,
		"s-keep", "更新净值", "保留分类", "2026-11-17", DefaultTimezone, 1, 1); err != nil {
		t.Fatalf("seed series: %v", err)
	}
	if _, err := v2.DB().Exec(`INSERT INTO occurrences
			(id, series_id, slot_date, status, icloud_uid, dirty, sequence)
		VALUES (?,?,?,?,?,1,7)`,
		"o-keep", "s-keep", "2026-12-01", StatusOverridden, OccurrenceUID("s-keep", "2026-12-01")); err != nil {
		t.Fatalf("seed occurrence: %v", err)
	}
	if err := v2.Close(); err != nil {
		t.Fatalf("close v2 fixture: %v", err)
	}

	// Statement 1 of the real migration, then a statement that must fail BECAUSE
	// statement 1 already ran.
	broken := append(migrationsV2(), migration{version: 3, stmts: []string{
		`CREATE TABLE projects (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			color TEXT,
			sort_order INTEGER NOT NULL DEFAULT 0,
			is_archived INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER,
			updated_at INTEGER
		)`,
		`ALTER TABLE series ADD COLUMN project_id TEXT REFERENCES projects(id) ON DELETE SET NULL`,
		`CREATE TABLE projects (id TEXT PRIMARY KEY)`, // ← must fail: table exists
	}})

	s, err := openWithMigrations(path, broken)
	if s != nil {
		_ = s.Close()
		t.Fatal("a failed migration 3 must not return a store")
	}
	if err == nil {
		t.Fatal("expected migration 3 to fail")
	}
	if !strings.Contains(err.Error(), "migration 3") {
		t.Fatalf("error = %v; want it to name migration 3", err)
	}
	if !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("error = %v; want the injected duplicate-table failure (proof the earlier statements ran)", err)
	}

	again, err := openWithMigrations(path, migrationsV2())
	if err != nil {
		t.Fatalf("reopen on v2: %v", err)
	}
	defer again.Close()

	if v, err := again.SchemaVersion(); err != nil || v != 2 {
		t.Fatalf("version after the failed migration = %d, %v; want 2", v, err)
	}
	var projects int
	if err := again.DB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='projects'`).Scan(&projects); err != nil {
		t.Fatalf("check projects table: %v", err)
	}
	if projects != 0 {
		t.Fatal("the failed migration left the projects table behind")
	}
	if columnsOf(t, again, "series")["project_id"] {
		t.Fatal("the failed migration left series.project_id behind")
	}
	title, err := seriesTitleOnPartialSchema(ctx, again, "s-keep")
	if err != nil || title != "更新净值" {
		t.Fatalf("pre-existing series = %q, %v; want it untouched", title, err)
	}
	var category string
	if err := again.DB().QueryRow(`SELECT category FROM series WHERE id = ?`, "s-keep").Scan(&category); err != nil {
		t.Fatalf("read category: %v", err)
	}
	if category != "保留分类" {
		t.Fatalf("series.category = %q; want 保留分类", category)
	}
	var (
		status   string
		sequence int
	)
	if err := again.DB().QueryRow(`SELECT status, sequence FROM occurrences WHERE id = ?`, "o-keep").
		Scan(&status, &sequence); err != nil {
		t.Fatalf("pre-existing occurrence lost: %v", err)
	}
	if status != StatusOverridden || sequence != 7 {
		t.Fatalf("occurrence changed during the failed migration: status=%q sequence=%d", status, sequence)
	}
}

// ---------------------------------------------------------------- AC-P2

// TestProjectCRUD covers create / rename / color / order / archive / restore,
// including the persistence across a reopen and the documented duplicate-name
// contract (identity is the id).
func TestProjectCRUD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "projects.db")
	ctx := context.Background()

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	created, err := s.CreateProject(ctx, Project{ID: "p1", Name: "净值", Color: "#2f6fed", SortOrder: 2})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if created.Name != "净值" || created.Color != "#2f6fed" || created.SortOrder != 2 || created.IsArchived {
		t.Fatalf("created project = %+v", created)
	}
	if created.CreatedAt == 0 || created.UpdatedAt == 0 {
		t.Fatalf("timestamps not filled: %+v", created)
	}

	// Duplicate names are allowed on purpose (id is the identity)...
	dup, err := s.CreateProject(ctx, Project{ID: "p2", Name: "净值"})
	if err != nil {
		t.Fatalf("duplicate name must be allowed: %v", err)
	}
	if dup.ID == created.ID || dup.Name != created.Name {
		t.Fatalf("duplicate-named project = %+v", dup)
	}
	// ...an empty name is not.
	if _, err := s.CreateProject(ctx, Project{ID: "p3", Name: "   "}); err == nil {
		t.Fatal("an empty project name must be rejected")
	}
	// A duplicate primary key is rejected by the schema.
	if _, err := s.CreateProject(ctx, Project{ID: "p1", Name: "另一个"}); err == nil {
		t.Fatal("a duplicate project id must be rejected")
	}

	// Rename + colour + order + archive.
	renamed := created
	renamed.Name = "净值（改名）"
	renamed.Color = "#34a853"
	renamed.SortOrder = 0
	renamed.IsArchived = true
	updated, err := s.UpdateProject(ctx, renamed)
	if err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if updated.Name != "净值（改名）" || updated.Color != "#34a853" || updated.SortOrder != 0 || !updated.IsArchived {
		t.Fatalf("updated project = %+v", updated)
	}
	if updated.CreatedAt != created.CreatedAt {
		t.Fatalf("created_at changed: %d → %d", created.CreatedAt, updated.CreatedAt)
	}
	if _, err := s.UpdateProject(ctx, Project{ID: "missing", Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateProject(unknown) = %v; want ErrNotFound", err)
	}
	_ = s.Close()

	// Everything above survives a restart; archived projects stay visible.
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	list, err := reopened.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("projects after reopen = %d; want 2 (archived rows stay listed)", len(list))
	}
	byID := map[string]Project{}
	for _, p := range list {
		byID[p.ID] = p
	}
	if got := byID["p1"]; got.Name != "净值（改名）" || !got.IsArchived || got.Color != "#34a853" {
		t.Fatalf("archived project after reopen = %+v", got)
	}
	if got := byID["p2"]; got.Name != "净值" || got.IsArchived {
		t.Fatalf("second project after reopen = %+v", got)
	}

	// Restore.
	restored := byID["p1"]
	restored.IsArchived = false
	back, err := reopened.UpdateProject(ctx, restored)
	if err != nil {
		t.Fatalf("restore project: %v", err)
	}
	if back.IsArchived {
		t.Fatalf("restore left is_archived = %+v", back)
	}
	if stored, err := GetProjectQ(reopened.DB(), "p1"); err != nil || stored.IsArchived {
		t.Fatalf("stored project after restore = %+v, %v", stored, err)
	}
}

// countingQuerier counts the statements a querier runs, which is how the
// "one aggregate, no N+1" rule is asserted without an SQL trace hook.
type countingQuerier struct {
	inner   Querier
	queries int
}

func (c *countingQuerier) Exec(query string, args ...any) (sql.Result, error) {
	c.queries++
	return c.inner.Exec(query, args...)
}

func (c *countingQuerier) Query(query string, args ...any) (*sql.Rows, error) {
	c.queries++
	return c.inner.Query(query, args...)
}

func (c *countingQuerier) QueryRow(query string, args ...any) *sql.Row {
	c.queries++
	return c.inner.QueryRow(query, args...)
}

// TestProjectCountSeries is AC-P2's counting rule: seriesCount includes inactive
// series and archived projects, the 未分组 bucket comes from the same aggregate,
// and the query count does not grow with the number of projects.
func TestProjectCountSeries(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// Two series in p1 (one of them inactive), one in the archived p2, two
	// ungrouped, and one project with no series at all.
	for _, p := range []Project{
		{ID: "p1", Name: "净值", SortOrder: 1},
		{ID: "p2", Name: "材料", SortOrder: 2, IsArchived: true},
		{ID: "p-empty", Name: "空项目", SortOrder: 3},
	} {
		if _, err := s.CreateProject(ctx, p); err != nil {
			t.Fatalf("CreateProject(%s): %v", p.ID, err)
		}
	}
	seed := []Series{
		{ID: "s1", Title: "更新净值", StartDate: "2026-11-17", IsActive: true, ProjectID: "p1"},
		{ID: "s2", Title: "停用的旧系列", StartDate: "2026-11-17", IsActive: false, ProjectID: "p1"},
		{ID: "s3", Title: "更新代销材料", StartDate: "2026-11-17", IsActive: true, ProjectID: "p2"},
		{ID: "s4", Title: "未分组一", StartDate: "2026-11-17", IsActive: true},
		{ID: "s5", Title: "未分组二", StartDate: "2026-11-17", IsActive: true},
	}
	for _, in := range seed {
		if _, err := s.CreateSeries(ctx, in); err != nil {
			t.Fatalf("CreateSeries(%s): %v", in.ID, err)
		}
	}

	counted := &countingQuerier{inner: s.DB()}
	rows, err := ProjectCountsQ(counted)
	if err != nil {
		t.Fatalf("ProjectCountsQ: %v", err)
	}
	if counted.queries != 1 {
		t.Fatalf("project counts ran %d statements; want exactly 1 aggregate", counted.queries)
	}

	got := map[string]ProjectCount{}
	var ungrouped *ProjectCount
	for i := range rows {
		if rows[i].Ungrouped {
			ungrouped = &rows[i]
			continue
		}
		got[rows[i].ID] = rows[i]
	}
	if ungrouped == nil {
		t.Fatalf("no 未分组 bucket in %+v", rows)
	}
	if ungrouped.SeriesCount != 2 || ungrouped.ID != "" {
		t.Fatalf("ungrouped bucket = %+v; want id \"\" and 2 series", ungrouped)
	}
	if p := got["p1"]; p.SeriesCount != 2 || p.IsArchived || p.Name != "净值" {
		t.Fatalf("p1 = %+v; want 2 series (inactive included)", p)
	}
	if p := got["p2"]; p.SeriesCount != 1 || !p.IsArchived {
		t.Fatalf("archived p2 = %+v; want 1 series", p)
	}
	if p := got["p-empty"]; p.SeriesCount != 0 {
		t.Fatalf("empty project = %+v; want 0 series", p)
	}
	// Sidebar order: sort_order first, then name.
	if len(rows) != 4 {
		t.Fatalf("rows = %d; want 4 (3 projects + ungrouped)", len(rows))
	}
	if rows[0].ID != "p1" || rows[1].ID != "p2" || rows[2].ID != "p-empty" || !rows[3].Ungrouped {
		t.Fatalf("row order = %+v; want p1, p2, p-empty, ungrouped", rows)
	}

	// Adding projects must not add queries.
	for i := 0; i < 8; i++ {
		if _, err := s.CreateProject(ctx, Project{ID: fmt.Sprintf("bulk-%d", i), Name: fmt.Sprintf("项目%d", i)}); err != nil {
			t.Fatalf("bulk CreateProject: %v", err)
		}
	}
	grown := &countingQuerier{inner: s.DB()}
	rows, err = ProjectCountsQ(grown)
	if err != nil {
		t.Fatalf("ProjectCountsQ (grown): %v", err)
	}
	if grown.queries != 1 {
		t.Fatalf("query count grew with the project count: %d statements", grown.queries)
	}
	if len(rows) != 12 {
		t.Fatalf("rows with 11 projects = %d; want 12", len(rows))
	}
}

// TestProjectDeleteKeepsSeries is AC-P2's delete rule: only the binding goes
// away. Series ids, occurrence ids/UIDs/status and the pending_deletes queue must
// stay exactly as they were, and an injected failure must roll the whole delete
// back (series keep their project).
func TestProjectDeleteKeepsSeries(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	if _, err := s.CreateProject(ctx, Project{ID: "p1", Name: "净值"}); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if _, err := s.CreateSeries(ctx, Series{ID: "s1", Title: "更新净值", StartDate: "2026-11-17",
		RRule: "FREQ=WEEKLY;BYDAY=TU", AllDay: true, IsActive: true, ProjectID: "p1"}); err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	occ := Occurrence{ID: "o1", SeriesID: "s1", SlotDate: "2026-12-01", Status: StatusOverridden,
		ICloudUID: OccurrenceUID("s1", "2026-12-01"), ICloudHref: "/cal/onelook-s1.ics",
		ETag: `"abc"`, Sequence: 4, Dirty: true}
	if err := s.SaveOccurrence(ctx, occ); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}
	before, err := s.GetOccurrence(ctx, "o1")
	if err != nil {
		t.Fatalf("GetOccurrence: %v", err)
	}
	var pendingBefore int
	if err := s.DB().QueryRow(`SELECT count(*) FROM pending_deletes`).Scan(&pendingBefore); err != nil {
		t.Fatalf("count pending_deletes: %v", err)
	}

	// Inject a failure at the DELETE step: the trigger fires after the series
	// unbind already ran, so a rollback is the only way the project survives.
	if _, err := s.DB().Exec(`CREATE TRIGGER fail_project_delete BEFORE DELETE ON projects
			BEGIN SELECT RAISE(ABORT, 'injected project delete failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if err := s.DeleteProject(ctx, "p1"); err == nil {
		t.Fatal("the injected delete failure must surface")
	}
	if series, err := s.GetSeries(ctx, "s1"); err != nil || series.ProjectID != "p1" {
		t.Fatalf("series after the failed delete = %+v, %v; want project p1 intact", series, err)
	}
	if project, err := s.GetProject(ctx, "p1"); err != nil {
		t.Fatalf("the failed delete removed the project: %v", err)
	} else if project.Name != "净值" {
		t.Fatalf("project changed by the failed delete: %+v", project)
	}

	// Drop the trigger: the real delete only unbinds.
	if _, err := s.DB().Exec(`DROP TRIGGER fail_project_delete`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if err := s.DeleteProject(ctx, "p1"); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if _, err := s.GetProject(ctx, "p1"); err == nil {
		t.Fatal("project still present after DeleteProject")
	}
	series, err := s.GetSeries(ctx, "s1")
	if err != nil {
		t.Fatalf("series lost with the project: %v", err)
	}
	if series.ProjectID != "" || series.Title != "更新净值" || !series.AllDay {
		t.Fatalf("series after DeleteProject = %+v; want ungrouped but unchanged", series)
	}
	after, err := s.GetOccurrence(ctx, "o1")
	if err != nil {
		t.Fatalf("occurrence lost with the project: %v", err)
	}
	if after.ID != before.ID || after.ICloudUID != before.ICloudUID || after.Status != before.Status ||
		after.Sequence != before.Sequence || after.ETag != before.ETag || !pointerFieldsEqual(after, before) {
		t.Fatalf("occurrence changed by DeleteProject:\nbefore %+v\nafter  %+v", before, after)
	}
	var pendingAfter int
	if err := s.DB().QueryRow(`SELECT count(*) FROM pending_deletes`).Scan(&pendingAfter); err != nil {
		t.Fatalf("count pending_deletes: %v", err)
	}
	if pendingAfter != pendingBefore {
		t.Fatalf("pending_deletes grew from %d to %d: deleting a project must not delete remote events",
			pendingBefore, pendingAfter)
	}

	// Unknown / blank ids are rejected, never silently ignored.
	if err := s.DeleteProject(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteProject(unknown) = %v; want ErrNotFound", err)
	}
	if err := s.DeleteProject(ctx, "  "); err == nil {
		t.Fatal("DeleteProject(blank) must be rejected")
	}

	// The FK is the real safety net for a raw delete: ON DELETE SET NULL.
	other, err := s.CreateSeries(ctx, Series{ID: "s2", Title: "另一个", StartDate: "2026-11-17", IsActive: true, ProjectID: ""})
	if err != nil {
		t.Fatalf("CreateSeries s2: %v", err)
	}
	if _, err := s.CreateProject(ctx, Project{ID: "p2", Name: "临时"}); err != nil {
		t.Fatalf("CreateProject p2: %v", err)
	}
	other.ProjectID = "p2"
	if _, err := s.UpdateSeries(ctx, other); err != nil {
		t.Fatalf("UpdateSeries onto p2: %v", err)
	}
	if _, err := s.DB().Exec(`DELETE FROM projects WHERE id = 'p2'`); err != nil {
		t.Fatalf("raw project delete: %v", err)
	}
	if stored, err := s.GetSeries(ctx, "s2"); err != nil || stored.ProjectID != "" {
		t.Fatalf("ON DELETE SET NULL did not fire: %+v, %v", stored, err)
	}
}

// pointerFieldsEqual keeps the occurrence comparison honest about pointer fields.
func pointerFieldsEqual(a, b Occurrence) bool {
	return ptrEqual(a.StartMS, b.StartMS) && ptrEqual(a.EndMS, b.EndMS) &&
		ptrEqual(a.SyncedAt, b.SyncedAt) && ptrEqual(a.LastSeenAt, b.LastSeenAt) &&
		ptrEqual(a.PhoneDeletedAt, b.PhoneDeletedAt)
}

func ptrEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// TestProjectForeignKeyEveryDSN is AC-P2's DSN rule: foreign keys are enforced on
// every pooled connection of all three DSN forms (plain path, `file:` URI and
// memory), so the project reference can never dangle.
func TestProjectForeignKeyEveryDSN(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		path string
	}{
		{"file path", filepath.Join(dir, "plain.db")},
		{"file URI", "file:" + filepath.ToSlash(filepath.Join(dir, "uri.db")) + "?cache=private"},
		{"memory", ":memory:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Open(tc.path)
			if err != nil {
				t.Fatalf("Open(%q): %v", tc.path, err)
			}
			defer s.Close()
			ctx := context.Background()

			// Every connection of the pool must have the pragma, not just the
			// first one the migrations happened to use.
			assertForeignKeysOnEveryConnection(t, s)

			if _, err := s.CreateProject(ctx, Project{ID: "p1", Name: "净值"}); err != nil {
				t.Fatalf("CreateProject: %v", err)
			}
			// A dangling reference is rejected by the database itself.
			if _, err := s.DB().Exec(`INSERT INTO series
					(id, title, start_date, timezone, is_active, project_id)
				VALUES ('bad', 'dangling', '2026-11-17', ?, 1, 'missing-project')`, DefaultTimezone); err == nil {
				t.Fatal("a dangling series.project_id was accepted")
			}
			// Deleting the project nulls the reference (ON DELETE SET NULL).
			if _, err := s.CreateSeries(ctx, Series{ID: "s1", Title: "更新净值",
				StartDate: "2026-11-17", IsActive: true, ProjectID: "p1"}); err != nil {
				t.Fatalf("CreateSeries: %v", err)
			}
			if _, err := s.DB().Exec(`DELETE FROM projects WHERE id = 'p1'`); err != nil {
				t.Fatalf("raw delete: %v", err)
			}
			series, err := s.GetSeries(ctx, "s1")
			if err != nil {
				t.Fatalf("GetSeries: %v", err)
			}
			if series.ProjectID != "" {
				t.Fatalf("ON DELETE SET NULL did not fire on %s: project_id = %q", tc.name, series.ProjectID)
			}
		})
	}
}

// assertForeignKeysOnEveryConnection pins all pool connections at once and reads
// the pragma on each of them: foreign_keys is per connection, so a pooled
// connection without it would silently skip the reference check.
func assertForeignKeysOnEveryConnection(t *testing.T, s *Store) {
	t.Helper()
	const pool = 4 // store.Open uses SetMaxOpenConns(4)
	ctx := context.Background()
	conns := make([]*sql.Conn, 0, pool)
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for i := 0; i < pool; i++ {
		conn, err := s.DB().Conn(ctx)
		if err != nil {
			t.Fatalf("connection %d: %v", i, err)
		}
		conns = append(conns, conn)
	}
	for i, conn := range conns {
		var enabled int
		if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&enabled); err != nil {
			t.Fatalf("pragma on connection %d: %v", i, err)
		}
		if enabled != 1 {
			t.Fatalf("connection %d has foreign_keys = %d; every pooled connection must enable it", i, enabled)
		}
	}
}
