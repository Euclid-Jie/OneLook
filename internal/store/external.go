package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// ----------------------------------------------------------------- calendars

// Calendar is one discovered/registered calendar.
type Calendar struct {
	ID          string
	Source      string // "wecom" | "icloud" | "ics"
	URL         string
	DisplayName string
	Color       string // the colour the server publishes
	// ColorOverride is the colour the user picked in Settings. It is never
	// written by discovery, so a manual choice survives every reload.
	ColorOverride string
	IsRead        bool
	IsWrite       bool
	LastSyncAt    *int64
	LastError     string
	// FeedETag / FeedLastModified are the HTTP validators of a subscribed ICS
	// feed (conditional GET). They stay empty for every CalDAV calendar.
	FeedETag         string
	FeedLastModified string
}

// Calendar sources.
const (
	SourceWeCom  = "wecom"
	SourceICloud = "icloud"
	// SourceICS is a subscribed iCalendar feed: the round GETs one URL and caches
	// its VEVENTs. It is read-only forever — nothing is ever pushed back to it.
	SourceICS = "ics"
)

// CalendarID derives the stable primary key of a calendar registration.
func CalendarID(source, url string) string {
	sum := sha256.Sum256([]byte(source + ":" + url))
	return hex.EncodeToString(sum[:])[:16]
}

const calendarColumns = `id, source, url, display_name, color, color_override, is_read, is_write,
	last_sync_at, last_error, feed_etag, feed_last_modified`

// UpsertCalendar registers or refreshes a calendar row.
func (s *Store) UpsertCalendar(ctx context.Context, c Calendar) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return UpsertCalendarTx(tx, c)
	})
}

// UpsertCalendarTx registers a calendar inside a transaction.
func UpsertCalendarTx(tx *sql.Tx, c Calendar) error {
	if c.ID == "" {
		c.ID = CalendarID(c.Source, c.URL)
	}
	_, err := tx.Exec(`INSERT INTO calendars (id, source, url, display_name, color, is_read, is_write, last_sync_at, last_error)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			source = excluded.source,
			url = excluded.url,
			display_name = excluded.display_name,
			color = excluded.color,
			is_read = CASE WHEN excluded.is_read = 1 THEN 1 ELSE calendars.is_read END,
			is_write = CASE WHEN excluded.is_write = 1 THEN 1 ELSE calendars.is_write END`,
		c.ID, c.Source, c.URL, nullStr(c.DisplayName), nullStr(c.Color),
		boolInt(c.IsRead), boolInt(c.IsWrite), nullI64(c.LastSyncAt), nullStr(c.LastError))
	if err != nil {
		return fmt.Errorf("store: upsert calendar %q: %w", c.ID, err)
	}
	return nil
}

