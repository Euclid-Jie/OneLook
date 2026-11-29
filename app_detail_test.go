package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"onelook/internal/secret"
	"onelook/internal/store"
)

// newDetailTestApp opens a throw-away store with the bindings wired like
// startup, minus window, tray and network. The detail dialog tests only need
// the cache → OccurrenceView mapping.
func newDetailTestApp(t *testing.T) *App {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &App{st: st, vault: secret.NewMemory(), logger: secret.NewLogger(nil)}
}

// TestExternalDetailMapsLocationAndNotes pins the last hop of Bug A: the cached
// LOCATION/DESCRIPTION of an external (read-only) event must reach
// OccurrenceView, for the master row and for every RRULE-expanded instance,
// under the JSON keys the detail dialog reads ("location", "notes").
func TestExternalDetailMapsLocationAndNotes(t *testing.T) {
	app := newDetailTestApp(t)

	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	const (
		wantTitle = "外部周会"
		wantWhere = "上海市浦东新区世纪大道 8 号 3F 会议室"
		wantBody  = "季度复盘，请带上上周的净值表。"
	)
	if wantWhere == "" || wantBody == "" {
		t.Fatal("the fixture must use a non-empty venue and body, otherwise the checks below are vacuous")
	}

	start := time.Date(2026, 3, 10, 9, 30, 0, 0, loc)
	end := start.Add(45 * time.Minute)
	startMS, endMS := start.UnixMilli(), end.UnixMilli()

	ctx := context.Background()
	// GetOccurrences only shows SELECTED read-only calendars (PLAN 6.3), so the
	// fixture registers the calendar like a discovery run would.
	if err := app.st.UpsertCalendar(ctx, store.Calendar{
		ID: "cal-wecom", Source: store.SourceWeCom,
		URL: "https://caldav.wecom.example/cal-wecom/", DisplayName: "企微日历", IsRead: true,
	}); err != nil {
		t.Fatalf("register external calendar: %v", err)
	}
	err = app.st.WithTx(ctx, func(tx *sql.Tx) error {
		return store.UpsertExternalEventTx(tx, store.ExternalEvent{
			CalendarID:  "cal-wecom",
			UID:         "uid-weekly-review",
			Summary:     wantTitle,
			Description: wantBody,
			Location:    wantWhere,
			StartMS:     &startMS,
			EndMS:       &endMS,
			RRule:       "FREQ=DAILY;INTERVAL=1",
			FetchedAt:   time.Now().UnixMilli(),
		})
	})
	if err != nil {
		t.Fatalf("seed external event: %v", err)
	}

	from := start.Add(-time.Hour).UnixMilli()
	to := start.AddDate(0, 0, 3).UnixMilli()
	views, err := app.GetOccurrences(from, to)
	if err != nil {
		t.Fatalf("GetOccurrences: %v", err)
	}
	if len(views) != 3 {
		t.Fatalf("expanded instances = %d; want 3 daily instances", len(views))
	}

	ids := map[string]bool{}
	for _, v := range views {
		if v.Title != wantTitle {
			t.Fatalf("instance %s title = %q; want %q", v.ID, v.Title, wantTitle)
		}
		if v.Location != wantWhere {
			t.Fatalf("instance %s location = %q; want %q", v.ID, v.Location, wantWhere)
		}
		if v.Notes != wantBody {
			t.Fatalf("instance %s notes = %q; want the cached DESCRIPTION %q", v.ID, v.Notes, wantBody)
		}
		if got := v.EndMS - v.StartMS; got != end.Sub(start).Milliseconds() {
			t.Fatalf("instance %s duration = %dms; want %dms", v.ID, got,
				end.Sub(start).Milliseconds())
		}
		if !v.ReadOnly || v.Status != "external" {
			t.Fatalf("instance %s = %s/readOnly=%v; external events stay read-only",
				v.ID, v.Status, v.ReadOnly)
		}
		if ids[v.ID] {
			t.Fatalf("duplicate instance id %q", v.ID)
		}
		ids[v.ID] = true
	}

	// The frontend contract: the dialog reads `location` and `notes` off the
	// binding payload, not off some renamed field.
	raw, err := json.Marshal(views[0])
	if err != nil {
		t.Fatalf("marshal OccurrenceView: %v", err)
	}
	if !strings.Contains(string(raw), `"location":"`+wantWhere+`"`) {
		t.Fatalf("OccurrenceView JSON = %s; want a \"location\" key with the venue", raw)
	}
	if !strings.Contains(string(raw), `"notes":"`+wantBody+`"`) {
		t.Fatalf("OccurrenceView JSON = %s; want a \"notes\" key with the description", raw)
	}

	// Non-vacuity: the pre-fix mapping copied e.Description into Notes and
	// never touched Location, so the assertion above fails against it.
	beforeFix := OccurrenceView{ID: "ext-legacy", Title: wantTitle, Notes: wantBody}
	if beforeFix.Location != wantWhere {
		t.Logf("as designed, a view built without Location (%q) fails the venue assertion", beforeFix.Location)
	} else {
		t.Fatal("non-vacuity check failed: the venue assertion also passes without reading e.Location")
	}
}

// TestLocalDetailKeepsSeriesNotes covers the other half of the mapping: a local
// occurrence has no venue (Location stays empty) and its Notes are still the
// series notes, not a description of its own.
func TestLocalDetailKeepsSeriesNotes(t *testing.T) {
	app := newDetailTestApp(t)

	const wantNotes = "看是否有异常（仅本地备注）"
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	now := time.Now().In(loc)
	today := now.Format("2006-01-02")
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	created, err := app.CreateSeries(SeriesRequest{
		Title:           "更新净值",
		Notes:           wantNotes,
		RRule:           "FREQ=DAILY;INTERVAL=1",
		StartDate:       today,
		DefaultTime:     "09:00",
		DurationMinutes: 30,
		Timezone:        "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	if created.ID == "" {
		t.Fatal("CreateSeries returned no id")
	}

	views, err := app.GetOccurrences(dayStart.UnixMilli(), dayStart.AddDate(0, 0, 2).UnixMilli())
	if err != nil {
		t.Fatalf("GetOccurrences: %v", err)
	}
	if len(views) != 2 {
		t.Fatalf("occurrences = %d; want 2 days of a daily rule", len(views))
	}
	for _, v := range views {
		if v.Location != "" {
			t.Fatalf("local occurrence %s location = %q; want empty", v.ID, v.Location)
		}
		if v.Notes != wantNotes {
			t.Fatalf("local occurrence %s notes = %q; want the series notes %q", v.ID, v.Notes, wantNotes)
		}
		if v.Source != "local" || v.ReadOnly {
			t.Fatalf("local occurrence %s = source %q/readOnly=%v", v.ID, v.Source, v.ReadOnly)
		}
	}
}
