package sync

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"onelook/internal/caldav"
	"onelook/internal/store"
)

// const feedBodyV1/V2 are two versions of the same holiday-style feed: the
// second one drops one event and changes another, which is exactly the case the
// prune step has to get right.
const feedBodyV1 = "BEGIN:VCALENDAR\r\n" +
	"VERSION:2.0\r\n" +
	"PRODID:-//OneLook//feed test//EN\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:feed-standup\r\n" +
	"DTSTART:20261130T090000Z\r\n" +
	"DTEND:20261130T093000Z\r\n" +
	"SUMMARY:站会\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:feed-review\r\n" +
	"DTSTART:20261201T140000Z\r\n" +
	"DTEND:20261201T150000Z\r\n" +
	"SUMMARY:评审\r\n" +
	"END:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

const feedBodyV2 = "BEGIN:VCALENDAR\r\n" +
	"VERSION:2.0\r\n" +
	"PRODID:-//OneLook//feed test//EN\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:feed-standup\r\n" +
	"DTSTART:20261130T100000Z\r\n" +
	"DTEND:20261130T103000Z\r\n" +
	"SUMMARY:站会（推迟）\r\n" +
	"END:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

// emptyCalendarBody is a valid VCALENDAR without any VEVENT: an empty feed must
// prune the cache instead of failing the round.
const emptyCalendarBody = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//OneLook//feed test//EN\r\nEND:VCALENDAR\r\n"

// mockFeed is an in-memory ICS host with conditional GET support.
type mockFeed struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	body     string
	etag     string
	status   int
	requests []feedHit
}

// feedHit is one recorded request: the validators a real host would act on.
type feedHit struct {
	IfNoneMatch string
	IfModified  string
}

func newMockFeed(t *testing.T, body string) *mockFeed {
	t.Helper()
	m := &mockFeed{t: t, body: body, etag: `"v1"`}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockFeed) URL(path string) string { return m.srv.URL + path }

func (m *mockFeed) handle(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.requests = append(m.requests, feedHit{
		IfNoneMatch: r.Header.Get("If-None-Match"),
		IfModified:  r.Header.Get("If-Modified-Since"),
	})
	body, etag, status := m.body, m.etag, m.status
	m.mu.Unlock()

	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if etag != "" && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	_, _ = w.Write([]byte(body))
}

// publish replaces what the host serves (a new body always means a new ETag).
func (m *mockFeed) publish(body, etag string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.body, m.etag = body, etag
}

func (m *mockFeed) failWith(status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status = status
}

func (m *mockFeed) hits() []feedHit {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]feedHit(nil), m.requests...)
}

// subscriptionFixture is a store + mock host + engine whose clock advances one
// minute per read: pruning compares fetched_at, so a frozen clock would keep a
// removed event in the cache forever and the test would pass for the wrong
// reason.
type subscriptionFixture struct {
	st     *store.Store
	mock   *mockFeed
	engine *Engine
	cal    store.Calendar
	at     time.Time
}

func newSubscriptionFixture(t *testing.T) *subscriptionFixture {
	t.Helper()
	st := openStore(t)
	mock := newMockFeed(t, feedBodyV1)
	f := &subscriptionFixture{st: st, mock: mock, at: testNow()}
	feedURL := mock.URL("/holidays.ics?token=not-logged")
	f.engine = &Engine{
		Store:      st,
		Now:        f.now,
		HTTPClient: mock.srv.Client(),
		Credentials: func(context.Context, caldav.Source) (caldav.Credentials, error) {
			return caldav.Credentials{}, nil
		},
		ProviderURL:     func(context.Context, caldav.Source) (string, error) { return "", ErrNotConfigured },
		ReadWindowWeeks: func() int { return 4 },
		Logf:            t.Logf,
	}
	f.cal = registerCalendar(t, st, store.SourceICS, feedURL, "节假日", true, false)
	return f
}

// now advances the clock on every read, so two rounds can never share a
// fetched_at.
func (f *subscriptionFixture) now() time.Time {
	f.at = f.at.Add(time.Minute)
	return f.at
}

// syncOnce runs one round and returns the result of the subscription only.
func (f *subscriptionFixture) syncOnce(t *testing.T) CalendarResult {
	t.Helper()
	res, err := f.engine.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	for _, result := range res.Calendars {
		if result.CalendarID == f.cal.ID {
			return result
		}
	}
	t.Fatalf("the subscription was not part of the round: %+v", res.Calendars)
	return CalendarResult{}
}

