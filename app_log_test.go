package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"onelook/internal/caldav"
	"onelook/internal/secret"
	"onelook/internal/store"
	syncengine "onelook/internal/sync"
)

// This file pins the diagnostics sink: onelook.log is bounded, every line is
// redacted, and no credential, request body or ICS body can reach it.

// TestLogRotation pins the size cap: the file never grows past the limit and the
// newest line always survives.
func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LogFileName)
	const limit = 2048

	rf, err := openLogFile(path, limit)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	defer rf.Close()

	line := strings.Repeat("x", 200) + "\n"
	for i := 0; i < 100; i++ {
		if _, err := rf.Write([]byte(line)); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Size() > limit {
			t.Fatalf("size after write %d = %d; the log must stay under %d", i, info.Size(), limit)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(data), "rotated") {
		t.Fatalf("log has no rotation marker:\n%s", data)
	}
	if !strings.HasSuffix(string(data), line) {
		t.Fatal("the newest line was lost by the rotation")
	}

	// Reopening appends instead of truncating a healthy file.
	if err := rf.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	rf2, err := openLogFile(path, limit)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer rf2.Close()
	if _, err := rf2.Write([]byte("after reopen\n")); err != nil {
		t.Fatalf("write after reopen: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.HasSuffix(string(data), "after reopen\n") {
		t.Fatal("reopen did not append")
	}
	if info, err := os.Stat(path); err != nil || info.Size() > limit {
		t.Fatalf("size after reopen = %v (err %v); want <= %d", info, err, limit)
	}
}

// TestLogRotationBrokenFileKeepsStderr: a closed/broken file sink must not
// silence the stderr copy.
func TestLogRotationBrokenFileKeepsStderr(t *testing.T) {
	dir := t.TempDir()
	var stderr bytes.Buffer
	diag := newDiagWriter(&stderr)
	closed, err := openLogFile(filepath.Join(dir, "closed.log"), 1024)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	_ = closed.Close()
	diag.Attach(closed)

	logger := secret.NewLogger(diag)
	logger.Printf("still visible")
	if !strings.Contains(stderr.String(), "still visible") {
		t.Fatalf("stderr = %q; a broken file sink must not silence it", stderr.String())
	}
}

// logTestApp builds an App whose logger writes to a real onelook.log.
func logTestApp(t *testing.T, stderr *bytes.Buffer) (*App, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	dir := t.TempDir()
	diag := newDiagWriter(stderr)
	app := &App{st: st, vault: secret.NewMemory(), logger: secret.NewLogger(diag), diag: diag}
	if err := app.attachLogFile(dir); err != nil {
		t.Fatalf("attachLogFile: %v", err)
	}
	t.Cleanup(app.closeLogFile)
	return app, filepath.Join(dir, LogFileName)
}

// TestLogRedaction is AC-S4: a real round logs the failing calendar (name,
// method, status) into onelook.log and never the password, the account name or
// any part of an ICS body.
func TestLogRedaction(t *testing.T) {
	const (
		password     = "onlk-LOG-SENTINEL-4f9c"
		account      = "user-sentinel@example.com"
		icsSummary   = "ICS-BODY-SENTINEL-9a1"
		icsUID       = "uid-body-sentinel-5c3"
		calendarName = "企微日历"
	)
	// A valid ICS body: the round parses and caches it, and its content must never
	// reach the log.
	icsBody := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:" + icsUID +
		"\r\nSUMMARY:" + icsSummary + "\r\nDTSTART:20261201T010000Z\r\nDTEND:20261201T020000Z" +
		"\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == caldav.MethodReport && r.URL.Path == "/calendar/":
			// A real failure (401 is not degraded), so the round logs an error.
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method == caldav.MethodReport && r.URL.Path == "/123/calendars/work/":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response><D:href>/123/calendars/work/a1.ics</D:href>
    <D:propstat><D:prop><D:getetag>"e1"</D:getetag><C:calendar-data>` + icsBody + `</C:calendar-data></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var stderr bytes.Buffer
	app, logPath := logTestApp(t, &stderr)

	// The vault holds the password, exactly like startup: the logger masks it.
	if err := app.vault.Set(secret.AccountWeComPassword, password); err != nil {
		t.Fatalf("vault.Set: %v", err)
	}
	app.logger.SetSecrets(app.loadSecretValues()...)

	ctx := context.Background()
	wecomURL := srv.URL + "/calendar"
	workURL := srv.URL + "/123/calendars/work/"
	for _, cal := range []store.Calendar{
		{ID: store.CalendarID(store.SourceWeCom, wecomURL), Source: store.SourceWeCom,
			URL: wecomURL, DisplayName: calendarName, IsRead: true},
		{ID: store.CalendarID(store.SourceICloud, workURL), Source: store.SourceICloud,
			URL: workURL, DisplayName: "work", IsRead: true},
	} {
		if err := app.st.UpsertCalendar(ctx, cal); err != nil {
			t.Fatalf("register %s: %v", cal.DisplayName, err)
		}
	}

	engine := syncengine.New(app.st)
	engine.HTTPClient = srv.Client()
	engine.Logf = app.logger.Printf
	engine.RedactError = app.redactError
	engine.Credentials = func(context.Context, caldav.Source) (caldav.Credentials, error) {
		return caldav.Credentials{Username: account, Password: password}, nil
	}
	app.engine = engine

	if _, err := app.runSyncRound(ctx); err == nil {
		t.Fatal("a 401 must fail the round")
	}
	// The healthy calendar really was parsed and cached (proves the ICS body
	// travelled through the process, so its absence from the log is meaningful).
	if n, err := app.st.CountExternalEvents(ctx, store.CalendarID(store.SourceICloud, workURL)); err != nil || n != 1 {
		t.Fatalf("work cache rows = %d (err %v); want the parsed ICS", n, err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read %s: %v", logPath, err)
	}
	text := string(data)

	// Load-bearing: the round really wrote to the file.
	for _, want := range []string{calendarName, "HTTP 401", "REPORT"} {
		if !strings.Contains(text, want) {
			t.Fatalf("log does not contain %q; the sink is not wired:\n%s", want, text)
		}
	}
	// ...and stderr got the same line (dual write).
	if !strings.Contains(stderr.String(), "HTTP 401") {
		t.Fatalf("stderr = %q; want the same line as the file", stderr.String())
	}
	// Nothing secret, nothing from a body.
	for _, forbidden := range []string{password, account, icsSummary, icsUID, "BEGIN:VCALENDAR"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("log leaks %q:\n%s", forbidden, text)
		}
	}
	t.Logf("log lines:\n%s", text)
}

// TestLogRedactionMasksSecrets proves the logger masks a secret that reaches a
// line through a message.
func TestLogRedactionMasksSecrets(t *testing.T) {
	const password = "onlk-MASK-SENTINEL-2b77"

	dir := t.TempDir()
	path := filepath.Join(dir, "mask.log")
	rf, err := openLogFile(path, maxLogBytes)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	defer rf.Close()

	logger := secret.NewLogger(rf)
	logger.SetSecrets(password)
	logger.Printf("sync: provider answered for %s", fmt.Sprintf("Basic %s", password))

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read mask.log: %v", err)
	}
	if strings.Contains(string(data), password) {
		t.Fatalf("log leaks the password:\n%s", data)
	}
	if !strings.Contains(string(data), "***") {
		t.Fatalf("log = %q; want the redaction mask", data)
	}
}
