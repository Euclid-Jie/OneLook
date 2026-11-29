package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"onelook/internal/caldav"
	"onelook/internal/store"
	syncengine "onelook/internal/sync"
)

// This file pins the app layer of the warning path: a degraded read-only
// calendar reaches SyncStatus.warnings, keeps the old cache on screen and never
// lands in lastError (bug: the round used to abort with "caldav: not found").

const warningsEvent = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:work-1\r\n" +
	"SUMMARY:值班\r\nDTSTART:20261201T010000Z\r\nDTEND:20261201T020000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

// newSyncTestApp opens a store and wires the engine like startup does (minus the
// window, the tray and the real providers).
//
// app.ctx stays nil on purpose: EmitStatus then skips the Wails event runtime,
// which refuses anything but the lifecycle context (log.Fatalf).
func newSyncTestApp(t *testing.T, srv *httptest.Server) *App {
	t.Helper()
	app := newBindingTestApp(t)

	engine := syncengine.New(app.st)
	engine.HTTPClient = srv.Client()
	engine.Logf = app.logger.Printf
	engine.RedactError = app.redactError
	engine.Credentials = func(context.Context, caldav.Source) (caldav.Credentials, error) {
		return caldav.Credentials{Username: "user@example.com", Password: "app-password"}, nil
	}
	engine.ProviderURL = func(context.Context, caldav.Source) (string, error) { return srv.URL, nil }
	app.engine = engine
	return app
}

// TestSyncWarnings is AC-S4 at the app level: the warning is exposed on
// SyncStatus, the round is not an error and lastError stays empty.
func TestSyncWarnings(t *testing.T) {
	ctx := context.Background()

	// refused flips the WeCom collection between "server refuses it" and healthy,
	// so the same test also proves a later round clears the warning.
	var refused atomic.Bool
	refused.Store(true)
	// reportWithOneEvent answers a calendar-query with one inlined event.
	reportWithOneEvent := func(w http.ResponseWriter, href, uid string) {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response><D:href>` + href + `</D:href>
    <D:propstat><D:prop><D:getetag>"` + uid + `"</D:getetag><C:calendar-data>` +
			strings.ReplaceAll(warningsEvent, "UID:work-1", "UID:"+uid) +
			`</C:calendar-data></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == caldav.MethodReport && r.URL.Path == "/calendar/":
			if refused.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			reportWithOneEvent(w, "/calendar/w2.ics", "wecom-2")
		case r.Method == caldav.MethodReport && r.URL.Path == "/123/calendars/work/":
			reportWithOneEvent(w, "/123/calendars/work/a1.ics", "work-1")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	app := newSyncTestApp(t, srv)
	wecomURL := srv.URL + "/calendar" // stored without the trailing slash, like a real row
	workURL := srv.URL + "/123/calendars/work/"
	wecom := store.Calendar{ID: store.CalendarID(store.SourceWeCom, wecomURL),
		Source: store.SourceWeCom, URL: wecomURL, DisplayName: "企微日历", IsRead: true}
	work := store.Calendar{ID: store.CalendarID(store.SourceICloud, workURL),
		Source: store.SourceICloud, URL: workURL, DisplayName: "work", IsRead: true}
	for _, cal := range []store.Calendar{wecom, work} {
		if err := app.st.UpsertCalendar(ctx, cal); err != nil {
			t.Fatalf("register %s: %v", cal.DisplayName, err)
		}
	}
	// The refused calendar already has a cache from an earlier round.
	start := int64(1_700_000_000_000)
	end := start + 3_600_000
	if err := app.st.WithTx(ctx, func(tx *sql.Tx) error {
		return store.UpsertExternalEventTx(tx, store.ExternalEvent{
			CalendarID: wecom.ID, UID: "wecom-old", Summary: "旧缓存事件",
			StartMS: &start, EndMS: &end, FetchedAt: start,
		})
	}); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	res, err := app.runSyncRound(ctx)
	if err != nil {
		t.Fatalf("runSyncRound: %v; a refused collection is a warning", err)
	}
	if len(res.Warnings) != 1 {
		t.Fatalf("SyncResult.Warnings = %v; want one", res.Warnings)
	}

	status, err := app.GetSyncStatus()
	if err != nil {
		t.Fatalf("GetSyncStatus: %v", err)
	}
	if status.LastError != "" {
		t.Fatalf("lastError = %q; a warning must not become an error", status.LastError)
	}
	if status.State != "idle" {
		t.Fatalf("state = %q; a warning is not a tray error", status.State)
	}
	if len(status.Warnings) != 1 {
		t.Fatalf("SyncStatus.Warnings = %v; want the degraded calendar", status.Warnings)
	}
	for _, want := range []string{"企微日历", string(caldav.SourceWeCom), "REPORT",
		strconv.Itoa(http.StatusNotFound), "旧缓存"} {
		if !strings.Contains(status.Warnings[0], want) {
			t.Fatalf("warning %q does not contain %q", status.Warnings[0], want)
		}
	}
	// The persisted value (survives a restart) is empty too.
	all, err := app.st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings: %v", err)
	}
	if v := all[settingLastError]; v != "" {
		t.Fatalf("settings %s = %q; want empty", settingLastError, v)
	}

	// Cache: the refused calendar keeps its row, the healthy one is refreshed.
	count := func(id string) int {
		n, err := app.st.CountExternalEvents(ctx, id)
		if err != nil {
			t.Fatalf("CountExternalEvents(%s): %v", id, err)
		}
		return n
	}
	if got := count(wecom.ID); got != 1 {
		t.Fatalf("wecom cache rows = %d; want the previous row kept", got)
	}
	if got := count(work.ID); got != 1 {
		t.Fatalf("work cache rows = %d; want the fresh event", got)
	}

	// A later round without the degradation clears the warnings.
	refused.Store(false)
	if _, err := app.runSyncRound(ctx); err != nil {
		t.Fatalf("second round: %v", err)
	}
	status, err = app.GetSyncStatus()
	if err != nil {
		t.Fatalf("GetSyncStatus: %v", err)
	}
	if len(status.Warnings) != 0 || status.Warnings == nil {
		t.Fatalf("warnings = %#v; a clean round must reset them to an empty list", status.Warnings)
	}
}

// TestSyncWarningsJSONShape pins the additive JSON contract on what the frontend
// really receives: the field exists, is a list even when empty (never null), and
// the older fields are untouched.
func TestSyncWarningsJSONShape(t *testing.T) {
	app := newBindingTestApp(t)
	status, err := app.GetSyncStatus()
	if err != nil {
		t.Fatalf("GetSyncStatus: %v", err)
	}
	data, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal SyncStatus: %v", err)
	}
	for _, want := range []string{`"state"`, `"lastSyncAt"`, `"lastError"`, `"pendingChanges"`, `"warnings":[]`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("SyncStatus JSON = %s; missing %s", data, want)
		}
	}
}
