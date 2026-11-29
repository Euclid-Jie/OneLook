package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// TestSelectedExternalCalendarsQueryPlan is the AC-8 index assertion: the week
// view's external query must reach external_events through
// ix_external_events_calendar_start, never through a full table scan.
func TestSelectedExternalCalendarsQueryPlan(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	rows, err := s.DB().QueryContext(ctx,
		`EXPLAIN QUERY PLAN `+selectedExternalEventsSQL, int64(1), int64(0))
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer rows.Close()

	var details []string
	for rows.Next() {
		var (
			id, parent, notUsed int
			detail              string
		)
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan plan row: %v", err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	if len(details) == 0 {
		t.Fatal("EXPLAIN QUERY PLAN returned no rows")
	}
	plan := strings.Join(details, "\n")
	t.Logf("query plan:\n%s", plan)

	if !strings.Contains(plan, "ix_external_events_calendar_start") {
		t.Fatalf("the plan does not use ix_external_events_calendar_start:\n%s", plan)
	}
	for _, line := range details {
		upper := strings.ToUpper(line)
		if !strings.Contains(upper, "E") {
			continue
		}
		// A full TABLE scan of external_events is the failure mode: every access
		// path must go through the (calendar_id, start_ms) index.
		touchesEvents := strings.Contains(upper, "SCAN E") || strings.Contains(upper, "SEARCH E") ||
			strings.Contains(upper, "EXTERNAL_EVENTS")
		if !touchesEvents {
			continue
		}
		if !strings.Contains(upper, "USING INDEX") {
			t.Fatalf("external_events is scanned without an index: %q\nplan:\n%s", line, plan)
		}
		if !strings.Contains(line, "ix_external_events_calendar_start") {
			t.Fatalf("external_events is read through an unexpected index: %q\nplan:\n%s", line, plan)
		}
	}
}

// TestSelectedExternalCalendarsStoreFilter pins the store half of the "只看已勾选
// 日历" rule: an unselected calendar and the write calendar keep their cache rows
// but are invisible, while ticking a calendar exposes its cached events with no
// sync at all.
func TestSelectedExternalCalendarsStoreFilter(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	ts := int64(1_700_000_000_000)

	unselected := Calendar{ID: "cal-unselected", Source: SourceWeCom, URL: "https://wecom.example/a/"}
	selected := Calendar{ID: "cal-selected", Source: SourceICloud, URL: "https://icloud.example/b/", IsRead: true}
	write := Calendar{ID: "cal-write", Source: SourceICloud, URL: "https://icloud.example/sp-sync/", IsWrite: true}
	for _, cal := range []Calendar{unselected, selected, write} {
		if err := s.UpsertCalendar(ctx, cal); err != nil {
			t.Fatalf("register %s: %v", cal.ID, err)
		}
		err := s.WithTx(ctx, func(tx *sql.Tx) error {
			return UpsertExternalEventTx(tx, ExternalEvent{
				CalendarID: cal.ID, UID: "uid-" + cal.ID, Summary: cal.ID,
				StartMS: &ts, FetchedAt: ts,
			})
		})
		if err != nil {
			t.Fatalf("cache event of %s: %v", cal.ID, err)
		}
	}

	uids := func() []string {
		events, err := s.ListExternalEvents(ctx, ts-1, ts+1)
		if err != nil {
			t.Fatalf("ListExternalEvents: %v", err)
		}
		out := make([]string, 0, len(events))
		for _, e := range events {
			out = append(out, e.CalendarID)
		}
		return out
	}

	visible := uids()
	if len(visible) != 1 || visible[0] != selected.ID {
		t.Fatalf("visible calendars = %v; want only %s", visible, selected.ID)
	}

	// Ticking the previously unselected calendar works without any refresh: the
	// cache already holds its rows.
	if err := s.SetCalendarSelection(ctx, []string{unselected.ID, selected.ID}, write.ID); err != nil {
		t.Fatalf("SetCalendarSelection: %v", err)
	}
	visible = uids()
	if len(visible) != 2 {
		t.Fatalf("visible calendars after ticking = %v; want 2", visible)
	}
	for _, id := range visible {
		if id == write.ID {
			t.Fatalf("the write calendar is a display source: %v", visible)
		}
	}

	// The filter is display-only: every cache row survives.
	for _, cal := range []Calendar{unselected, selected, write} {
		if n, err := s.CountExternalEvents(ctx, cal.ID); err != nil || n != 1 {
			t.Fatalf("cache rows of %s = %d, %v; the filter must not delete rows", cal.ID, n, err)
		}
	}
}
