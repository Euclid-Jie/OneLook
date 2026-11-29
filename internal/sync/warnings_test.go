package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"onelook/internal/caldav"
	"onelook/internal/store"
)

// This file pins the error grading of a sync round (bug: one refused read-only
// collection aborted the whole "立即同步" with "caldav: not found ... REPORT").
//
// Rule under test: ONLY a 400/403/404 answer to the collection-level REPORT
// degrades to a per-calendar warning (old cache kept, round succeeds). Every
// other status, the resource GETs, transport failures and malformed bodies stay
// errors.

// cachedRow is the part of a cached external event the assertions compare.
type cachedRow struct {
	UID       string
	Summary   string
	ETag      string
	FetchedAt int64
}

// cacheRows reads the raw cache of one calendar straight from SQLite so a
// "the old value is kept" assertion cannot be fooled by a reader that filters.
func cacheRows(t *testing.T, st *store.Store, calendarID string) map[string]cachedRow {
	t.Helper()
	rows, err := st.DB().QueryContext(context.Background(),
		`SELECT uid, COALESCE(summary,''), COALESCE(etag,''), COALESCE(fetched_at,0)
		   FROM external_events WHERE calendar_id = ? ORDER BY uid`, calendarID)
	if err != nil {
		t.Fatalf("read cache rows: %v", err)
	}
	defer rows.Close()
	out := map[string]cachedRow{}
	for rows.Next() {
		var r cachedRow
		if err := rows.Scan(&r.UID, &r.Summary, &r.ETag, &r.FetchedAt); err != nil {
			t.Fatalf("scan cache row: %v", err)
		}
		out[r.UID] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate cache rows: %v", err)
	}
	return out
}

// seedCachedEvent writes one cache row with an explicit fetched_at.
func seedCachedEvent(t *testing.T, st *store.Store, calendarID, uid, summary, etag string, fetchedAt int64) {
	t.Helper()
	start := testNow().Add(-24 * time.Hour).UnixMilli()
	end := start + int64(time.Hour/time.Millisecond)
	err := st.WithTx(context.Background(), func(tx *sql.Tx) error {
		return store.UpsertExternalEventTx(tx, store.ExternalEvent{
			CalendarID: calendarID,
			UID:        uid,
			Summary:    summary,
			ETag:       etag,
			StartMS:    &start,
			EndMS:      &end,
			FetchedAt:  fetchedAt,
		})
	})
	if err != nil {
		t.Fatalf("seed cache row %q: %v", uid, err)
	}
}

