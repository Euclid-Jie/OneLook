// Package sync owns the synchronisation pipeline.
//
// The local half materializes the window and turns dirty rows into a
// deterministic list of PUT/DELETE intents. The network half (network.go) sends
// exactly those intents with the CalDAV clients, keeps every network call
// outside a database transaction, and records the outcome afterwards.
package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"onelook/internal/caldav"
	"onelook/internal/ics"
	"onelook/internal/recurrence"
	"onelook/internal/store"
)

// IntentKind is the remote operation a dirty row needs.
type IntentKind string

// Intent kinds.
const (
	IntentPut    IntentKind = "put"
	IntentDelete IntentKind = "delete"
)

// Intent is one planned remote operation. It is pure data so tests can assert
// idempotency without touching the network.
type Intent struct {
	Kind         IntentKind
	OccurrenceID string
	SeriesID     string
	UID          string
	Href         string
	ETag         string
	Sequence     int
	Fingerprint  string
	Body         string
	// Pending marks a delete that came from pending_deletes (the local row is
	// already gone).
	Pending bool
	// RetryCount is the pending_deletes.retry_count of a queued delete.
	RetryCount int
}

// Report is the outcome of a planning pass.
type Report struct {
	Materialized        map[string]recurrence.Result
	Intents             []Intent
	ClearedUnchanged    int
	SkippedWithoutEvent int
	MissingWriteTarget  bool
}

// PutOutcome is what a successful PUT tells the store.
type PutOutcome struct {
	Href        string
	ETag        string
	Sequence    int
	Fingerprint string
}

// Engine coordinates materialization and remote intents.
type Engine struct {
	Store *store.Store
	// WriteCalendarURL is the single iCloud write calendar (PLAN 5.1).
	WriteCalendarURL string
	// WriteCalendarID is the calendars.id of the write calendar; it keys the
	// sync_state row of the write path.
	WriteCalendarID string
	// Now is injectable so tests can pin the window.
	Now func() time.Time

	// Network wiring. Every hook is optional so the network-free planner tests
	// can keep using a bare Engine.
	//
	// Credentials resolves the provider credentials (app: DPAPI vault).
	Credentials func(ctx context.Context, source caldav.Source) (caldav.Credentials, error)
	// ProviderURL resolves the discovery base URL of a provider.
	ProviderURL func(ctx context.Context, source caldav.Source) (string, error)
	// ReadWindowWeeks returns the ±weeks read window of the external cache.
	ReadWindowWeeks func() int
	// HTTPClient injects the transport (tests pass the httptest client).
	HTTPClient *http.Client
	// Logf logs a line; the sink must redact secrets (secret.Logger does).
	Logf func(format string, args ...any)
	// RedactError sanitises provider errors before they are logged or stored.
	RedactError func(error) error

	// DisableFingerprintShortCircuit is a test-only switch: it forces every
	// planned PUT through even when the content fingerprint is unchanged, which
	// is how the AC-5 idempotency assertion is proven to be load-bearing.
	// Production code never sets it.
	DisableFingerprintShortCircuit bool

	// gate serialises the sync round with local UI writes (PLAN 7 并发安全);
	// rounds makes a concurrent SyncOnce a deterministic skip instead of a queue.
	gate   sync.Mutex
	rounds sync.Mutex

	// missing counts the consecutive complete enumerations that did not list an
	// onelook-* resource (PLAN 5.4 rule 3). It is in-memory on purpose: a restart
	// starts the observation over instead of inheriting a stale suspicion.
	missingMu sync.Mutex
	missing   map[string]int
}

// Edit runs a local write (UI edit) while holding the same gate as SyncOnce, so
// a user edit never interleaves with a sync round. Lock order is gate first,
// then the store's writeMu, which SyncOnce also keeps.
func (e *Engine) Edit(fn func() error) error {
	e.gate.Lock()
	defer e.gate.Unlock()
	return fn()
}

