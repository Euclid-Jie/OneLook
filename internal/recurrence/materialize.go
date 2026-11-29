package recurrence

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"onelook/internal/store"
)

// Result summarises one materialization pass.
type Result struct {
	Window    Window
	Created   int
	Updated   int
	Unchanged int
	Skipped   int
	Deleted   int
}

// Materialize recomputes the window of one series inside a single transaction:
// window rows are upserted, rows that the rule no longer generates are queued
// for remote deletion and removed, rows outside the window are never touched
// (PLAN 4.2 / architect boundary rules).
func Materialize(ctx context.Context, st *store.Store, seriesID string, now time.Time) (Result, error) {
	var res Result
	err := st.WithTx(ctx, func(tx *sql.Tx) error {
		series, err := store.GetSeriesQ(tx, seriesID)
		if err != nil {
			return err
		}
		var innerErr error
		res, innerErr = MaterializeSeriesTx(tx, series, now)
		return innerErr
	})
	return res, err
}

// MaterializeAll recomputes every active series (used by startup and sync).
func MaterializeAll(ctx context.Context, st *store.Store, now time.Time) (map[string]Result, error) {
	series, err := st.ListActiveSeries(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Result, len(series))
	for _, s := range series {
		res, err := Materialize(ctx, st, s.ID, now)
		if err != nil {
			return out, err
		}
		out[s.ID] = res
	}
	return out, nil
}

// MaterializeSeriesTx materializes one series using an open transaction.
func MaterializeSeriesTx(tx *sql.Tx, series store.Series, now time.Time) (Result, error) {
	loc, err := LocFor(series.Timezone)
	if err != nil {
		return Result{}, err
	}
	window := ComputeWindow(now, loc)
	res := Result{Window: window}
	if !series.IsActive {
		return res, nil
	}

	slots, err := Slots(series, window)
	if err != nil {
		return res, err
	}
	existing, err := store.ListOccurrencesInSlots(tx, series.ID, window.StartDate, window.EndDateExclusive)
	if err != nil {
		return res, err
	}

	byDate := make(map[string]store.Occurrence, len(existing))
	for _, o := range existing {
		byDate[o.SlotDate] = o
	}

	desired := make(map[string]bool, len(slots))
	for _, slot := range slots {
		desired[slot.Date] = true
		if o, ok := byDate[slot.Date]; ok {
			changed, err := applySlot(tx, series, &o, slot)
			if err != nil {
				return res, err
			}
			switch {
			case changed:
				res.Updated++
			case o.Status == store.StatusSkipped:
				res.Skipped++
			default:
				res.Unchanged++
			}
			continue
		}
		startMS, endMS := slot.StartMS, slot.EndMS
		o := store.Occurrence{
			ID:        store.NewID(),
			SeriesID:  series.ID,
			SlotDate:  slot.Date,
			StartMS:   &startMS,
			EndMS:     &endMS,
			AllDay:    slot.AllDay,
			Status:    store.StatusActive,
			ICloudUID: store.OccurrenceUID(series.ID, slot.Date),
			Dirty:     true,
		}
		if err := store.InsertOccurrenceTx(tx, o); err != nil {
			return res, err
		}
		res.Created++
	}

	// Rows inside the window that the rule no longer generates.
	sort.Slice(existing, func(i, j int) bool { return existing[i].SlotDate < existing[j].SlotDate })
	for _, o := range existing {
		if desired[o.SlotDate] {
			continue
		}
		if o.Status != store.StatusSkipped {
			if err := queueRemoteDeleteTx(tx, o); err != nil {
				return res, err
			}
		}
		if err := store.DeleteOccurrenceTx(tx, o.ID); err != nil {
			return res, err
		}
		res.Deleted++
	}
	return res, nil
}

