package recurrence

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"onelook/internal/store"
)

// State machine errors.
var (
	ErrInvalidTimes = errors.New("recurrence: end must be after start")
	ErrBadStatus    = errors.New("recurrence: unexpected occurrence status")
)

// Move marks an occurrence as moved (status=overridden).
// The slot date and therefore the iCloud UID stay untouched (PLAN 4.3).
func Move(o *store.Occurrence, startMS, endMS int64, allDay bool) error {
	if endMS <= startMS {
		return ErrInvalidTimes
	}
	if o.Status == store.StatusDeleted {
		return fmt.Errorf("%w: occurrence %s is being deleted", ErrBadStatus, o.ID)
	}
	if o.ICloudUID == "" {
		o.ICloudUID = store.OccurrenceUID(o.SeriesID, o.SlotDate)
	}
	o.Status = store.StatusOverridden
	o.OverrideStartMS = &startMS
	o.OverrideEndMS = &endMS
	o.OverrideAllDay = allDay
	o.StartMS = &startMS
	o.EndMS = &endMS
	o.AllDay = allDay
	o.SkipReason = ""
	o.Dirty = true
	return nil
}

// ResetToDefault drops the override and returns to the series default times
// ("拖回默认变 active", PLAN 4.3).
func ResetToDefault(o *store.Occurrence, slot Slot) error {
	if o.Status == store.StatusDeleted {
		return fmt.Errorf("%w: occurrence %s is being deleted", ErrBadStatus, o.ID)
	}
	startMS, endMS := slot.StartMS, slot.EndMS
	o.Status = store.StatusActive
	o.OverrideStartMS = nil
	o.OverrideEndMS = nil
	o.OverrideAllDay = false
	o.StartMS = &startMS
	o.EndMS = &endMS
	o.AllDay = slot.AllDay
	o.SkipReason = ""
	o.Dirty = true
	return nil
}

// Skip marks the occurrence skipped while KEEPING any override
// (PLAN 4.4: a previously moved occurrence keeps its override_*).
func Skip(o *store.Occurrence, reason string) error {
	if o.Status == store.StatusDeleted {
		return fmt.Errorf("%w: occurrence %s is being deleted", ErrBadStatus, o.ID)
	}
	if reason == "" {
		reason = store.SkipReasonUser
	}
	o.Status = store.StatusSkipped
	o.SkipReason = reason
	o.Dirty = true
	return nil
}

// Restore undoes a skip: back to overridden when an override survived,
// otherwise back to active with the series default times (PLAN 4.4).
//
// A skip that came from the phone (PLAN 5.4) also drops the stale href/etag:
// the remote resource is gone, so reusing its ETag as If-Match would 412 on
// every round. The UID stays, so the PUT recreates the SAME event.
func Restore(o *store.Occurrence, slot Slot) error {
	if o.Status != store.StatusSkipped {
		return fmt.Errorf("%w: occurrence %s is %q, not skipped", ErrBadStatus, o.ID, o.Status)
	}
	if o.SkipReason == store.SkipReasonPhoneDeleted || o.PhoneDeletedAt != nil {
		o.ICloudHref = ""
		o.ETag = ""
		// The content is still "unchanged" locally, but the remote resource is
		// gone: without dropping the fingerprint the planner would short-circuit
		// the PUT and the event would never come back.
		o.Fingerprint = ""
	}
	o.PhoneDeletedAt = nil
	if o.OverrideStartMS != nil && o.OverrideEndMS != nil {
		startMS, endMS := *o.OverrideStartMS, *o.OverrideEndMS
		o.StartMS = &startMS
		o.EndMS = &endMS
		o.AllDay = o.OverrideAllDay
		o.Status = store.StatusOverridden
	} else {
		startMS, endMS := slot.StartMS, slot.EndMS
		o.StartMS = &startMS
		o.EndMS = &endMS
		o.AllDay = slot.AllDay
		o.Status = store.StatusActive
	}
	o.SkipReason = ""
	o.Dirty = true
	return nil
}

// EffectiveTimes returns the times that must be written for an occurrence.
func EffectiveTimes(o store.Occurrence, slot Slot) (startMS, endMS int64, allDay bool) {
	if o.Status == store.StatusOverridden || o.Status == store.StatusSkipped {
		if o.OverrideStartMS != nil && o.OverrideEndMS != nil {
			return *o.OverrideStartMS, *o.OverrideEndMS, o.OverrideAllDay
		}
	}
	if o.StartMS != nil && o.EndMS != nil {
		return *o.StartMS, *o.EndMS, o.AllDay
	}
	return slot.StartMS, slot.EndMS, slot.AllDay
}

// RuleChangeWarnings reports the window rows whose per-occurrence adjustments
// will be destroyed by a rule change (PLAN 4.5: the UI must warn).
//
// It returns nil when the rule itself is unchanged, so a plain title edit does
// not nag the user.
func RuleChangeWarnings(oldSeries, newSeries store.Series, windowOccurrences []store.Occurrence) []string {
	if !ruleChanged(oldSeries, newSeries) {
		return nil
	}
	var (
		moved    []string
		skipped  []string
		affected int
	)
	for _, o := range windowOccurrences {
		switch o.Status {
		case store.StatusOverridden:
			moved = append(moved, o.SlotDate)
			affected++
		case store.StatusSkipped:
			skipped = append(skipped, o.SlotDate)
			affected++
		}
	}
	if affected == 0 {
		return nil
	}
	sort.Strings(moved)
	sort.Strings(skipped)

	var parts []string
	if len(moved) > 0 {
		parts = append(parts, "已移动："+strings.Join(moved, "、"))
	}
	if len(skipped) > 0 {
		parts = append(parts, "已跳过："+strings.Join(skipped, "、"))
	}
	return []string{fmt.Sprintf(
		"修改循环规则会删除这些日期的单独调整/跳过记录（共 %d 条）— %s",
		affected, strings.Join(parts, "；"))}
}

func ruleChanged(oldSeries, newSeries store.Series) bool {
	return oldSeries.RRule != newSeries.RRule ||
		oldSeries.StartDate != newSeries.StartDate ||
		oldSeries.AllDay != newSeries.AllDay ||
		oldSeries.DefaultTime != newSeries.DefaultTime ||
		oldSeries.DefaultDurationMinutes != newSeries.DefaultDurationMinutes
}