// New creates an engine.
func New(st *store.Store) *Engine {
	return &Engine{Store: st, Now: time.Now}
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Prepare performs every local step of PLAN 7 steps 1-2 and returns the intents
// that step 3-4 would execute. It is safe to call repeatedly: unchanged rows
// produce no intent.
func (e *Engine) Prepare(ctx context.Context) (Report, error) {
	report := Report{MissingWriteTarget: e.WriteCalendarURL == ""}

	now := e.now()
	materialized, err := recurrence.MaterializeAll(ctx, e.Store, now)
	if err != nil {
		return report, err
	}
	report.Materialized = materialized

	dirty, err := e.Store.ListDirtyOccurrences(ctx)
	if err != nil {
		return report, err
	}

	seriesCache := map[string]store.Series{}
	loadSeries := func(id string) (store.Series, error) {
		if s, ok := seriesCache[id]; ok {
			return s, nil
		}
		s, err := e.Store.GetSeries(ctx, id)
		if err != nil {
			return store.Series{}, err
		}
		seriesCache[id] = s
		return s, nil
	}

	var intents []Intent
	for _, o := range dirty {
		series, err := loadSeries(o.SeriesID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				// Series disappeared between materialize and planning; the row
				// will be handled by the delete path on the next pass.
				continue
			}
			return report, err
		}

		switch o.Status {
		case store.StatusActive, store.StatusOverridden:
			if e.WriteCalendarURL == "" {
				continue
			}
			intent, unchanged, err := planPut(series, o, now, !e.DisableFingerprintShortCircuit)
			if err != nil {
				return report, err
			}
			if unchanged {
				// Content identical: clear the dirty flag without any request.
				if err := e.markClean(ctx, o.ID); err != nil {
					return report, err
				}
				report.ClearedUnchanged++
				continue
			}
			intents = append(intents, intent)
		case store.StatusSkipped, store.StatusDeleted:
			if o.ICloudHref == "" && o.SyncedAt == nil {
				// Nothing was ever written for this slot.
				report.SkippedWithoutEvent++
				if err := e.markClean(ctx, o.ID); err != nil {
					return report, err
				}
				continue
			}
			intents = append(intents, Intent{
				Kind:         IntentDelete,
				OccurrenceID: o.ID,
				SeriesID:     o.SeriesID,
				UID:          o.ICloudUID,
				Href:         o.ICloudHref,
				ETag:         o.ETag,
			})
		}
	}

	pending, err := e.Store.ListPendingDeletes(ctx)
	if err != nil {
		return report, err
	}
	for _, p := range pending {
		intents = append(intents, Intent{
			Kind:       IntentDelete,
			UID:        p.ICloudUID,
			Href:       p.ICloudHref,
			ETag:       p.ETag,
			Pending:    true,
			RetryCount: p.RetryCount,
		})
	}

	sort.SliceStable(intents, func(i, j int) bool {
		if intents[i].Kind != intents[j].Kind {
			return intents[i].Kind < intents[j].Kind
		}
		return intents[i].UID < intents[j].UID
	})
	report.Intents = intents
	return report, nil
}

// planPut renders one occurrence and reports whether it already matches what was
// pushed last time. allowShortCircuit is false only in the AC-5 negative test.
func planPut(series store.Series, o store.Occurrence, now time.Time, allowShortCircuit bool) (Intent, bool, error) {
	loc, err := recurrence.LocFor(series.Timezone)
	if err != nil {
		return Intent{}, false, err
	}
	if o.StartMS == nil || o.EndMS == nil {
		return Intent{}, false, fmt.Errorf("sync: occurrence %s has no start/end", o.ID)
	}

	sequence := o.Sequence
	body, err := buildBody(series, o, sequence, now, loc)
	if err != nil {
		return Intent{}, false, err
	}
	fingerprint := ics.Fingerprint(body)
	if allowShortCircuit && o.Fingerprint != "" && fingerprint == o.Fingerprint {
		return Intent{}, true, nil
	}
	if o.Fingerprint != "" {
		// Real change: bump SEQUENCE once (PLAN 3 "sequence 每次 PUT 递增").
		sequence = o.Sequence + 1
		body, err = buildBody(series, o, sequence, now, loc)
		if err != nil {
			return Intent{}, false, err
		}
		fingerprint = ics.Fingerprint(body)
	}

	return Intent{
		Kind:         IntentPut,
		OccurrenceID: o.ID,
		SeriesID:     o.SeriesID,
		UID:          o.ICloudUID,
		Href:         o.ICloudHref,
		ETag:         o.ETag,
		Sequence:     sequence,
		Fingerprint:  fingerprint,
		Body:         body,
	}, false, nil
}