// applySlot reconciles one existing row with its slot and reports whether the
// row had to change.
func applySlot(tx *sql.Tx, series store.Series, o *store.Occurrence, slot Slot) (changed bool, err error) {
	if o.ICloudUID == "" {
		o.ICloudUID = store.OccurrenceUID(series.ID, slot.Date)
		changed = true
	}
	switch o.Status {
	case store.StatusSkipped, store.StatusDeleted:
		// Skipped rows are never rebuilt (PLAN 4.4); deleted rows already owe a
		// remote DELETE.
		if changed {
			return true, store.UpdateOccurrenceTx(tx, *o)
		}
		return false, nil
	case store.StatusOverridden:
		// Keep the user's move; only repair inconsistent overrides.
		if o.OverrideStartMS == nil || o.OverrideEndMS == nil {
			startMS, endMS := slot.StartMS, slot.EndMS
			o.StartMS, o.EndMS, o.AllDay = &startMS, &endMS, slot.AllDay
			o.Status = store.StatusActive
			o.Dirty = true
			return true, store.UpdateOccurrenceTx(tx, *o)
		}
		if o.StartMS == nil || *o.StartMS != *o.OverrideStartMS ||
			o.EndMS == nil || *o.EndMS != *o.OverrideEndMS || o.AllDay != o.OverrideAllDay {
			startMS, endMS := *o.OverrideStartMS, *o.OverrideEndMS
			o.StartMS, o.EndMS, o.AllDay = &startMS, &endMS, o.OverrideAllDay
			o.Dirty = true
			return true, store.UpdateOccurrenceTx(tx, *o)
		}
		if changed {
			return true, store.UpdateOccurrenceTx(tx, *o)
		}
		return false, nil
	default: // active
		same := o.StartMS != nil && *o.StartMS == slot.StartMS &&
			o.EndMS != nil && *o.EndMS == slot.EndMS &&
			o.AllDay == slot.AllDay
		if same && !changed {
			return false, nil
		}
		startMS, endMS := slot.StartMS, slot.EndMS
		o.StartMS, o.EndMS, o.AllDay = &startMS, &endMS, slot.AllDay
		if !same {
			o.Dirty = true
		}
		return true, store.UpdateOccurrenceTx(tx, *o)
	}
}

// queueRemoteDeleteTx records the intent to DELETE a remote event. Only rows
// that may already exist remotely are queued.
func queueRemoteDeleteTx(tx *sql.Tx, o store.Occurrence) error {
	if o.ICloudHref == "" && o.SyncedAt == nil {
		return nil
	}
	return store.AddPendingDeleteTx(tx, store.PendingDelete{
		ICloudUID:  o.ICloudUID,
		ICloudHref: o.ICloudHref,
		ETag:       o.ETag,
		CreatedAt:  time.Now().UnixMilli(),
	})
}

// QueueSeriesDeletesTx queues a remote DELETE for every known occurrence of a
// series (window and history) before the rows disappear (PLAN 4.6).
func QueueSeriesDeletesTx(tx *sql.Tx, seriesID string) error {
	occs, err := store.ListOccurrencesBySeriesQ(tx, seriesID)
	if err != nil {
		return err
	}
	for _, o := range occs {
		if err := queueRemoteDeleteTx(tx, o); err != nil {
			return err
		}
	}
	return nil
}

// MarkWindowDirtyTx flags every window row of a series for re-push, which is how
// a title/notes edit reaches iCloud without touching the schedule.
func MarkWindowDirtyTx(tx *sql.Tx, seriesID, startDate, endDateExclusive string) error {
	occs, err := store.ListOccurrencesInSlots(tx, seriesID, startDate, endDateExclusive)
	if err != nil {
		return err
	}
	for _, o := range occs {
		if o.Status == store.StatusDeleted {
			continue
		}
		if _, err := tx.Exec(`UPDATE occurrences SET dirty = 1 WHERE id = ?`, o.ID); err != nil {
			return fmt.Errorf("recurrence: mark occurrence %q dirty: %w", o.ID, err)
		}
	}
	return nil
}