// SetCalendarSelection replaces which calendars are read / written.
// Only one iCloud calendar may hold is_write = 1.
func (s *Store) SetCalendarSelection(ctx context.Context, readIDs []string, writeID string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE calendars SET is_read = 0, is_write = 0`); err != nil {
			return fmt.Errorf("store: clear calendar selection: %w", err)
		}
		for _, id := range readIDs {
			if _, err := tx.Exec(`UPDATE calendars SET is_read = 1 WHERE id = ?`, id); err != nil {
				return fmt.Errorf("store: select read calendar %q: %w", id, err)
			}
		}
		if writeID != "" {
			if _, err := tx.Exec(
				`UPDATE calendars SET is_write = 1 WHERE id = ? AND source = ?`,
				writeID, SourceICloud); err != nil {
				return fmt.Errorf("store: select write calendar %q: %w", writeID, err)
			}
		}
		return nil
	})
}

// SetCalendarStatusTx records the last successful sync and the last error of a
// registered calendar. lastSyncAt == nil keeps the stored timestamp; an empty
// lastErr clears the error column.
func SetCalendarStatusTx(tx *sql.Tx, calendarID string, lastSyncAt *int64, lastErr string) error {
	if calendarID == "" {
		return fmt.Errorf("store: set calendar status: empty calendar id")
	}
	if _, err := tx.Exec(`UPDATE calendars SET
			last_sync_at = COALESCE(?, last_sync_at),
			last_error = ?
		WHERE id = ?`, nullI64(lastSyncAt), nullStr(lastErr), calendarID); err != nil {
		return fmt.Errorf("store: set calendar status %q: %w", calendarID, err)
	}
	return nil
}

// ListCalendars returns all registrations ordered by source/name.
func (s *Store) ListCalendars(ctx context.Context) ([]Calendar, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+calendarColumns+` FROM calendars ORDER BY source, display_name, id`)
	if err != nil {
		return nil, fmt.Errorf("store: list calendars: %w", err)
	}
	defer rows.Close()
	var out []Calendar
	for rows.Next() {
		var (
			c        Calendar
			name     sql.NullString
			color    sql.NullString
			override sql.NullString
			lastSync sql.NullInt64
			lastErr  sql.NullString
			feedTag  sql.NullString
			feedMod  sql.NullString
		)
		if err := rows.Scan(&c.ID, &c.Source, &c.URL, &name, &color, &override,
			&c.IsRead, &c.IsWrite, &lastSync, &lastErr, &feedTag, &feedMod); err != nil {
			return nil, fmt.Errorf("store: scan calendar: %w", err)
		}
		c.DisplayName = strOrEmpty(name)
		c.Color = strOrEmpty(color)
		c.ColorOverride = strOrEmpty(override)
		c.LastSyncAt = i64Ptr(lastSync)
		c.LastError = strOrEmpty(lastErr)
		c.FeedETag = strOrEmpty(feedTag)
		c.FeedLastModified = strOrEmpty(feedMod)
		out = append(out, c)
	}
	return out, rows.Err()
}

// WriteCalendar returns the single iCloud write calendar, if configured.
func (s *Store) WriteCalendar(ctx context.Context) (Calendar, error) {
	var (
		c        Calendar
		lastSync sql.NullInt64
		lastErr  sql.NullString
		name     sql.NullString
		color    sql.NullString
		override sql.NullString
		feedTag  sql.NullString
		feedMod  sql.NullString
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT `+calendarColumns+` FROM calendars WHERE is_write = 1 LIMIT 1`).
		Scan(&c.ID, &c.Source, &c.URL, &name, &color, &override, &c.IsRead, &c.IsWrite,
			&lastSync, &lastErr, &feedTag, &feedMod)
	if err == sql.ErrNoRows {
		return Calendar{}, fmt.Errorf("store: write calendar: %w", ErrNotFound)
	}
	if err != nil {
		return Calendar{}, fmt.Errorf("store: get write calendar: %w", err)
	}
	c.DisplayName = strOrEmpty(name)
	c.Color = strOrEmpty(color)
	c.ColorOverride = strOrEmpty(override)
	c.LastSyncAt = i64Ptr(lastSync)
	c.LastError = strOrEmpty(lastErr)
	c.FeedETag = strOrEmpty(feedTag)
	c.FeedLastModified = strOrEmpty(feedMod)
	return c, nil
}

