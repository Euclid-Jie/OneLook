package caldav

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// This file pins the PER-RESOURCE GET contract of the read path (bug: "立即同步"
// failed with
//
//	caldav: not found: caldav: GET https://caldav.wecom.work/calendar/.../x.ics: HTTP 404
//
// because WeCom answers calendar-query with hrefs only and marks a deleted event
// by answering 404 to the single-resource GET).
//
// Rule under test: a 404 on that GET means "this event is gone" and the resource
// is skipped, while every other failure (401/403/400/5xx/timeout/malformed body)
// still fails the whole calendar. A listing where EVERY GET answered 404 is
// reported as ErrAllDeleted so the caller can keep the previous cache instead of
// pruning the calendar away.

// hrefOnlyReport builds a WeCom-style calendar-query answer: hrefs and etags, no
// calendar-data, so every resource needs its own GET.
func hrefOnlyReport(hrefs ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">`)
	for _, href := range hrefs {
		b.WriteString(`<D:response><D:href>` + href + `</D:href>`)
		b.WriteString(`<D:propstat><D:prop><D:getetag>"e` + href + `"</D:getetag>`)
		b.WriteString(`</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`)
	}
	b.WriteString(`</D:multistatus>`)
	return b.String()
}

// fetchWindow is the [from, to) of every test in this file.
func fetchWindow() (time.Time, time.Time) {
	return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
}

// deletedHref is the resource WeCom no longer has.
const deletedHref = "/calendar/gone.ics"

// TestFetchEventsDeletedResourceIsSkipped is AC-R1: a listing of three hrefs
// where ONE GET answers 404 returns the two survivors and no error.
//
// Non-vacuity: with the 404 treated as fatal (the old behaviour) FetchEvents
// returns (nil, ErrNotFound), so both the "no error" and the "two events"
// assertion fail. The GET counter catches the opposite mistake (never trying the
// deleted resource at all).
func TestFetchEventsDeletedResourceIsSkipped(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == MethodReport:
			mustWrite(w, http.StatusMultiStatus,
				hrefOnlyReport(deletedHref, "/calendar/one.ics", "/calendar/two.ics"))
		case r.Method == http.MethodGet && r.URL.Path == deletedHref:
			// WeCom's deletion marker (wecom-icloud-bridge fake-caldav.ts:10).
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			w.Header().Set("ETag", `"get`+r.URL.Path+`"`)
			if strings.Contains(r.URL.Path, "one") {
				_, _ = w.Write([]byte(eventOne))
			} else {
				_, _ = w.Write([]byte(eventTwo))
			}
		default:
			http.NotFound(w, r)
		}
	})

	client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/",
		Credentials{Username: "u", Password: "p"}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}

	from, to := fetchWindow()
	events, err := client.FetchEvents(context.Background(), srv.URL+"/calendar/", from, to)
	if err != nil {
		t.Fatalf("FetchEvents: %v; a 404 on ONE resource GET is a deletion, not a failure", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v; want the 2 surviving resources", events)
	}
	var hrefs []string
	for _, ev := range events {
		if ev.Href == deletedHref {
			t.Fatalf("the deleted resource %q is still in the result", deletedHref)
		}
		if ev.Data == "" {
			t.Fatalf("resource %q came back without a body", ev.Href)
		}
		if want := `"e` + pathOf(ev.Href) + `"`; ev.ETag != want {
			t.Fatalf("resource %q etag = %q; want the listing etag %q", ev.Href, ev.ETag, want)
		}
		hrefs = append(hrefs, pathOf(ev.Href))
	}
	if len(hrefs) != 2 || !strings.HasSuffix(hrefs[0], "/one.ics") || !strings.HasSuffix(hrefs[1], "/two.ics") {
		t.Fatalf("surviving hrefs = %v; want one.ics and two.ics", hrefs)
	}

	// The client really asked for all three, the deleted one included.
	if got := rec.count(http.MethodGet); got != 3 {
		t.Fatalf("GET count = %d; want 3 (one per href, the deleted one included)", got)
	}
	if n := rec.count(http.MethodPut) + rec.count(http.MethodDelete); n != 0 {
		t.Fatalf("the read path issued %d write request(s)", n)
	}
}

// pathOf is the URL path of an absolute href (the href itself when it is not
// absolute).
func pathOf(href string) string {
	if i := strings.Index(href, "://"); i >= 0 {
		rest := href[i+3:]
		if j := strings.Index(rest, "/"); j >= 0 {
			return rest[j:]
		}
		return ""
	}
	return href
}

