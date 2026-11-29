package caldav

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestResourceETagsBoundary pins the Phase 2 read-back capability of the WRITE
// client (PLAN 5.4): one PROPFIND Depth:1 that asks for href + getetag only, no
// calendar-data, no REPORT, no GET, and no display data.
func TestResourceETagsBoundary(t *testing.T) {
	ctx := context.Background()
	const calendarPath = "/123/calendars/sp-sync/"

	listing := `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response><D:href>/123/calendars/sp-sync/</D:href>
    <D:propstat><D:prop></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/123/calendars/sp-sync/onelook-abc-20261201.local.ics</D:href>
    <D:propstat><D:prop><D:getetag>"e-1"</D:getetag></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/123/calendars/sp-sync/onelook-abc-20261208%40local.ics</D:href>
    <D:propstat><D:prop><D:getetag>"e-2"</D:getetag></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/123/calendars/sp-sync/sp-update-nav-20261201.ics</D:href>
    <D:propstat><D:prop><D:getetag>"e-sp"</D:getetag></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`

	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case MethodPropfind:
			if r.Header.Get("Depth") != "1" {
				mustWrite(w, http.StatusForbidden, "")
				return
			}
			mustWrite(w, http.StatusMultiStatus, listing)
		default:
			// Any REPORT/GET/PUT/DELETE here would be a boundary violation.
			mustWrite(w, http.StatusForbidden, "")
		}
	})

	client, err := NewWriteClient(SourceICloud, srv.URL+calendarPath, Credentials{Username: "u", Password: "p"},
		WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewWriteClient: %v", err)
	}
	resources, err := client.ResourceETags(ctx)
	if err != nil {
		t.Fatalf("ResourceETags: %v", err)
	}
	if len(resources) != 3 {
		t.Fatalf("resources = %d (%+v); want the 3 children, not the collection", len(resources), resources)
	}
	byName := map[string]string{}
	for _, res := range resources {
		// Hrefs stay as the server sent them; the sync layer compares them through
		// pathKey (percent escapes decoded), which is exactly what is checked here.
		byName[pathKey(res.Href)] = res.ETag
	}
	if byName["/123/calendars/sp-sync/onelook-abc-20261208@local.ics"] != `"e-2"` {
		t.Fatalf("percent-encoded href was not normalised: %+v", byName)
	}

	reqs := rec.all()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d; the read-back must be exactly one PROPFIND", len(reqs))
	}
	req := reqs[0]
	if req.Method != MethodPropfind || req.Depth != "1" || req.Path != calendarPath {
		t.Fatalf("request = %s %s Depth:%s; want PROPFIND %s Depth:1", req.Method, req.Path, req.Depth, calendarPath)
	}
	if strings.Contains(req.Body, "calendar-data") {
		t.Fatalf("the enumeration must never ask for calendar-data:\n%s", req.Body)
	}
	if !strings.Contains(req.Body, "getetag") {
		t.Fatalf("the enumeration does not ask for getetag:\n%s", req.Body)
	}
	if req.CT == "" || !strings.HasPrefix(req.CT, "application/xml") {
		t.Fatalf("Content-Type = %q; want application/xml", req.CT)
	}
}

// TestResourceETagsStrictness proves an incomplete listing is an error instead of
// a suspiciously short list: a wrong status, malformed XML, a response without a
// successful propstat and non-207 answers all fail.
func TestResourceETagsStrictness(t *testing.T) {
	const calendarPath = "/123/calendars/sp-sync/"

	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "empty-body", status: http.StatusMultiStatus, body: ""},
		{name: "not-xml", status: http.StatusMultiStatus, body: "<D:multistatus"},
		{name: "truncated", status: http.StatusMultiStatus,
			body: `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>/x/onelook-`},
		{name: "wrong-root", status: http.StatusMultiStatus,
			body: `<?xml version="1.0"?><D:propfind xmlns:D="DAV:"/>`},
		{name: "partial-207", status: http.StatusMultiStatus,
			body: `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">
				<D:response><D:href>/123/calendars/sp-sync/onelook-a.ics</D:href>
				<D:propstat><D:prop></D:prop><D:status>HTTP/1.1 404 Not Found</D:status></D:propstat>
				</D:response></D:multistatus>`},
		{name: "status-207-but-plain-200", status: http.StatusOK,
			body: `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"/>`},
		{name: "unauthorized", status: http.StatusUnauthorized},
		{name: "forbidden", status: http.StatusForbidden},
		{name: "not-found", status: http.StatusNotFound},
		{name: "server-error", status: http.StatusInternalServerError},
		{name: "bad-href", status: http.StatusMultiStatus,
			body: `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">
				<D:response><D:href>http://[::1]:namedport/onelook-a.ics</D:href>
				<D:propstat><D:prop><D:getetag>"e"</D:getetag></D:prop>
				<D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.body == "" {
					w.WriteHeader(tc.status)
					return
				}
				w.Header().Set("Content-Type", "application/xml; charset=utf-8")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			client, err := NewWriteClient(SourceICloud, srv.URL+calendarPath, Credentials{},
				WithHTTPClient(srv.Client()))
			if err != nil {
				t.Fatalf("NewWriteClient: %v", err)
			}
			resources, err := client.ResourceETags(context.Background())
			if err == nil {
				t.Fatalf("ResourceETags succeeded with %d resource(s) on %s; want an error",
					len(resources), tc.name)
			}
			if len(resources) != 0 {
				t.Fatalf("a failing enumeration returned %d resource(s)", len(resources))
			}
		})
	}
}

// TestResourceETagsReadClientHasNoSuchMethod keeps the separation honest: only
// the WRITE client may enumerate Sp Sync.
func TestResourceETagsReadClientHasNoSuchMethod(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
		mustWrite(w, http.StatusMultiStatus, `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"/>`)
	})
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{Username: "u", Password: "p"},
		WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	if _, ok := interface{}(client).(interface {
		ResourceETags(context.Context) ([]ResourceETag, error)
	}); ok {
		t.Fatal("ReadClient must not expose the write-calendar enumeration")
	}
	for _, req := range rec.all() {
		if req.Method == http.MethodPut || req.Method == http.MethodDelete {
			t.Fatalf("the read client sent %s", req.Method)
		}
	}
}
