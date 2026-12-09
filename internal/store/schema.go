// Package store owns the OneLook SQLite schema, its versioned migrations and
// all persistence for series / occurrences / external cache.
//
// Schema version 1 is the base schema. Everything the app considers
// authoritative lives here; the iCloud calendar is only a projection of it.
package store

// SchemaVersion is the schema revision this build expects.
const SchemaVersion = 6

// schemaVersionKey is the settings row holding the applied schema version.
const schemaVersionKey = "schema_version"

// migration is one ordered, transactional schema step.
type migration struct {
	version int
	stmts   []string
}

// migrations must stay append-only. Version 2 appended phone_deleted_at and
// sync_token instead of editing version 1.
var migrations = []migration{
	{
		version: 1,
		stmts: []string{
			// ---------------------------------------------------------------
			// Non-sensitive configuration only. Passwords never land here:
			// they are stored through internal/secret (DPAPI).
			// ---------------------------------------------------------------
			`CREATE TABLE settings (
				key TEXT PRIMARY KEY,
				value TEXT
			)`,

			// ---------------------------------------------------------------
			// Registered calendars. is_write is a single-row invariant,
			// enforced by ux_calendars_single_write below.
			// ---------------------------------------------------------------
			`CREATE TABLE calendars (
				id TEXT PRIMARY KEY,
				source TEXT NOT NULL,
				url TEXT NOT NULL,
				display_name TEXT,
				color TEXT,
				is_read INTEGER NOT NULL DEFAULT 0,
				is_write INTEGER NOT NULL DEFAULT 0,
				last_sync_at INTEGER,
				last_error TEXT
			)`,
			`CREATE UNIQUE INDEX ux_calendars_single_write
				ON calendars(is_write) WHERE is_write = 1`,
			`CREATE UNIQUE INDEX ux_calendars_source_url
				ON calendars(source, url)`,

			// ---------------------------------------------------------------
			// Read-only external cache (WeCom + iCloud non-write calendars).
			// recurrence_id is nullable, but SQLite treats NULLs as distinct in
			// UNIQUE constraints, so identity is ALSO covered by the coalescing
			// expression index: without it every refresh would insert a new row
			// for master events (recurrence_id IS NULL).
			// ---------------------------------------------------------------
			`CREATE TABLE external_events (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				calendar_id TEXT NOT NULL,
				uid TEXT NOT NULL,
				recurrence_id TEXT,
				summary TEXT,
				description TEXT,
				location TEXT,
				start_ms INTEGER,
				end_ms INTEGER,
				all_day INTEGER,
				rrule TEXT,
				etag TEXT,
				raw_ics TEXT,
				fetched_at INTEGER,
				UNIQUE(calendar_id, uid, recurrence_id)
			)`,
			`CREATE UNIQUE INDEX ux_external_events_identity
				ON external_events(calendar_id, uid, COALESCE(recurrence_id, ''))`,
			`CREATE INDEX ix_external_events_calendar_start
				ON external_events(calendar_id, start_ms)`,

			// ---------------------------------------------------------------
			// Local plan series (recurring or one-off when rrule = '').
			// ---------------------------------------------------------------
			`CREATE TABLE series (
				id TEXT PRIMARY KEY,
				title TEXT NOT NULL,
				notes TEXT,
				category TEXT,
				rrule TEXT,
				start_date TEXT NOT NULL,
				default_time TEXT,
				default_duration_minutes INTEGER,
				all_day INTEGER NOT NULL DEFAULT 0,
				timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
				is_active INTEGER NOT NULL DEFAULT 1,
				created_at INTEGER,
				updated_at INTEGER
			)`,

			// ---------------------------------------------------------------
			// Materialized occurrences. Local rows are the source of truth.
			// slot_date is the recurrence slot, never the moved date.
			// ---------------------------------------------------------------
			`CREATE TABLE occurrences (
				id TEXT PRIMARY KEY,
				series_id TEXT NOT NULL,
				slot_date TEXT NOT NULL,
				start_ms INTEGER,
				end_ms INTEGER,
				all_day INTEGER,
				status TEXT NOT NULL,
				override_start_ms INTEGER,
				override_end_ms INTEGER,
				override_all_day INTEGER,
				icloud_uid TEXT NOT NULL,
				icloud_href TEXT,
				etag TEXT,
				sequence INTEGER NOT NULL DEFAULT 0,
				fingerprint TEXT,
				dirty INTEGER NOT NULL DEFAULT 1,
				synced_at INTEGER,
				last_seen_at INTEGER,
				skip_reason TEXT,
				UNIQUE(series_id, slot_date)
			)`,
			`CREATE INDEX ix_occurrences_series ON occurrences(series_id)`,
			`CREATE INDEX ix_occurrences_dirty ON occurrences(dirty)`,

			// ---------------------------------------------------------------
			// Remote deletes that still owe an iCloud DELETE.
			// ---------------------------------------------------------------
			`CREATE TABLE pending_deletes (
				icloud_uid TEXT PRIMARY KEY,
				icloud_href TEXT,
				etag TEXT,
				retry_count INTEGER NOT NULL DEFAULT 0,
				created_at INTEGER
			)`,

			// ---------------------------------------------------------------
			// Per-calendar sync bookkeeping.
			// ---------------------------------------------------------------
			`CREATE TABLE sync_state (
				calendar_id TEXT PRIMARY KEY,
				last_sync_at INTEGER,
				last_error TEXT
			)`,

			`CREATE INDEX ix_pending_deletes_created ON pending_deletes(created_at)`,
		},
	},
	{
		// Read-back support. Both columns land in the SAME transaction as the
		// version bump: a failure leaves version 1 and no column behind.
		version: 2,
		stmts: []string{
			// Set when the phone deleted the iCloud event (skip_reason =
			// 'phone_deleted'). Existing rows stay NULL (never phone-deleted).
			`ALTER TABLE occurrences ADD COLUMN phone_deleted_at INTEGER`,
			// Reserved for sync-collection; this build keeps it NULL (full
			// enumeration every round).
			`ALTER TABLE sync_state ADD COLUMN sync_token TEXT`,
		},
	},
	{
		// User-approved scope extension: 「项目」 grouping (方案 A). A project is a
		// local label over series; it never reaches iCloud and never touches
		// occurrences, so existing series simply stay ungrouped (project_id NULL).
		// The old free-text series.category is NOT reused and keeps its values.
		//
		// ADD COLUMN with REFERENCES is legal in SQLite because the new column
		// defaults to NULL and foreign_keys is enabled per connection (see
		// dsnFor); the FK is therefore real: a dangling project_id is rejected and
		// deleting a project nulls its series (backstop for DeleteProjectTx).
		version: 3,
		stmts: []string{
			`CREATE TABLE projects (
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				color TEXT,
				sort_order INTEGER NOT NULL DEFAULT 0,
				is_archived INTEGER NOT NULL DEFAULT 0,
				created_at INTEGER,
				updated_at INTEGER
			)`,
			`CREATE INDEX ix_projects_order ON projects(is_archived, sort_order, name)`,
			`ALTER TABLE series ADD COLUMN project_id TEXT REFERENCES projects(id) ON DELETE SET NULL`,
			`CREATE INDEX ix_series_project ON series(project_id)`,
		},
	},
	{
		// User-chosen calendar colour. It lives in its own column so a discovery
		// round (which refreshes calendars.color from the server) can never
		// overwrite the choice; an empty value means "follow the server".
		version: 4,
		stmts: []string{
			`ALTER TABLE calendars ADD COLUMN color_override TEXT`,
		},
	},
	{
		// Incremental fetch: store the DAV href of every cached resource so a
		// later round can reuse the body when the listing's ETag is unchanged.
		// WeCom only returns hrefs, so this is what keeps its per-event GETs from
		// dominating every sync round.
		version: 5,
		stmts: []string{
			`ALTER TABLE external_events ADD COLUMN href TEXT`,
			`CREATE INDEX ix_external_events_href ON external_events(calendar_id, href)`,
		},
	},
	{
		// ICS subscriptions: the validators of the FEED itself (per-event ETags live
		// in external_events.etag). Storing them lets the next round send
		// If-None-Match / If-Modified-Since and pay one 304 instead of downloading,
		// parsing and re-writing a whole holiday calendar.
		version: 6,
		stmts: []string{
			`ALTER TABLE calendars ADD COLUMN feed_etag TEXT`,
			`ALTER TABLE calendars ADD COLUMN feed_last_modified TEXT`,
		},
	},
}

// schemaTables lists every table the current schema version must provide.
var schemaTables = []string{
	"settings",
	"calendars",
	"external_events",
	"series",
	"occurrences",
	"pending_deletes",
	"sync_state",
	"projects",
}

// occurrenceStatuses are the only legal occurrence.status values.
var occurrenceStatuses = []string{
	StatusActive,
	StatusOverridden,
	StatusSkipped,
	StatusDeleted,
}

// Occurrence status values.
const (
	StatusActive     = "active"
	StatusOverridden = "overridden"
	StatusSkipped    = "skipped"
	StatusDeleted    = "deleted"
)

// Skip reasons.
const (
	// SkipReasonUser is a skip the user asked for in the week view.
	SkipReasonUser = "user"
	// SkipReasonPhoneDeleted is a skip OneLook detected on the phone.
	SkipReasonPhoneDeleted = "phone_deleted"
)
