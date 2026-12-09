package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"onelook/internal/caldav"
	"onelook/internal/ics"
	"onelook/internal/recurrence"
	"onelook/internal/store"
)

// maxCalendarReads bounds how many read-only calendars are refreshed at once.
// Each calendar is an independent REPORT (+ per-event GETs), so this turns N
// sequential round trips into roughly one.
const maxCalendarReads = 4

// Errors of the network half.
var (
	// ErrSyncInProgress means another SyncOnce still owns the round; the caller
	// did not touch the network or the database.
	ErrSyncInProgress = errors.New("sync: another round is already running")
	// ErrNoWriteCalendar means no iCloud write calendar is configured yet.
	ErrNoWriteCalendar = errors.New("sync: no iCloud write calendar is configured")
	// ErrNotConfigured means a provider has no URL/credentials.
	ErrNotConfigured = errors.New("sync: provider is not configured")
)

// WriteStateID is the sync_state key of the write path when the write calendar
// has no registered calendars row yet.
const WriteStateID = "icloud:write"

// DefaultReadWindowWeeks is the ±weeks window of the external cache.
const DefaultReadWindowWeeks = 4

// CalendarResult is the outcome of one read-only calendar refresh.
type CalendarResult struct {
	CalendarID  string
	Source      string
	DisplayName string
	Events      int
	// Err is the redacted failure of this calendar; a failure keeps the
	// previous cache and never aborts the round.
	Err error
	// Warning is set when the calendar was skipped this round without being a
	// failure, keeping the previous cache on screen and recording no calendar
	// error:
	//
	//   - its collection refused the REPORT (400/403/404), or
	//   - its listing returned resources but every per-resource GET answered 404
	//     (WeCom's deletion marker), so the cache is kept rather than emptied.
	Warning string
}

// SyncResult summarises one full round.
type SyncResult struct {
	StartedAt  time.Time
	FinishedAt time.Time

	Calendars []CalendarResult
	// Warnings are the per-calendar degradations of this round (a read-only
	// collection the server refuses to REPORT). They are shown to the user and
	// never become the round's error or the sticky lastError.
	Warnings []string

	Materialized       map[string]recurrence.Result
	OccurrencesChanged bool
	// Readback is the read-back pass over the write calendar.
	Readback         ReadbackResult
	Planned          int
	Pushed           int
	Deleted          int
	Failed           int
	QueuedDeletes    int
	AbandonedDeletes int

	WriteCalendarMissing bool
}

