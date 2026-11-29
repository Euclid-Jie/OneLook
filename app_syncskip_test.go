package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"onelook/internal/caldav"
	"onelook/internal/lifecycle"
	"onelook/internal/store"
	syncengine "onelook/internal/sync"
)

// This file pins AC-R3 at the binding level: "立即同步" landing on a round that is
// still running is a SKIP, not a failure.
//
// Before the fix TriggerSync returned sync.ErrSyncInProgress, the user got an
// error toast (`sync: another round is already running`, see onelook.log) and the
// tray turned red for something that is not a problem. The round gate itself is
// unchanged: a second SyncOnce is still a deterministic skip (TestSyncSerialized
// covers the engine half).

// blockedRoundBody is the calendar-query answer of the blocked round: one inlined
// event, so the round is a normal healthy one once it is released.
const blockedRoundBody = `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response><D:href>/calendar/w1.ics</D:href>
    <D:propstat><D:prop><D:getetag>"wecom-1"</D:getetag><C:calendar-data><![CDATA[` + warningsEvent + `]]></C:calendar-data></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`

func TestConcurrentTriggerSyncInProgress(t *testing.T) {
	ctx := context.Background()

	entered := make(chan struct{})
	release := make(chan struct{})
	var (
		enteredOnce sync.Once
		releaseOnce sync.Once
	)
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	// The blocked REPORT holds the first round inside SyncOnce, which owns the
	// round gate (engine.rounds) for its whole duration.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != caldav.MethodReport || r.URL.Path != "/calendar/" {
			http.NotFound(w, r)
			return
		}
		enteredOnce.Do(func() { close(entered) })
		<-release
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(blockedRoundBody))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(unblock) // LIFO: unblock before the server waits for its handler

	app := newSyncTestApp(t, srv)
	// Stored without the trailing slash, like the real registration row.
	calURL := srv.URL + "/calendar"
	cal := store.Calendar{
		ID:          store.CalendarID(store.SourceWeCom, calURL),
		Source:      store.SourceWeCom,
		URL:         calURL,
		DisplayName: "企微日历",
		IsRead:      true,
	}
	if err := app.st.UpsertCalendar(ctx, cal); err != nil {
		t.Fatalf("UpsertCalendar: %v", err)
	}

	firstDone := make(chan error, 1)
	go func() { firstDone <- app.TriggerSync() }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first round never reached the mock server")
	}

	// The engine keeps the strict semantics: never queue, never interleave.
	if _, err := app.engine.SyncOnce(ctx); !errors.Is(err, syncengine.ErrSyncInProgress) {
		t.Fatalf("concurrent SyncOnce = %v; want ErrSyncInProgress", err)
	}

	// The binding, however, reports a skip: nil error plus one warning.
	if err := app.TriggerSync(); err != nil {
		t.Fatalf("TriggerSync = %v; a skipped request must not be an error", err)
	}

	status, err := app.GetSyncStatus()
	if err != nil {
		t.Fatalf("GetSyncStatus: %v", err)
	}
	if status.LastError != "" {
		t.Fatalf("lastError = %q; a skip must not become an error", status.LastError)
	}
	if status.State == string(lifecycle.TrayError) {
		t.Fatalf("state = %q; the tray must not turn red for a skip", status.State)
	}
	if status.State != string(lifecycle.TraySyncing) {
		t.Fatalf("state = %q; the running round still owns the tray", status.State)
	}
	if len(status.Warnings) != 1 {
		t.Fatalf("warnings = %v; want exactly one skip notice", status.Warnings)
	}
	if !strings.Contains(status.Warnings[0], "已有一轮") {
		t.Fatalf("warning = %q; want the skip notice", status.Warnings[0])
	}
	if status.Warnings[0] != syncSkipNotice {
		t.Fatalf("warning = %q; want %q", status.Warnings[0], syncSkipNotice)
	}
	// The persisted value (survives a restart) stays empty too.
	all, err := app.st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings: %v", err)
	}
	if v := all[settingLastError]; v != "" {
		t.Fatalf("settings %s = %q; want empty", settingLastError, v)
	}

	// Two extra clicks during the SAME round must not stack the notice up.
	if err := app.TriggerSync(); err != nil {
		t.Fatalf("second skipped TriggerSync = %v; want nil", err)
	}
	if status, err = app.GetSyncStatus(); err != nil {
		t.Fatalf("GetSyncStatus: %v", err)
	} else if len(status.Warnings) != 1 {
		t.Fatalf("warnings = %v; the skip notice must not duplicate", status.Warnings)
	}

	// Let the real round finish: it takes the status back over without an error.
	unblock()
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatalf("the running round failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first round never finished")
	}
	status, err = app.GetSyncStatus()
	if err != nil {
		t.Fatalf("GetSyncStatus after the round: %v", err)
	}
	if status.State != string(lifecycle.TrayIdle) {
		t.Fatalf("state = %q; want idle after the healthy round", status.State)
	}
	if status.LastError != "" {
		t.Fatalf("lastError = %q; want empty", status.LastError)
	}
	if len(status.Warnings) != 0 {
		t.Fatalf("warnings = %v; the finished round replaces the skip notice", status.Warnings)
	}
	if n, err := app.st.CountExternalEvents(ctx, cal.ID); err != nil || n != 1 {
		t.Fatalf("cache rows = %d (err %v); the released round must have refreshed it", n, err)
	}
}
