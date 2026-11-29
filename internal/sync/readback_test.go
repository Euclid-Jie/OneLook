package sync

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"onelook/internal/caldav"
	"onelook/internal/recurrence"
	"onelook/internal/store"
)

// readbackFixture is a store + mock server + engine with two written occurrences
// (12-01 and 12-08) and a clock that has already left the 5 minute grace window.
type readbackFixture struct {
	st     *store.Store
	mock   *mockCalDAV
	engine *Engine
	series store.Series
	write  store.Calendar
	now    time.Time
}

func newReadbackFixture(t *testing.T) *readbackFixture {
	t.Helper()
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	write := registerCalendar(t, st, store.SourceICloud,
		mock.URL()+"/123/calendars/sp-sync/", "Sp Sync", false, true)
	engine.WriteCalendarID = write.ID
	series := seedSeries(t, st)

	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("initial round: %v", err)
	}
	if puts := mock.count(http.MethodPut); puts != 2 {
		t.Fatalf("initial PUT count = %d; want 2", puts)
	}

	f := &readbackFixture{st: st, mock: mock, engine: engine, series: series, write: write,
		now: testNow()}
	f.advance(0)
	f.mock.resetCounters()
	return f
}

// advance moves the engine clock to base + d and keeps it pinned.
func (f *readbackFixture) advance(d time.Duration) {
	at := f.now.Add(d)
	f.engine.Now = func() time.Time { return at }
}

// pathOf is the resource path of one slot.
func (f *readbackFixture) pathOf(t *testing.T, slot string) string {
	t.Helper()
	return "/123/calendars/sp-sync/" + store.OccurrenceUID(f.series.ID, slot) + ".ics"
}

// rowOf reloads one occurrence by slot.
func (f *readbackFixture) rowOf(t *testing.T, slot string) store.Occurrence {
	t.Helper()
	return occurrenceBySlot(t, f.st, f.series.ID, slot)
}