// SyncOnce runs one complete synchronisation round:
//
//  1. read every selected read-only calendar and commit each of them
//     atomically (a failure keeps that calendar's previous cache),
//  2. materialize the local window,
//     3./4. push dirty occurrences and retry pending deletes,
//     5./6. record sync_state and return a summary the caller turns into tray
//     state plus sync:status / sync:error / occurrence:changed events.
//
// Network calls never run inside a database transaction.
func (e *Engine) SyncOnce(ctx context.Context) (SyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.rounds.TryLock() {
		// A second concurrent round is a skip, not a queue: the scheduler and the
		// tray keep a single round and the caller can show "同步中".
		return SyncResult{}, ErrSyncInProgress
	}
	defer e.rounds.Unlock()
	// A local UI write in progress delays the round slightly; it never makes the
	// round fail (so the tray cannot get stuck in "syncing").
	e.gate.Lock()
	defer e.gate.Unlock()

	res := SyncResult{StartedAt: e.now()}

	var firstErr error
	note := func(err error) {
		if err == nil {
			return
		}
		err = e.redact(err)
		if firstErr == nil {
			firstErr = err
		}
	}

	// ---- step 1: refresh the read-only calendars ---------------------------
	//
	// The calendars are independent, so they are read in parallel (bounded) and
	// the write-calendar read-back runs alongside them: a round costs about one
	// round trip instead of one per calendar.
	type readbackOutcome struct {
		result   ReadbackResult
		err      error
		started  time.Time
		finished time.Time
	}
	readbackCh := make(chan readbackOutcome, 1)
	go func() {
		started := e.now()
		result, err := e.readbackWriteCalendar(ctx)
		readbackCh <- readbackOutcome{result: result, err: err, started: started, finished: e.now()}
	}()

	readStarted := e.now()
	cals, err := e.readableCalendars(ctx)
	if err != nil {
		note(err)
		e.logf("sync: list calendars: %v", err)
	} else {
		results := make([]CalendarResult, len(cals))
		var wg sync.WaitGroup
		sem := make(chan struct{}, maxCalendarReads)
		for i := range cals {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[i] = e.syncExternalCalendar(ctx, cals[i])
			}(i)
		}
		wg.Wait()
		for i, result := range results {
			if result.Warning != "" {
				// A degraded calendar is a warning, not a failure: the round keeps
				// going and firstErr stays empty.
				res.Warnings = append(res.Warnings, result.Warning)
				e.logf("sync: %s", result.Warning)
			}
			if result.Err != nil {
				e.logf("sync: calendar %q (%s) failed, keeping the previous cache: %v",
					cals[i].DisplayName, cals[i].Source, result.Err)
				note(result.Err)
			}
			res.Calendars = append(res.Calendars, result)
		}
	}

	// ---- step 1b: read back the write calendar -----------------
	//
	// One full enumeration per round, href + getetag only, BEFORE Prepare so a
	// phone-side deletion is visible to the same round that materializes. A
	// failure never judges a deletion; it is reported like any other step.
	readFinished := e.now()
	rb := <-readbackCh
	res.Readback = rb.result
	if rb.err != nil {
		note(rb.err)
		e.logf("sync: read back the write calendar: %v", rb.err)
	}

	// ---- step 2 + planning for steps 3/4 ----------------------------------
	prepareStarted := e.now()
	report, err := e.Prepare(ctx)
	prepareFinished := e.now()
	if err != nil {
		note(err)
		e.logf("sync: local planning failed: %v", err)
		res.FinishedAt = e.now()
		e.recordFailure(ctx, err)
		return res, firstErr
	}
	res.Materialized = report.Materialized
	res.OccurrencesChanged = materializationChanged(report.Materialized)
	res.WriteCalendarMissing = report.MissingWriteTarget
	res.Planned = len(report.Intents)
	if report.MissingWriteTarget {
		e.logf("sync: no iCloud write calendar configured; %d local occurrence(s) stay queued",
			len(report.Intents))
	}

	// ---- step 3/4: push dirty occurrences and retry pending deletes -------
	pushStarted := e.now()
	var writeErr error
	if len(report.Intents) > 0 {
		writeErr = e.pushIntents(ctx, report.Intents, &res)
		if writeErr != nil {
			note(writeErr)
		}
	}

	pushFinished := e.now()
	res.FinishedAt = pushFinished
	e.logf("sync: timings read=%s readback=%s prepare=%s push=%s",
		readFinished.Sub(readStarted).Round(time.Millisecond),
		rb.finished.Sub(rb.started).Round(time.Millisecond),
		prepareFinished.Sub(prepareStarted).Round(time.Millisecond),
		pushFinished.Sub(pushStarted).Round(time.Millisecond))
	// One line of evidence for "why was the sync slow": the round duration and
	// the number of network-visible operations.
	e.logf("sync: round finished in %s (calendars=%d, planned=%d, pushed=%d, deleted=%d, queued=%d, failed=%d, warnings=%d)",
		res.FinishedAt.Sub(res.StartedAt).Round(time.Millisecond), len(res.Calendars),
		res.Planned, res.Pushed, res.Deleted, res.QueuedDeletes, res.Failed, len(res.Warnings))
	if writeErr != nil {
		// The write path's own sync_state row; read-calendar failures already
		// recorded theirs per calendar.
		e.recordFailure(ctx, writeErr)
	} else {
		if err := e.RecordSuccessAt(ctx, e.stateID(), res.FinishedAt.UnixMilli()); err != nil {
			e.logf("sync: record success: %v", err)
		}
	}
	return res, firstErr
}

