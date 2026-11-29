package caldav

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// This file pins the collection-URL contract of the network paths (bug: "立即
// 同步" answered 404 because the REPORT went to a collection URL without its
// trailing slash).
//
// Every assertion below is made on what the FAKE SERVER actually received, not on
// what the client wanted to send, so a client that "normalizes" only in its own
// head cannot pass.

// uriRecorder records the exact request URI of every call.
type uriRecorder struct {
	mu   sync.Mutex
	reqs []string // "METHOD /path?query"
}

func (r *uriRecorder) add(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req.Method+" "+req.URL.RequestURI())
}

func (r *uriRecorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.reqs))
	copy(out, r.reqs)
	return out
}

func (r *uriRecorder) find(method string) []string {
	var out []string
	for _, line := range r.all() {
		if strings.HasPrefix(line, method+" ") {
			out = append(out, strings.TrimPrefix(line, method+" "))
		}
	}
	return out
}

func newURIServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *uriRecorder) {
	t.Helper()
	rec := &uriRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// ------------------------------------------------------------------- TestCollectionURL

// TestCollectionURLNormalization pins the pure function.
func TestCollectionURLNormalization(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "already-slash", in: "https://caldav.wecom.work/calendar/", want: "https://caldav.wecom.work/calendar/"},
		{name: "missing-slash", in: "https://caldav.wecom.work/calendar", want: "https://caldav.wecom.work/calendar/"},
		{name: "bare-host", in: "https://caldav.wecom.work", want: "https://caldav.wecom.work/"},
		{name: "double-slash", in: "https://h.example/dav//", want: "https://h.example/dav/"},
		{name: "escaped-path", in: "https://h.example/dav/cal%40work", want: "https://h.example/dav/cal%40work/"},
		{name: "query-and-fragment", in: "https://h.example/dav/cal/?a=1&b=2#frag", want: "https://h.example/dav/cal/"},
		{name: "query-only", in: "https://h.example/dav/cal?x=1", want: "https://h.example/dav/cal/"},
		// iCloud lists its collections with the slash; it must be left alone.
		{name: "icloud", in: "https://caldav.icloud.com/123456/calendars/work/",
			want: "https://caldav.icloud.com/123456/calendars/work/"},
		{name: "padded", in: "  https://h.example/dav/cal  ", want: "https://h.example/dav/cal/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeCollectionURL(tc.in)
			if err != nil {
				t.Fatalf("normalizeCollectionURL(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("normalizeCollectionURL(%q) = %q; want %q", tc.in, got, tc.want)
			}
		})
	}

	if _, err := normalizeCollectionURL("   "); err == nil {
		t.Fatal("an empty collection URL must be an ErrConfig error")
	}
}