// TestPhoneDeletion is AC-6's positive path: a resource the phone deleted is only
// marked after the grace window, two consecutive complete enumerations without
// it, and a 404 confirmation — and it is never rebuilt afterwards.
func TestPhoneDeletion(t *testing.T) {
	ctx := context.Background()
	f := newReadbackFixture(t)
	targetSlot := "2026-12-08"
	keepSlot := "2026-12-01"

	// The phone deletes 12-08.
	f.mock.removeResource(f.pathOf(t, targetSlot))

	// ---- round 2: inside the 5 minute grace window ------------------------
	f.advance(2 * time.Minute)
	before := f.rowOf(t, targetSlot).SyncedAt
	if before == nil {
		t.Fatal("fixture: synced_at was not recorded")
	}
	res, err := f.engine.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("round 2: %v", err)
	}
	if res.Readback.MarkedDeleted != 0 || res.Readback.Deferred == 0 {
		t.Fatalf("grace round = %+v; want no deletion judgement", res.Readback)
	}
	if probes := f.mock.countDepth(caldav.MethodPropfind, "0"); probes != 0 {
		t.Fatalf("grace round sent %d Depth:0 probe(s); want 0", probes)
	}
	if row := f.rowOf(t, targetSlot); row.Status != store.StatusActive || row.PhoneDeletedAt != nil {
		t.Fatalf("row inside the grace window = status %q phoneDeletedAt %v; want untouched", row.Status, row.PhoneDeletedAt)
	}
	if row := f.rowOf(t, targetSlot); row.SyncedAt == nil || *row.SyncedAt != *before {
		t.Fatalf("grace round changed synced_at: %v -> %v", before, row.SyncedAt)
	}

	// ---- round 3: past the grace window, FIRST complete enumeration --------
	f.advance(10 * time.Minute)
	res, err = f.engine.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("round 3: %v", err)
	}
	if res.Readback.MissingThisRound != 1 || res.Readback.MarkedDeleted != 0 {
		t.Fatalf("first missing round = %+v; one enumeration is not evidence", res.Readback)
	}
	if got := f.engine.missingSnapshot()[f.rowOf(t, targetSlot).ICloudUID]; got != 1 {
		t.Fatalf("missing counter = %d; want 1", got)
	}
	if probes := f.mock.countDepth(caldav.MethodPropfind, "0"); probes != 0 {
		t.Fatalf("first missing round probed %d time(s); want 0", probes)
	}

	// ---- round 4: SECOND consecutive complete enumeration → probe → 404 ---
	f.mock.resetCounters()
	res, err = f.engine.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("round 4: %v", err)
	}
	if res.Readback.Probed != 1 || res.Readback.MarkedDeleted != 1 {
		t.Fatalf("second missing round = %+v; want one probe and one deletion", res.Readback)
	}
	if enumerations := f.mock.countDepth(caldav.MethodPropfind, "1"); enumerations != 1 {
		t.Fatalf("round 4 sent %d Depth:1 enumeration(s); want exactly 1 per round", enumerations)
	}
	if probes := f.mock.countDepth(caldav.MethodPropfind, "0"); probes != 1 {
		t.Fatalf("round 4 sent %d Depth:0 probe(s); want 1", probes)
	}
	if got := f.mock.paths(caldav.MethodPropfind); len(got) != 2 {
		t.Fatalf("round 4 PROPFIND paths = %v; want the collection plus one resource", got)
	}
	t.Logf("round 4 requests: PROPFIND Depth:1=%d Depth:0=%d PUT=%d DELETE=%d",
		f.mock.countDepth(caldav.MethodPropfind, "1"),
		f.mock.countDepth(caldav.MethodPropfind, "0"),
		f.mock.count(http.MethodPut), f.mock.count(http.MethodDelete))

	row := f.rowOf(t, targetSlot)
	if row.Status != store.StatusSkipped {
		t.Fatalf("status = %q; want %q", row.Status, store.StatusSkipped)
	}
	if row.SkipReason != store.SkipReasonPhoneDeleted {
		t.Fatalf("skip_reason = %q; want %q", row.SkipReason, store.SkipReasonPhoneDeleted)
	}
	if row.PhoneDeletedAt == nil {
		t.Fatal("phone_deleted_at was not stamped")
	}
	if row.Dirty {
		t.Fatal("a phone-deleted row must not stay dirty (it would be rewritten)")
	}
	if row := f.rowOf(t, keepSlot); row.Status != store.StatusActive {
		t.Fatalf("the surviving occurrence changed to %q", row.Status)
	}

	// ---- round 5: not rebuilt, not re-marked ------------------------------
	f.mock.resetCounters()
	res, err = f.engine.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("round 5: %v", err)
	}
	if puts, deletes := f.mock.count(http.MethodPut), f.mock.count(http.MethodDelete); puts != 0 || deletes != 0 {
		t.Fatalf("post-deletion round sent PUT=%d DELETE=%d; the slot must stay skipped", puts, deletes)
	}
	if res.Readback.MarkedDeleted != 0 {
		t.Fatalf("post-deletion round marked %d more rows", res.Readback.MarkedDeleted)
	}
	if len(f.mock.resourcesSnapshot()) != 1 {
		t.Fatalf("remote resources = %d; want only 12-01", len(f.mock.resourcesSnapshot()))
	}
	// A phone-deleted row is not a read-back candidate any more.
	for _, o := range mustCandidates(t, f.st) {
		if o.SlotDate == targetSlot {
			t.Fatal("the phone-deleted row is still a read-back candidate")
		}
	}
}

// mustCandidates loads the read-back candidates or fails the test.
func mustCandidates(t *testing.T, st *store.Store) []store.Occurrence {
	t.Helper()
	rows, err := st.ListReadbackCandidates(context.Background())
	if err != nil {
		t.Fatalf("ListReadbackCandidates: %v", err)
	}
	return rows
}

