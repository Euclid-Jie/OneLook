package sync

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"onelook/internal/recurrence"
	"onelook/internal/store"
)

var cst = time.FixedZone("Asia/Shanghai", 8*3600)

func testNow() time.Time {
	return time.Date(2026, 11, 28, 10, 30, 0, 0, cst)
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedSeries(t *testing.T, st *store.Store) store.Series {
	t.Helper()
	s, err := st.CreateSeries(context.Background(), store.Series{
		ID:        store.NewID(),
		Title:     "更新净值",
		RRule:     "FREQ=WEEKLY;INTERVAL=1;BYDAY=TU",
		StartDate: "2026-11-17",
		AllDay:    true,
		Timezone:  "Asia/Shanghai",
		IsActive:  true,
	})
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	return s
}

// TestThreeSyncsIdempotentPlanner runs the local half of three consecutive syncs
// and asserts that only the first one plans writes.
//
// Scope note: the network half (actual PUT/DELETE against Sp Sync) belongs to
// increment 4, so the AC-5 "three syncs produce no duplicates / no extra PUTs"
// property is proven here at the planner + bookkeeping level, not against a live
// CalDAV server.
func TestThreeSyncsIdempotentPlanner(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	series := seedSeries(t, st)
	engine := &Engine{Store: st, WriteCalendarURL: "https://caldav.icloud.com/1/calendars/sp-sync/", Now: testNow}

	// ---- sync #1 ------------------------------------------------------------
	report, err := engine.Prepare(ctx)
	if err != nil {
		t.Fatalf("Prepare #1: %v", err)
	}
	puts := intentsOfKind(report.Intents, IntentPut)
	if len(puts) != 2 {
		t.Fatalf("sync #1 PUT intents = %d; want 2 (12-01, 12-08)", len(puts))
	}
	for _, in := range puts {
		if !strings.HasPrefix(in.UID, "onelook-") {
			t.Fatalf("PUT UID %q must start with onelook-", in.UID)
		}
		if in.Sequence != 0 {
			t.Fatalf("first PUT sequence = %d; want 0", in.Sequence)
		}
		if strings.Contains(strings.ToUpper(in.Body), "RRULE") {
			t.Fatalf("body contains RRULE:\n%s", in.Body)
		}
		if !strings.Contains(in.Body, "DTSTART;VALUE=DATE:") {
			t.Fatalf("all-day body is not a DATE value:\n%s", in.Body)
		}
		if len(in.Fingerprint) != 64 {
			t.Fatalf("fingerprint for %s = %q; want a sha256 hex digest", in.UID, in.Fingerprint)
		}
	}

	// Simulate the (increment 4) successful PUTs.
	for _, in := range puts {
		if err := engine.ApplyPutSuccess(ctx, in.OccurrenceID, PutOutcome{
			Href: "/1/calendars/sp-sync/" + in.UID + ".ics", ETag: `"e-` + in.UID + `"`,
			Sequence: in.Sequence, Fingerprint: in.Fingerprint,
		}); err != nil {
			t.Fatalf("ApplyPutSuccess: %v", err)
		}
	}
	if dirty, err := st.CountDirtyOccurrences(ctx); err != nil || dirty != 0 {
		t.Fatalf("dirty after sync #1 = %d, %v; want 0", dirty, err)
	}

	// ---- sync #2, #3 --------------------------------------------------------
	for i := 2; i <= 3; i++ {
		report, err := engine.Prepare(ctx)
		if err != nil {
			t.Fatalf("Prepare #%d: %v", i, err)
		}
		if len(report.Intents) != 0 {
			t.Fatalf("sync #%d planned %d intents; a stable state must plan none: %+v",
				i, len(report.Intents), report.Intents)
		}
		occs, err := st.ListOccurrencesBySeries(ctx, series.ID)
		if err != nil {
			t.Fatalf("ListOccurrencesBySeries: %v", err)
		}
		if len(occs) != 2 {
			t.Fatalf("sync #%d has %d occurrence rows; want exactly 2 (no duplicates)", i, len(occs))
		}
		for _, o := range occs {
			if o.Dirty {
				t.Fatalf("sync #%d left %s dirty", i, o.SlotDate)
			}
			if o.ETag == "" || o.Fingerprint == "" || o.SyncedAt == nil {
				t.Fatalf("sync #%d lost the sync bookkeeping on %s: %+v", i, o.SlotDate, o)
			}
		}
	}

	// ---- content change: exactly one new PUT per occurrence -----------------
	updated := series
	updated.Title = "更新净值（新）"
	if _, err := st.UpdateSeries(ctx, updated); err != nil {
		t.Fatalf("UpdateSeries: %v", err)
	}
	if err := st.WithTx(ctx, func(tx *sql.Tx) error {
		return recurrence.MarkWindowDirtyTx(tx, series.ID, "2026-11-28", "2026-12-13")
	}); err != nil {
		t.Fatalf("MarkWindowDirtyTx: %v", err)
	}

	report, err = engine.Prepare(ctx)
	if err != nil {
		t.Fatalf("Prepare after rename: %v", err)
	}
	puts = intentsOfKind(report.Intents, IntentPut)
	if len(puts) != 2 {
		t.Fatalf("rename PUT intents = %d; want 2", len(puts))
	}
	for _, in := range puts {
		if !strings.Contains(in.Body, "SUMMARY:") {
			t.Fatalf("body has no SUMMARY:\n%s", in.Body)
		}
		if in.Sequence != 1 {
			t.Fatalf("rename sequence = %d; want 1 (incremented once)", in.Sequence)
		}
	}

	// Applying again returns to a quiet state.
	for _, in := range puts {
		if err := engine.ApplyPutSuccess(ctx, in.OccurrenceID, PutOutcome{
			Href: "/sp-sync/" + in.UID + ".ics", ETag: `"e2"`,
			Sequence: in.Sequence, Fingerprint: in.Fingerprint,
		}); err != nil {
			t.Fatalf("ApplyPutSuccess after rename: %v", err)
		}
	}
	report, err = engine.Prepare(ctx)
	if err != nil {
		t.Fatalf("Prepare after rename apply: %v", err)
	}
	if len(report.Intents) != 0 {
		t.Fatalf("intents after rename applied = %+v; want none", report.Intents)
	}
}

func TestThreeSyncsSkipProducesDeleteOnce(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	series := seedSeries(t, st)
	engine := &Engine{Store: st, WriteCalendarURL: "https://caldav.iCloud.com/1/calendars/sp-sync/", Now: testNow}

	report, err := engine.Prepare(ctx)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	for _, in := range intentsOfKind(report.Intents, IntentPut) {
		if err := engine.ApplyPutSuccess(ctx, in.OccurrenceID, PutOutcome{
			Href: "/sp-sync/" + in.UID + ".ics", ETag: `"e1"`,
			Sequence: in.Sequence, Fingerprint: in.Fingerprint,
		}); err != nil {
			t.Fatalf("ApplyPutSuccess: %v", err)
		}
	}

	// Skip 12-08: it owed a remote DELETE exactly once.
	occs, err := st.ListOccurrencesBySeries(ctx, series.ID)
	if err != nil {
		t.Fatalf("ListOccurrences: %v", err)
	}
	var target store.Occurrence
	for _, o := range occs {
		if o.SlotDate == "2026-12-08" {
			target = o
		}
	}
	if target.ID == "" {
		t.Fatal("12-08 occurrence not found")
	}
	if err := recurrence.Skip(&target, store.SkipReasonUser); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if err := st.SaveOccurrence(ctx, target); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}

	report, err = engine.Prepare(ctx)
	if err != nil {
		t.Fatalf("Prepare after skip: %v", err)
	}
	deletes := intentsOfKind(report.Intents, IntentDelete)
	if len(deletes) != 1 || deletes[0].UID != target.ICloudUID {
		t.Fatalf("delete intents = %+v; want exactly one for %s", deletes, target.ICloudUID)
	}

	if err := engine.ApplyDeleteSuccess(ctx, deletes[0].UID, deletes[0].OccurrenceID); err != nil {
		t.Fatalf("ApplyDeleteSuccess: %v", err)
	}

	// The skipped row stays in the database but must never be re-created.
	for i := 0; i < 2; i++ {
		report, err = engine.Prepare(ctx)
		if err != nil {
			t.Fatalf("Prepare after delete #%d: %v", i, err)
		}
		if len(report.Intents) != 0 {
			t.Fatalf("post-delete pass #%d planned %+v; want none", i, report.Intents)
		}
	}
	occs, err = st.ListOccurrencesBySeries(ctx, series.ID)
	if err != nil {
		t.Fatalf("ListOccurrences: %v", err)
	}
	if len(occs) != 2 {
		t.Fatalf("rows = %d; the skipped row must be kept", len(occs))
	}
}

func TestPrepareWithoutWriteCalendar(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	seedSeries(t, st)
	engine := &Engine{Store: st, Now: testNow}
	report, err := engine.Prepare(ctx)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !report.MissingWriteTarget {
		t.Fatal("report must flag the missing write calendar")
	}
	if len(intentsOfKind(report.Intents, IntentPut)) != 0 {
		t.Fatal("no PUT may be planned without a write calendar")
	}
}

func intentsOfKind(in []Intent, kind IntentKind) []Intent {
	var out []Intent
	for _, i := range in {
		if i.Kind == kind {
			out = append(out, i)
		}
	}
	return out
}
