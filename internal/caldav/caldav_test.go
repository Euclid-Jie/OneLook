package caldav

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// ------------------------------------------------------------------ test kit

type recordedRequest struct {
	Method   string
	Path     string
	Depth    string
	IfMatch  string
	CT       string
	Body     string
	RawQuery string
}

type recorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (r *recorder) add(req *http.Request) {
	body := ""
	if req.Body != nil {
		buf := make([]byte, 8192)
		n, _ := req.Body.Read(buf)
		body = string(buf[:n])
		_ = req.Body.Close()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, recordedRequest{
		Method:   req.Method,
		Path:     req.URL.Path,
		Depth:    req.Header.Get("Depth"),
		IfMatch:  req.Header.Get("If-Match"),
		CT:       req.Header.Get("Content-Type"),
		Body:     body,
		RawQuery: req.URL.RawQuery,
	})
}

func (r *recorder) all() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]recordedRequest, len(r.reqs))
	copy(out, r.reqs)
	return out
}

// count returns how many recorded requests match the method ("" = any).
func (r *recorder) count(method string) int {
	n := 0
	for _, req := range r.all() {
		if method == "" || req.Method == method {
			n++
		}
	}
	return n
}

func (r *recorder) methods() []string {
	seen := map[string]bool{}
	var out []string
	for _, req := range r.all() {
		if !seen[req.Method] {
			seen[req.Method] = true
			out = append(out, req.Method)
		}
	}
	return out
}