// cachedOf reads the cached events of the subscription keyed by UID.
func (f *subscriptionFixture) cachedOf(t *testing.T) map[string]store.ExternalEvent {
	t.Helper()
	rows, err := f.st.ListExternalEvents(context.Background(),
		testNow().Add(-30*24*time.Hour).UnixMilli(), testNow().Add(30*24*time.Hour).UnixMilli())
	if err != nil {
		t.Fatalf("ListExternalEvents: %v", err)
	}
	out := map[string]store.ExternalEvent{}
	for _, row := range rows {
		if row.CalendarID == f.cal.ID {
			out[row.UID] = row
		}
	}
	return out
}

// calendarRow reloads the subscription registration.
func (f *subscriptionFixture) calendarRow(t *testing.T) store.Calendar {
	t.Helper()
	cals, err := f.st.ListCalendars(context.Background())
	if err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	for _, cal := range cals {
		if cal.ID == f.cal.ID {
			return cal
		}
	}
	t.Fatalf("subscription %q disappeared", f.cal.ID)
	return store.Calendar{}
}

// TestSubscriptionCachesFeedThenRevalidates is the happy path: the first round
// downloads and caches the feed, the second one is answered with a 304 and leaves
// the cache alone.
func TestSubscriptionCachesFeedThenRevalidates(t *testing.T) {
	f := newSubscriptionFixture(t)

	first := f.syncOnce(t)
	if first.Err != nil {
		t.Fatalf("first round: %v", first.Err)
	}
	if first.Events != 2 {
		t.Fatalf("first round cached %d event(s); want 2", first.Events)
	}
	cached := f.cachedOf(t)
	if len(cached) != 2 {
		t.Fatalf("cache = %+v; want the two feed events", cached)
	}
	if got := cached["feed-standup"]; got.Summary != "站会" || got.AllDay {
		t.Fatalf("cached event = %+v; want the parsed summary", got)
	}
	row := f.calendarRow(t)
	if row.FeedETag != `"v1"` {
		t.Fatalf("feed_etag = %q; the validator must be stored for the next round", row.FeedETag)
	}
	if row.LastError != "" {
		t.Fatalf("last_error = %q; a successful round must clear it", row.LastError)
	}
	if row.LastSyncAt == nil {
		t.Fatal("last_sync_at was not recorded")
	}

	second := f.syncOnce(t)
	if second.Err != nil {
		t.Fatalf("second round: %v", second.Err)
	}
	if second.Events != 0 {
		t.Fatalf("a 304 round reported %d event(s); want 0", second.Events)
	}
	if again := f.cachedOf(t); len(again) != 2 {
		t.Fatalf("cache after 304 = %+v; want it untouched", again)
	}
	hits := f.mock.hits()
	if len(hits) != 2 {
		t.Fatalf("requests = %d; want 2", len(hits))
	}
	if hits[1].IfNoneMatch != `"v1"` {
		t.Fatalf("second request If-None-Match = %q; want the stored validator", hits[1].IfNoneMatch)
	}
}

// TestSubscriptionPrunesEventsTheFeedDropped proves the cache follows the feed:
// an event the feed no longer lists disappears, a changed one is rewritten.
func TestSubscriptionPrunesEventsTheFeedDropped(t *testing.T) {
	f := newSubscriptionFixture(t)
	f.syncOnce(t)

	f.mock.publish(feedBodyV2, `"v2"`)
	result := f.syncOnce(t)
	if result.Err != nil {
		t.Fatalf("second round: %v", result.Err)
	}
	if result.Events != 1 {
		t.Fatalf("second round cached %d event(s); want 1", result.Events)
	}
	cached := f.cachedOf(t)
	if _, ok := cached["feed-review"]; ok {
		t.Fatalf("feed-review was dropped by the feed but is still cached: %+v", cached)
	}
	if got := cached["feed-standup"]; got.Summary != "站会（推迟）" {
		t.Fatalf("cached summary = %q; want the new title", got.Summary)
	}
	if row := f.calendarRow(t); row.FeedETag != `"v2"` {
		t.Fatalf("feed_etag = %q; want the new validator", row.FeedETag)
	}
}