// TestReadbackRace covers the conservative half of AC-6: an error between two
// missing enumerations restarts the observation, a young PUT is never judged, an
// etag change is LWW bookkeeping only, and a probe that finds the resource keeps
// it alive.
func TestReadbackRace(t *testing.T) {
	ctx := context.Background()

	t.Run("an-error-between-two-missing-rounds-blocks-the-judgement", func(t *testing.T) {
		f := newReadbackFixture(t)
		f.mock.removeResource(f.pathOf(t, "2026-12-08"))
		f.advance(10 * time.Minute)

		if _, err := f.engine.SyncOnce(ctx); err != nil {
			t.Fatalf("missing round 1: %v", err)
		}
		if got := len(f.engine.missingSnapshot()); got != 1 {
			t.Fatalf("missing counters = %d; want 1", got)
		}

		// The second enumeration fails (500): the counter must reset.
		f.mock.mu.Lock()
		f.mock.listStatus = http.StatusInternalServerError
		f.mock.mu.Unlock()
		if _, err := f.engine.SyncOnce(ctx); err == nil {
			t.Fatal("a 500 on the read-back must be reported")
		}
		if got := len(f.engine.missingSnapshot()); got != 0 {
			t.Fatalf("missing counters after the error = %d; want 0 (observation restarts)", got)
		}
		if row := f.rowOf(t, "2026-12-08"); row.Status != store.StatusActive {
			t.Fatalf("status after the failed round = %q; want active", row.Status)
		}

		// Healing the server and missing once more is still only ONE round.
		f.mock.mu.Lock()
		f.mock.listStatus = 0
		f.mock.mu.Unlock()
		f.mock.resetCounters()
		res, err := f.engine.SyncOnce(ctx)
		if err != nil {
			t.Fatalf("missing round after the error: %v", err)
		}
		if res.Readback.Probed != 0 || res.Readback.MarkedDeleted != 0 {
			t.Fatalf("round after the error = %+v; the two missing rounds must be adjacent", res.Readback)
		}
		if row := f.rowOf(t, "2026-12-08"); row.Status != store.StatusActive || row.PhoneDeletedAt != nil {
			t.Fatalf("row = status %q phoneDeletedAt %v; want untouched", row.Status, row.PhoneDeletedAt)
		}
	})

	t.Run("a-fresh-put-is-never-judged", func(t *testing.T) {
		f := newReadbackFixture(t)
		// Pretend the PUT happened a minute ago: still inside the grace window.
		syncedAt := testNow().Add(-1 * time.Minute).UnixMilli()
		row := f.rowOf(t, "2026-12-08")
		row.SyncedAt = &syncedAt
		if err := f.st.SaveOccurrence(ctx, row); err != nil {
			t.Fatalf("SaveOccurrence: %v", err)
		}
		f.mock.removeResource(f.pathOf(t, "2026-12-08"))
		// Three minutes after the PUT: still young, no matter how often we look.
		f.engine.Now = func() time.Time { return testNow().Add(3 * time.Minute) }

		for round := 0; round < 3; round++ {
			if _, err := f.engine.SyncOnce(ctx); err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		if got := len(f.engine.missingSnapshot()); got != 0 {
			t.Fatalf("a row inside the grace window was observed as missing: %v", f.engine.missingSnapshot())
		}
		if row := f.rowOf(t, "2026-12-08"); row.Status != store.StatusActive {
			t.Fatalf("status = %q; a fresh PUT must never be judged", row.Status)
		}
	})

	t.Run("etag-change-is-lww-bookkeeping", func(t *testing.T) {
		f := newReadbackFixture(t)
		target := f.pathOf(t, "2026-12-08")
		before := f.rowOf(t, "2026-12-08")
		if before.StartMS == nil || before.ETag == "" {
			t.Fatal("fixture is incomplete")
		}

		// The phone rewrote the event: same href, new etag.
		f.mock.mu.Lock()
		f.mock.etags[target] = `"phone-edit-1"`
		f.mock.mu.Unlock()

		if _, err := f.engine.SyncOnce(ctx); err != nil {
			t.Fatalf("round: %v", err)
		}
		after := f.rowOf(t, "2026-12-08")
		if after.ETag != `"phone-edit-1"` {
			t.Fatalf("etag = %q; want the observed %q", after.ETag, `"phone-edit-1"`)
		}
		if after.LastSeenAt == nil {
			t.Fatal("last_seen_at was not refreshed")
		}
		if *after.StartMS != *before.StartMS || *after.EndMS != *before.EndMS {
			t.Fatalf("LWW broken: local times changed %d..%d -> %d..%d",
				*before.StartMS, *before.EndMS, *after.StartMS, *after.EndMS)
		}
		if after.Status != store.StatusActive || after.Fingerprint != before.Fingerprint {
			t.Fatalf("an etag change must not touch status/fingerprint: %+v", after)
		}
		if puts := f.mock.count(http.MethodPut); puts != 0 {
			t.Fatalf("an etag change caused %d PUT(s); the local content is authoritative", puts)
		}
	})

	t.Run("a-resource-that-reappears-clears-the-counter", func(t *testing.T) {
		f := newReadbackFixture(t)
		target := f.pathOf(t, "2026-12-08")
		f.mock.removeResource(target)
		f.advance(10 * time.Minute)

		if _, err := f.engine.SyncOnce(ctx); err != nil {
			t.Fatalf("missing round: %v", err)
		}
		if got := len(f.engine.missingSnapshot()); got != 1 {
			t.Fatalf("missing counters = %d; want 1", got)
		}

		// The phone event comes back (or the listing raced): it must win.
		f.mock.mu.Lock()
		f.mock.resources[target] = allDayICS(f.rowOf(t, "2026-12-08").ICloudUID, "更新净值", "20261208")
		f.mock.etags[target] = `"came-back"`
		f.mock.mu.Unlock()

		if _, err := f.engine.SyncOnce(ctx); err != nil {
			t.Fatalf("reappeared round: %v", err)
		}
		if got := len(f.engine.missingSnapshot()); got != 0 {
			t.Fatalf("missing counters = %d; a present resource must clear it", got)
		}
		if row := f.rowOf(t, "2026-12-08"); row.Status != store.StatusActive {
			t.Fatalf("status = %q; want active", row.Status)
		}
	})

	t.Run("a-probe-that-still-finds-the-resource-keeps-it-alive", func(t *testing.T) {
		f := newReadbackFixture(t)
		target := f.pathOf(t, "2026-12-08")
		// The listing "misses" the resource only once: the second round sees it.
		f.mock.removeResource(target)
		f.advance(10 * time.Minute)
		if _, err := f.engine.SyncOnce(ctx); err != nil {
			t.Fatalf("missing round: %v", err)
		}
		if got := len(f.engine.missingSnapshot()); got != 1 {
			t.Fatalf("missing counters = %d; want 1", got)
		}

		// Put the resource back: the second round sees it, so no probe happens.
		f.mock.mu.Lock()
		f.mock.resources[target] = allDayICS(f.rowOf(t, "2026-12-08").ICloudUID, "更新净值", "20261208")
		f.mock.etags[target] = `"still-there"`
		f.mock.mu.Unlock()
		f.mock.resetCounters()

		res, err := f.engine.SyncOnce(ctx)
		if err != nil {
			t.Fatalf("recovery round: %v", err)
		}
		if res.Readback.Probed != 0 {
			t.Fatalf("a present resource was probed %d time(s)", res.Readback.Probed)
		}
		row := f.rowOf(t, "2026-12-08")
		if row.Status != store.StatusActive || row.ETag != `"still-there"` {
			t.Fatalf("row = status %q etag %q; want active with the observed etag", row.Status, row.ETag)
		}
		if got := f.engine.missingSnapshot(); len(got) != 0 {
			t.Fatalf("missing counters = %v; want empty", got)
		}
	})
}

// TestRestoreSameUID is AC-1's recovery half: restoring a phone-deleted row PUTs
// the SAME UID without a stale If-Match, and the read-back stops treating it as
// missing.
func TestRestoreSameUID(t *testing.T) {
	ctx := context.Background()
	f := newReadbackFixture(t)
	slot := "2026-12-08"
	originalPath := f.pathOf(t, slot)
	originalUID := store.OccurrenceUID(f.series.ID, slot)

	// ---- the phone deletes it; two complete rounds confirm -----------------
	f.mock.removeResource(originalPath)
	f.advance(10 * time.Minute)
	if _, err := f.engine.SyncOnce(ctx); err != nil {
		t.Fatalf("missing round 1: %v", err)
	}
	if _, err := f.engine.SyncOnce(ctx); err != nil {
		t.Fatalf("missing round 2: %v", err)
	}
	deleted := f.rowOf(t, slot)
	if deleted.Status != store.StatusSkipped || deleted.SkipReason != store.SkipReasonPhoneDeleted {
		t.Fatalf("row = %q/%q; want skipped/phone_deleted", deleted.Status, deleted.SkipReason)
	}

	// ---- restore through the same state machine the binding uses ----------
	series, err := f.st.GetSeries(ctx, deleted.SeriesID)
	if err != nil {
		t.Fatalf("GetSeries: %v", err)
	}
	loc, err := recurrence.LocFor(series.Timezone)
	if err != nil {
		t.Fatalf("LocFor: %v", err)
	}
	startMS, endMS, err := recurrence.SlotTimes(series.AllDay, series.DefaultTime,
		series.DefaultDurationMinutes, deleted.SlotDate, loc)
	if err != nil {
		t.Fatalf("SlotTimes: %v", err)
	}
	if err := recurrence.Restore(&deleted, recurrence.Slot{
		Date: deleted.SlotDate, StartMS: startMS, EndMS: endMS, AllDay: series.AllDay,
	}); err != nil {
		t.Fatalf("recurrence.Restore: %v", err)
	}
	if err := f.st.SaveOccurrence(ctx, deleted); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}

	// ---- next round: same UID, no stale If-Match -------------------------
	f.mock.resetCounters()
	if _, err := f.engine.SyncOnce(ctx); err != nil {
		t.Fatalf("restore round: %v", err)
	}
	puts := f.mock.requestsSnapshot()
	var putPaths, ifMatches []string
	putBodies := map[string]string{}
	for _, req := range puts {
		if req.Method != http.MethodPut {
			continue
		}
		putPaths = append(putPaths, req.Path)
		ifMatches = append(ifMatches, req.IfMatch)
		putBodies[req.Path] = req.Body
	}
	if len(putPaths) != 1 || putPaths[0] != originalPath {
		t.Fatalf("restore PUTs = %v; want exactly the original %q (same UID, no second event)",
			putPaths, originalPath)
	}
	if ifMatches[0] != "" {
		t.Fatalf("restore PUT sent If-Match %q; the stale etag must be dropped", ifMatches[0])
	}
	if uid := uidOf(putBodies[originalPath]); uid != originalUID {
		t.Fatalf("restore PUT UID = %q; want the original %q", uid, originalUID)
	}

	restored := f.rowOf(t, slot)
	if restored.Status != store.StatusActive {
		t.Fatalf("status after restore = %q; want active", restored.Status)
	}
	if restored.PhoneDeletedAt != nil {
		t.Fatalf("phone_deleted_at = %d after restore; want NULL", *restored.PhoneDeletedAt)
	}
	if restored.SyncedAt == nil {
		t.Fatal("the restore PUT did not refresh synced_at")
	}
	if got := f.engine.missingSnapshot(); len(got) != 0 {
		t.Fatalf("missing counters after the restore PUT = %v; want empty", got)
	}

	// ---- the following round must not treat it as missing again -----------
	f.mock.resetCounters()
	res, err := f.engine.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("post-restore round: %v", err)
	}
	if res.Readback.MissingThisRound != 0 || res.Readback.Probed != 0 || res.Readback.MarkedDeleted != 0 {
		t.Fatalf("post-restore readback = %+v; the restored resource exists again", res.Readback)
	}
	if puts := f.mock.count(http.MethodPut); puts != 0 {
		t.Fatalf("post-restore round re-PUT %d time(s); the fingerprint must short-circuit", puts)
	}
	if row := f.rowOf(t, slot); row.Status != store.StatusActive {
		t.Fatalf("post-restore status = %q; want active", row.Status)
	}
}