// calendarByID returns the stored registration (last_error / last_sync_at).
func calendarByID(t *testing.T, st *store.Store, id string) store.Calendar {
	t.Helper()
	cals, err := st.ListCalendars(context.Background())
	if err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	for _, c := range cals {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("calendar %q is not registered", id)
	return store.Calendar{}
}

// TestCalendarWarnings is AC-S2: two read-only calendars, one refused by the
// server and one healthy. The round succeeds, the healthy calendar is refreshed,
// the refused one keeps its previous cache and the user sees a warning.
func TestCalendarWarnings(t *testing.T) {
	const oldFetchedAt = int64(1_700_000_000_000)

	for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusBadRequest} {
		t.Run("report-"+strconv.Itoa(status), func(t *testing.T) {
			ctx := context.Background()
			st := openStore(t)
			mock := newMockCalDAV(t)

			// The refused calendar: WeCom, stored WITHOUT the trailing slash on
			// purpose (the real registration form).
			wecomURL := mock.URL() + "/calendar"
			mock.setReportStatus("/calendar/", status)
			// The healthy calendar: iCloud with one inlined event.
			workURL := mock.URL() + "/123/calendars/work/"
			mock.setReport("/123/calendars/work/", map[string]string{
				"/123/calendars/work/a1.ics": timedICS("work-1", "值班",
					"20261201T010000Z", "20261201T020000Z", ""),
			})

			wecom := registerCalendar(t, st, store.SourceWeCom, wecomURL, "企微日历", true, false)
			work := registerCalendar(t, st, store.SourceICloud, workURL, "work", true, false)
			seedCachedEvent(t, st, wecom.ID, "wecom-old", "旧缓存事件", `"old-etag"`, oldFetchedAt)
			before := cacheRows(t, st, wecom.ID)
			if len(before) != 1 {
				t.Fatalf("seed = %+v; want one cached row", before)
			}

			engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
			res, err := engine.SyncOnce(ctx)
			if err != nil {
				t.Fatalf("SyncOnce: %v; a refused read-only collection must not fail the round", err)
			}

			// ---- the round succeeded and the healthy calendar was refreshed ---
			if n, err := st.CountExternalEvents(ctx, work.ID); err != nil || n != 1 {
				t.Fatalf("work cache = %d (err %v); want the fresh event", n, err)
			}
			if state, err := st.GetSyncState(ctx, WriteStateID); err != nil {
				t.Fatalf("GetSyncState: %v", err)
			} else if state.LastError != "" {
				t.Fatalf("write-path sync_state last_error = %q; a warning is not a failure", state.LastError)
			}

			// ---- the refused calendar still shows its old cache --------------
			after := cacheRows(t, st, wecom.ID)
			if len(after) != len(before) {
				t.Fatalf("wecom cache = %+v; want the untouched previous rows %+v", after, before)
			}
			if got, want := after["wecom-old"], before["wecom-old"]; got != want {
				t.Fatalf("wecom cache row = %+v; want the previous value %+v", got, want)
			}

			// ---- the warning carries provider, name, method and status -------
			if len(res.Warnings) != 1 {
				t.Fatalf("warnings = %v; want exactly one", res.Warnings)
			}
			warning := res.Warnings[0]
			for _, want := range []string{"企微日历", string(caldav.SourceWeCom), "REPORT",
				strconv.Itoa(status), "旧缓存"} {
				if !strings.Contains(warning, want) {
					t.Fatalf("warning %q does not contain %q", warning, want)
				}
			}
			if strings.Contains(warning, "onlk-") || strings.Contains(warning, "app-password") {
				t.Fatalf("warning leaks a credential: %q", warning)
			}

			// ---- the degraded calendar recorded no error --------------------
			stored := calendarByID(t, st, wecom.ID)
			if stored.LastError != "" {
				t.Fatalf("calendars.last_error = %q; a warning must not write an error", stored.LastError)
			}
			if stored.LastSyncAt != nil {
				t.Fatalf("calendars.last_sync_at = %v; a skipped calendar was not synced", *stored.LastSyncAt)
			}
			if state, err := st.GetSyncState(ctx, wecom.ID); err != nil {
				t.Fatalf("GetSyncState(wecom): %v", err)
			} else if state.LastError != "" {
				t.Fatalf("sync_state.last_error = %q; want empty", state.LastError)
			}

			// The healthy calendar carries no warning and no error.
			for _, cr := range res.Calendars {
				if cr.CalendarID == wecom.ID {
					if cr.Err != nil {
						t.Fatalf("degraded calendar Err = %v; want nil", cr.Err)
					}
					if cr.Warning == "" {
						t.Fatal("degraded calendar has no warning")
					}
				}
				if cr.CalendarID == work.ID && (cr.Err != nil || cr.Warning != "") {
					t.Fatalf("healthy calendar = %+v; want no error and no warning", cr)
				}
			}
		})
	}

	t.Run("the-report-really-hit-the-collection", func(t *testing.T) {
		// Guards the test itself: the mock must have received the normalized
		// collection path, otherwise the warning above proves nothing.
		st := openStore(t)
		mock := newMockCalDAV(t)
		mock.setReportStatus("/calendar/", http.StatusNotFound)
		registerCalendar(t, st, store.SourceWeCom, mock.URL()+"/calendar", "企微日历", true, false)
		engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
		if _, err := engine.SyncOnce(context.Background()); err != nil {
			t.Fatalf("SyncOnce: %v", err)
		}
		var reports []string
		for _, req := range mock.requestsSnapshot() {
			if req.Method == caldav.MethodReport {
				reports = append(reports, req.Path)
			}
		}
		if len(reports) != 1 || reports[0] != "/calendar/" {
			t.Fatalf("REPORT paths = %v; want [/calendar/]", reports)
		}
	})
}