// TestSubscriptionEmptyFeedPrunesEverything: a valid calendar without events is an
// answer, not a failure — the cache empties instead of keeping stale rows.
func TestSubscriptionEmptyFeedPrunesEverything(t *testing.T) {
	f := newSubscriptionFixture(t)
	f.syncOnce(t)

	f.mock.publish(emptyCalendarBody, `"empty"`)
	result := f.syncOnce(t)
	if result.Err != nil {
		t.Fatalf("empty feed round failed: %v", result.Err)
	}
	if cached := f.cachedOf(t); len(cached) != 0 {
		t.Fatalf("cache = %+v; an empty feed must prune every row", cached)
	}
}

// TestSubscriptionFailureKeepsCache is the degradation rule: a broken feed records
// the error on the calendar only, and the last good cache stays on screen.
func TestSubscriptionFailureKeepsCache(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := newSubscriptionFixture(t)
			f.syncOnce(t)

			f.mock.failWith(status)
			res, err := f.engine.SyncOnce(context.Background())
			if err == nil {
				t.Fatal("a broken feed must be reported as the round's first error")
			}
			if len(res.Calendars) != 1 || res.Calendars[0].Err == nil {
				t.Fatalf("calendar result = %+v; want a per-calendar failure", res.Calendars)
			}
			if cached := f.cachedOf(t); len(cached) != 2 {
				t.Fatalf("cache after a failed round = %+v; want the previous two events", cached)
			}
			row := f.calendarRow(t)
			if row.LastError == "" {
				t.Fatal("last_error was not recorded for the broken feed")
			}
			if strings.Contains(row.LastError, "token=") {
				t.Fatalf("last_error leaked the subscription token: %q", row.LastError)
			}
		})
	}
}

// TestSubscriptionNotACalendarKeepsCache: a captive login page (HTML with HTTP
// 200) must not empty the calendar either.
func TestSubscriptionNotACalendarKeepsCache(t *testing.T) {
	f := newSubscriptionFixture(t)
	f.syncOnce(t)

	f.mock.publish("<html><body>请先登录</body></html>", `"html"`)
	res, err := f.engine.SyncOnce(context.Background())
	if err == nil {
		t.Fatal("an HTML answer must fail the calendar")
	}
	if len(res.Calendars) != 1 || res.Calendars[0].Err == nil {
		t.Fatalf("calendar result = %+v; want a failure", res.Calendars)
	}
	if cached := f.cachedOf(t); len(cached) != 2 {
		t.Fatalf("cache = %+v; an HTML answer must not prune the calendar", cached)
	}
	if row := f.calendarRow(t); row.FeedETag != `"v1"` {
		t.Fatalf("feed_etag = %q; a failed download must keep the old validator", row.FeedETag)
	}
}

// TestUntickedSubscriptionIsNotFetched: unticking a subscription is the switch
// that stops it, without deleting the registration.
func TestUntickedSubscriptionIsNotFetched(t *testing.T) {
	f := newSubscriptionFixture(t)
	if err := f.st.SetCalendarSelection(context.Background(), nil, ""); err != nil {
		t.Fatalf("SetCalendarSelection: %v", err)
	}
	res, err := f.engine.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	if len(res.Calendars) != 0 {
		t.Fatalf("calendars = %+v; an unticked subscription is not a read source", res.Calendars)
	}
	if hits := f.mock.hits(); len(hits) != 0 {
		t.Fatalf("requests = %d; an unticked subscription must not be fetched", len(hits))
	}
}

// TestTestFeedURL proves the "测试订阅" probe reports the event count and never
// writes a cache row.
func TestTestFeedURL(t *testing.T) {
	f := newSubscriptionFixture(t)

	check := f.engine.TestFeedURL(context.Background(), f.cal.URL)
	if !check.OK {
		t.Fatalf("TestFeedURL = %+v; want OK", check)
	}
	if !strings.Contains(check.Message, "2") {
		t.Fatalf("message = %q; want the event count", check.Message)
	}
	if cached := f.cachedOf(t); len(cached) != 0 {
		t.Fatalf("cache = %+v; the probe must not write anything", cached)
	}

	f.mock.publish("<html>nope</html>", `"x"`)
	broken := f.engine.TestFeedURL(context.Background(), f.cal.URL)
	if broken.OK {
		t.Fatalf("TestFeedURL on an HTML answer = %+v; want a failure", broken)
	}
	if strings.Contains(broken.Message, "token=") {
		t.Fatalf("message leaked the subscription token: %q", broken.Message)
	}
}
