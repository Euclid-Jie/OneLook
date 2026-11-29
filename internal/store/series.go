package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Series is a local plan definition (recurring, or one-off when RRule == "").
//
// DefaultTime == "" means "not set" (all-day series); DefaultDurationMinutes
// == 0 means "not set" as well. ProjectID == "" means "未分组" (the column is
// NULL); it is a purely local grouping and never reaches iCloud.
type Series struct {
	ID                     string
	Title                  string
	Notes                  string
	Category               string
	ProjectID              string
	RRule                  string
	StartDate              string // YYYY-MM-DD, first occurrence date
	DefaultTime            string // HH:MM local, "" for all-day
	DefaultDurationMinutes int
	AllDay                 bool
	Timezone               string
	IsActive               bool
	CreatedAt              int64
	UpdatedAt              int64
}

const seriesColumns = `id, title, notes, category, project_id, rrule, start_date, default_time,
	default_duration_minutes, all_day, timezone, is_active, created_at, updated_at`

func scanSeries(row interface{ Scan(...any) error }) (Series, error) {
	var (
		s          Series
		notes      sql.NullString
		category   sql.NullString
		projectID  sql.NullString
		rrule      sql.NullString
		defTime    sql.NullString
		defMinutes sql.NullInt64
		allDay     int
		isActive   int
		createdAt  sql.NullInt64
		updatedAt  sql.NullInt64
	)
	err := row.Scan(&s.ID, &s.Title, &notes, &category, &projectID, &rrule, &s.StartDate,
		&defTime, &defMinutes, &allDay, &s.Timezone, &isActive, &createdAt, &updatedAt)
	if err != nil {
		return Series{}, err
	}
	s.Notes = strOrEmpty(notes)
	s.Category = strOrEmpty(category)
	s.ProjectID = strOrEmpty(projectID)
	s.RRule = strOrEmpty(rrule)
	s.DefaultTime = strOrEmpty(defTime)
	if defMinutes.Valid {
		s.DefaultDurationMinutes = int(defMinutes.Int64)
	}
	s.AllDay = allDay != 0
	s.IsActive = isActive != 0
	if createdAt.Valid {
		s.CreatedAt = createdAt.Int64
	}
	if updatedAt.Valid {
		s.UpdatedAt = updatedAt.Int64
	}
	return s, nil
}

// CreateSeries inserts a series and returns it as stored.
func (s *Store) CreateSeries(ctx context.Context, in Series) (Series, error) {
	var out Series
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = InsertSeriesTx(tx, in)
		return err
	})
	return out, err
}

// InsertSeriesTx inserts a series inside an existing transaction.
func InsertSeriesTx(tx *sql.Tx, in Series) (Series, error) {
	now := time.Now().UnixMilli()
	if in.CreatedAt == 0 {
		in.CreatedAt = now
	}
	in.UpdatedAt = now
	if in.Timezone == "" {
		in.Timezone = DefaultTimezone
	}
	_, err := tx.Exec(`INSERT INTO series (`+seriesColumns+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		in.ID, in.Title, nullStr(in.Notes), nullStr(in.Category), nullStr(in.ProjectID),
		nullStr(in.RRule), in.StartDate, nullStr(in.DefaultTime),
		nullableInt(in.DefaultDurationMinutes),
		boolInt(in.AllDay), in.Timezone, boolInt(in.IsActive), in.CreatedAt, in.UpdatedAt)
	if err != nil {
		return Series{}, fmt.Errorf("store: insert series %q: %w", in.ID, err)
	}
	return in, nil
}

// UpdateSeries rewrites a series definition (created_at preserved).
func (s *Store) UpdateSeries(ctx context.Context, in Series) (Series, error) {
	var out Series
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = UpdateSeriesTx(tx, in)
		return err
	})
	return out, err
}

// UpdateSeriesTx rewrites a series (keeping created_at).
func UpdateSeriesTx(tx *sql.Tx, in Series) (Series, error) {
	in.UpdatedAt = time.Now().UnixMilli()
	if in.Timezone == "" {
		in.Timezone = DefaultTimezone
	}
	res, err := tx.Exec(`UPDATE series SET
			title = ?, notes = ?, category = ?, project_id = ?, rrule = ?, start_date = ?,
			default_time = ?, default_duration_minutes = ?, all_day = ?,
			timezone = ?, is_active = ?, updated_at = ?
		WHERE id = ?`,
		in.Title, nullStr(in.Notes), nullStr(in.Category), nullStr(in.ProjectID),
		nullStr(in.RRule), in.StartDate, nullStr(in.DefaultTime),
		nullableInt(in.DefaultDurationMinutes),
		boolInt(in.AllDay), in.Timezone, boolInt(in.IsActive), in.UpdatedAt, in.ID)
	if err != nil {
		return Series{}, fmt.Errorf("store: update series %q: %w", in.ID, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return Series{}, fmt.Errorf("store: update series %q: %w", in.ID, ErrNotFound)
	}
	return in, nil
}

func nullableInt(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

// DefaultTimezone is used when a series does not pin one.
const DefaultTimezone = "Asia/Shanghai"

// GetSeries loads one series.
func (s *Store) GetSeries(ctx context.Context, id string) (Series, error) {
	return GetSeriesQ(s.db, id)
}

// GetSeriesQ loads one series from any querier.
func GetSeriesQ(q Querier, id string) (Series, error) {
	out, err := scanSeries(q.QueryRow(`SELECT `+seriesColumns+` FROM series WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Series{}, fmt.Errorf("store: series %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return Series{}, fmt.Errorf("store: get series %q: %w", id, err)
	}
	return out, nil
}

// ListSeries returns every series (active or not), newest update first.
func (s *Store) ListSeries(ctx context.Context) ([]Series, error) {
	return listSeriesQ(s.db, false)
}

// ListActiveSeries returns the series that must be materialized.
func (s *Store) ListActiveSeries(ctx context.Context) ([]Series, error) {
	return listSeriesQ(s.db, true)
}

func listSeriesQ(q Querier, activeOnly bool) ([]Series, error) {
	query := `SELECT ` + seriesColumns + ` FROM series`
	if activeOnly {
		query += ` WHERE is_active = 1`
	}
	query += ` ORDER BY start_date, id`
	rows, err := q.Query(query)
	if err != nil {
		return nil, fmt.Errorf("store: list series: %w", err)
	}
	defer rows.Close()
	var out []Series
	for rows.Next() {
		s, err := scanSeries(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan series: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// DeleteSeriesTx removes a series and all of its occurrence rows. Remote
// deletes must already have been queued by the caller (same transaction).
func DeleteSeriesTx(tx *sql.Tx, seriesID string) error {
	if _, err := tx.Exec(`DELETE FROM occurrences WHERE series_id = ?`, seriesID); err != nil {
		return fmt.Errorf("store: delete occurrences of %q: %w", seriesID, err)
	}
	if _, err := tx.Exec(`DELETE FROM series WHERE id = ?`, seriesID); err != nil {
		return fmt.Errorf("store: delete series %q: %w", seriesID, err)
	}
	return nil
}