// TestReadbackMatrix is AC-9's transport half: every broken/hostile answer to the
// read-back leaves the deletion state alone.
func TestReadbackMatrix(t *testing.T) {
	ctx := context.Background()

	type testCase struct {
		name  string
		apply func(t *testing.T, f *readbackFixture)
		// rounds is how often the read-back runs (a single complete empty
		// listing is not evidence either).
		rounds int
		// direct calls readbackWriteCalendar instead of SyncOnce (timeouts need
		// their own context).
		direct bool
	}

	cases := []testCase{
		{name: "empty-collection", rounds: 1, apply: func(t *testing.T, f *readbackFixture) {
			for _, slot := range []string{"2026-12-01", "2026-12-08"} {
				f.mock.removeResource(f.pathOf(t, slot))
			}
		}},
		{name: "malformed-xml", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listBody = "<D:multistatus><D:this is not xml"
			f.mock.mu.Unlock()
		}},
		{name: "truncated-body", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listBody = davXMLHeader + `<D:multistatus xmlns:D="DAV:"><D:response><D:href>/123/calendars/sp-sync/onelook-`
			f.mock.mu.Unlock()
		}},
		{name: "partial-207", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listPartial = true
			f.mock.mu.Unlock()
		}},
		{name: "missing-etag", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listOmitETags = true
			f.mock.mu.Unlock()
		}},
		{name: "status-401", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listStatus = http.StatusUnauthorized
			f.mock.mu.Unlock()
		}},
		{name: "status-403", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listStatus = http.StatusForbidden
			f.mock.mu.Unlock()
		}},
		{name: "status-404", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listStatus = http.StatusNotFound
			f.mock.mu.Unlock()
		}},
		{name: "status-500", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listStatus = http.StatusInternalServerError
			f.mock.mu.Unlock()
		}},
		{name: "timeout", rounds: 1, direct: true, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listDelay = 2 * time.Second
			f.mock.mu.Unlock()
		}},
		{name: "unresolvable-href", rounds: 2, apply: func(t *testing.T, f *readbackFixture) {
			f.mock.mu.Lock()
			f.mock.listBody = davXMLHeader + `<D:multistatus xmlns:D="DAV:">` +
				`<D:response><D:href>http://[::1]:namedport/x.ics</D:href>` +
				`<D:propstat><D:prop><D:getetag>"x"</D:getetag></D:prop>` +
				`<D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`
			f.mock.mu.Unlock()
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newReadbackFixture(t)
			// Past the grace window and, for the empty-collection case, a real
			// absence that a second round could turn into a deletion.
			f.advance(10 * time.Minute)
			tc.apply(t, f)

			for round := 0; round < tc.rounds; round++ {
				if tc.direct {
					deadline, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
					res, err := f.engine.readbackWriteCalendar(deadline)
					cancel()
					if err == nil {
						t.Fatalf("read-back %d must fail on %s (result %+v)", round, tc.name, res)
					}
					continue
				}
				_, err := f.engine.SyncOnce(ctx)
				if err == nil {
					// A complete listing that simply lacks a resource is not an
					// error; the assertion below still guards the state.
					continue
				}
				if tc.name != "empty-collection" {
					t.Logf("round %d reported: %v", round, err)
				}
			}

			for _, slot := range []string{"2026-12-01", "2026-12-08"} {
				row := f.rowOf(t, slot)
				if row.Status != store.StatusActive {
					t.Fatalf("%s: status = %q; a broken answer must not change the deletion state",
						slot, row.Status)
				}
				if row.PhoneDeletedAt != nil {
					t.Fatalf("%s: phone_deleted_at was stamped from a broken answer", slot)
				}
				if row.SkipReason != "" {
					t.Fatalf("%s: skip_reason = %q", slot, row.SkipReason)
				}
			}
		})
	}

	t.Run("no-write-calendar", func(t *testing.T) {
		f := newReadbackFixture(t)
		f.engine.WriteCalendarURL = ""
		res, err := f.engine.readbackWriteCalendar(ctx)
		if err != nil {
			t.Fatalf("readback without a write calendar: %v", err)
		}
		if res.Enumerated != 0 || res.MarkedDeleted != 0 {
			t.Fatalf("readback without a write calendar = %+v; want a no-op", res)
		}
	})

	t.Run("sp-star-is-ignored", func(t *testing.T) {
		f := newReadbackFixture(t)
		// A legacy SP event sits in the write calendar and is NOT deleted there.
		spPath := "/123/calendars/sp-sync/sp-update-nav-20261208"
		f.mock.mu.Lock()
		f.mock.resources[spPath] = allDayICS("sp-update-nav-20261208", "更新净值", "20261208")
		f.mock.etags[spPath] = `"sp"`
		f.mock.mu.Unlock()
		f.advance(10 * time.Minute)

		res, err := f.engine.readbackWriteCalendar(ctx)
		if err != nil {
			t.Fatalf("readback: %v", err)
		}
		if res.Ignored == 0 {
			t.Fatalf("read-back counted no ignored resource: %+v", res)
		}
		if got, ok := f.mock.resourcesSnapshot()[spPath]; !ok || got == "" {
			t.Fatal("the read-back removed the legacy sp-* resource")
		}
		// sp-* has no local row, so nothing can be marked.
		if res.MarkedDeleted != 0 {
			t.Fatalf("read-back marked %d row(s) because of sp-*", res.MarkedDeleted)
		}
	})
}

