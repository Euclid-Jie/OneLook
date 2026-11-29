package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Occurrence is one materialized slot of a series.
//
// StartMS/EndMS always hold the *effective* values; Override* only exist for
// status=overridden (or a skipped occurrence that was moved before skipping).
// SlotDate is the recurrence slot and never follows a move.
type Occurrence struct {
	ID              string
	SeriesID        string
	SlotDate        string // YYYY-MM-DD
	StartMS         *int64
	EndMS           *int64
	AllDay          bool
	Status          string
	OverrideStartMS *int64
	OverrideEndMS   *int64
	OverrideAllDay  bool
	ICloudUID       string
	ICloudHref      string
	ETag            string
	Sequence        int
	Fingerprint     string
	Dirty           bool
	SyncedAt        *int64
	LastSeenAt      *int64
	SkipReason      string
	// PhoneDeletedAt is set when the phone deleted the remote event and the
	// read-back confirmed it (PLAN 5.4). NULL for every other row.
	PhoneDeletedAt *int64
}

const occurrenceColumns = `id, series_id, slot_date, start_ms, end_ms, all_day, status,
	override_start_ms, override_end_ms, override_all_day, icloud_uid, icloud_href, etag,
	sequence, fingerprint, dirty, synced_at, last_seen_at, skip_reason, phone_deleted_at`

func scanOccurrence(row interface{ Scan(...any) error }) (Occurrence, error) {
	var (
		o            Occurrence
		startMS      sql.NullInt64
		endMS        sql.NullInt64
		allDay       sql.NullInt64
		ovStart      sql.NullInt64
		ovEnd        sql.NullInt64
		ovAllDay     sql.NullInt64
		href         sql.NullString
		etag         sql.NullString
		fingerprint  sql.NullString
		dirty        int
		syncedAt     sql.NullInt64
		lastSeenAt   sql.NullInt64
		skipReason   sql.NullString
		phoneDeleted sql.NullInt64
	)
	err := row.Scan(&o.ID, &o.SeriesID, &o.SlotDate, &startMS, &endMS, &allDay, &o.Status,
		&ovStart, &ovEnd, &ovAllDay, &o.ICloudUID, &href, &etag, &o.Sequence,
		&fingerprint, &dirty, &syncedAt, &lastSeenAt, &skipReason, &phoneDeleted)
	if err != nil {
		return Occurrence{}, err
	}
	o.StartMS = i64Ptr(startMS)
	o.EndMS = i64Ptr(endMS)
	o.AllDay = allDay.Valid && allDay.Int64 != 0
	o.OverrideStartMS = i64Ptr(ovStart)
	o.OverrideEndMS = i64Ptr(ovEnd)
	o.OverrideAllDay = ovAllDay.Valid && ovAllDay.Int64 != 0
	o.ICloudHref = strOrEmpty(href)
	o.ETag = strOrEmpty(etag)
	o.Fingerprint = strOrEmpty(fingerprint)
	o.Dirty = dirty != 0
	o.SyncedAt = i64Ptr(syncedAt)
	o.LastSeenAt = i64Ptr(lastSeenAt)
	o.SkipReason = strOrEmpty(skipReason)
	o.PhoneDeletedAt = i64Ptr(phoneDeleted)
	return o, nil
}

// OccurrenceUID builds the stable iCloud UID of one slot (PLAN 3).
// The slot date is used verbatim, so a moved occurrence keeps its UID.
func OccurrenceUID(seriesID, slotDate string) string {
	return "onelook-" + seriesID + "-" + strings.ReplaceAll(slotDate, "-", "") + "@local"
}

// InsertOccurrenceTx inserts one occurrence inside a transaction.
func InsertOccurrenceTx(tx *sql.Tx, o Occurrence) error {
	_, err := tx.Exec(`INSERT INTO occurrences (`+occurrenceColumns+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		o.ID, o.SeriesID, o.SlotDate, nullI64(o.StartMS), nullI64(o.EndMS), boolInt(o.AllDay),
		o.Status, nullI64(o.OverrideStartMS), nullI64(o.OverrideEndMS), nullableBool(o.OverrideAllDay, o.OverrideStartMS),
		o.ICloudUID, nullStr(o.ICloudHref), nullStr(o.ETag), o.Sequence, nullStr(o.Fingerprint),
		boolInt(o.Dirty), nullI64(o.SyncedAt), nullI64(o.LastSeenAt), nullStr(o.SkipReason),
		nullI64(o.PhoneDeletedAt))
	if err != nil {
		return fmt.Errorf("store: insert occurrence %q: %w", o.ID, err)
	}
	return nil
}

