package caldav

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Source identifies a calendar provider. The value is persisted in
// calendars.source.
type Source string

// Supported sources.
const (
	SourceWeCom  Source = "wecom"
	SourceICloud Source = "icloud"
)

// WeComCalendarEntry is the only WeCom CalDAV entry point that works
// (PLAN 6.1). Discovery must not guess any other path.
const WeComCalendarEntry = "https://caldav.wecom.work/calendar/"

// WriteCalendarName is the iCloud calendar OneLook is allowed to write.
const WriteCalendarName = "Sp Sync"

// Calendar is one discovered calendar collection.
type Calendar struct {
	URL              string
	DisplayName      string
	Color            string
	IsWriteCandidate bool // display name matches "Sp Sync"
}

// RawEvent is one fetched calendar resource. Data may be empty only when the
// server refused to inline calendar-data; FetchEvents fills it with a GET.
type RawEvent struct {
	Href string
	ETag string
	Data string
}

// ReadClient is the read-only CalDAV client. It exposes no write method at all:
// WeCom and non-write iCloud calendars must never receive PUT/DELETE (PLAN 6.1).
type ReadClient struct {
	doer   *httpDoer
	base   *url.URL
	source Source
	cache  map[string]CachedResource
	logf   func(format string, args ...any)
}

// NewReadClient builds a read-only client for one provider.
func NewReadClient(source Source, baseURL string, creds Credentials, opts ...Option) (*ReadClient, error) {
	if source != SourceWeCom && source != SourceICloud {
		return nil, fmt.Errorf("%w: unknown source %q", ErrConfig, source)
	}
	if baseURL == "" && source == SourceWeCom {
		baseURL = WeComCalendarEntry
	}
	if baseURL == "" {
		return nil, fmt.Errorf("%w: missing base URL for %s", ErrConfig, source)
	}
	if err := validateTransportURL(baseURL); err != nil {
		return nil, err
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfig, err)
	}
	cfg := newClientConfig(opts)
	return &ReadClient{
		doer:   newHTTPDoer(cfg, creds, allowedReadMethods),
		base:   base,
		source: source,
		cache:  cfg.resourceCache,
		logf:   cfg.logf,
	}, nil
}

// Source reports the provider this client was built for.
func (c *ReadClient) Source() Source { return c.source }

// Discover runs the PLAN 6.0 discovery flow for the client's provider.
func (c *ReadClient) Discover(ctx context.Context) ([]Calendar, error) {
	if c.source == SourceWeCom {
		// WeCom has no usable well-known/principal chain: PROPFIND the fixed
		// entry point with Depth:1 and enumerate from there.
		return c.enumerate(ctx, c.base.String())
	}

	principal, err := c.currentUserPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	home, err := c.calendarHomeSet(ctx, principal)
	if err != nil {
		return nil, err
	}
	return c.enumerate(ctx, home)
}

func (c *ReadClient) currentUserPrincipal(ctx context.Context) (string, error) {
	wellKnown := *c.base
	wellKnown.Path = "/.well-known/caldav"
	wellKnown.RawQuery = ""
	wellKnown.Fragment = ""

	res, err := c.doer.do(ctx, MethodPropfind, wellKnown.String(), "0",
		[]byte(propfindPrincipalBody), "application/xml; charset=utf-8")
	if err != nil {
		return "", err
	}
	if res.status != http.StatusMultiStatus && res.status != http.StatusOK {
		return "", statusError(MethodPropfind, res.url, &http.Response{StatusCode: res.status})
	}
	ms, err := parseMultiStatus(res.body)
	if err != nil {
		return "", err
	}
	for _, r := range ms.Responses {
		for _, ps := range r.Propstats {
			if href := strings.TrimSpace(ps.Prop.CurrentUserPrincipal.Href); href != "" {
				return resolveHref(mustParseURL(res.url), href)
			}
		}
	}
	return "", fmt.Errorf("%w: no current-user-principal in %s", ErrMalformed, redactURL(wellKnown.String()))
}

func (c *ReadClient) calendarHomeSet(ctx context.Context, principal string) (string, error) {
	res, err := c.doer.do(ctx, MethodPropfind, principal, "0",
		[]byte(propfindHomeSetBody), "application/xml; charset=utf-8")
	if err != nil {
		return "", err
	}
	if res.status != http.StatusMultiStatus && res.status != http.StatusOK {
		return "", statusError(MethodPropfind, res.url, &http.Response{StatusCode: res.status})
	}
	ms, err := parseMultiStatus(res.body)
	if err != nil {
		return "", err
	}
	for _, r := range ms.Responses {
		for _, ps := range r.Propstats {
			if href := strings.TrimSpace(ps.Prop.CalendarHomeSet.Href); href != "" {
				return resolveHref(mustParseURL(res.url), href)
			}
		}
	}
	return "", fmt.Errorf("%w: no calendar-home-set in %s", ErrMalformed, redactURL(principal))
}

