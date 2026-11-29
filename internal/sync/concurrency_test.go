package sync

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"onelook/internal/recurrence"
	"onelook/internal/store"
)

// ---------------------------------------------------------------- AC-10

// TestSyncSerialized proves the round gate: a second concurrent SyncOnce is a
// deterministic skip (no network, no database work), a local edit waits for the
// running round instead of interleaving with it, and exactly one round's work
// reaches the server.
func TestSyncSerialized(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	createSeries(t, st, store.Series{Title: "月度复盘", StartDate: "2026-12-01", AllDay: true})
	createSeries(t, st, store.Series{Title: "体检", StartDate: "2026-12-03", AllDay: true})

	blocker := mock.blockPuts()
	firstDone := make(chan error, 1)
	go func() {
		_, err := engine.SyncOnce(ctx)
		firstDone <- err
	}()

	select {
	case <-blocker.seen:
	case <-time.After(10 * time.Second):
		t.Fatal("the first round never reached the mock server")
	}

	// A second concurrent round is skipped, not queued: it must not touch the
	// server and must report the conflict deterministically.
	before := len(mock.requestsSnapshot())
	if res, err := engine.SyncOnce(ctx); !errors.Is(err, ErrSyncInProgress) {
		t.Fatalf("concurrent SyncOnce = %v (%+v); want ErrSyncInProgress", err, res)
	} else if res.Pushed != 0 || res.Deleted != 0 || res.Planned != 0 {
		t.Fatalf("the skipped round did work: %+v", res)
	}
	if after := len(mock.requestsSnapshot()); after != before {
		t.Fatalf("the skipped round sent %d request(s)", after-before)
	}

	// Local writes go through the same gate: they wait, they never interleave.
	editRan := make(chan struct{})
	go func() {
		_ = engine.Edit(func() error {
			close(editRan)
			return nil
		})
	}()
	select {
	case <-editRan:
		t.Fatal("a local edit ran while a sync round held the gate")
	case <-time.After(100 * time.Millisecond):
	}

	mock.releasePuts(blocker)
	if err := <-firstDone; err != nil {
		t.Fatalf("first round: %v", err)
	}
	select {
	case <-editRan:
	case <-time.After(10 * time.Second):
		t.Fatal("the queued local edit never ran after the round finished")
	}

	if puts := mock.count(http.MethodPut); puts != 2 {
		t.Fatalf("total PUT count = %d; want the 2 of the single round", puts)
	}
	// The gate is free again.
	ran := false
	if err := engine.Edit(func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("a local edit after the round failed: %v", err)
	}
}

// TestSyncFailureDoesNotBlockLocalEdit is AC-10's second half: a 500 on the
// write path fails the round, but the local store stays editable and the next
// round pushes everything that accumulated (a queued DELETE included).
func TestSyncFailureDoesNotBlockLocalEdit(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	series := seedSeries(t, st) // weekly -> 12-01 and 12-08

	// One healthy round first, so the skipped occurrence really owns a remote
	// resource and later owes a DELETE.
	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("initial round: %v", err)
	}
	if puts := mock.count(http.MethodPut); puts != 2 {
		t.Fatalf("initial round PUT count = %d; want 2", puts)
	}

	// The server rejects every write from now on.
	mock.setStatus(http.StatusInternalServerError, http.StatusInternalServerError)

	// Local edits: create, move and skip, all under the same gate the sync uses.
	newSeries := store.Series{
		ID: store.NewID(), Title: "临时计划", StartDate: "2026-12-05",
		AllDay: true, Timezone: "Asia/Shanghai", IsActive: true,
	}
	if err := engine.Edit(func() error {
		_, err := st.CreateSeries(ctx, newSeries)
		return err
	}); err != nil {
		t.Fatalf("CreateSeries while the write path is broken: %v", err)
	}

	moved := occurrenceBySlot(t, st, series.ID, "2026-12-01")
	startMS := time.Date(2026, 12, 1, 10, 0, 0, 0, cstZone).UnixMilli()
	if err := recurrence.Move(&moved, startMS, startMS+30*60*1000, false); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := engine.Edit(func() error { return st.SaveOccurrence(ctx, moved) }); err != nil {
		t.Fatalf("Move while the write path is broken: %v", err)
	}

	skipped := occurrenceBySlot(t, st, series.ID, "2026-12-08")
	if err := recurrence.Skip(&skipped, store.SkipReasonUser); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if err := engine.Edit(func() error { return st.SaveOccurrence(ctx, skipped) }); err != nil {
		t.Fatalf("Skip while the write path is broken: %v", err)
	}

	// The broken round fails, but nothing is lost: the PUT rows stay dirty and
	// the DELETE moves into pending_deletes.
	if _, err := engine.SyncOnce(ctx); err == nil {
		t.Fatal("a 500 on the write path must fail the round")
	}
	if dirty, err := st.CountDirtyOccurrences(ctx); err != nil || dirty != 2 {
		t.Fatalf("dirty after the failed round = %d (err %v); want the 2 PUT rows", dirty, err)
	}
	pending, err := st.ListPendingDeletes(ctx)
	if err != nil {
		t.Fatalf("ListPendingDeletes: %v", err)
	}
	if len(pending) != 1 || pending[0].ICloudUID != skipped.ICloudUID {
		t.Fatalf("pending_deletes = %+v; want the skipped UID", pending)
	}

	// The next round catches up: 2 PUTs (moved 12-01, new one-off) + 1 DELETE.
	mock.setStatus(0, 0)
	mock.resetCounters()
	res, err := engine.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("catch-up round: %v", err)
	}
	if puts, deletes := mock.count(http.MethodPut), mock.count(http.MethodDelete); puts != 2 || deletes != 1 {
		t.Fatalf("catch-up round sent puts=%d deletes=%d; want 2/1", puts, deletes)
	}
	if res.Failed != 0 {
		t.Fatalf("catch-up round reported %d failure(s)", res.Failed)
	}
	if dirty, err := st.CountDirtyOccurrences(ctx); err != nil || dirty != 0 {
		t.Fatalf("dirty after the catch-up round = %d (err %v); want 0", dirty, err)
	}
	pending, err = st.ListPendingDeletes(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending_deletes after the catch-up round = %+v (err %v); want empty", pending, err)
	}
}

// TestSyncWaitsForLocalEdit guards the other direction of the gate: an edit in
// progress must delay the round, never make it fail (otherwise the tray could
// stay stuck on "syncing" because no round would own the state).
func TestSyncWaitsForLocalEdit(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	createSeries(t, st, store.Series{Title: "月度复盘", StartDate: "2026-12-01", AllDay: true})
	createSeries(t, st, store.Series{Title: "体检", StartDate: "2026-12-03", AllDay: true})

	editStarted := make(chan struct{})
	releaseEdit := make(chan struct{})
	editDone := make(chan struct{})
	go func() {
		_ = engine.Edit(func() error {
			close(editStarted)
			<-releaseEdit
			return nil
		})
		close(editDone)
	}()
	<-editStarted

	roundDone := make(chan error, 1)
	go func() {
		_, err := engine.SyncOnce(ctx)
		roundDone <- err
	}()
	select {
	case err := <-roundDone:
		t.Fatalf("SyncOnce returned %v while only a local edit held the gate", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseEdit)
	<-editDone
	select {
	case err := <-roundDone:
		if err != nil {
			t.Fatalf("the queued round failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the round never ran after the edit released the gate")
	}
	if puts := mock.count(http.MethodPut); puts != 2 {
		t.Fatalf("PUT count = %d; want 2", puts)
	}
}