func nullableBool(b bool, set *int64) any {
	if set == nil {
		return nil
	}
	return boolInt(b)
}

// UpdateOccurrenceTx rewrites the mutable columns of an occurrence.
func UpdateOccurrenceTx(tx *sql.Tx, o Occurrence) error {
	res, err := tx.Exec(`UPDATE occurrences SET
			start_ms = ?, end_ms = ?, all_day = ?, status = ?,
			override_start_ms = ?, override_end_ms = ?, override_all_day = ?,
			icloud_uid = ?, icloud_href = ?, etag = ?, sequence = ?, fingerprint = ?,
			dirty = ?, synced_at = ?, last_seen_at = ?, skip_reason = ?, phone_deleted_at = ?
		WHERE id = ?`,
		nullI64(o.StartMS), nullI64(o.EndMS), boolInt(o.AllDay), o.Status,
		nullI64(o.OverrideStartMS), nullI64(o.OverrideEndMS), nullableBool(o.OverrideAllDay, o.OverrideStartMS),
		o.ICloudUID, nullStr(o.ICloudHref), nullStr(o.ETag), o.Sequence, nullStr(o.Fingerprint),
		boolInt(o.Dirty), nullI64(o.SyncedAt), nullI64(o.LastSeenAt), nullStr(o.SkipReason),
		nullI64(o.PhoneDeletedAt), o.ID)
	if err != nil {
		return fmt.Errorf("store: update occurrence %q: %w", o.ID, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("store: update occurrence %q: %w", o.ID, ErrNotFound)
	}
	return nil
}

// SaveOccurrence upserts one occurrence (insert when new).
func (s *Store) SaveOccurrence(ctx context.Context, o Occurrence) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return SaveOccurrenceTx(tx, o)
	})
}

// SaveOccurrenceTx upserts one occurrence inside a transaction.
func SaveOccurrenceTx(tx *sql.Tx, o Occurrence) error {
	var exists int
	err := tx.QueryRow(`SELECT count(*) FROM occurrences WHERE id = ?`, o.ID).Scan(&exists)
	if err != nil {
		return fmt.Errorf("store: probe occurrence %q: %w", o.ID, err)
	}
	if exists == 0 {
		return InsertOccurrenceTx(tx, o)
	}
	return UpdateOccurrenceTx(tx, o)
}

// GetOccurrence loads one occurrence by id.
func (s *Store) GetOccurrence(ctx context.Context, id string) (Occurrence, error) {
	return GetOccurrenceQ(s.db, id)
}