// SetCalendarColor stores the user's colour override of one calendar. An empty
// colour clears it, so the server colour applies again.
func (s *Store) SetCalendarColor(ctx context.Context, calendarID, color string) error {
	if strings.TrimSpace(calendarID) == "" {
		return fmt.Errorf("store: set calendar colour: empty calendar id")
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE calendars SET color_override = ? WHERE id = ?`, nullStr(color), calendarID)
	if err != nil {
		return fmt.Errorf("store: set calendar colour %q: %w", calendarID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: set calendar colour %q: %w", calendarID, err)
	}
	if n == 0 {
		return fmt.Errorf("store: calendar %q: %w", calendarID, ErrNotFound)
	}
	return nil
}

// SetCalendarFeedState records the HTTP validators of a subscribed ICS feed, so
// the next round can send If-None-Match / If-Modified-Since and be answered with
// a 304 instead of the whole body.
func (s *Store) SetCalendarFeedState(ctx context.Context, calendarID, etag, lastModified string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return SetCalendarFeedStateTx(tx, calendarID, etag, lastModified)
	})
}

// SetCalendarFeedStateTx is the transactional form of SetCalendarFeedState.
func SetCalendarFeedStateTx(tx *sql.Tx, calendarID, etag, lastModified string) error {
	if calendarID == "" {
		return fmt.Errorf("store: set feed state: empty calendar id")
	}
	if _, err := tx.Exec(
		`UPDATE calendars SET feed_etag = ?, feed_last_modified = ? WHERE id = ?`,
		nullStr(etag), nullStr(lastModified), calendarID); err != nil {
		return fmt.Errorf("store: set feed state %q: %w", calendarID, err)
	}
	return nil
}

// DeleteCalendar removes one registration together with its cached events and
// sync bookkeeping.
//
// The write calendar is refused: it is the projection target of the local plans,
// so deleting it would leave every dirty occurrence without a destination.
func (s *Store) DeleteCalendar(ctx context.Context, calendarID string) error {
	if strings.TrimSpace(calendarID) == "" {
		return fmt.Errorf("store: delete calendar: empty calendar id")
	}
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		var isWrite int
		err := tx.QueryRow(`SELECT is_write FROM calendars WHERE id = ?`, calendarID).Scan(&isWrite)
		if err == sql.ErrNoRows {
			return fmt.Errorf("store: calendar %q: %w", calendarID, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("store: read calendar %q: %w", calendarID, err)
		}
		if isWrite != 0 {
			return fmt.Errorf("store: calendar %q: %w", calendarID, ErrWriteTarget)
		}
		for _, stmt := range []string{
			`DELETE FROM external_events WHERE calendar_id = ?`,
			`DELETE FROM sync_state WHERE calendar_id = ?`,
			`DELETE FROM calendars WHERE id = ?`,
		} {
			if _, err := tx.Exec(stmt, calendarID); err != nil {
				return fmt.Errorf("store: delete calendar %q: %w", calendarID, err)
			}
		}
		return nil
	})
}

// --------------------------------------------------------- external_events

// ExternalEvent is a cached read-only calendar event (master row only:
// RRULE expansion happens in memory).
type ExternalEvent struct {
	ID           int64
	CalendarID   string
	UID          string
	RecurrenceID string
	Summary      string
	Description  string
	Location     string
	StartMS      *int64
	EndMS        *int64
	AllDay       bool
	RRule        string
	ETag         string
	Href         string
	RawICS       string
	FetchedAt    int64
}

// UpsertExternalEventTx writes one cached event. Identity is
// (calendar_id, uid, coalesce(recurrence_id,”)) so master events dedupe.
func UpsertExternalEventTx(tx *sql.Tx, e ExternalEvent) error {
	var recurrenceID any
	if e.RecurrenceID != "" {
		recurrenceID = e.RecurrenceID
	}
	_, err := tx.Exec(`INSERT INTO external_events
			(calendar_id, uid, recurrence_id, summary, description, location, start_ms, end_ms,
			 all_day, rrule, etag, href, raw_ics, fetched_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (calendar_id, uid, COALESCE(recurrence_id, '')) DO UPDATE SET
			summary = excluded.summary,
			description = excluded.description,
			location = excluded.location,
			start_ms = excluded.start_ms,
			end_ms = excluded.end_ms,
			all_day = excluded.all_day,
			rrule = excluded.rrule,
			etag = excluded.etag,
			href = excluded.href,
			raw_ics = excluded.raw_ics,
			fetched_at = excluded.fetched_at`,
		e.CalendarID, e.UID, recurrenceID, nullStr(e.Summary), nullStr(e.Description),
		nullStr(e.Location), nullI64(e.StartMS), nullI64(e.EndMS), boolInt(e.AllDay),
		nullStr(e.RRule), nullStr(e.ETag), nullStr(e.Href), nullStr(e.RawICS), e.FetchedAt)
	if err != nil {
		return fmt.Errorf("store: upsert external event %q: %w", e.UID, err)
	}
	return nil
}

// PruneExternalEventsTx deletes cached rows of a calendar that were not part of
// the latest successful fetch of that calendar window.
func PruneExternalEventsTx(tx *sql.Tx, calendarID string, fetchedAt int64) (int64, error) {
	res, err := tx.Exec(
		`DELETE FROM external_events WHERE calendar_id = ? AND (fetched_at IS NULL OR fetched_at < ?)`,
		calendarID, fetchedAt)
	if err != nil {
		return 0, fmt.Errorf("store: prune external events of %q: %w", calendarID, err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// selectedExternalEventsSQL is the display query of the week view: cached events
// of the SELECTED read-only calendars only. It is a package constant so the
// query-plan test asserts the exact statement production runs.
//
// INDEXED BY pins the join lookup to ix_external_events_calendar_start, so this
// query can never degrade into a full scan of external_events.
const selectedExternalEventsSQL = `SELECT e.id, e.calendar_id, e.uid, e.recurrence_id, e.summary,
		e.description, e.location, e.start_ms, e.end_ms, e.all_day, e.rrule, e.etag, e.raw_ics, e.fetched_at
	FROM external_events AS e INDEXED BY ix_external_events_calendar_start
	JOIN calendars AS c ON c.id = e.calendar_id
	WHERE c.is_read = 1 AND c.is_write = 0
		AND e.start_ms IS NOT NULL AND e.start_ms < ? AND (e.end_ms IS NULL OR e.end_ms >= ?)
	ORDER BY e.start_ms`

// ListExternalEvents returns the cached events of SELECTED read-only calendars.
//
// One JOIN filters against the calendars table, so unticking a calendar hides its
// cached events immediately: no sync round is needed and no cache row is touched.
// The write calendar is never a display source.
func (s *Store) ListExternalEvents(ctx context.Context, startMS, endMS int64) ([]ExternalEvent, error) {
	rows, err := s.db.QueryContext(ctx, selectedExternalEventsSQL, endMS, startMS)
	if err != nil {
		return nil, fmt.Errorf("store: list external events: %w", err)
	}
	defer rows.Close()
	var out []ExternalEvent
	for rows.Next() {
		var (
			e            ExternalEvent
			recurrenceID sql.NullString
			summary      sql.NullString
			desc         sql.NullString
			location     sql.NullString
			startMS      sql.NullInt64
			endMS        sql.NullInt64
			allDay       sql.NullInt64
			rrule        sql.NullString
			etag         sql.NullString
			raw          sql.NullString
			fetchedAt    sql.NullInt64
		)
		if err := rows.Scan(&e.ID, &e.CalendarID, &e.UID, &recurrenceID, &summary, &desc,
			&location, &startMS, &endMS, &allDay, &rrule, &etag, &raw, &fetchedAt); err != nil {
			return nil, fmt.Errorf("store: scan external event: %w", err)
		}
		e.RecurrenceID = strOrEmpty(recurrenceID)
		e.Summary = strOrEmpty(summary)
		e.Description = strOrEmpty(desc)
		e.Location = strOrEmpty(location)
		e.StartMS = i64Ptr(startMS)
		e.EndMS = i64Ptr(endMS)
		e.AllDay = allDay.Valid && allDay.Int64 != 0
		e.RRule = strOrEmpty(rrule)
		e.ETag = strOrEmpty(etag)
		e.RawICS = strOrEmpty(raw)
		e.FetchedAt = fetchedAt.Int64
		out = append(out, e)
	}
	return out, rows.Err()
}

// ExternalEventBodies returns the cached fetch units of one calendar keyed by
// href: {etag, raw ICS}. The sync engine hands this map to the read client so a
// resource whose listing ETag did not change is reused instead of downloaded
// again (WeCom answers calendar-query with hrefs only).
func (s *Store) ExternalEventBodies(ctx context.Context, calendarID string) (map[string]ExternalEvent, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT href, etag, raw_ics FROM external_events
		WHERE calendar_id = ? AND href IS NOT NULL AND href <> ''
			AND raw_ics IS NOT NULL AND raw_ics <> ''`, calendarID)
	if err != nil {
		return nil, fmt.Errorf("store: list external bodies: %w", err)
	}
	defer rows.Close()
	out := map[string]ExternalEvent{}
	for rows.Next() {
		var (
			e    ExternalEvent
			href sql.NullString
			etag sql.NullString
			raw  sql.NullString
		)
		if err := rows.Scan(&href, &etag, &raw); err != nil {
			return nil, fmt.Errorf("store: scan external body: %w", err)
		}
		key := strOrEmpty(href)
		if key == "" {
			continue
		}
		e.Href = key
		e.ETag = strOrEmpty(etag)
		e.RawICS = strOrEmpty(raw)
		out[key] = e
	}
	return out, rows.Err()
}

// CountExternalEvents counts cached rows of a calendar (test/debug helper).
func (s *Store) CountExternalEvents(ctx context.Context, calendarID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM external_events WHERE calendar_id = ?`, calendarID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count external events: %w", err)
	}
	return n, nil
}

// -------------------------------------------------------- pending_deletes

// PendingDelete is a remote DELETE that still has to happen.
type PendingDelete struct {
	ICloudUID  string
	ICloudHref string
	ETag       string
	RetryCount int
	CreatedAt  int64
}

// MaxDeleteRetries is where a queued delete is dropped.
const MaxDeleteRetries = 5

// AddPendingDeleteTx queues a remote delete.
func AddPendingDeleteTx(tx *sql.Tx, p PendingDelete) error {
	if p.CreatedAt == 0 {
		p.CreatedAt = time.Now().UnixMilli()
	}
	_, err := tx.Exec(`INSERT INTO pending_deletes (icloud_uid, icloud_href, etag, retry_count, created_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(icloud_uid) DO UPDATE SET
			icloud_href = COALESCE(excluded.icloud_href, pending_deletes.icloud_href),
			etag = COALESCE(excluded.etag, pending_deletes.etag)`,
		p.ICloudUID, nullStr(p.ICloudHref), nullStr(p.ETag), p.RetryCount, p.CreatedAt)
	if err != nil {
		return fmt.Errorf("store: queue delete %q: %w", p.ICloudUID, err)
	}
	return nil
}

// ListPendingDeletes returns queued deletes ordered by age.
func (s *Store) ListPendingDeletes(ctx context.Context) ([]PendingDelete, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT icloud_uid, icloud_href, etag, retry_count, created_at
		 FROM pending_deletes ORDER BY created_at`)
	if err != nil {
		return nil, fmt.Errorf("store: list pending deletes: %w", err)
	}
	defer rows.Close()
	var out []PendingDelete
	for rows.Next() {
		var (
			p       PendingDelete
			href    sql.NullString
			etag    sql.NullString
			created sql.NullInt64
		)
		if err := rows.Scan(&p.ICloudUID, &href, &etag, &p.RetryCount, &created); err != nil {
			return nil, fmt.Errorf("store: scan pending delete: %w", err)
		}
		p.ICloudHref = strOrEmpty(href)
		p.ETag = strOrEmpty(etag)
		p.CreatedAt = created.Int64
		out = append(out, p)
	}
	return out, rows.Err()
}

// ClearPendingDelete removes a queue entry after a successful DELETE.
func (s *Store) ClearPendingDelete(ctx context.Context, uid string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM pending_deletes WHERE icloud_uid = ?`, uid)
		if err != nil {
			return fmt.Errorf("store: clear pending delete %q: %w", uid, err)
		}
		return nil
	})
}

// BumpPendingDeleteRetry increments the retry counter and returns it.
func (s *Store) BumpPendingDeleteRetry(ctx context.Context, uid string) (int, error) {
	var count int
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(
			`UPDATE pending_deletes SET retry_count = retry_count + 1 WHERE icloud_uid = ?`, uid); err != nil {
			return fmt.Errorf("store: bump delete retry %q: %w", uid, err)
		}
		return tx.QueryRow(`SELECT retry_count FROM pending_deletes WHERE icloud_uid = ?`, uid).Scan(&count)
	})
	return count, err
}

// ------------------------------------------------------------- sync_state

// SyncState is the per-calendar sync bookkeeping row.
type SyncState struct {
	CalendarID string
	LastSyncAt *int64
	LastError  string
}

// SetSyncStateTx writes one calendar's sync state.
func SetSyncStateTx(tx *sql.Tx, st SyncState) error {
	_, err := tx.Exec(`INSERT INTO sync_state (calendar_id, last_sync_at, last_error)
		VALUES (?,?,?)
		ON CONFLICT(calendar_id) DO UPDATE SET
			last_sync_at = excluded.last_sync_at,
			last_error = excluded.last_error`,
		st.CalendarID, nullI64(st.LastSyncAt), nullStr(st.LastError))
	if err != nil {
		return fmt.Errorf("store: set sync state %q: %w", st.CalendarID, err)
	}
	return nil
}

// GetSyncState reads one calendar's sync state.
func (s *Store) GetSyncState(ctx context.Context, calendarID string) (SyncState, error) {
	var (
		st      SyncState
		last    sql.NullInt64
		lastErr sql.NullString
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT calendar_id, last_sync_at, last_error FROM sync_state WHERE calendar_id = ?`,
		calendarID).Scan(&st.CalendarID, &last, &lastErr)
	if err == sql.ErrNoRows {
		return SyncState{CalendarID: calendarID}, nil
	}
	if err != nil {
		return SyncState{}, fmt.Errorf("store: get sync state %q: %w", calendarID, err)
	}
	st.LastSyncAt = i64Ptr(last)
	st.LastError = strOrEmpty(lastErr)
	return st, nil
}