// pushIntents executes the planned remote operations one by one and returns the
// first failure. Every result is written back after the request returns, never
// inside a transaction.
func (e *Engine) pushIntents(ctx context.Context, intents []Intent, res *SyncResult) error {
	client, err := e.writeClient(ctx)
	if err != nil {
		e.logf("sync: cannot push %d remote operation(s): %v", len(intents), err)
		return err
	}
	var firstErr error
	note := func(err error) {
		if err == nil {
			return
		}
		err = e.redact(err)
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, intent := range intents {
		switch intent.Kind {
		case IntentPut:
			out, putErr := client.Put(ctx, intent.UID, intent.Body, intent.ETag)
			if putErr != nil {
				res.Failed++
				putErr = e.redact(putErr)
				e.logf("sync: PUT %s failed (dirty stays 1): %v", intent.UID, putErr)
				note(putErr)
				continue
			}
			etag := out.ETag
			if etag == "" {
				// Some servers do not echo an ETag; keep the previous one so a
				// later change still gets the 412 probe recovery path.
				etag = intent.ETag
			}
			if err := e.ApplyPutSuccess(ctx, intent.OccurrenceID, PutOutcome{
				Href:        out.Href,
				ETag:        etag,
				Sequence:    intent.Sequence,
				Fingerprint: intent.Fingerprint,
			}); err != nil {
				note(err)
				e.logf("sync: record PUT of %s: %v", intent.UID, err)
				continue
			}
			res.Pushed++

		case IntentDelete:
			if intent.Pending && intent.RetryCount > store.MaxDeleteRetries {
				// Beyond the retry budget: log once per round and stop calling
				// the network (the queue row is kept for diagnostics).
				res.AbandonedDeletes++
				e.logf("sync: remote delete of %s failed %d time(s); giving up, not retrying again",
					intent.UID, intent.RetryCount)
				continue
			}
			if err := client.Delete(ctx, intent.UID, intent.Href, intent.ETag); err != nil {
				res.Failed++
				err = e.redact(err)
				e.logf("sync: DELETE %s failed: %v", intent.UID, err)
				note(err)
				e.parkFailedDelete(ctx, intent, res)
				continue
			}
			if err := e.ApplyDeleteSuccess(ctx, intent.UID, intent.OccurrenceID); err != nil {
				note(err)
				e.logf("sync: record DELETE of %s: %v", intent.UID, err)
				continue
			}
			res.Deleted++
		}
	}
	return firstErr
}

// parkFailedDelete keeps a failed DELETE for a later round. A queued delete that
// keeps failing only bumps its retry counter.
func (e *Engine) parkFailedDelete(ctx context.Context, intent Intent, res *SyncResult) {
	if intent.Pending {
		count, err := e.Store.BumpPendingDeleteRetry(ctx, intent.UID)
		if err != nil {
			e.logf("sync: bump retry of %s: %v", intent.UID, err)
			return
		}
		if count > store.MaxDeleteRetries {
			e.logf("sync: remote delete of %s failed %d time(s); giving up, not retrying again",
				intent.UID, count)
			res.AbandonedDeletes++
		}
		return
	}
	err := e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		if err := store.AddPendingDeleteTx(tx, store.PendingDelete{
			ICloudUID:  intent.UID,
			ICloudHref: intent.Href,
			ETag:       intent.ETag,
			CreatedAt:  e.now().UnixMilli(),
		}); err != nil {
			return err
		}
		// The queue owns the delete now; clearing dirty stops the same row from
		// planning a second DELETE outside the retry counter.
		if _, err := tx.Exec(`UPDATE occurrences SET dirty = 0 WHERE id = ?`, intent.OccurrenceID); err != nil {
			return fmt.Errorf("sync: park occurrence %q: %w", intent.OccurrenceID, err)
		}
		return nil
	})
	if err != nil {
		e.logf("sync: queue delete of %s: %v", intent.UID, err)
		return
	}
	res.QueuedDeletes++
}

// ------------------------------------------------------- external calendars

// readableCalendars returns the registrations the round may read: selected
// read-only calendars. The write calendar is not a display source.
func (e *Engine) readableCalendars(ctx context.Context) ([]store.Calendar, error) {
	all, err := e.Store.ListCalendars(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.Calendar, 0, len(all))
	for _, cal := range all {
		if cal.IsWrite || !cal.IsRead {
			continue
		}
		out = append(out, cal)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		return out[i].URL < out[j].URL
	})
	return out, nil
}

