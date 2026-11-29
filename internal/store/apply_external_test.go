package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// TestApplyExternalCalendarAtomic proves the architect rule: fetch+parse happen
// outside the transaction, and only a COMPLETE result is committed together with
// the prune and the sync_state update. A failure keeps the previous cache.
func TestApplyExternalCalendarAtomic(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	calID := "cal-1"
	// ListExternalEvents only shows SELECTED read-only calendars, so the cache
	// tests register the calendar like the sync round does.
	if err := s.UpsertCalendar(ctx, Calendar{ID: calID, Source: SourceWeCom,
		URL: "https://wecom.example/c1/", IsRead: true}); err != nil {
		t.Fatalf("register calendar: %v", err)
	}

	first := int64(1_700_000_000_000)
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		_, _, err := ApplyExternalCalendarTx(tx, calID, []ExternalEvent{
			{UID: "keep", Summary: "第一轮", StartMS: int64Ptr(first), FetchedAt: first},
			{UID: "drop", Summary: "第二轮应消失", StartMS: int64Ptr(first), FetchedAt: first},
		}, first)
		return err
	})
	if err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if n, err := s.CountExternalEvents(ctx, calID); err != nil || n != 2 {
		t.Fatalf("cached rows = %d, %v; want 2", n, err)
	}
	state, err := s.GetSyncState(ctx, calID)
	if err != nil {
		t.Fatalf("GetSyncState: %v", err)
	}
	if state.LastSyncAt == nil || *state.LastSyncAt != first {
		t.Fatalf("sync_state.LastSyncAt = %v; want %d", state.LastSyncAt, first)
	}

	// Second refresh only returns "keep": "drop" must be pruned in the same tx.
	second := first + 60_000
	err = s.WithTx(ctx, func(tx *sql.Tx) error {
		upserted, pruned, err := ApplyExternalCalendarTx(tx, calID, []ExternalEvent{
			{UID: "keep", Summary: "第二轮", StartMS: int64Ptr(first)},
		}, second)
		if err != nil {
			return err
		}
		if upserted != 1 || pruned != 1 {
			t.Fatalf("upserted=%d pruned=%d; want 1/1", upserted, pruned)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	events, err := s.ListExternalEvents(ctx, first-1, first+1)
	if err != nil {
		t.Fatalf("ListExternalEvents: %v", err)
	}
	if len(events) != 1 || events[0].UID != "keep" || events[0].Summary != "第二轮" {
		t.Fatalf("events = %+v; want only the refreshed 'keep' row", events)
	}

	// A caller that fails after the apply must roll the whole refresh back.
	boom := errors.New("boom")
	err = s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, _, err := ApplyExternalCalendarTx(tx, calID, []ExternalEvent{
			{UID: "transient", Summary: "不应提交", StartMS: int64Ptr(second)},
		}, second+1000); err != nil {
			return err
		}
		return boom // simulate a post-apply failure
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v; want boom", err)
	}
	events, err = s.ListExternalEvents(ctx, first-1, second+2000)
	if err != nil {
		t.Fatalf("ListExternalEvents after rollback: %v", err)
	}
	if len(events) != 1 || events[0].UID != "keep" {
		t.Fatalf("cache after rollback = %+v; the failed refresh must not be visible", events)
	}
	if state, _ := s.GetSyncState(ctx, calID); state.LastSyncAt == nil || *state.LastSyncAt != second {
		t.Fatalf("sync_state changed by the rolled back pass: %+v", state)
	}

	// An empty calendar id is a programming error, not a silent no-op.
	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		_, _, err := ApplyExternalCalendarTx(tx, "", nil, second)
		return err
	}); err == nil {
		t.Fatal("empty calendar id must fail")
	}
}

// TestApplyExternalCalendarSeparatesCalendars guards against cross-calendar
// pruning (each calendar reconciles only its own rows).
func TestApplyExternalCalendarSeparatesCalendars(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	ts := int64(1_700_000_000_000)

	for _, id := range []string{"wecom", "icloud"} {
		err := s.WithTx(ctx, func(tx *sql.Tx) error {
			_, _, err := ApplyExternalCalendarTx(tx, id, []ExternalEvent{
				{UID: "shared-uid", Summary: id, StartMS: int64Ptr(ts)},
			}, ts)
			return err
		})
		if err != nil {
			t.Fatalf("apply %s: %v", id, err)
		}
	}
	// Refreshing wecom must not prune icloud's row.
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		_, _, err := ApplyExternalCalendarTx(tx, "wecom", []ExternalEvent{
			{UID: "shared-uid", Summary: "wecom v2", StartMS: int64Ptr(ts)},
		}, ts+10)
		return err
	})
	if err != nil {
		t.Fatalf("apply wecom v2: %v", err)
	}
	for _, id := range []string{"wecom", "icloud"} {
		if n, err := s.CountExternalEvents(ctx, id); err != nil || n != 1 {
			t.Fatalf("%s rows = %d, %v; want 1", id, n, err)
		}
	}
}

func int64Ptr(v int64) *int64 { return &v }

var _ = filepath.Join