func buildBody(series store.Series, o store.Occurrence, sequence int, now time.Time, loc *time.Location) (string, error) {
	return ics.Build(ics.BuildInput{
		UID:         o.ICloudUID,
		Summary:     series.Title,
		Description: series.Notes,
		AllDay:      o.AllDay,
		Start:       time.UnixMilli(*o.StartMS),
		End:         time.UnixMilli(*o.EndMS),
		Sequence:    sequence,
		Now:         now,
		Zone:        loc,
	})
}

func (e *Engine) markClean(ctx context.Context, occurrenceID string) error {
	return e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE occurrences SET dirty = 0 WHERE id = ?`, occurrenceID)
		if err != nil {
			return fmt.Errorf("sync: clear dirty %q: %w", occurrenceID, err)
		}
		return nil
	})
}

// ApplyPutSuccess records a successful PUT (step 3 bookkeeping): href, etag,
// sequence, fingerprint, synced_at and dirty=0. A written row is by definition
// not phone-deleted any more, and the read-back must stop treating its UID as
// missing (PLAN 5.4 recovery path).
func (e *Engine) ApplyPutSuccess(ctx context.Context, occurrenceID string, out PutOutcome) error {
	var uid string
	err := e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE occurrences SET
				icloud_href = ?, etag = ?, sequence = ?, fingerprint = ?,
				dirty = 0, synced_at = ?, phone_deleted_at = NULL
			WHERE id = ?`,
			out.Href, out.ETag, out.Sequence, out.Fingerprint, e.now().UnixMilli(), occurrenceID); err != nil {
			return fmt.Errorf("sync: record PUT of %q: %w", occurrenceID, err)
		}
		err := tx.QueryRow(`SELECT icloud_uid FROM occurrences WHERE id = ?`, occurrenceID).Scan(&uid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // the row disappeared between planning and writing
		}
		return err
	})
	if err != nil {
		return err
	}
	e.clearMissing(uid)
	return nil
}

// ApplyDeleteSuccess records a successful DELETE and clears the queue entry.
func (e *Engine) ApplyDeleteSuccess(ctx context.Context, uid, occurrenceID string) error {
	return e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		if occurrenceID != "" {
			_, err := tx.Exec(`UPDATE occurrences
				SET icloud_href = NULL, etag = NULL, synced_at = NULL, dirty = 0
				WHERE id = ?`, occurrenceID)
			if err != nil {
				return fmt.Errorf("sync: clear remote link of %q: %w", occurrenceID, err)
			}
		}
		if _, err := tx.Exec(`DELETE FROM pending_deletes WHERE icloud_uid = ?`, uid); err != nil {
			return fmt.Errorf("sync: clear pending delete %q: %w", uid, err)
		}
		return nil
	})
}

// RecordError stores the last error of a calendar (PLAN 7 step 6). The message
// must already be redacted by the caller.
func (e *Engine) RecordError(ctx context.Context, calendarID string, err error) error {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	return e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		if err := store.SetSyncStateTx(tx, store.SyncState{
			CalendarID: calendarID,
			LastError:  msg,
		}); err != nil {
			return err
		}
		return store.SetCalendarStatusTx(tx, calendarID, nil, msg)
	})
}

// RecordSuccess marks a calendar as successfully synced now.
func (e *Engine) RecordSuccess(ctx context.Context, calendarID string) error {
	return e.RecordSuccessAt(ctx, calendarID, time.Now().UnixMilli())
}

// RecordSuccessAt marks a calendar as successfully synced at ms and clears a
// previous error. Registered calendars also get their own row refreshed.
func (e *Engine) RecordSuccessAt(ctx context.Context, calendarID string, ms int64) error {
	return e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		if err := store.SetSyncStateTx(tx, store.SyncState{
			CalendarID: calendarID,
			LastSyncAt: &ms,
		}); err != nil {
			return err
		}
		return store.SetCalendarStatusTx(tx, calendarID, &ms, "")
	})
}