// syncExternalCalendar fetches, parses and commits ONE calendar. Fetch and parse
// complete before the transaction opens, so a failure leaves the cache intact.
func (e *Engine) syncExternalCalendar(ctx context.Context, cal store.Calendar) CalendarResult {
	started := e.now()
	if cal.Source == store.SourceICS {
		// A subscription has no CalDAV collection: the whole feed is one GET.
		return e.syncICSFeed(ctx, cal, started)
	}
	result := CalendarResult{CalendarID: cal.ID, Source: cal.Source, DisplayName: cal.DisplayName}

	source := caldav.Source(cal.Source)
	if source != caldav.SourceWeCom && source != caldav.SourceICloud {
		result.Err = fmt.Errorf("%w: unknown calendar source %q", ErrNotConfigured, cal.Source)
		return result
	}
	creds, err := e.credentials(ctx, source)
	if err != nil {
		result.Err = e.parkCalendarError(ctx, cal.ID, err)
		return result
	}
	// Incremental fetch: hand the read client the bodies of the last round so
	// resources whose listing ETag is unchanged are not downloaded again.
	opts := append(e.clientOptions(), caldav.WithLogf(e.logf))
	if bodies, err := e.Store.ExternalEventBodies(ctx, cal.ID); err == nil && len(bodies) > 0 {
		cache := make(map[string]caldav.CachedResource, len(bodies))
		for href, body := range bodies {
			cache[href] = caldav.CachedResource{ETag: body.ETag, Data: body.RawICS}
		}
		opts = append(opts, caldav.WithResourceCache(cache))
	} else if err != nil {
		e.logf("sync: read cached bodies of %q: %v", cal.DisplayName, err)
	}
	client, err := caldav.NewReadClient(source, cal.URL, creds, opts...)
	if err != nil {
		result.Err = e.parkCalendarError(ctx, cal.ID, err)
		return result
	}

	from, to := e.readWindow()
	raws, err := client.FetchEvents(ctx, cal.URL, from, to)
	if err != nil {
		if caldav.IsCollectionReadDenied(err) {
			// Only the collection-level REPORT degrades: the server refuses to
			// list THIS read-only calendar (WeCom answers 404 on some
			// collections). Keep the old cache, warn, and write no calendar
			// error so lastError stays clean.
			result.Warning = e.calendarWarning(cal, err)
			return result
		}
		if errors.Is(err, caldav.ErrAllDeleted) {
			// The listing came back, but every single resource GET answered 404.
			// A whole window cannot be deleted at once: keep the previous cache
			// and warn, so a server hiccup cannot wipe the calendar.
			result.Warning = e.allDeletedWarning(cal, err)
			return result
		}
		result.Err = e.parkCalendarError(ctx, cal.ID, err)
		return result
	}
	events, err := parseRawEvents(raws, cal)
	if err != nil {
		result.Err = e.parkCalendarError(ctx, cal.ID, err)
		return result
	}

	fetchedAt := e.now().UnixMilli()
	err = e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, _, err := store.ApplyExternalCalendarTx(tx, cal.ID, events, fetchedAt); err != nil {
			return err
		}
		return store.SetCalendarStatusTx(tx, cal.ID, &fetchedAt, "")
	})
	if err != nil {
		result.Err = e.parkCalendarError(ctx, cal.ID, err)
		return result
	}
	result.Events = len(events)
	e.logf("sync: %s「%s」 %d event(s) in %s", providerLabel(cal.Source), calendarName(cal),
		len(events), e.now().Sub(started).Round(time.Millisecond))
	return result
}

// parkCalendarError records a redacted per-calendar failure and returns it.
func (e *Engine) parkCalendarError(ctx context.Context, calendarID string, err error) error {
	redacted := e.redact(err)
	if recordErr := e.RecordError(ctx, calendarID, redacted); recordErr != nil {
		e.logf("sync: record calendar error: %v", recordErr)
	}
	return redacted
}

// calendarWarning renders the warning of one skipped read-only calendar.
//
// It carries provider, calendar name, method and status code only — the URL comes
// from caldav.StatusError and is already redacted. Never a body, never a
// credential.
func (e *Engine) calendarWarning(cal store.Calendar, err error) string {
	var se *caldav.StatusError
	method, target, status := "", "", 0
	if errors.As(err, &se) && se != nil {
		method, target, status = se.Method, se.URL, se.Status
	}
	msg := fmt.Sprintf("%s (%s)「%s」本轮未同步：%s %s 返回 HTTP %d；显示的是旧缓存",
		providerLabel(cal.Source), cal.Source, calendarName(cal), method, target, status)
	return e.redactText(msg)
}

// allDeletedWarning renders the conservative "every listed resource 404ed" case.
// The previous cache is kept: the alternative (pruning the whole calendar in one
// round) would erase the user's view because of a single server hiccup.
func (e *Engine) allDeletedWarning(cal store.Calendar, err error) string {
	listed := 0
	var all *caldav.AllDeletedError
	if errors.As(err, &all) && all != nil {
		listed = all.Listed
	}
	msg := fmt.Sprintf("%s (%s)「%s」本轮未同步：列表返回 %d 条事件但全部 404（视为已删除），保留旧缓存",
		providerLabel(cal.Source), cal.Source, calendarName(cal), listed)
	return e.redactText(msg)
}

// calendarName is the user-facing label of one registration.
func calendarName(cal store.Calendar) string {
	if name := strings.TrimSpace(cal.DisplayName); name != "" {
		return name
	}
	return cal.ID
}

// providerLabel is the user-facing name of a calendar source.
func providerLabel(source string) string {
	switch source {
	case store.SourceWeCom:
		return "企业微信日历"
	case store.SourceICloud:
		return "iCloud 日历"
	case store.SourceICS:
		return "ICS 订阅"
	default:
		return source
	}
}

