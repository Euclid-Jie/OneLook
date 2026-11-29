package main

import (
	"context"
	"testing"
	"time"

	"onelook/internal/store"
)

// importNow pins the materialization window: 2026-11-28 (Sa) → 12-12, so the
// Tuesday slots 12-01/12-08 and the first-Wednesday slot 12-02 are inside it.
func importNow() time.Time {
	return time.Date(2026, 11, 28, 10, 30, 0, 0, time.FixedZone("Asia/Shanghai", 8*3600))
}

// TestImportSPRules is AC-4: the three SP rules import idempotently, with fixed
// ids, one row per (series_id, slot_date), no back-filled history, no overwrite
// of user edits and no partial insert when a rule fails.
func TestImportSPRules(t *testing.T) {
	app := newBindingTestApp(t)
	app.nowFn = importNow
	ctx := context.Background()

	const (
		navTitle       = "更新净值"
		materialsTitle = "更新代销材料"
		reportTitle    = "后维月报 图片"
	)

	first, err := app.ImportSPRules()
	if err != nil {
		t.Fatalf("ImportSPRules #1: %v", err)
	}
	if first.Created != 3 || first.Skipped != 0 {
		t.Fatalf("first import = %+v; want created 3 / skipped 0", first)
	}

	series, err := app.st.ListSeries(ctx)
	if err != nil {
		t.Fatalf("ListSeries: %v", err)
	}
	if len(series) != 3 {
		t.Fatalf("series rows = %d; want 3", len(series))
	}
	byID := map[string]store.Series{}
	byTitle := map[string]store.Series{}
	for _, s := range series {
		byID[s.ID] = s
		byTitle[s.Title] = s
	}
	// The ids are the hard-coded constants, so a re-import is a no-op.
	for _, id := range []string{spRuleUpdateNavID, spRuleMaterialsID, spRuleMonthlyReportID} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("series %q was not imported; have %v", id, keysOfSeries(byID))
		}
	}

	nav := byTitle[navTitle]
	if nav.RRule != "FREQ=WEEKLY;BYDAY=TU" || nav.StartDate != "2026-11-17" || !nav.AllDay {
		t.Fatalf("更新净值 = %+v; want FREQ=WEEKLY;BYDAY=TU, all-day, start 2026-11-17", nav)
	}
	if nav.Timezone != "Asia/Shanghai" {
		t.Fatalf("更新净值 timezone = %q; want Asia/Shanghai", nav.Timezone)
	}
	materials := byTitle[materialsTitle]
	if materials.RRule != "FREQ=WEEKLY;BYDAY=TU" || materials.StartDate != "2026-11-17" || !materials.AllDay {
		t.Fatalf("更新代销材料 = %+v; want the same weekly rule", materials)
	}
	report := byTitle[reportTitle]
	if report.RRule != "FREQ=MONTHLY;BYDAY=1WE" || report.StartDate != "2026-12-02" || !report.AllDay {
		t.Fatalf("后维月报 图片 = %+v; want FREQ=MONTHLY;BYDAY=1WE, start 2026-12-02", report)
	}

	// Window materialization: 12-01 + 12-08 for each weekly rule, 12-02 for the
	// monthly one. Nothing before the window start is back-filled.
	var (
		slots     []string
		totalRows int
	)
	for _, id := range []string{spRuleUpdateNavID, spRuleMaterialsID, spRuleMonthlyReportID} {
		occs, err := app.st.ListOccurrencesBySeries(ctx, id)
		if err != nil {
			t.Fatalf("ListOccurrencesBySeries(%s): %v", id, err)
		}
		if len(occs) == 0 {
			t.Fatalf("series %q has no materialized occurrence", id)
		}
		totalRows += len(occs)
		for _, o := range occs {
			slots = append(slots, o.SlotDate)
			if o.SlotDate < "2026-11-28" {
				t.Fatalf("import back-filled history: %s", o.SlotDate)
			}
		}
	}
	if first.Materialized != totalRows {
		t.Fatalf("Materialized = %d; the stored rows are %d", first.Materialized, totalRows)
	}
	// 12-01 and 12-08 for both weekly rules, 12-02 for the monthly one.
	if totalRows != 5 {
		t.Fatalf("materialized rows = %d (slots %v); want 5", totalRows, slots)
	}

	// Per (series_id, slot_date) uniqueness comes from the schema; assert that
	// the import did not create two rows for the same slot.
	var duplicates int
	if err := app.st.DB().QueryRow(`SELECT count(*) FROM (
			SELECT series_id, slot_date FROM occurrences GROUP BY series_id, slot_date
			HAVING count(*) > 1)`).Scan(&duplicates); err != nil {
		t.Fatalf("count duplicate slots: %v", err)
	}
	if duplicates != 0 {
		t.Fatalf("%d duplicate (series_id, slot_date) pair(s) after import", duplicates)
	}

	// ---- second click: idempotent -----------------------------------------
	second, err := app.ImportSPRules()
	if err != nil {
		t.Fatalf("ImportSPRules #2: %v", err)
	}
	if second.Created != 0 || second.Skipped != 3 {
		t.Fatalf("second import = %+v; want created 0 / skipped 3", second)
	}
	series, err = app.st.ListSeries(ctx)
	if err != nil {
		t.Fatalf("ListSeries after re-import: %v", err)
	}
	if len(series) != 3 {
		t.Fatalf("series rows after re-import = %d; want 3", len(series))
	}
	var rowsAfter int
	if err := app.st.DB().QueryRow(`SELECT count(*) FROM occurrences`).Scan(&rowsAfter); err != nil {
		t.Fatalf("count occurrences: %v", err)
	}
	if rowsAfter != totalRows {
		t.Fatalf("occurrence rows after re-import = %d; want %d", rowsAfter, totalRows)
	}

	// ---- user edits survive a re-import -----------------------------------
	edited := nav
	edited.Title = "更新净值（我的改法）"
	edited.RRule = "FREQ=WEEKLY;BYDAY=WE"
	edited.StartDate = "2026-11-18"
	if _, err := app.st.UpdateSeries(ctx, edited); err != nil {
		t.Fatalf("UpdateSeries: %v", err)
	}
	third, err := app.ImportSPRules()
	if err != nil {
		t.Fatalf("ImportSPRules #3: %v", err)
	}
	if third.Created != 0 || third.Skipped != 3 {
		t.Fatalf("third import = %+v; want created 0 / skipped 3", third)
	}
	stored, err := app.st.GetSeries(ctx, spRuleUpdateNavID)
	if err != nil {
		t.Fatalf("GetSeries: %v", err)
	}
	if stored.Title != edited.Title || stored.RRule != edited.RRule || stored.StartDate != edited.StartDate {
		t.Fatalf("re-import overwrote the user edit: %+v", stored)
	}

	// ---- an injected failure leaves no partial import ----------------------
	broken := newBindingTestApp(t)
	broken.nowFn = importNow
	rules := []spRule{
		{ID: "broken-1", Title: "第一条", RRule: "FREQ=WEEKLY;BYDAY=TU", StartDate: "2026-11-17"},
		{ID: "broken-2", Title: "第二条", RRule: "FREQ=NOT-A-RULE", StartDate: "2026-11-17"},
		{ID: "broken-3", Title: "第三条", RRule: "FREQ=WEEKLY;BYDAY=TU", StartDate: "2026-11-17"},
	}
	if _, err := broken.importSPRules(context.Background(), broken.st, rules, importNow()); err == nil {
		t.Fatal("an invalid rule must fail the import")
	}
	remaining, err := broken.st.ListSeries(context.Background())
	if err != nil {
		t.Fatalf("ListSeries: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("partial import: %d series row(s) survived the failed transaction", len(remaining))
	}
	var orphans int
	if err := broken.st.DB().QueryRow(`SELECT count(*) FROM occurrences`).Scan(&orphans); err != nil {
		t.Fatalf("count occurrences: %v", err)
	}
	if orphans != 0 {
		t.Fatalf("partial import: %d occurrence row(s) survived the failed transaction", orphans)
	}
}

func keysOfSeries(m map[string]store.Series) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