// TestCollectionURLRequests: the server really receives the REPORT and
// the Depth:1 PROPFIND with a trailing slash, and the resource GET is left alone.
func TestCollectionURLRequests(t *testing.T) {
	ctx := context.Background()
	const event = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:evt-1\r\n" +
		"SUMMARY:x\r\nDTSTART:20261201T020000Z\r\nDTEND:20261201T030000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

	t.Run("wecom-report-gets-the-slash", func(t *testing.T) {
		srv, rec := newURIServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case MethodReport:
				// Hrefs only, like the WeCom server: every event needs its own GET.
				mustWrite(w, http.StatusMultiStatus, reportDocHrefOnly())
			case http.MethodGet:
				w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
				w.Header().Set("ETag", `"w1"`)
				_, _ = w.Write([]byte(event))
			default:
				http.NotFound(w, r)
			}
		})

		// The stored URL of a WeCom calendar may lack the slash; the request must
		// not. Before normalizeCollectionURL the REPORT went to "/calendar" and
		// the server answered 404 — exactly the user-visible bug.
		client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar", Credentials{Username: "u"},
			WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatalf("NewReadClient: %v", err)
		}
		if _, err := client.FetchEvents(ctx, srv.URL+"/calendar",
			time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatalf("FetchEvents: %v", err)
		}

		t.Logf("fake server received: %v", rec.all())
		reports := rec.find(MethodReport)
		if len(reports) != 1 {
			t.Fatalf("REPORT URIs = %v; want exactly one", reports)
		}
		if reports[0] != "/calendar/" {
			t.Fatalf("REPORT went to %q; the collection REPORT needs the trailing slash", reports[0])
		}
		// Resource hrefs are GET targets, not collections: no slash is appended.
		gets := rec.find(http.MethodGet)
		if len(gets) != 2 {
			t.Fatalf("GET URIs = %v; want one per href", gets)
		}
		for _, uri := range gets {
			if !strings.HasSuffix(uri, ".ics") || strings.HasSuffix(uri, "/") {
				t.Fatalf("resource GET went to %q; a resource href must not gain a slash", uri)
			}
		}
	})

	t.Run("relative-href-resolves-inside-the-collection", func(t *testing.T) {
		srv, rec := newURIServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case MethodReport:
				// A relative href: only the request URL decides where it lands.
				mustWrite(w, http.StatusMultiStatus, `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response><D:href>evt1.ics</D:href>
    <D:propstat><D:prop><D:getetag>"w1"</D:getetag></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`)
			case http.MethodGet:
				w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
				_, _ = w.Write([]byte(event))
			default:
				http.NotFound(w, r)
			}
		})

		client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{},
			WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatalf("NewReadClient: %v", err)
		}
		if _, err := client.FetchEvents(ctx, srv.URL+"/calendar/", time.Now(), time.Now().Add(24*time.Hour)); err != nil {
			t.Fatalf("FetchEvents: %v", err)
		}
		if gets := rec.find(http.MethodGet); len(gets) != 1 || gets[0] != "/calendar/evt1.ics" {
			t.Fatalf("GET URIs = %v; want [/calendar/evt1.ics]", gets)
		}
	})

	t.Run("icloud-report-keeps-its-slash", func(t *testing.T) {
		srv, rec := newURIServer(t, func(w http.ResponseWriter, r *http.Request) {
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
		if _, err := client.FetchEvents(ctx, srv.URL+"/123/calendars/work/",
			time.Now(), time.Now().Add(24*time.Hour)); err != nil {
			t.Fatalf("FetchEvents: %v", err)
		}
		if reports := rec.find(MethodReport); len(reports) != 1 || reports[0] != "/123/calendars/work/" {
			t.Fatalf("REPORT URIs = %v; want [/123/calendars/work/]", reports)
		}
	})

	t.Run("escaped-collection-path-stays-escaped", func(t *testing.T) {
		srv, rec := newURIServer(t, func(w http.ResponseWriter, r *http.Request) {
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
		if _, err := client.FetchEvents(ctx, srv.URL+"/123/calendars/cal%40work",
			time.Now(), time.Now().Add(24*time.Hour)); err != nil {
			t.Fatalf("FetchEvents: %v", err)
		}
		if reports := rec.find(MethodReport); len(reports) != 1 ||
			reports[0] != "/123/calendars/cal%40work/" {
			t.Fatalf("REPORT URIs = %v; want [/123/calendars/cal%%40work/]", reports)
		}
	})

	t.Run("write-client-enumerates-with-the-slash", func(t *testing.T) {
		srv, rec := newURIServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case MethodPropfind:
				mustWrite(w, http.StatusMultiStatus, `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response><D:href>/123/calendars/sp-sync/</D:href>
    <D:propstat><D:prop></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/123/calendars/sp-sync/onelook-a.ics</D:href>
    <D:propstat><D:prop><D:getetag>"a"</D:getetag></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`)
			case http.MethodPut:
				w.Header().Set("ETag", `"new"`)
				w.WriteHeader(http.StatusCreated)
			default:
				http.NotFound(w, r)
			}
		})

		// The configured write URL has no trailing slash: it must be normalized
		// once, and every href must stay inside the same collection.
		client, err := NewWriteClient(SourceICloud, srv.URL+"/123/calendars/sp-sync",
			Credentials{}, WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatalf("NewWriteClient: %v", err)
		}
		if got := client.CalendarURL(); got != srv.URL+"/123/calendars/sp-sync/" {
			t.Fatalf("CalendarURL = %q; want the collection form", got)
		}
		tags, err := client.ResourceETags(ctx)
		if err != nil {
			t.Fatalf("ResourceETags: %v", err)
		}
		if len(tags) != 1 || tags[0].ETag != `"a"` {
			t.Fatalf("ResourceETags = %+v; want the single resource", tags)
		}
		t.Logf("fake server received: %v", rec.all())
		if projects := rec.find(MethodPropfind); len(projects) != 1 ||
			projects[0] != "/123/calendars/sp-sync/" {
			t.Fatalf("PROPFIND URIs = %v; want the collection with a trailing slash", projects)
		}
		if _, err := client.Put(ctx, testUID, "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", ""); err != nil {
			t.Fatalf("Put: %v", err)
		}
		if puts := rec.find(http.MethodPut); len(puts) != 1 ||
			puts[0] != "/123/calendars/sp-sync/"+testUID+".ics" {
			t.Fatalf("PUT URIs = %v; want the resource without an extra slash", puts)
		}
		// The write target keeps refusing query/fragment: a URL like that is a
		// configuration error, not something to silently normalise.
		if _, err := NewWriteClient(SourceICloud, srv.URL+"/123/calendars/sp-sync/?x=1", Credentials{}); err == nil {
			t.Fatal("a write URL with a query must stay an ErrConfig error")
		}
	})
}

