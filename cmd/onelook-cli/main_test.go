package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientEnvOverrideAndContentType(t *testing.T) {
	var gotMethod, gotPath, gotCT, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	t.Setenv("ONELOOK_API_URL", srv.URL)
	c, err := newClient()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.do("POST", "/api/v1/series", map[string]string{"title": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != "POST" || gotPath != "/api/v1/series" {
		t.Fatalf("method=%q path=%q", gotMethod, gotPath)
	}
	if !strings.HasPrefix(gotCT, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", gotCT)
	}
	if gotAuth != "" {
		t.Fatalf("the loopback API is tokenless; got Authorization = %q", gotAuth)
	}
	var resp map[string]bool
	if err := json.Unmarshal(raw, &resp); err != nil || !resp["ok"] {
		t.Fatalf("unexpected response: %s", raw)
	}
}

func TestClientSurfacesAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"onelook: 标题不能为空"}`))
	}))
	defer srv.Close()

	t.Setenv("ONELOOK_API_URL", srv.URL)
	c, err := newClient()
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.do("POST", "/api/v1/series", map[string]string{})
	var apiErr *apiError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected apiError, got %v", err)
	}
	if apiErr.Status != http.StatusBadRequest || !strings.Contains(apiErr.Error(), "标题不能为空") {
		t.Fatalf("unexpected api error: %+v", apiErr)
	}
}

func TestNewClientWithoutRuntimeFile(t *testing.T) {
	t.Setenv("ONELOOK_API_URL", "")
	t.Setenv("ONELOOK_DATA_DIR", t.TempDir())
	if _, err := newClient(); err == nil {
		t.Fatal("expected error when runtime file is missing")
	}
}

func TestParseLocalTime(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)

	got, dateOnly, err := parseLocalTime("2026-12-05", loc)
	if err != nil || !dateOnly {
		t.Fatalf("date-only parse: %v dateOnly=%v", err, dateOnly)
	}
	if got.Format("2006-01-02 15:04") != "2026-12-05 00:00" {
		t.Fatalf("date-only = %s", got)
	}

	got, dateOnly, err = parseLocalTime("2026-12-05 09:30", loc)
	if err != nil || dateOnly || got.Format("2006-01-02 15:04") != "2026-12-05 09:30" {
		t.Fatalf("datetime parse: %v %s", err, got)
	}

	// RFC3339 carries its own zone; only the instant matters
	got, _, err = parseLocalTime("2026-12-05T01:30:00Z", loc)
	if err != nil || got.In(loc).Format("2006-01-02 15:04") != "2026-12-05 09:30" {
		t.Fatalf("RFC3339 parse: %v %s", err, got)
	}

	if _, _, err := parseLocalTime("明天", loc); err == nil {
		t.Fatal("expected an error for an unparseable time")
	}
}

func TestResolveOccurrenceRange(t *testing.T) {
	// --start date + --end date: end date is inclusive (runs to next midnight)
	startMS, endMS, err := resolveOccurrenceRange("2026-12-05", "2026-12-08", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.UnixMilli(startMS).Format("2006-01-02 15:04"); got != "2026-12-05 00:00" {
		t.Fatalf("start = %s", got)
	}
	if got := time.UnixMilli(endMS).Format("2006-01-02 15:04"); got != "2026-12-09 00:00" {
		t.Fatalf("end = %s", got)
	}

	// --start + --days
	startMS, endMS, err = resolveOccurrenceRange("2026-12-05 10:00", "", 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.UnixMilli(endMS).Format("2006-01-02 15:04"); got != "2026-12-08 10:00" {
		t.Fatalf("days end = %s", got)
	}

	// default: today 00:00 for 7 days
	now := time.Now()
	startMS, endMS, err = resolveOccurrenceRange("", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	start := time.UnixMilli(startMS)
	wantStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	if !start.Equal(wantStart) {
		t.Fatalf("default start = %s, want %s", start, wantStart)
	}
	if !time.UnixMilli(endMS).Equal(wantStart.AddDate(0, 0, 7)) {
		t.Fatalf("default end = %s", time.UnixMilli(endMS))
	}

	if _, _, err := resolveOccurrenceRange("2026-12-08", "2026-12-05", 0); err == nil {
		t.Fatal("expected an error when end is before start")
	}
}

func TestSchemaDoc(t *testing.T) {
	doc, ok := schemaDoc().(map[string]any)
	if !ok {
		t.Fatal("schemaDoc must be a map")
	}
	if doc["name"] != "onelook-cli" {
		t.Fatalf("name = %v", doc["name"])
	}
	commands, ok := doc["commands"].([]string)
	if !ok || len(commands) < 5 {
		t.Fatalf("commands = %#v", doc["commands"])
	}
}