// TestCalendarCache is AC-S2 (second half): a transaction that fails after the
// upsert/prune/status work started rolls every part of it back, so a broken
// round can never leave a half-refreshed cache behind.
func TestCalendarCache(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	cal := registerCalendar(t, st, store.SourceICloud, "https://icloud.example/work/", "work", true, false)

	const oldFetchedAt = int64(1_700_000_000_000)
	seedCachedEvent(t, st, cal.ID, "old-1", "旧的一", `"e1"`, oldFetchedAt)
	seedCachedEvent(t, st, cal.ID, "old-2", "旧的二", `"e2"`, oldFetchedAt)
	before := cacheRows(t, st, cal.ID)
	if len(before) != 2 {
		t.Fatalf("seed = %+v; want two cached rows", before)
	}

	start := testNow().UnixMilli()
	end := start + int64(time.Hour/time.Millisecond)
	fresh := testNow().UnixMilli()
	next := []store.ExternalEvent{{
		UID: "new-1", Summary: "新事件", StartMS: &start, EndMS: &end, FetchedAt: fresh,
	}}

	// The real round writes the cache and the calendar status in ONE transaction
	// (internal/sync/syncExternalCalendar). A failing status write is the
	// realistic mid-transaction failure, so that is what is replayed here.
	err := st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, _, err := store.ApplyExternalCalendarTx(tx, cal.ID, next, fresh); err != nil {
			return err
		}
		// An empty calendar id is refused by SetCalendarStatusTx: the upsert and
		// the prune have already run at this point.
		return store.SetCalendarStatusTx(tx, "", &fresh, "")
	})
	if err == nil {
		t.Fatal("the transaction was supposed to fail after the cache write")
	}

	after := cacheRows(t, st, cal.ID)
	if len(after) != len(before) {
		t.Fatalf("cache = %+v; the rollback must keep both previous rows", after)
	}
	for uid, want := range before {
		if got := after[uid]; got != want {
			t.Fatalf("cache row %q = %+v; want the previous value %+v", uid, got, want)
		}
	}
	if _, ok := after["new-1"]; ok {
		t.Fatal("the rolled-back upsert left a row behind")
	}
	if state, err := st.GetSyncState(ctx, cal.ID); err != nil {
		t.Fatalf("GetSyncState: %v", err)
	} else if state.LastSyncAt != nil || state.LastError != "" {
		t.Fatalf("sync_state = %+v; the rolled-back round must not have written it", state)
	}
	if stored := calendarByID(t, st, cal.ID); stored.LastSyncAt != nil || stored.LastError != "" {
		t.Fatalf("calendars row = %+v; the rolled-back round must not touch it", stored)
	}

	// Same statements, committed: this proves the assertion above is not vacuous
	// (the identical code path does update state when the transaction succeeds).
	if err := st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, _, err := store.ApplyExternalCalendarTx(tx, cal.ID, next, fresh); err != nil {
			return err
		}
		return store.SetCalendarStatusTx(tx, cal.ID, &fresh, "")
	}); err != nil {
		t.Fatalf("committed transaction: %v", err)
	}
	committed := cacheRows(t, st, cal.ID)
	if len(committed) != 1 {
		t.Fatalf("committed cache = %+v; want the pruned single new row", committed)
	}
	if _, ok := committed["new-1"]; !ok {
		t.Fatalf("committed cache = %+v; want new-1", committed)
	}
	if state, err := st.GetSyncState(ctx, cal.ID); err != nil {
		t.Fatalf("GetSyncState after commit: %v", err)
	} else if state.LastSyncAt == nil || *state.LastSyncAt != fresh {
		t.Fatalf("sync_state after commit = %+v; want last_sync_at = %d", state, fresh)
	}
}