// TestCollectionURLErrorIsStructured pins the structured error the sync layer
// needs to tell a refused collection from a real failure.
func TestCollectionURLErrorIsStructured(t *testing.T) {
	srv, _ := newURIServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{},
		WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	_, err = client.FetchEvents(context.Background(), srv.URL+"/calendar", time.Now(), time.Now().Add(time.Hour))
	if err == nil {
		t.Fatal("a 404 REPORT must be an error")
	}
	var se *StatusError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v (%T); want a *caldav.StatusError", err, err)
	}
	if se.Method != MethodReport || se.Status != http.StatusNotFound {
		t.Fatalf("StatusError = %+v; want METHOD REPORT / 404", se)
	}
	if !IsCollectionReadDenied(err) {
		t.Fatal("a 404 on the collection REPORT is the degraded case")
	}
	if !strings.Contains(err.Error(), "/calendar/") {
		t.Fatalf("err = %v; the message must carry the requested collection URL", err)
	}
}

// TestErrorMatrixCollectionReadDenied is the caldav half of the error matrix: the grading
// predicate must accept exactly the collection-REPORT 400/403/404 case, decided
// from the structured error (never from a message).
func TestErrorMatrixCollectionReadDenied(t *testing.T) {
	denied := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound}
	for _, status := range denied {
		err := statusError(MethodReport, "https://h.example/calendar/",
			&http.Response{StatusCode: status})
		if !IsCollectionReadDenied(err) {
			t.Fatalf("REPORT %d = not degraded; want a warning", status)
		}
		// The sentinel of the status class stays reachable.
		var se *StatusError
		if !errors.As(err, &se) {
			t.Fatalf("REPORT %d: err %T is not a *StatusError", status, err)
		}
		if se.Method != MethodReport || se.Status != status {
			t.Fatalf("REPORT %d: StatusError = %+v", status, se)
		}
	}

	// Same statuses on another verb: never degraded.
	for _, method := range []string{http.MethodGet, MethodPropfind, http.MethodPut} {
		for _, status := range denied {
			err := statusError(method, "https://h.example/calendar/x.ics",
				&http.Response{StatusCode: status})
			if IsCollectionReadDenied(err) {
				t.Fatalf("%s %d = degraded; only the collection REPORT may be a warning", method, status)
			}
		}
	}

	// REPORT with a status that is not 400/403/404: never degraded.
	for _, status := range []int{
		http.StatusUnauthorized, http.StatusConflict, http.StatusInternalServerError,
		http.StatusServiceUnavailable, http.StatusBadGateway,
	} {
		err := statusError(MethodReport, "https://h.example/calendar/",
			&http.Response{StatusCode: status})
		if IsCollectionReadDenied(err) {
			t.Fatalf("REPORT %d = degraded; only 400/403/404 may be a warning", status)
		}
	}

	// Transport failures, timeouts and malformed bodies are not status errors.
	for _, err := range []error{
		nil,
		fmt.Errorf("%w: REPORT (no response)", ErrTimeout),
		fmt.Errorf("%w: no calendar collections", ErrMalformed),
		fmt.Errorf("%w: REPORT: %v", ErrConfig, "bad url"),
	} {
		if IsCollectionReadDenied(err) {
			t.Fatalf("err = %v was degraded; a transport/malformed failure stays an error", err)
		}
	}

	// A wrapped StatusError keeps working (the sync layer redacts first).
	wrapped := fmt.Errorf("caldav: report: %w", statusError(MethodReport,
		"https://h.example/calendar/", &http.Response{StatusCode: http.StatusNotFound}))
	if !IsCollectionReadDenied(wrapped) {
		t.Fatal("a wrapped StatusError must still be recognised")
	}
	if !errors.Is(wrapped, ErrNotFound) {
		t.Fatal("errors.Is(ErrNotFound) must survive the wrap")
	}
}