func newTestServer(t *testing.T, handler func(rec *recorder, w http.ResponseWriter, r *http.Request)) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		handler(rec, w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func mustWrite(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// ------------------------------------------------------------- XMl fixtures

const principalDoc = `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response><D:href>/</D:href>
    <D:propstat><D:prop><D:current-user-principal><D:href>/123/principal/</D:href></D:current-user-principal></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat>
  </D:response>
</D:multistatus>`

const homeSetDoc = `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response><D:href>/123/principal/</D:href>
    <D:propstat><D:prop><C:calendar-home-set><D:href>/123/calendars/</D:href></C:calendar-home-set></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat>
  </D:response>
</D:multistatus>`

const calendarsDoc = `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:CS="http://calendarserver.org/ns/" xmlns:A="http://apple.com/ns/ical/">
  <D:response><D:href>/123/calendars/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype><D:displayname></D:displayname></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/123/calendars/work/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/><C:calendar/></D:resourcetype>
      <D:displayname>work</D:displayname><CS:calendar-color>#FF2968FF</CS:calendar-color></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/123/calendars/home/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/><C:calendar/></D:resourcetype></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat>
    <D:propstat><D:prop><D:displayname>home</D:displayname></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat>
    <D:propstat><D:prop><A:calendar-color>#1BADF8FF</A:calendar-color></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/123/calendars/sp-sync/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/><C:calendar/></D:resourcetype>
      <D:displayname>Sp Sync</D:displayname></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`

const eventOne = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:ext-1\r\nSUMMARY:work item\r\nDTSTART:20261201T020000Z\r\nDTEND:20261201T030000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
const eventTwo = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:ext-2\r\nSUMMARY:second item\r\nDTSTART:20261203T020000Z\r\nDTEND:20261203T030000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func reportDocWithData() string {
	return `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response><D:href>/123/calendars/work/evt1.ics</D:href>
    <D:propstat><D:prop><D:getetag>"e1"</D:getetag><C:calendar-data>` + eventOne + `</C:calendar-data></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`
}

func reportDocHrefOnly() string {
	return `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response><D:href>/calendar/evt1.ics</D:href>
    <D:propstat><D:prop><D:getetag>"w1"</D:getetag></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/calendar/evt2.ics</D:href>
    <D:propstat><D:prop></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`
}

func etagDoc(etag string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response><D:href>/x.ics</D:href>
    <D:propstat><D:prop><D:getetag>` + etag + `</D:getetag></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat>
  </D:response>
</D:multistatus>`
}

const testUID = "onelook-abc-20261201@local"

// ------------------------------------------------------------ TestWriteBoundary

func TestWriteBoundaryReadPathNeverWrites(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == MethodPropfind && r.URL.Path == "/.well-known/caldav":
			mustWrite(w, http.StatusMultiStatus, principalDoc)
		case r.Method == MethodPropfind && r.URL.Path == "/123/principal/":
			mustWrite(w, http.StatusMultiStatus, homeSetDoc)
		case r.Method == MethodPropfind && r.URL.Path == "/123/calendars/":
			mustWrite(w, http.StatusMultiStatus, calendarsDoc)
		case r.Method == MethodReport:
			mustWrite(w, http.StatusMultiStatus, reportDocWithData())
		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{Username: "u", Password: "p"})
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}

	cals, err := client.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(cals) != 3 {
		t.Fatalf("calendars = %d; want 3", len(cals))
	}
	var work, home, spSync *Calendar
	for i := range cals {
		switch cals[i].DisplayName {
		case "work":
			work = &cals[i]
		case "home":
			home = &cals[i]
		case "Sp Sync":
			spSync = &cals[i]
		}
	}
	if work == nil || home == nil || spSync == nil {
		t.Fatalf("calendars = %+v; want work, home and Sp Sync", cals)
	}
	if work.IsWriteCandidate {
		t.Fatal("work must not be a write candidate")
	}
	if !spSync.IsWriteCandidate {
		t.Fatal("Sp Sync must be recognised as the write candidate")
	}
	// Colours: the calendarserver spelling and the Apple one both arrive, and
	// the 8-digit iCloud value loses its alpha channel.
	if work.Color != "#ff2968" {
		t.Fatalf("work colour = %q; want #ff2968", work.Color)
	}
	if home.Color != "#1badf8" {
		t.Fatalf("home colour = %q; want #1badf8 (apple.com/ns/ical)", home.Color)
	}
	if spSync.Color != "" {
		t.Fatalf("Sp Sync colour = %q; want empty", spSync.Color)
	}

	events, err := client.FetchEvents(ctx, work.URL,
		time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("FetchEvents: %v", err)
	}
	if len(events) != 1 || !strings.Contains(events[0].Data, "UID:ext-1") {
		t.Fatalf("events = %+v; want the inlined calendar-data", events)
	}

	for _, m := range rec.methods() {
		switch m {
		case MethodPropfind, MethodReport, http.MethodGet:
		default:
			t.Fatalf("read path issued forbidden method %q (all: %v)", m, rec.methods())
		}
	}
	if n := rec.count(http.MethodPut) + rec.count(http.MethodDelete); n != 0 {
		t.Fatalf("read path issued %d write requests", n)
	}
}

func TestWriteBoundaryWeComIsEntryDepthOne(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == MethodPropfind && r.URL.Path == "/calendar/":
			mustWrite(w, http.StatusMultiStatus, calendarsDoc)
		case r.Method == MethodReport:
			mustWrite(w, http.StatusMultiStatus, reportDocHrefOnly())
		case r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			w.Header().Set("ETag", `"w-get"`)
			if strings.Contains(r.URL.Path, "evt2") {
				_, _ = w.Write([]byte(eventTwo))
			} else {
				_, _ = w.Write([]byte(eventOne))
			}
		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()
	client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{Username: "u", Password: "p"})
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	cals, err := client.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(cals) != 3 {
		t.Fatalf("calendars = %d; want 3", len(cals))
	}

	// WeCom only returns hrefs from calendar-query: every event needs its own GET.
	events, err := client.FetchEvents(ctx, srv.URL+"/calendar/",
		time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("FetchEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d; want 2", len(events))
	}
	if got := rec.count(http.MethodGet); got != 2 {
		t.Fatalf("GET count = %d; want one GET per href", got)
	}
	// WeCom must never be asked for a full enumeration via well-known.
	for _, req := range rec.all() {
		if strings.Contains(req.Path, ".well-known") {
			t.Fatalf("WeCom discovery used .well-known (%s)", req.Path)
		}
	}
	if n := rec.count(http.MethodPut) + rec.count(http.MethodDelete); n != 0 {
		t.Fatalf("WeCom read path issued %d write requests", n)
	}
}

func TestWriteBoundaryReadClientRejectsWriteVerbs(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
		mustWrite(w, http.StatusMultiStatus, calendarsDoc)
	})
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{Username: "u"}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	ctx := context.Background()
	for _, method := range []string{http.MethodPut, http.MethodDelete, "MKCALENDAR", "PROPPATCH"} {
		if _, err := client.doer.do(ctx, method, srv.URL+"/123/calendars/work/x.ics", "", []byte("x"), "text/calendar"); !errors.Is(err, ErrWriteBoundary) {
			t.Fatalf("method %s: err = %v; want ErrWriteBoundary", method, err)
		}
	}
	if n := len(rec.all()); n != 0 {
		t.Fatalf("%d requests reached the server; the read client must refuse before sending", n)
	}
}

func TestWriteBoundaryUIDAndTarget(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})

	ctx := context.Background()
	creds := Credentials{Username: "u", Password: "p"}

	// WeCom is never writable.
	if _, err := NewWriteClient(SourceWeCom, srv.URL+"/calendar/", creds); !errors.Is(err, ErrTarget) {
		t.Fatalf("write client on WeCom: err = %v; want ErrTarget", err)
	}
	// Plaintext http outside loopback is refused.
	if _, err := NewWriteClient(SourceICloud, "http://caldav.icloud.com/123/calendars/sp-sync/", creds); !errors.Is(err, ErrConfig) {
		t.Fatalf("http target: err = %v; want ErrConfig", err)
	}
	// Query strings are not accepted for the write target.
	if _, err := NewWriteClient(SourceICloud, srv.URL+"/123/calendars/sp-sync/?x=1", creds); !errors.Is(err, ErrConfig) {
		t.Fatalf("query target: err = %v; want ErrConfig", err)
	}

	client, err := NewWriteClient(SourceICloud, srv.URL+"/123/calendars/sp-sync/", creds)
	if err != nil {
		t.Fatalf("NewWriteClient: %v", err)
	}

	badUIDs := []string{
		"",
		"sp-update-nav-20261201",
		"unknown-prefix-20261201",
		"onelook-../escape",
		"onelook-x/y",
		"onelook-x y",
		"onelook-x%2f",
		"onelook-x\x00",
	}
	for _, uid := range badUIDs {
		if _, err := client.Put(ctx, uid, "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", ""); !errors.Is(err, ErrUID) {
			t.Fatalf("Put(%q): err = %v; want ErrUID", uid, err)
		}
		if err := client.Delete(ctx, uid, "", ""); !errors.Is(err, ErrUID) {
			t.Fatalf("Delete(%q): err = %v; want ErrUID", uid, err)
		}
	}

	// A href outside the configured write calendar must be refused.
	if err := client.Delete(ctx, testUID, srv.URL+"/123/calendars/work/x.ics", ""); !errors.Is(err, ErrTarget) {
		t.Fatalf("Delete outside target: err = %v; want ErrTarget", err)
	}
	if _, err := client.ProbeETag(ctx, srv.URL+"/123/calendars/work/x.ics"); !errors.Is(err, ErrTarget) {
		t.Fatalf("ProbeETag outside target: err = %v; want ErrTarget", err)
	}

	if n := rec.count(""); n != 0 {
		t.Fatalf("%d requests were sent for rejected operations", n)
	}
}

func TestWriteBoundary412ProbeAndSingleRetry(t *testing.T) {
	var (
		mu       sync.Mutex
		putCalls int
	)
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			mu.Lock()
			putCalls++
			call := putCalls
			mu.Unlock()
			if call == 1 {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			w.Header().Set("ETag", `"new"`)
			w.WriteHeader(http.StatusCreated)
		case MethodPropfind:
			mustWrite(w, http.StatusMultiStatus, etagDoc(`"new"`))
		default:
			http.NotFound(w, r)
		}
	})

	client, err := NewWriteClient(SourceICloud, srv.URL+"/123/calendars/sp-sync/",
		Credentials{Username: "u"}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewWriteClient: %v", err)
	}
	res, err := client.Put(context.Background(), testUID,
		"BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:"+testUID+"\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", `"old"`)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if !res.Retried || !res.Created {
		t.Fatalf("result = %+v; want Retried and Created", res)
	}
	if res.ETag != `"new"` {
		t.Fatalf("ETag = %q; want \"new\"", res.ETag)
	}

	reqs := rec.all()
	var puts, probes int
	for _, req := range reqs {
		switch req.Method {
		case http.MethodPut:
			puts++
			if puts == 2 && req.IfMatch != `"new"` {
				t.Fatalf("retry If-Match = %q; want the freshly probed etag", req.IfMatch)
			}
		case MethodPropfind:
			probes++
			if req.Depth != "0" {
				t.Fatalf("probe Depth = %q; only Depth:0 is allowed on Sp Sync", req.Depth)
			}
			if !strings.HasSuffix(req.Path, testUID+".ics") {
				t.Fatalf("probe hit %q; must target only the failed resource", req.Path)
			}
		case MethodReport, http.MethodGet:
			t.Fatalf("unexpected %s on the write calendar (no read-back allowed)", req.Method)
		}
	}
	if puts != 2 || probes != 1 {
		t.Fatalf("puts=%d probes=%d; want 2 puts and exactly 1 probe", puts, probes)
	}
	for _, req := range rec.all() {
		if req.Depth == "1" {
			t.Fatalf("write calendar received Depth:1 enumeration: %+v", req)
		}
	}
}

func TestWriteBoundaryConflictIsBounded(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			w.WriteHeader(http.StatusPreconditionFailed)
		case MethodPropfind:
			mustWrite(w, http.StatusMultiStatus, etagDoc(`"other"`))
		default:
			http.NotFound(w, r)
		}
	})
	client, err := NewWriteClient(SourceICloud, srv.URL+"/123/calendars/sp-sync/",
		Credentials{}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewWriteClient: %v", err)
	}
	_, err = client.Put(context.Background(), testUID,
		"BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:"+testUID+"\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", `"old"`)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v; want ErrConflict after the single retry", err)
	}
	if n := rec.count(http.MethodPut); n != 2 {
		t.Fatalf("PUT count = %d; a persistent conflict must not be retried endlessly", n)
	}
	if n := rec.count(MethodPropfind); n != 1 {
		t.Fatalf("probe count = %d; want exactly 1", n)
	}
}

func TestWriteBoundaryDelete404IsSuccess(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			http.NotFound(w, r)
			return
		}
		http.NotFound(w, r)
	})
	client, err := NewWriteClient(SourceICloud, srv.URL+"/123/calendars/sp-sync/",
		Credentials{}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewWriteClient: %v", err)
	}
	if err := client.Delete(context.Background(), testUID, "", `"e"`); err != nil {
		t.Fatalf("Delete on 404: %v; want nil (idempotent)", err)
	}
	if n := rec.count(http.MethodDelete); n != 1 {
		t.Fatalf("DELETE count = %d; want 1", n)
	}
}

// --------------------------------------------------------------- TestResponses

func TestResponsesReadPath(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		want    error
		timeout bool
	}{
		{name: "401", status: http.StatusUnauthorized, body: "", want: ErrAuth},
		{name: "403", status: http.StatusForbidden, body: "", want: ErrForbidden},
		{name: "404", status: http.StatusNotFound, body: "", want: ErrNotFound},
		{name: "500", status: http.StatusInternalServerError, body: "", want: ErrServer},
		{name: "503", status: http.StatusServiceUnavailable, body: "", want: ErrServer},
		{name: "malformed-xml", status: http.StatusMultiStatus, body: "<html>not dav</html>", want: ErrMalformed},
		{name: "empty-body", status: http.StatusMultiStatus, body: "   \n", want: ErrMalformed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
				mustWrite(w, tc.status, tc.body)
			})
			client, err := NewReadClient(SourceICloud, srv.URL, Credentials{Username: "u", Password: "p"},
				WithHTTPClient(srv.Client()))
			if err != nil {
				t.Fatalf("NewReadClient: %v", err)
			}
			_, err = client.Discover(context.Background())
			if err == nil {
				t.Fatal("expected an error")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want errors.Is(%v)", err, tc.want)
			}
			if strings.Contains(err.Error(), "p") && strings.Contains(err.Error(), "Password") {
				t.Fatalf("error leaks credentials: %v", err)
			}
		})
	}
}

func TestResponsesTimeout(t *testing.T) {
	srv, _ := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		mustWrite(w, http.StatusMultiStatus, principalDoc)
	})
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{},
		WithHTTPClient(&http.Client{Timeout: 40 * time.Millisecond}))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	_, err = client.Discover(context.Background())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v; want ErrTimeout", err)
	}
}

func TestResponsesContextDeadline(t *testing.T) {
	srv, _ := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
	})
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := client.Discover(ctx); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v; want ErrTimeout", err)
	}
}

func TestResponsesRedirectLoop(t *testing.T) {
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/forever")
		w.WriteHeader(http.StatusMovedPermanently)
	})
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	_, err = client.Discover(context.Background())
	if !errors.Is(err, ErrRedirect) {
		t.Fatalf("err = %v; want ErrRedirect", err)
	}
	if n := len(rec.all()); n > 6 {
		t.Fatalf("redirect hops = %d; must be bounded", n)
	}
}

func TestNormalizeCalendarColor(t *testing.T) {
	cases := []struct{ in, want string }{
		{"#FF2968FF", "#ff2968"}, // iCloud: #RRGGBBAA
		{"#1badf8", "#1badf8"},
		{"1BADF8", "#1badf8"},
		{"#ABC", "#aabbcc"},
		{"#ABCD", "#aabbcc"}, // #RGBA loses its alpha
		{"  #34a853  ", "#34a853"},
		{"", ""},
		{"red", ""},
		{"#12345", ""},
		{"#GGGGGG", ""},
	}
	for _, c := range cases {
		if got := normalizeCalendarColor(c.in); got != c.want {
			t.Fatalf("normalizeCalendarColor(%q) = %q; want %q", c.in, got, c.want)
		}
	}
}

func TestResponsesRedirectPreservesPropfind(t *testing.T) {
	// The iCloud well-known endpoint redirects to another host/path; PROPFIND
	// must survive the redirect (Go would downgrade it to GET on 301).
	srv, rec := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/caldav":
			w.Header().Set("Location", "/dav/")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		case "/dav/":
			if r.Method != MethodPropfind {
				t.Errorf("followed redirect with method %s; want PROPFIND", r.Method)
			}
			mustWrite(w, http.StatusMultiStatus, principalDoc)
		case "/123/principal/":
			mustWrite(w, http.StatusMultiStatus, homeSetDoc)
		case "/123/calendars/":
			mustWrite(w, http.StatusMultiStatus, calendarsDoc)
		default:
			http.NotFound(w, r)
		}
	})
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	if _, err := client.Discover(context.Background()); err != nil {
		t.Fatalf("Discover through redirect: %v", err)
	}
	if n := rec.count(MethodPropfind); n < 2 {
		t.Fatalf("PROPFIND count = %d; want the follow-up request too", n)
	}
}

func TestResponsesWritePath(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		want    error
		probe   int
		bodyPut int
	}{
		{name: "401", status: http.StatusUnauthorized, want: ErrAuth, probe: http.StatusNotFound},
		{name: "403", status: http.StatusForbidden, want: ErrForbidden, probe: http.StatusNotFound},
		{name: "404-on-put", status: http.StatusNotFound, want: ErrNotFound, probe: http.StatusNotFound},
		{name: "409", status: http.StatusConflict, want: nil, probe: http.StatusNotFound},
		{name: "500", status: http.StatusInternalServerError, want: ErrServer, probe: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
				if r.Method == MethodPropfind {
					w.WriteHeader(tc.probe)
					return
				}
				w.WriteHeader(tc.status)
			})
			client, err := NewWriteClient(SourceICloud, srv.URL+"/cal/",
				Credentials{Username: "u", Password: "p"}, WithHTTPClient(srv.Client()))
			if err != nil {
				t.Fatalf("NewWriteClient: %v", err)
			}
			_, err = client.Put(context.Background(), testUID,
				"BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:"+testUID+"\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", "")
			if tc.want == nil {
				// 409 is not a DAV status OneLook maps; it must still be an error,
				// but not one of the retryable sentinels.
				if err == nil || errors.Is(err, ErrConflict) {
					t.Fatalf("err = %v; a 409 must surface as a plain error", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want errors.Is(%v)", err, tc.want)
			}
		})
	}
}

func TestResponsesMalformedReport(t *testing.T) {
	srv, _ := newTestServer(t, func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		mustWrite(w, http.StatusMultiStatus, `{"json":"not dav"}`)
	})
	client, err := NewReadClient(SourceWeCom, srv.URL+"/calendar/", Credentials{}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	_, err = client.FetchEvents(context.Background(), srv.URL+"/calendar/",
		time.Now(), time.Now().Add(24*time.Hour))
	if !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v; want ErrMalformed", err)
	}
}

func TestResponsesBodyLimit(t *testing.T) {
	srv, _ := newTestServer(t, func(_ *recorder, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		// Write more than the 8 MiB cap.
		chunk := strings.Repeat("x", 1<<20)
		for i := 0; i < 9; i++ {
			if _, err := w.Write([]byte(chunk)); err != nil {
				return
			}
		}
	})
	client, err := NewReadClient(SourceICloud, srv.URL, Credentials{}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewReadClient: %v", err)
	}
	if _, err := client.Discover(context.Background()); err == nil {
		t.Fatal("oversized body must be rejected")
	}
}
