package store

import (
	"database/sql"
	"testing"
)

func TestZZProbeMemory(t *testing.T) {
	for _, dsn := range []string{
		"file::memory:?cache=shared",
		"file::memory:?cache=shared&_pragma=foreign_keys(1)",
	} {
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatalf("%s: open: %v", dsn, err)
		}
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(4)
		if _, err := db.Exec(`CREATE TABLE t (a TEXT)`); err != nil {
			t.Fatalf("%s: create: %v", dsn, err)
		}
		if _, err := db.Exec(`INSERT INTO t VALUES ('x')`); err != nil {
			t.Fatalf("%s: insert: %v", dsn, err)
		}
		// hold two connections open at once
		tx1, err := db.Begin()
		if err != nil {
			t.Fatalf("%s: tx1: %v", dsn, err)
		}
		rows, err := db.Query(`SELECT count(*) FROM t`)
		if err != nil {
			t.Fatalf("%s: query: %v", dsn, err)
		}
		var n int
		if rows.Next() {
			_ = rows.Scan(&n)
		}
		rows.Close()
		_ = tx1.Rollback()
		var fk int
		if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
			t.Fatalf("%s: fk pragma: %v", dsn, err)
		}
		t.Logf("%s: concurrent rows=%d foreign_keys=%d", dsn, n, fk)
		_ = db.Close()
	}
}

func TestZZProbeAlterFK(t *testing.T) {
	for _, dsn := range []string{
		"file:" + t.TempDir() + "/p.db?_pragma=foreign_keys(1)",
		"file::memory:?cache=shared&_pragma=foreign_keys(1)",
	} {
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatalf("%s: open: %v", dsn, err)
		}
		db.SetMaxOpenConns(2)
		if _, err := db.Exec(`CREATE TABLE projects (id TEXT PRIMARY KEY)`); err != nil {
			t.Fatalf("%s: create projects: %v", dsn, err)
		}
		if _, err := db.Exec(`CREATE TABLE series (id TEXT PRIMARY KEY)`); err != nil {
			t.Fatalf("%s: create series: %v", dsn, err)
		}
		if _, err := db.Exec(`ALTER TABLE series ADD COLUMN project_id TEXT REFERENCES projects(id) ON DELETE SET NULL`); err != nil {
			t.Fatalf("%s: alter: %v", dsn, err)
		}
		if _, err := db.Exec(`INSERT INTO projects VALUES ('p1')`); err != nil {
			t.Fatalf("%s: insert project: %v", dsn, err)
		}
		if _, err := db.Exec(`INSERT INTO series VALUES ('s1', 'p1')`); err != nil {
			t.Fatalf("%s: insert series: %v", dsn, err)
		}
		if _, err := db.Exec(`INSERT INTO series VALUES ('s2', 'nope')`); err == nil {
			t.Fatalf("%s: dangling project_id accepted", dsn)
		} else {
			t.Logf("%s: dangling rejected: %v", dsn, err)
		}
		if _, err := db.Exec(`DELETE FROM projects WHERE id='p1'`); err != nil {
			t.Fatalf("%s: delete project: %v", dsn, err)
		}
		var nullable sql.NullString
		if err := db.QueryRow(`SELECT project_id FROM series WHERE id='s1'`).Scan(&nullable); err != nil {
			t.Fatalf("%s: read back: %v", dsn, err)
		}
		t.Logf("%s: after delete project_id valid=%v value=%q", dsn, nullable.Valid, nullable.String)
		if nullable.Valid {
			t.Fatalf("%s: ON DELETE SET NULL did not fire", dsn)
		}
		_ = db.Close()
	}
}