// enumerate lists the calendar collections below collectionURL (Depth:1).
func (c *ReadClient) enumerate(ctx context.Context, collectionURL string) ([]Calendar, error) {
	res, err := c.doer.do(ctx, MethodPropfind, collectionURL, "1",
		[]byte(propfindCalendarsBody), "application/xml; charset=utf-8")
	if err != nil {
		return nil, err
	}
	if res.status != http.StatusMultiStatus && res.status != http.StatusOK {
		return nil, statusError(MethodPropfind, res.url, &http.Response{StatusCode: res.status})
	}
	ms, err := parseMultiStatus(res.body)
	if err != nil {
		return nil, err
	}
	baseURL := mustParseURL(res.url)
	var out []Calendar
	for _, r := range ms.Responses {
		href := strings.TrimSpace(r.Href)
		if href == "" {
			continue
		}
		abs, err := resolveHref(baseURL, href)
		if err != nil {
			continue
		}
		// Aggregate every successful propstat of this response BEFORE reading the
		// properties. Servers are free to split one resource over several
		// propstats (resourcetype in one, calendar-color in another); reading only
		// the propstat that carried resourcetype is exactly why iCloud colours
		// stayed empty.
		var display, color string
		isCalendar := false
		answered := false
		for _, ps := range r.Propstats {
			if ps.Status != "" && !isSuccessStatus(ps.Status) {
				continue
			}
			answered = true
			if display == "" {
				display = strings.TrimSpace(ps.Prop.DisplayName)
			}
			if color == "" {
				color = firstColor(ps.Prop.AppleCalendarColor, ps.Prop.CalendarColor)
			}
			if ps.Prop.ResourceType.isCalendar() {
				isCalendar = true
			}
		}
		if !answered || !isCalendar {
			continue
		}
		out = append(out, Calendar{
			URL:              abs,
			DisplayName:      display,
			Color:            normalizeCalendarColor(color),
			IsWriteCandidate: strings.EqualFold(display, WriteCalendarName),
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no calendar collections below %s", ErrMalformed, redactURL(collectionURL))
	}
	return out, nil
}

// firstColor returns the first non-blank calendar colour of a propstat.
func firstColor(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// normalizeCalendarColor turns a CalDAV colour value into #rrggbb.
//
// iCloud stores #RRGGBBAA under the Apple iCal namespace, CalendarServer uses
// #RRGGBB (sometimes without the '#'). Alpha carries no meaning for a calendar
// swatch, so it is dropped; anything that is not a plain hex value degrades to
// "" and the UI falls back to its own palette instead of painting garbage.
func normalizeCalendarColor(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "#")
	switch len(s) {
	case 4:
		s = s[:3] // #RGBA: the alpha channel has no meaning here
		fallthrough
	case 3:
		expanded := make([]byte, 0, 6)
		for i := 0; i < len(s); i++ {
			expanded = append(expanded, s[i], s[i])
		}
		s = string(expanded)
	case 8:
		s = s[:6]
	case 6:
	default:
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isHex := (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isDigit && !isHex {
			return ""
		}
	}
	return "#" + strings.ToLower(s)
}

// maxResourceFetches bounds the parallel per-resource GETs of one listing.
// WeCom answers calendar-query with hrefs only, so this is the difference
// between "one round trip per event" and a sync that finishes in about a second.
const maxResourceFetches = 8

// FetchEvents runs calendar-query over one READ-ONLY calendar and returns the
// resources inside [from, to).
//
// iCloud inlines calendar-data; WeCom only returns hrefs, so each resource is
// then fetched individually with GET (calendar-multiget answers 403 there).
//
// A per-resource GET that answers 404 means "this event was deleted": WeCom uses
// the single-resource 404 as its deletion marker, so the resource is skipped
// instead of failing the whole calendar (the caller's next upsert+prune drops it
// from the cache). Every other GET failure — 401/403/5xx, timeout, malformed
// body — still fails the calendar.
func (c *ReadClient) FetchEvents(ctx context.Context, calendarURL string, from, to time.Time) ([]RawEvent, error) {
	// Collection-level requests always use the canonical URL: a stored URL that
	// lacks the trailing slash makes some servers answer 404 on REPORT.
	collection, err := normalizeCollectionURL(calendarURL)
	if err != nil {
		return nil, err
	}
	if err := validateTransportURL(collection); err != nil {
		return nil, err
	}
	body := calendarQueryBody(from.UTC().Format("20060102T150405Z"), to.UTC().Format("20060102T150405Z"))
	res, err := c.doer.do(ctx, MethodReport, collection, "1", []byte(body), "application/xml; charset=utf-8")
	if err != nil {
		return nil, err
	}
	if res.status != http.StatusMultiStatus && res.status != http.StatusOK {
		return nil, statusError(MethodReport, res.url, &http.Response{StatusCode: res.status})
	}
	ms, err := parseMultiStatus(res.body)
	if err != nil {
		return nil, err
	}
	baseURL := mustParseURL(res.url)

	type resource struct {
		href    string
		etag    string
		data    string
		needGet bool
	}
	var reused, inlineCount int
	resources := make([]resource, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		href, err := resolveHref(baseURL, r.Href)
		if err != nil {
			continue
		}
		item := resource{href: href}
		ok := false
		for _, ps := range r.Propstats {
			if ps.Status != "" && !isSuccessStatus(ps.Status) {
				continue
			}
			ok = true
			if v := strings.TrimSpace(ps.Prop.GetETag); v != "" {
				item.etag = v
			}
			if v := strings.TrimSpace(ps.Prop.CalendarData); v != "" {
				item.data = v
			}
		}
		if !ok {
			continue
		}
		item.needGet = item.data == ""
		// Incremental fetch: reuse the stored body when the listing ETag proves
		// the resource is unchanged. WeCom only returns hrefs, so this is what
		// keeps a round at about one REPORT instead of one GET per event.
		if item.needGet && item.etag != "" {
			if cached, ok := c.cache[item.href]; ok && cached.Data != "" && cached.ETag == item.etag {
				item.data = cached.Data
				item.needGet = false
				reused++
			}
		} else if !item.needGet {
			inlineCount++
		}
		resources = append(resources, item)
	}

	// The per-resource GETs of one listing run in parallel (bounded). They are
	// what distinguishes "one event was deleted" from "the whole listing is
	// stale": attempts/fetched count them.
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		attempts int
		fetched  int
		firstErr error
	)
	getCtx, cancelGets := context.WithCancel(ctx)
	defer cancelGets()
	sem := make(chan struct{}, maxResourceFetches)
	for i := range resources {
		if !resources[i].needGet {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-getCtx.Done():
				return
			}
			defer func() { <-sem }()

			mu.Lock()
			attempts++
			mu.Unlock()

			got, err := c.fetchOne(getCtx, resources[i].href)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					// Deleted on the server between the listing and the GET: skip
					// the resource, do not fail the calendar.
					return
				}
				mu.Lock()
				if firstErr == nil {
					firstErr = err
					cancelGets()
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			fetched++
			resources[i].data = got.Data
			// Keep the listing ETag: it is the validator the next REPORT will
			// be compared against. Some servers answer the GET with a different
			// ETag flavour, which would defeat the cache forever.
			if got.ETag != "" && resources[i].etag == "" {
				resources[i].etag = got.ETag
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	out := make([]RawEvent, 0, len(resources))
	for _, item := range resources {
		if item.needGet && item.data == "" {
			// A 404'd or canceled GET: the resource is simply not part of the
			// listing anymore.
			continue
		}
		out = append(out, RawEvent{Href: item.href, ETag: item.etag, Data: item.data})
	}
	// Conservative fallback: a listing where NOTHING survived the GET is not
	// evidence of N deletions. Report it as a degradation so the caller keeps the
	// previous cache instead of pruning the whole calendar away.
	if attempts > 0 && fetched == 0 && len(out) == 0 {
		return nil, &AllDeletedError{Listed: attempts}
	}
	if c.logf != nil {
		c.logf("caldav: fetched %s: events=%d inline=%d reused=%d get=%d",
			redactURL(collection), len(out), inlineCount, reused, fetched)
	}
	return out, nil
}

// fetchOne GETs a single resource (the WeCom read path).
func (c *ReadClient) fetchOne(ctx context.Context, href string) (RawEvent, error) {
	res, err := c.doer.do(ctx, http.MethodGet, href, "", nil, "")
	if err != nil {
		return RawEvent{}, err
	}
	if res.status != http.StatusOK {
		return RawEvent{}, statusError(http.MethodGet, res.url, &http.Response{StatusCode: res.status})
	}
	return RawEvent{Href: href, ETag: strings.TrimSpace(res.header.Get("ETag")), Data: string(res.body)}, nil
}

func mustParseURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		return &url.URL{}
	}
	return u
}

// isSuccessStatus checks a DAV propstat status line such as "HTTP/1.1 200 OK".
func isSuccessStatus(status string) bool {
	s := strings.TrimSpace(status)
	if s == "" {
		return true
	}
	parts := strings.Fields(s)
	for _, p := range parts {
		if strings.HasPrefix(p, "2") && len(p) == 3 {
			return true
		}
	}
	return false
}