// ------------------------------------------------------------------- export

// Export is the JSON backup shape.
// It never contains secrets: passwords live in internal/secret only.
type Export struct {
	ExportedAt  int64             `json:"exportedAt"`
	SchemaVer   int               `json:"schemaVersion"`
	Settings    map[string]string `json:"settings"`
	Calendars   []Calendar        `json:"calendars"`
	Projects    []Project         `json:"projects"`
	Series      []Series          `json:"series"`
	Occurrences []Occurrence      `json:"occurrences"`
}

// ExportJSON returns the non-secret contents of the database as JSON.
func (s *Store) ExportJSON(ctx context.Context) ([]byte, error) {
	settings, err := s.AllSettings(ctx)
	if err != nil {
		return nil, err
	}
	series, err := s.ListSeries(ctx)
	if err != nil {
		return nil, err
	}
	projects, err := s.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	calendarList, err := s.ListCalendars(ctx)
	if err != nil {
		return nil, err
	}
	var occ []Occurrence
	for _, sr := range series {
		list, err := s.ListOccurrencesBySeries(ctx, sr.ID)
		if err != nil {
			return nil, err
		}
		occ = append(occ, list...)
	}
	version, err := s.SchemaVersion()
	if err != nil {
		return nil, err
	}
	exp := Export{
		ExportedAt:  time.Now().UnixMilli(),
		SchemaVer:   version,
		Settings:    settings,
		Calendars:   calendarList,
		Projects:    projects,
		Series:      series,
		Occurrences: occ,
	}
	data, err := json.MarshalIndent(exp, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("store: marshal export: %w", err)
	}
	return data, nil
}

