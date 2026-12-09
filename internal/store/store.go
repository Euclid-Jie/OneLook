package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned for lookups that must exist.
var ErrNotFound = errors.New("store: not found")

// ErrWriteTarget is returned when an operation would damage the single iCloud
// write calendar (deleting its registration, for instance).
var ErrWriteTarget = errors.New("store: calendar is the write target")

// Store is the single SQLite handle used by the UI and the sync worker.
//
// Reads may run concurrently; every write goes through WithTx which serialises
// writers with writeMu.
type Store struct {
	db      *sql.DB
	path    string
	writeMu sync.Mutex
}

// Open opens (creating if needed) the database at path and applies pending
// migrations. ":memory:" gives an isolated in-memory database for tests.
func Open(path string) (*Store, error) {
	return openWithMigrations(path, migrations)
}

// openWithMigrations is the testable form of Open: it allows injecting a
// failing/partial migration list.
func openWithMigrations(path string, migs []migration) (*Store, error) {
	dsn, err := dsnFor(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	// A small pool: SQLite + WAL likes few connections, and the sync worker
	// holds a single write transaction at a time.
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping %s: %w", path, err)
	}
	if _, err := applyMigrations(db, migs); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, path: path}, nil
}

// sqlitePragmas are applied by the driver to EVERY pooled connection. SQLite
// keeps foreign key enforcement in connection state, not in the database file,
// so the pragma must travel in the DSN: the schema v3 projects foreign key
// (series.project_id → projects.id) only works when every connection has it.
const sqlitePragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"

// dsnFor turns a path, a `file:` DSN or ":memory:" into a DSN that carries the
// connection pragmas — every form, including the one a caller supplied.
func dsnFor(path string) (string, error) {
	switch {
	case path == ":memory:":
		// A bare ":memory:" hands every pooled connection its OWN database; the
		// shared-cache URI keeps the whole pool on one database.
		return withForeignKeys(appendDSNParams("file::memory:?cache=shared", sqlitePragmas)), nil
	case strings.HasPrefix(path, "file:"):
		return withForeignKeys(appendDSNParams(path, sqlitePragmas)), nil
	case path == "":
		return "", errors.New("store: empty database path")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("store: create data dir: %w", err)
		}
	}
	// forward slashes keep the URI valid on Windows.
	return withForeignKeys(appendDSNParams("file:"+filepath.ToSlash(path), sqlitePragmas)), nil
}

// appendDSNParams appends `key=value` parameters to a `file:` DSN without
// breaking the query it may already carry.
func appendDSNParams(dsn string, params ...string) string {
	if len(params) == 0 {
		return dsn
	}
	separator := "?"
	switch {
	case strings.HasSuffix(dsn, "?") || strings.HasSuffix(dsn, "&"):
		separator = ""
	case strings.Contains(dsn, "?"):
		separator = "&"
	}
	return dsn + separator + strings.Join(params, "&")
}

// withForeignKeys guarantees the foreign_keys pragma is part of the DSN, also
// when the caller supplied its own `_pragma` list.
func withForeignKeys(dsn string) string {
	if strings.Contains(dsn, "foreign_keys") {
		return dsn
	}
	return appendDSNParams(dsn, "_pragma=foreign_keys(1)")
}

// Close releases the database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path reports the database file path (":memory:" for in-memory stores).
func (s *Store) Path() string { return s.path }

// DB exposes the handle for read-only queries in other packages.
func (s *Store) DB() *sql.DB { return s.db }

// WithTx runs fn inside a write transaction. On error the transaction rolls
// back; on panic the transaction rolls back and the panic propagates.
func (s *Store) WithTx(ctx context.Context, fn func(*sql.Tx) error) (err error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin tx: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit tx: %w", err)
	}
	return nil
}

// SchemaVersion reports the applied schema version (0 for an untouched db).
func (s *Store) SchemaVersion() (int, error) {
	return schemaVersionReader(s.db)
}

// Querier is satisfied by *sql.DB and *sql.Tx.
type Querier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// ---------------------------------------------------------------- migrations

// applyMigrations applies every migration newer than the stored version.
// Each migration runs in its own transaction TOGETHER with the version bump:
// a failure rolls both back, leaving the previous version intact.
func applyMigrations(db *sql.DB, migs []migration) (int, error) {
	current, err := schemaVersionReader(db)
	if err != nil {
		return 0, err
	}
	for _, m := range migs {
		if m.version <= current {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			return current, fmt.Errorf("store: begin migration %d: %w", m.version, err)
		}
		for _, stmt := range m.stmts {
			if _, err := tx.Exec(stmt); err != nil {
				_ = tx.Rollback()
				return current, fmt.Errorf("store: migration %d failed: %w", m.version, err)
			}
		}
		if _, err := tx.Exec(
			`INSERT INTO settings (key, value) VALUES (?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			schemaVersionKey, strconv.Itoa(m.version),
		); err != nil {
			_ = tx.Rollback()
			return current, fmt.Errorf("store: migration %d version bump failed: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return current, fmt.Errorf("store: commit migration %d: %w", m.version, err)
		}
		current = m.version
	}
	return current, nil
}

func schemaVersionReader(q Querier) (int, error) {
	var exists int
	if err := q.QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='settings'`,
	).Scan(&exists); err != nil {
		return 0, fmt.Errorf("store: read schema: %w", err)
	}
	if exists == 0 {
		return 0, nil
	}
	var raw string
	err := q.QueryRow(`SELECT value FROM settings WHERE key = ?`, schemaVersionKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: read schema_version: %w", err)
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("store: schema_version %q is not a number: %w", raw, err)
	}
	return v, nil
}

// ------------------------------------------------------------------ settings

// SetSetting writes a non-sensitive configuration value.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return SetSettingTx(tx, key, value)
	})
}

// SetSettingTx writes a setting inside an existing transaction.
func SetSettingTx(tx *sql.Tx, key, value string) error {
	_, err := tx.Exec(
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("store: set setting %q: %w", key, err)
	}
	return nil
}

// GetSetting reads a setting; ok is false when the key is absent.
func (s *Store) GetSetting(ctx context.Context, key string) (value string, ok bool, err error) {
	return GetSettingQ(s.db, key)
}

// GetSettingQ reads a setting from any querier.
func GetSettingQ(q Querier, key string) (string, bool, error) {
	var v sql.NullString
	err := q.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: get setting %q: %w", key, err)
	}
	if !v.Valid {
		return "", true, nil
	}
	return v.String, true, nil
}

// AllSettings returns every non-sensitive setting.
func (s *Store) AllSettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings WHERE key <> ?`, schemaVersionKey)
	if err != nil {
		return nil, fmt.Errorf("store: list settings: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k string
		var v sql.NullString
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("store: scan setting: %w", err)
		}
		out[k] = v.String
	}
	return out, rows.Err()
}

// ------------------------------------------------------------------- helpers

// nullI64 maps a *int64 to a driver value.
func nullI64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// nullStr maps "" to NULL.
func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// i64Ptr maps a nullable column to *int64.
func i64Ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// strOrEmpty maps a nullable string column to "".
func strOrEmpty(n sql.NullString) string {
	if !n.Valid {
		return ""
	}
	return n.String
}

// boolInt maps a bool to the 0/1 the schema stores.
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