// TestFetchEventsOtherGetFailuresStayFatal is the other half of AC-R1: only 404
// is a deletion. 401/403/400/5xx keep failing the calendar, and a REPORT that is
// not CalDAV XML stays ErrMalformed.
func TestFetchEventsOtherGetFailuresStayFatal(t *testing.T) {
	hrefs := []string{"/calendar/one.ics", "/calendar/two.ics", "/calendar/three.ics"}

	cases := []struct {
		name    string
		status  int
		wantErr error
	}{
		{name: "401", status: http.StatusUnauthorized, wantErr: ErrAuth},
		{name: "403", status: http.StatusForbidden, wantErr: ErrForbidden},
		{name: "500", status: http.StatusInternalServerError, wantErr: ErrServer},
		{name: "503", status: http.StatusServiceUnavailable, wantErr: ErrServer},
		// A 400 on a resource GET is not mapped to a sentinel: any error counts.
		{name: "400", status: http.StatusBadRequest},
	}

	for _, tc := range cases {
		t.Run("get-"+tc.name, func(t *testing.T) {
			srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case MethodReport:
					mustWrite(w, http.StatusMultiStatus, hrefOnlyReport(hrefs...))
				case http.MethodGet:
					w.WriteHeader(tc.status)
				default:
					http.NotFound(w, r)
				}
			})
			client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{},
				WithHTTPClient(srv.Client()))
			if err != nil {
				t.Fatalf("NewReadClient: %v", err)
			}

			from, to := fetchWindow()
			events, err := client.FetchEvents(context.Background(), srv.URL+"/calendar/", from, to)
			if err == nil {
				t.Fatalf("FetchEvents: nil (%+v); GET %d must stay fatal", events, tc.status)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v; want errors.Is(%v)", err, tc.wantErr)
			}
			if errors.Is(err, ErrAllDeleted) {
				t.Fatalf("err = %v; only 404 counts as deleted", err)
			}
			if n := rec.count(http.MethodGet); n < 1 || n > len(hrefs) {
				// The GETs of one listing run in parallel (bounded), so the
				// canceled siblings may have been sent too — but never more than
				// the listing itself.
				t.Fatalf("GET count = %d; want 1..%d", n, len(hrefs))
			}
		})
	}

	t.Run("malformed-report-body", func(t *testing.T) {
		srv, _ := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
			mustWrite(w, http.StatusMultiStatus, `{"json":"not dav"}`)
		})
		client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{},
			WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatalf("NewReadClient: %v", err)
		}
		from, to := fetchWindow()
		if _, err := client.FetchEvents(context.Background(), srv.URL+"/calendar/", from, to); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v; want ErrMalformed", err)
		}
	})

	t.Run("timeout-is-an-error", func(t *testing.T) {
		block := make(chan struct{})
		t.Cleanup(func() { close(block) })
		srv, _ := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case MethodReport:
				mustWrite(w, http.StatusMultiStatus, hrefOnlyReport(hrefs[0]))
			case http.MethodGet:
				select {
				case <-block:
				case <-r.Context().Done():
				}
			default:
				http.NotFound(w, r)
			}
		})
		client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{},
			WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatalf("NewReadClient: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		from, to := fetchWindow()
		if _, err := client.FetchEvents(ctx, srv.URL+"/calendar/", from, to); !errors.Is(err, ErrTimeout) {
			t.Fatalf("err = %v; want ErrTimeout", err)
		}
	})
}

// TestFetchEventsAllDeletedIsReported pins the conservative fallback: a listing
// where NOTHING survives must not look like "the calendar is empty". The caller
// keeps the previous cache on this signal (ErrAllDeleted).
func TestFetchEventsAllDeletedIsReported(t *testing.T) {
	hrefs := []string{"/calendar/one.ics", "/calendar/two.ics", "/calendar/three.ics"}
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case MethodReport:
			mustWrite(w, http.StatusMultiStatus, hrefOnlyReport(hrefs...))
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	})
	client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{},
		WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}

	from, to := fetchWindow()
	events, err := client.FetchEvents(context.Background(), srv.URL+"/calendar/", from, to)
	if err == nil {
		t.Fatalf("FetchEvents: nil (%+v); an all-404 listing must be reported", events)
	}
	if !errors.Is(err, ErrAllDeleted) {
		t.Fatalf("err = %v; want errors.Is(ErrAllDeleted)", err)
	}
	var all *AllDeletedError
	if !errors.As(err, &all) {
		t.Fatalf("err = %v (%T); want a *AllDeletedError", err, err)
	}
	if all.Listed != len(hrefs) {
		t.Fatalf("Listed = %d; want %d", all.Listed, len(hrefs))
	}
	// It is not a resource-level "not found": the two sentinels must not blur.
	if errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v; ErrAllDeleted must not unwrap to ErrNotFound", err)
	}
	if IsCollectionReadDenied(err) {
		t.Fatalf("err = %v; the collection-REPORT degradation must not match", err)
	}
	if !strings.Contains(err.Error(), "3") {
		t.Fatalf("err = %v; the message must carry the listed count", err)
	}
	// Every href was really attempted.
	if got := rec.count(http.MethodGet); got != len(hrefs) {
		t.Fatalf("GET count = %d; want %d", got, len(hrefs))
	}
}

