package sync

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path"
	"strings"
	"time"

	"onelook/internal/caldav"
	"onelook/internal/store"
)

// Phase 2 read-back of the write calendar (PLAN 5.4).
//
// OneLook keeps treating the local database as the source of truth, but it has to
// notice events the phone deleted; otherwise the next series edit would recreate
// them. The rules below are deliberately conservative — a wrong "deleted"
// judgement destroys a user's plan, a late one only delays it.
const (
	// PhoneDeletionGrace is how long a successful PUT must be in the past before
	// a resource may be considered missing. iCloud needs a moment to accept and
	// propagate a write, so a resource that is absent right after the PUT is not
	// evidence of anything.
	PhoneDeletionGrace = 5 * time.Minute

	// PhoneDeletionRounds is the number of CONSECUTIVE complete enumerations that
	// must miss the resource before it is probed and marked.
	PhoneDeletionRounds = 2
)

// ReadbackResult summarises one read-back pass.
type ReadbackResult struct {
	// Enumerated is the number of resources the complete listing returned.
	Enumerated int
	// Candidates is the number of local rows the pass was allowed to judge.
	Candidates int
	// Present counts candidates that the listing (or the probe) still showed.
	Present int
	// ETagUpdated counts candidates whose remote etag differed.
	ETagUpdated int
	// MissingThisRound counts candidates absent from this complete listing.
	MissingThisRound int
	// Deferred counts candidates whose absence could not be judged yet (grace
	// period or first observation).
	Deferred int
	// Probed counts the Depth:0 confirmations that were sent.
	Probed int
	// MarkedDeleted counts rows turned into skipped/phone_deleted.
	MarkedDeleted int
	// Ignored counts listed resources outside the onelook-* namespace.
	Ignored int
}