// parseRawEvents turns fetched ICS resources into cache rows. A resource that
// cannot be parsed fails the whole calendar, because a partial keep+prune would
// silently drop events.
func parseRawEvents(raws []caldav.RawEvent, cal store.Calendar) ([]store.ExternalEvent, error) {
	loc, err := recurrence.LocFor(store.DefaultTimezone)
	if err != nil {
		return nil, err
	}
	out := make([]store.ExternalEvent, 0, len(raws))
	for _, raw := range raws {
		events, err := ics.ParseCalendar(raw.Data, loc)
		if err != nil {
			return nil, fmt.Errorf("sync: parse %s of %q: %w", raw.Href, cal.DisplayName, err)
		}
		out = append(out, externalEventsFrom(events, cal, raw.ETag, raw.Href, raw.Data)...)
	}
	return out, nil
}

// externalEventsFrom maps parsed VEVENTs to cache rows.
//
// etag/href/rawICS describe the fetch unit the events came from: one CalDAV
// resource (its own href, etag and body) or one whole feed (the feed URL, the
// feed etag and NO body). A feed body is the same string for every row, so
// storing it per event would multiply an 8 MiB holiday calendar by the number of
// events in it for no gain — the conditional GET already covers that case.
func externalEventsFrom(events []ics.Event, cal store.Calendar, etag, href, rawICS string) []store.ExternalEvent {
	out := make([]store.ExternalEvent, 0, len(events))
	for _, ev := range events {
		start, end := ev.Start.UnixMilli(), ev.End.UnixMilli()
		out = append(out, store.ExternalEvent{
			CalendarID:   cal.ID,
			UID:          ev.UID,
			RecurrenceID: ev.RecurrenceID,
			Summary:      ev.Summary,
			Description:  ev.Description,
			Location:     ev.Location,
			StartMS:      &start,
			EndMS:        &end,
			AllDay:       ev.AllDay,
			RRule:        ev.RRule,
			ETag:         etag,
			Href:         href,
			RawICS:       rawICS,
		})
	}
	return out
}

// readWindow is the ±ReadWindowWeeks window of the external cache.
func (e *Engine) readWindow() (time.Time, time.Time) {
	weeks := DefaultReadWindowWeeks
	if e.ReadWindowWeeks != nil {
		if v := e.ReadWindowWeeks(); v > 0 {
			weeks = v
		}
	}
	now := e.now()
	span := time.Duration(weeks) * 7 * 24 * time.Hour
	return now.Add(-span), now.Add(span)
}

// materializationChanged reports whether the window materialization created,
// moved or deleted anything (the trigger for occurrence:changed).
func materializationChanged(materialized map[string]recurrence.Result) bool {
	for _, result := range materialized {
		if result.Created > 0 || result.Updated > 0 || result.Deleted > 0 {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- internals

// writeClient builds the client of the single configured write calendar.
func (e *Engine) writeClient(ctx context.Context) (*caldav.WriteClient, error) {
	target := strings.TrimSpace(e.WriteCalendarURL)
	if target == "" {
		return nil, ErrNoWriteCalendar
	}
	creds, err := e.credentials(ctx, caldav.SourceICloud)
	if err != nil {
		return nil, err
	}
	return caldav.NewWriteClient(caldav.SourceICloud, target, creds, e.clientOptions()...)
}

func (e *Engine) credentials(ctx context.Context, source caldav.Source) (caldav.Credentials, error) {
	if e.Credentials == nil {
		return caldav.Credentials{}, nil
	}
	return e.Credentials(ctx, source)
}

func (e *Engine) clientOptions() []caldav.Option {
	if e.HTTPClient == nil {
		return nil
	}
	return []caldav.Option{caldav.WithHTTPClient(e.HTTPClient)}
}

// stateID is the sync_state key of the write path.
func (e *Engine) stateID() string {
	if strings.TrimSpace(e.WriteCalendarID) != "" {
		return e.WriteCalendarID
	}
	return WriteStateID
}

func (e *Engine) recordFailure(ctx context.Context, err error) {
	if err == nil || e.Store == nil {
		return
	}
	if recordErr := e.RecordError(ctx, e.stateID(), err); recordErr != nil {
		e.logf("sync: record error: %v", recordErr)
	}
}

func (e *Engine) redact(err error) error {
	if err == nil {
		return nil
	}
	if e.RedactError != nil {
		return e.RedactError(err)
	}
	return err
}

// redactText redacts a message that has no error value (binding results).
func (e *Engine) redactText(msg string) string {
	if e.RedactError == nil {
		return msg
	}
	return e.RedactError(errors.New(msg)).Error()
}

func (e *Engine) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}