// TestFetchEventsInlinedDataNeedsNoGet guards the iCloud path: when the REPORT
// inlines calendar-data there is no GET at all, so the fallback above can never
// fire for a calendar the server answered completely.
func TestFetchEventsInlinedDataNeedsNoGet(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		if r.Method == MethodReport {
			mustWrite(w, http.StatusMultiStatus, reportDocWithData())
			return
		}
		http.NotFound(w, r)
	})
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	from, to := fetchWindow()
	events, err := client.FetchEvents(context.Background(), srv.URL+"/123/calendars/work/", from, to)
	if err != nil {
		t.Fatalf("FetchEvents: %v", err)
	}
	if len(events) != 1 || !strings.Contains(events[0].Data, "UID:ext-1") {
		t.Fatalf("events = %+v; want the inlined calendar-data", events)
	}
	if got := rec.count(http.MethodGet); got != 0 {
		t.Fatalf("GET count = %d; an inlined REPORT needs none", got)
	}
}

// TestFetchEventsReusesUnchangedResources is the incremental-fetch contract:
// the listing's ETag is enough to trust the stored body, so WeCom's per-event
// GET is skipped for unchanged resources and only a changed ETag downloads.
func TestFetchEventsReusesUnchangedResources(t *testing.T) {
	hrefs := []string{"/calendar/one.ics", "/calendar/two.ics"}
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case MethodReport:
			mustWrite(w, http.StatusMultiStatus, hrefOnlyReport(hrefs...))
		case http.MethodGet:
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			w.Header().Set("ETag", `"e/calendar/two.ics"`)
			_, _ = w.Write([]byte(eventTwo))
		default:
			http.NotFound(w, r)
		}
	})
	from, to := fetchWindow()

	cached := map[string]CachedResource{
		srv.URL + hrefs[0]: {ETag: `"e/calendar/one.ics"`, Data: eventOne},
	}
	client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{},
		WithHTTPClient(srv.Client()), WithResourceCache(cached))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	events, err := client.FetchEvents(context.Background(), srv.URL+"/calendar/", from, to)
	if err != nil {
		t.Fatalf("FetchEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d; want 2 (one cached + one fetched)", len(events))
	}
	if n := rec.count(http.MethodGet); n != 1 {
		t.Fatalf("GET count = %d; the unchanged resource must be served from the cache", n)
	}
	byHref := map[string]RawEvent{}
	for _, e := range events {
		byHref[e.Href] = e
	}
	if got := byHref[srv.URL+hrefs[0]]; got.Data != eventOne || got.ETag != `"e/calendar/one.ics"` {
		t.Fatalf("cached resource = %+v", got)
	}
	if got := byHref[srv.URL+hrefs[1]]; got.Data != eventTwo {
		t.Fatalf("fetched resource = %+v", got)
	}

	// A changed listing ETag invalidates the cache entry and forces a GET.
	stale := map[string]CachedResource{
		srv.URL + hrefs[0]: {ETag: `"old"`, Data: eventOne},
	}
	client, err = NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{},
		WithHTTPClient(srv.Client()), WithResourceCache(stale))
	if err != nil {
		t.Fatalf("NewReadClient (stale): %v", err)
	}
	before := rec.count(http.MethodGet)
	// The mock answers every GET with eventTwo: both resources are downloaded.
	if _, err := client.FetchEvents(context.Background(), srv.URL+"/calendar/", from, to); err != nil {
		t.Fatalf("FetchEvents (stale): %v", err)
	}
	if got := rec.count(http.MethodGet) - before; got != 2 {
		t.Fatalf("GET count = %d; a changed ETag must re-download", got)
	}
}