// readbackWriteCalendar performs the PLAN 5.4 pass: ONE full PROPFIND Depth:1 of
// the write calendar (href + getetag only), then the conservative deletion
// judgement for every local onelook-* row that is clean and synced.
//
// A non-nil error means the listing was incomplete or the network/permission
// layer failed. In that case NOTHING is judged and the consecutive-missing
// counters start over, so two complete enumerations must be adjacent.
func (e *Engine) readbackWriteCalendar(ctx context.Context) (ReadbackResult, error) {
	var out ReadbackResult
	if strings.TrimSpace(e.WriteCalendarURL) == "" {
		return out, nil
	}
	client, err := e.writeClient(ctx)
	if err != nil {
		e.resetMissing()
		return out, err
	}
	listed, err := client.ResourceETags(ctx)
	if err != nil {
		// Rule 2: a partial/broken listing is never evidence of a deletion.
		e.resetMissing()
		return out, err
	}
	out.Enumerated = len(listed)
	present := make(map[string]string, len(listed))
	for _, res := range listed {
		key := resourcePathKey(res.Href)
		present[key] = res.ETag
		if !isOneLookResource(key) {
			out.Ignored++
		}
	}

	candidates, err := e.Store.ListReadbackCandidates(ctx)
	if err != nil {
		e.resetMissing()
		return out, err
	}
	out.Candidates = len(candidates)
	now := e.now()

	// Present rows are collected and written in ONE transaction: the read-back
	// can touch hundreds of occurrences, and one fsync per row used to dominate
	// the round time on Windows.
	type seenUpdate struct {
		id   string
		etag string
	}
	seen := make([]seenUpdate, 0, len(candidates))

	for _, o := range candidates {
		href, err := client.Href(o.ICloudUID)
		if err != nil {
			e.logf("sync: read-back skips %s: %v", o.ID, err)
			continue
		}
		key := resourcePathKey(href)
		etag, exists := present[key]
		if exists {
			e.clearMissing(o.ICloudUID)
			seen = append(seen, seenUpdate{id: o.ID, etag: etag})
			out.Present++
			if etag != "" && etag != o.ETag {
				out.ETagUpdated++
				e.logf("sync: %s changed on the phone (etag %q -> %q); keeping the local times (LWW)",
					o.SlotDate, o.ETag, etag)
			}
			continue
		}

		// Rule 3a: never judge a resource that was written less than the grace
		// period ago.
		if o.SyncedAt == nil {
			out.Deferred++
			continue
		}
		if now.Sub(time.UnixMilli(*o.SyncedAt)) < PhoneDeletionGrace {
			out.Deferred++
			continue
		}
		out.MissingThisRound++
		// Rule 3b: the same resource must be missing in two consecutive COMPLETE
		// enumerations (the counter resets on any error, see resetMissing).
		if rounds := e.bumpMissing(o.ICloudUID); rounds < PhoneDeletionRounds {
			out.Deferred++
			e.logf("sync: %s is missing from the write calendar (%d/%d complete enumerations)",
				o.SlotDate, rounds, PhoneDeletionRounds)
			continue
		}

		// Rule 3c: confirm with a single-resource PROPFIND Depth:0.
		out.Probed++
		probeETag, probeErr := client.ProbeETag(ctx, href)
		switch {
		case errors.Is(probeErr, caldav.ErrNotFound):
			if err := e.markPhoneDeleted(ctx, o, now); err != nil {
				return out, err
			}
			e.clearMissing(o.ICloudUID)
			out.MarkedDeleted++
			e.logf("sync: %s was deleted on the phone; marked skipped (phone_deleted), not rebuilt",
				o.SlotDate)
		case probeErr != nil:
			// Unknown state: keep the counter, judge nothing.
			e.logf("sync: probe of %s failed, no deletion judgement: %v", o.ID, probeErr)
		default:
			// The resource exists after all (listing race): refresh the etag.
			e.clearMissing(o.ICloudUID)
			seen = append(seen, seenUpdate{id: o.ID, etag: probeETag})
			out.Present++
		}
	}

	if len(seen) > 0 {
		seenAt := now.UnixMilli()
		if err := e.Store.WithTx(ctx, func(tx *sql.Tx) error {
			for _, u := range seen {
				if err := store.TouchRemoteSeenTx(tx, u.id, u.etag, seenAt); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// markPhoneDeleted turns one row into skipped/phone_deleted (rule 4).
func (e *Engine) markPhoneDeleted(ctx context.Context, o store.Occurrence, now time.Time) error {
	deletedAt := now.UnixMilli()
	return e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		return store.MarkPhoneDeletedTx(tx, o.ID, deletedAt)
	})
}

// ------------------------------------------------- missing-candidate memory

// resetMissing drops the observation state: after any error, the two missing
// enumerations must start over from zero.
func (e *Engine) resetMissing() {
	e.missingMu.Lock()
	e.missing = nil
	e.missingMu.Unlock()
}

// bumpMissing counts one more consecutive complete enumeration without the UID.
func (e *Engine) bumpMissing(uid string) int {
	e.missingMu.Lock()
	defer e.missingMu.Unlock()
	if e.missing == nil {
		e.missing = map[string]int{}
	}
	e.missing[uid]++
	return e.missing[uid]
}

// clearMissing forgets a UID that the server (or a successful PUT) showed again.
func (e *Engine) clearMissing(uid string) {
	if uid == "" {
		return
	}
	e.missingMu.Lock()
	delete(e.missing, uid)
	e.missingMu.Unlock()
}

// ------------------------------------------------------------- helpers

// resourcePathKey normalises an href for comparison: percent escapes decoded, no
// trailing slash.
func resourcePathKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	p := u.Path
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	return strings.TrimSuffix(p, "/")
}

// isOneLookResource reports whether the resource file name belongs to OneLook.
// Everything else (legacy sp-*, foreign calendars) is ignored by the read-back.
func isOneLookResource(key string) bool {
	return strings.HasPrefix(path.Base(key), caldav.WriteUIDPrefix)
}

// missingSnapshot is a test helper: a copy of the consecutive-missing counters.
func (e *Engine) missingSnapshot() map[string]int {
	e.missingMu.Lock()
	defer e.missingMu.Unlock()
	out := make(map[string]int, len(e.missing))
	for k, v := range e.missing {
		out[k] = v
	}
	return out
}
