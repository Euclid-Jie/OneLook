package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"onelook/internal/feed"
	"onelook/internal/ics"
	"onelook/internal/netguard"
	"onelook/internal/recurrence"
	"onelook/internal/store"
)

// feedTimeout is the per-request budget of a subscription download when the app
// injects no client of its own.
const feedTimeout = 30 * time.Second

// syncICSFeed refreshes one subscribed .ics feed.
//
// A subscription is a single resource: one GET replaces the cached events of
// that calendar. The feed's own validators live on the calendars row, so an
// unchanged feed is answered with 304 and only its bookkeeping is rewritten.
//
// Degradation follows the CalDAV rule: a failed fetch or a failed parse keeps the
// previous cache and records the failure on that calendar only — it never empties
// the week view and never fails the round.
func (e *Engine) syncICSFeed(ctx context.Context, cal store.Calendar, started time.Time) CalendarResult {
	result := CalendarResult{CalendarID: cal.ID, Source: cal.Source, DisplayName: cal.DisplayName}

	loc, err := recurrence.LocFor(store.DefaultTimezone)
	if err != nil {
		result.Err = e.parkCalendarError(ctx, cal.ID, err)
		return result
	}

	fetched, err := feed.Fetch(ctx, e.feedClient(), feed.Request{
		URL:          cal.URL,
		ETag:         cal.FeedETag,
		LastModified: cal.FeedLastModified,
	})
	if err != nil {
		result.Err = e.parkCalendarError(ctx, cal.ID, err)
		return result
	}

	fetchedAt := e.now().UnixMilli()
	if fetched.NotModified {
		// 304: the cached rows are still current. Record the success (and the
		// validator the host echoed) without touching external_events.
		err = e.Store.WithTx(ctx, func(tx *sql.Tx) error {
			if err := store.SetCalendarFeedStateTx(tx, cal.ID, fetched.ETag, fetched.LastModified); err != nil {
				return err
			}
			return store.SetCalendarStatusTx(tx, cal.ID, &fetchedAt, "")
		})
		if err != nil {
			result.Err = e.parkCalendarError(ctx, cal.ID, err)
			return result
		}
		e.logf("sync: %s「%s」未变化（HTTP 304），保留缓存",
			providerLabel(cal.Source), calendarName(cal))
		return result
	}

	events, parseErr := ics.ParseCalendar(fetched.Body, loc)
	if parseErr != nil && !errors.Is(parseErr, ics.ErrNoEvent) {
		// ErrNoEvent is a legitimate empty calendar ("this season's fixtures are
		// not published yet"); anything else is a broken body and keeps the cache.
		result.Err = e.parkCalendarError(ctx, cal.ID,
			fmt.Errorf("sync: parse the feed of %q: %w", calendarName(cal), parseErr))
		return result
	}
	rows := externalEventsFrom(events, cal, fetched.ETag, cal.URL, "")

	err = e.Store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, _, err := store.ApplyExternalCalendarTx(tx, cal.ID, rows, fetchedAt); err != nil {
			return err
		}
		if err := store.SetCalendarFeedStateTx(tx, cal.ID, fetched.ETag, fetched.LastModified); err != nil {
			return err
		}
		return store.SetCalendarStatusTx(tx, cal.ID, &fetchedAt, "")
	})
	if err != nil {
		result.Err = e.parkCalendarError(ctx, cal.ID, err)
		return result
	}

	result.Events = len(rows)
	e.logf("sync: %s「%s」 %d event(s) in %s", providerLabel(cal.Source), calendarName(cal),
		len(rows), e.now().Sub(started).Round(time.Millisecond))
	return result
}

// feedClient is the transport of the subscription path: the injected client
// (tests pass the httptest client) or a plain one with the same budget.
func (e *Engine) feedClient() *http.Client {
	if e.HTTPClient != nil {
		return e.HTTPClient
	}
	return &http.Client{Timeout: feedTimeout}
}

// TestFeedURL is the "测试订阅" probe of the settings page: one conditional-free
// GET, then the same parse the round would do. It never writes anything, so it is
// safe on the edit path.
//
// The returned message is built from redacted URLs only (the subscription token
// lives in the query string).
func (e *Engine) TestFeedURL(ctx context.Context, rawURL string) ConnectionCheck {
	if ctx == nil {
		ctx = context.Background()
	}
	target := strings.TrimSpace(rawURL)
	if target == "" {
		return ConnectionCheck{Message: "请填写订阅地址"}
	}
	loc, err := recurrence.LocFor(store.DefaultTimezone)
	if err != nil {
		return ConnectionCheck{Message: e.redactText(err.Error())}
	}
	res, err := feed.Fetch(ctx, e.feedClient(), feed.Request{URL: target})
	if err != nil {
		message := e.redactText(err.Error())
		// Never log the raw address: a subscription URL carries its token in the
		// query string.
		e.logf("sync: test feed %s failed: %s", netguard.Redact(target), message)
		return ConnectionCheck{Message: message}
	}
	if res.NotModified {
		return ConnectionCheck{OK: true, Message: "内容未变化"}
	}
	events, parseErr := ics.ParseCalendar(res.Body, loc)
	if parseErr != nil && !errors.Is(parseErr, ics.ErrNoEvent) {
		return ConnectionCheck{Message: "不是有效的 iCalendar：" + e.redactText(parseErr.Error())}
	}
	return ConnectionCheck{OK: true, Message: fmt.Sprintf("%d 个事件", len(events))}
}