// ExportToFile writes the JSON backup to path.
func (s *Store) ExportToFile(ctx context.Context, path string) error {
	data, err := s.ExportJSON(ctx)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("store: write export %q: %w", path, err)
	}
	return nil
}

// ApplyExternalCalendarTx commits one calendar's refresh atomically: every
// fetched master row is upserted, rows that the fetch window no longer returned
// are pruned, and sync_state is updated — all inside the caller's transaction.
//
// The network fetch and the ICS parsing must have COMPLETED before this is
// called, so a failed fetch/parse leaves the previous cache untouched
// (architect boundary rule).
func ApplyExternalCalendarTx(tx *sql.Tx, calendarID string, events []ExternalEvent, fetchedAt int64) (upserted int, pruned int64, err error) {
	if calendarID == "" {
		return 0, 0, fmt.Errorf("store: apply external calendar: empty calendar id")
	}
	if fetchedAt == 0 {
		fetchedAt = time.Now().UnixMilli()
	}
	for _, e := range events {
		e.CalendarID = calendarID
		if e.FetchedAt == 0 {
			e.FetchedAt = fetchedAt
		}
		if err := UpsertExternalEventTx(tx, e); err != nil {
			return upserted, 0, err
		}
		upserted++
	}
	pruned, err = PruneExternalEventsTx(tx, calendarID, fetchedAt)
	if err != nil {
		return upserted, 0, err
	}
	syncedAt := fetchedAt
	if err := SetSyncStateTx(tx, SyncState{CalendarID: calendarID, LastSyncAt: &syncedAt}); err != nil {
		return upserted, pruned, err
	}
	return upserted, pruned, nil
}