// GetOccurrenceQ loads one occurrence from any querier.
func GetOccurrenceQ(q Querier, id string) (Occurrence, error) {
	o, err := scanOccurrence(q.QueryRow(`SELECT `+occurrenceColumns+` FROM occurrences WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Occurrence{}, fmt.Errorf("store: occurrence %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return Occurrence{}, fmt.Errorf("store: get occurrence %q: %w", id, err)
	}
	return o, nil
}

// GetOccurrenceBySlot loads the occurrence of (series, slot date).
func GetOccurrenceBySlot(q Querier, seriesID, slotDate string) (Occurrence, error) {
	o, err := scanOccurrence(q.QueryRow(
		`SELECT `+occurrenceColumns+` FROM occurrences WHERE series_id = ? AND slot_date = ?`,
		seriesID, slotDate))
	if errors.Is(err, sql.ErrNoRows) {
		return Occurrence{}, fmt.Errorf("store: occurrence %s/%s: %w", seriesID, slotDate, ErrNotFound)
	}
	if err != nil {
		return Occurrence{}, fmt.Errorf("store: get occurrence %s/%s: %w", seriesID, slotDate, err)
	}
	return o, nil
}

// ListOccurrencesBySeries returns every occurrence row of a series (all history).
func (s *Store) ListOccurrencesBySeries(ctx context.Context, seriesID string) ([]Occurrence, error) {
	return listOccurrencesQ(s.db, `WHERE series_id = ? ORDER BY slot_date`, seriesID)
}

// ListOccurrencesBySeriesQ returns every occurrence row of a series (all
// history) from any querier, including an open transaction.
func ListOccurrencesBySeriesQ(q Querier, seriesID string) ([]Occurrence, error) {
	return listOccurrencesQ(q, `WHERE series_id = ? ORDER BY slot_date`, seriesID)
}

// ListOccurrencesInRange returns local occurrences whose effective start is
// inside [startMS, endMS). Used by the week view binding.
func (s *Store) ListOccurrencesInRange(ctx context.Context, startMS, endMS int64) ([]Occurrence, error) {
	return listOccurrencesQ(s.db,
		`WHERE start_ms IS NOT NULL AND start_ms >= ? AND start_ms < ? ORDER BY start_ms, slot_date`,
		startMS, endMS)
}

// ListOccurrencesInSlots returns the occurrences whose slot_date falls in
// [startDate, endDateExclusive) (both YYYY-MM-DD, string order is enough).
func ListOccurrencesInSlots(q Querier, seriesID, startDate, endDateExclusive string) ([]Occurrence, error) {
	return listOccurrencesQ(q,
		`WHERE series_id = ? AND slot_date >= ? AND slot_date < ? ORDER BY slot_date`,
		seriesID, startDate, endDateExclusive)
}

// ListDirtyOccurrences returns rows still owing a remote PUT/DELETE.
func (s *Store) ListDirtyOccurrences(ctx context.Context) ([]Occurrence, error) {
	return listOccurrencesQ(s.db, `WHERE dirty = 1 ORDER BY slot_date`)
}

// ListSkippedOccurrences returns the 'skipped' rows whose effective start falls
// inside [startMS, endMS). It backs the "已跳过" list of the week view, which is
// additive: ListOccurrencesInRange keeps hiding skipped rows (PLAN 4.4).
func (s *Store) ListSkippedOccurrences(ctx context.Context, startMS, endMS int64) ([]Occurrence, error) {
	return listOccurrencesQ(s.db,
		`WHERE status = ? AND start_ms IS NOT NULL AND start_ms >= ? AND start_ms < ?
		 ORDER BY start_ms, slot_date`,
		StatusSkipped, startMS, endMS)
}

// ListReadbackCandidates returns the onelook-* rows the Phase 2 read-back may
// judge (PLAN 5.4 rule 1): written once, currently clean, still expected to
// exist remotely, and not already owed a delete.
func (s *Store) ListReadbackCandidates(ctx context.Context) ([]Occurrence, error) {
	return listOccurrencesQ(s.db, `WHERE dirty = 0 AND synced_at IS NOT NULL
		 AND status IN (?, ?)
		 AND icloud_uid LIKE 'onelook-%'
		 AND NOT EXISTS (SELECT 1 FROM pending_deletes p WHERE p.icloud_uid = occurrences.icloud_uid)
		 ORDER BY slot_date`, StatusActive, StatusOverridden)
}

// MarkPhoneDeletedTx records a phone-side deletion: the row is skipped with the
// 'phone_deleted' reason and stops owing a remote write (PLAN 5.4 rule 4).
func MarkPhoneDeletedTx(tx *sql.Tx, id string, now int64) error {
	res, err := tx.Exec(`UPDATE occurrences SET
			status = ?, skip_reason = ?, phone_deleted_at = ?, dirty = 0
		WHERE id = ?`, StatusSkipped, SkipReasonPhoneDeleted, now, id)
	if err != nil {
		return fmt.Errorf("store: mark occurrence %q phone-deleted: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("store: mark occurrence %q phone-deleted: %w", id, ErrNotFound)
	}
	return nil
}

// TouchRemoteSeenTx refreshes the observed etag / last_seen_at of a row that the
// read-back found on the server. Times and status stay untouched (LWW).
// An empty etag keeps the stored one (some servers omit it).
func TouchRemoteSeenTx(tx *sql.Tx, id, etag string, seenAt int64) error {
	res, err := tx.Exec(`UPDATE occurrences SET
			etag = CASE WHEN ? <> '' THEN ? ELSE etag END,
			last_seen_at = ?
		WHERE id = ?`, etag, etag, seenAt, id)
	if err != nil {
		return fmt.Errorf("store: touch occurrence %q: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("store: touch occurrence %q: %w", id, ErrNotFound)
	}
	return nil
}

func listOccurrencesQ(q Querier, whereAndOrder string, args ...any) ([]Occurrence, error) {
	rows, err := q.Query(`SELECT `+occurrenceColumns+` FROM occurrences `+whereAndOrder, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list occurrences: %w", err)
	}
	defer rows.Close()
	var out []Occurrence
	for rows.Next() {
		o, err := scanOccurrence(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan occurrence: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// DeleteOccurrenceTx removes one occurrence row.
func DeleteOccurrenceTx(tx *sql.Tx, id string) error {
	if _, err := tx.Exec(`DELETE FROM occurrences WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: delete occurrence %q: %w", id, err)
	}
	return nil
}

// CountDirtyOccurrences reports how many local changes are unsynced.
func (s *Store) CountDirtyOccurrences(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM occurrences WHERE dirty = 1`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count dirty: %w", err)
	}
	return n, nil
}