// TestReadbackExcludesUnsafeCandidates pins rule 1/4 at the store level: dirty,
// never-synced, queued and finished rows are not even considered.
func TestReadbackExcludesUnsafeCandidates(t *testing.T) {
	f := newReadbackFixture(t)
	ctx := context.Background()

	for _, slot := range []string{"2026-12-01", "2026-12-08"} {
		row := f.rowOf(t, slot)
		switch slot {
		case "2026-12-01":
			row.Dirty = true
		case "2026-12-08":
			row.SyncedAt = nil
		}
		if err := f.st.SaveOccurrence(ctx, row); err != nil {
			t.Fatalf("SaveOccurrence: %v", err)
		}
	}
	if rows := mustCandidates(t, f.st); len(rows) != 0 {
		t.Fatalf("candidates = %d; dirty/synced_at=NULL rows must be excluded", len(rows))
	}

	// A queued delete of the same UID excludes the row as well.
	clean := f.rowOf(t, "2026-12-01")
	clean.Dirty = false
	synced := testNow().UnixMilli()
	clean.SyncedAt = &synced
	if err := f.st.SaveOccurrence(ctx, clean); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}
	if rows := mustCandidates(t, f.st); len(rows) != 1 {
		t.Fatalf("candidates = %d; want 1 clean row", len(rows))
	}
	if err := f.st.WithTx(ctx, func(tx *sql.Tx) error {
		return store.AddPendingDeleteTx(tx, store.PendingDelete{ICloudUID: clean.ICloudUID})
	}); err != nil {
		t.Fatalf("AddPendingDeleteTx: %v", err)
	}
	if rows := mustCandidates(t, f.st); len(rows) != 0 {
		t.Fatalf("candidates = %d; a queued delete must exclude the row", len(rows))
	}

	// Skipped / deleted rows never come back as candidates either.
	if err := f.st.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM pending_deletes`)
		return err
	}); err != nil {
		t.Fatalf("clear pending deletes: %v", err)
	}
	row := f.rowOf(t, "2026-12-01")
	if err := recurrence.Skip(&row, store.SkipReasonUser); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if err := f.st.SaveOccurrence(ctx, row); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}
	if rows := mustCandidates(t, f.st); len(rows) != 0 {
		t.Fatalf("candidates = %d; skipped rows are not read back", len(rows))
	}

	// A status=deleted row (already owing a remote DELETE) is excluded too.
	deleted := f.rowOf(t, "2026-12-08")
	syncedAt := testNow().UnixMilli()
	deleted.SyncedAt = &syncedAt
	deleted.Status = store.StatusDeleted
	deleted.Dirty = false
	if err := f.st.SaveOccurrence(ctx, deleted); err != nil {
		t.Fatalf("SaveOccurrence(deleted): %v", err)
	}
	if rows := mustCandidates(t, f.st); len(rows) != 0 {
		t.Fatalf("candidates = %d; deleted rows are not read back", len(rows))
	}

	// And the engine round leaves both finished rows alone even though their
	// resources are missing from the server.
	f.mock.removeResource(f.pathOf(t, "2026-12-01"))
	f.mock.removeResource(f.pathOf(t, "2026-12-08"))
	f.advance(10 * time.Minute)
	res, err := f.engine.readbackWriteCalendar(context.Background())
	if err != nil {
		t.Fatalf("readback: %v", err)
	}
	if res.MarkedDeleted != 0 {
		t.Fatalf("read-back marked %d finished row(s)", res.MarkedDeleted)
	}
	if row := f.rowOf(t, "2026-12-01"); row.Status != store.StatusSkipped {
		t.Fatalf("skipped row changed to %q", row.Status)
	}
	if row := f.rowOf(t, "2026-12-08"); row.Status != store.StatusDeleted {
		t.Fatalf("deleted row changed to %q", row.Status)
	}
}