// TestErrorMatrix is AC-S3: only the collection REPORT's 400/403/404 is a
// warning; everything else stays a hard error of the round.
func TestErrorMatrix(t *testing.T) {
	type result struct {
		warn     bool
		sentinel error
	}
	cases := []struct {
		name string
		// prepare wires the fake server; it returns the calendar URL to register.
		prepare func(t *testing.T, mock *mockCalDAV) string
		want    result
	}{
		{
			name: "report-404-is-a-warning",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReportStatus("/calendar/", http.StatusNotFound)
				return mock.URL() + "/calendar"
			},
			want: result{warn: true},
		},
		{
			name: "report-403-is-a-warning",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReportStatus("/calendar/", http.StatusForbidden)
				return mock.URL() + "/calendar"
			},
			want: result{warn: true},
		},
		{
			name: "report-400-is-a-warning",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReportStatus("/calendar/", http.StatusBadRequest)
				return mock.URL() + "/calendar"
			},
			want: result{warn: true},
		},
		{
			name: "report-401-is-an-error",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReportStatus("/calendar/", http.StatusUnauthorized)
				return mock.URL() + "/calendar"
			},
			want: result{sentinel: caldav.ErrAuth},
		},
		{
			name: "report-500-is-an-error",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReportStatus("/calendar/", http.StatusInternalServerError)
				return mock.URL() + "/calendar"
			},
			want: result{sentinel: caldav.ErrServer},
		},
		{
			name: "report-503-is-an-error",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReportStatus("/calendar/", http.StatusServiceUnavailable)
				return mock.URL() + "/calendar"
			},
			want: result{sentinel: caldav.ErrServer},
		},
		{
			name: "malformed-report-is-an-error",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReportBody("/calendar/", `{"json":"not dav"}`)
				return mock.URL() + "/calendar"
			},
			want: result{sentinel: caldav.ErrMalformed},
		},
		{
			// Bug fix: WeCom marks a deleted event by answering 404 to the
			// single-resource GET. A listing whose ONLY resource 404ed is the
			// conservative "everything is gone" case: the round keeps the
			// previous cache and warns instead of failing (TestPartialFetch
			// pins the mixed case, where the deletion is applied).
			name: "get-404-only-resource-is-a-warning",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReport("/calendar/", map[string]string{"/calendar/w1.ics": ""})
				mock.setGetStatus(http.StatusNotFound)
				return mock.URL() + "/calendar"
			},
			want: result{warn: true},
		},
		{
			name: "get-403-is-an-error",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReport("/calendar/", map[string]string{"/calendar/w1.ics": ""})
				mock.setGetStatus(http.StatusForbidden)
				return mock.URL() + "/calendar"
			},
			want: result{sentinel: caldav.ErrForbidden},
		},
		{
			name: "get-400-is-an-error",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				mock.setReport("/calendar/", map[string]string{"/calendar/w1.ics": ""})
				mock.setGetStatus(http.StatusBadRequest)
				return mock.URL() + "/calendar"
			},
			// 400 on a resource GET is not mapped to a sentinel: any error counts.
			want: result{},
		},
		{
			name: "network-failure-is-an-error",
			prepare: func(t *testing.T, mock *mockCalDAV) string {
				dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
				url := dead.URL + "/calendar/"
				dead.Close()
				return url
			},
			want: result{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := openStore(t)
			mock := newMockCalDAV(t)
			calendarURL := tc.prepare(t, mock)
			registerCalendar(t, st, store.SourceWeCom, calendarURL, "企微日历", true, false)
			seedCachedEvent(t, st, store.CalendarID(store.SourceWeCom, calendarURL), "wecom-old",
				"旧缓存事件", `"old-etag"`, int64(1_700_000_000_000))

			engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
			res, err := engine.SyncOnce(ctx)

			if tc.want.warn {
				if err != nil {
					t.Fatalf("SyncOnce: %v; want a warning, not an error", err)
				}
				if len(res.Warnings) != 1 {
					t.Fatalf("warnings = %v; want exactly one", res.Warnings)
				}
				return
			}

			if err == nil {
				t.Fatalf("SyncOnce: nil; %s must stay an error", tc.name)
			}
			if len(res.Warnings) != 0 {
				t.Fatalf("warnings = %v; %s must not degrade to a warning", res.Warnings, tc.name)
			}
			if tc.want.sentinel != nil && !errors.Is(err, tc.want.sentinel) {
				t.Fatalf("err = %v; want errors.Is(%v)", err, tc.want.sentinel)
			}
			// A real failure is recorded on the calendar.
			if stored := calendarByID(t, st, store.CalendarID(store.SourceWeCom, calendarURL)); stored.LastError == "" {
				t.Fatalf("%s: calendars.last_error is empty; a failure must be recorded", tc.name)
			}
		})
	}
}

// TestCalendarWarningsDoNotLeakSecrets keeps the warning text free of the
// credentials the round was configured with.
func TestCalendarWarningsDoNotLeakSecrets(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	const password = "onlk-WARN-SENTINEL-77c1"
	mock.setReportStatus("/calendar/", http.StatusNotFound)
	registerCalendar(t, st, store.SourceWeCom, mock.URL()+"/calendar", "企微日历", true, false)

	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	engine.Credentials = func(context.Context, caldav.Source) (caldav.Credentials, error) {
		return caldav.Credentials{Username: "user@example.com", Password: password}, nil
	}
	engine.RedactError = func(err error) error { return err }

	res, err := engine.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	if len(res.Warnings) != 1 {
		t.Fatalf("warnings = %v; want one", res.Warnings)
	}
	if strings.Contains(res.Warnings[0], password) || strings.Contains(res.Warnings[0], "user@example.com") {
		t.Fatalf("warning leaks credentials: %q", res.Warnings[0])
	}
	if !strings.Contains(res.Warnings[0], fmt.Sprintf("%d", http.StatusNotFound)) {
		t.Fatalf("warning = %q; want the status code", res.Warnings[0])
	}
}

// TestPartialFetch is AC-R2: the per-resource GET of the WeCom read path.
//
// The real failure was `caldav: not found: caldav: GET
// https://caldav.wecom.work/calendar/.../x.ics: HTTP 404` aborting the whole
// "立即同步". WeCom reports a deleted event with exactly that 404, so:
//
//   - 1 deleted + 2 healthy  -> the round succeeds, the cache keeps the 2 live
//     events (the deleted one is pruned);
//   - all 3 deleted          -> the round succeeds, the previous cache is KEPT
//     and the calendar degrades to a warning (a whole window cannot vanish);
//   - 401/5xx                -> still a failure, recorded in calendars.last_error.
func TestPartialFetch(t *testing.T) {
	const oldFetchedAt = int64(1_700_000_000_000)

	t.Run("one-deleted-resource-is-pruned", func(t *testing.T) {
		ctx := context.Background()
		st := openStore(t)
		mock := newMockCalDAV(t)

		// href-only REPORT (WeCom shape) + two live bodies + one missing resource,
		// which the mock answers with 404 exactly like the real server.
		mock.setReport("/calendar/", map[string]string{
			"/calendar/live1.ics": "",
			"/calendar/live2.ics": "",
			"/calendar/gone.ics":  "",
		})
		mock.setResource("/calendar/live1.ics", timedICS("wecom-1", "周会",
			"20261201T010000Z", "20261201T020000Z", ""))
		mock.setResource("/calendar/live2.ics", timedICS("wecom-2", "站会",
			"20261202T010000Z", "20261202T020000Z", ""))

		cal := registerCalendar(t, st, store.SourceWeCom, mock.URL()+"/calendar", "企微日历", true, false)
		for _, uid := range []string{"wecom-1", "wecom-2", "wecom-gone"} {
			seedCachedEvent(t, st, cal.ID, uid, "旧-"+uid, `"old-`+uid+`"`, oldFetchedAt)
		}

		engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
		res, err := engine.SyncOnce(ctx)
		if err != nil {
			t.Fatalf("SyncOnce: %v; a 404 on one resource GET is a deletion, not a failure", err)
		}
		if len(res.Warnings) != 0 {
			t.Fatalf("warnings = %v; one deletion is not a degradation", res.Warnings)
		}

		rows := cacheRows(t, st, cal.ID)
		if len(rows) != 2 {
			t.Fatalf("cache rows = %+v; want the 2 live events", rows)
		}
		for _, uid := range []string{"wecom-1", "wecom-2"} {
			if _, ok := rows[uid]; !ok {
				t.Fatalf("cache rows = %+v; missing %q", rows, uid)
			}
		}
		if _, ok := rows["wecom-gone"]; ok {
			t.Fatalf("cache rows = %+v; the deleted event must be pruned", rows)
		}
		// The client really tried the deleted resource too.
		if got := mock.count(http.MethodGet); got != 3 {
			t.Fatalf("GET count = %d; want one per href (3)", got)
		}

		if stored := calendarByID(t, st, cal.ID); stored.LastError != "" {
			t.Fatalf("calendars.last_error = %q; want empty", stored.LastError)
		}
		if n, err := st.CountExternalEvents(ctx, cal.ID); err != nil || n != 2 {
			t.Fatalf("CountExternalEvents = %d (err %v); want 2", n, err)
		}
	})

	t.Run("all-404-keeps-the-previous-cache", func(t *testing.T) {
		ctx := context.Background()
		st := openStore(t)
		mock := newMockCalDAV(t)

		// Three hrefs, none of them seeded: every GET is a 404.
		mock.setReport("/calendar/", map[string]string{
			"/calendar/a.ics": "",
			"/calendar/b.ics": "",
			"/calendar/c.ics": "",
		})
		cal := registerCalendar(t, st, store.SourceWeCom, mock.URL()+"/calendar", "企微日历", true, false)
		for _, uid := range []string{"wecom-1", "wecom-2", "wecom-3"} {
			seedCachedEvent(t, st, cal.ID, uid, "旧缓存-"+uid, `"old-`+uid+`"`, oldFetchedAt)
		}
		before := cacheRows(t, st, cal.ID)
		if len(before) != 3 {
			t.Fatalf("seed = %+v; want three cached rows", before)
		}

		engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
		res, err := engine.SyncOnce(ctx)
		if err != nil {
			t.Fatalf("SyncOnce: %v; an all-404 listing degrades, it does not fail the round", err)
		}
		if len(res.Warnings) != 1 {
			t.Fatalf("warnings = %v; want exactly one", res.Warnings)
		}
		for _, want := range []string{"全部 404", "保留旧缓存", "企微日历", "3"} {
			if !strings.Contains(res.Warnings[0], want) {
				t.Fatalf("warning %q does not contain %q", res.Warnings[0], want)
			}
		}

		// The cache is untouched, not emptied.
		after := cacheRows(t, st, cal.ID)
		if len(after) != len(before) {
			t.Fatalf("cache rows = %+v; the previous three rows must be kept", after)
		}
		for uid, want := range before {
			if got := after[uid]; got != want {
				t.Fatalf("cache row %q = %+v; want the previous value %+v", uid, got, want)
			}
		}
		// Every href was attempted: the fallback is decided AFTER the listing.
		if got := mock.count(http.MethodGet); got != 3 {
			t.Fatalf("GET count = %d; want 3", got)
		}
		// A degraded calendar records no error and is not marked as synced.
		stored := calendarByID(t, st, cal.ID)
		if stored.LastError != "" {
			t.Fatalf("calendars.last_error = %q; a warning must not write an error", stored.LastError)
		}
		if stored.LastSyncAt != nil {
			t.Fatalf("calendars.last_sync_at = %v; the calendar was skipped this round", *stored.LastSyncAt)
		}
		for _, cr := range res.Calendars {
			if cr.CalendarID != cal.ID {
				continue
			}
			if cr.Err != nil {
				t.Fatalf("calendar Err = %v; want a warning instead", cr.Err)
			}
			if cr.Warning == "" {
				t.Fatal("the degraded calendar carries no warning")
			}
		}
	})

	t.Run("other-get-failures-stay-fatal", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden,
			http.StatusInternalServerError, http.StatusServiceUnavailable} {
			t.Run(strconv.Itoa(status), func(t *testing.T) {
				ctx := context.Background()
				st := openStore(t)
				mock := newMockCalDAV(t)
				mock.setReport("/calendar/", map[string]string{
					"/calendar/a.ics": "",
					"/calendar/b.ics": "",
					"/calendar/c.ics": "",
				})
				mock.setGetStatus(status)
				cal := registerCalendar(t, st, store.SourceWeCom, mock.URL()+"/calendar", "企微日历", true, false)
				seedCachedEvent(t, st, cal.ID, "wecom-1", "旧缓存", `"old"`, oldFetchedAt)

				engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
				res, err := engine.SyncOnce(ctx)
				if err == nil {
					t.Fatalf("SyncOnce: nil; GET %d must stay a failure", status)
				}
				if len(res.Warnings) != 0 {
					t.Fatalf("warnings = %v; GET %d must not degrade", res.Warnings, status)
				}
				stored := calendarByID(t, st, cal.ID)
				if stored.LastError == "" {
					t.Fatalf("GET %d: calendars.last_error is empty; a failure must be recorded", status)
				}
				// The cache survives the failed round.
				if rows := cacheRows(t, st, cal.ID); len(rows) != 1 {
					t.Fatalf("cache rows = %+v; a failed round keeps the previous cache", rows)
				}
			})
		}
	})
}
