package sync

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"onelook/internal/caldav"
	"onelook/internal/recurrence"
	"onelook/internal/secret"
	"onelook/internal/store"
)

// ------------------------------------------------------------------ mock CalDAV

// mockRequest is one recorded HTTP request (method + path + what mattered).
type mockRequest struct {
	Method  string
	Path    string
	Depth   string
	IfMatch string
	Body    string
}

// putBlocker lets a test hold a sync round inside its first PUT.
type putBlocker struct {
	seen    chan struct{}
	release chan struct{}
	once    sync.Once
}

func newPutBlocker() *putBlocker {
	return &putBlocker{seen: make(chan struct{}), release: make(chan struct{})}
}

func (b *putBlocker) wait() {
	b.once.Do(func() { close(b.seen) })
	<-b.release
}

// mockCalDAV is a minimal in-memory CalDAV server: enough for discovery,
// calendar-query REPORTs, PUT and DELETE, plus a request log for the boundary
// assertions (PLAN 7 idempotency / PLAN 9.3 regression checks).
type mockCalDAV struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	requests  []mockRequest
	resources map[string]string            // path -> ICS body
	etags     map[string]string            // path -> ETag
	reports   map[string]map[string]string // calendar path -> resource path -> ICS
	nextETag  int

	putStatus    int
	deleteStatus int

	// Per-path REPORT/GET knobs (bug: "立即同步" answered 404 on one collection).
	reportStatuses map[string]int    // calendar path -> forced HTTP status
	reportBodies   map[string]string // calendar path -> forced raw body
	getStatus      int               // non-zero forces that HTTP status on GET

	// Depth:1 collection-listing knobs (Phase 2 read-back, PLAN 5.4).
	listStatus    int           // non-zero forces that HTTP status
	listBody      string        // non-empty forces this raw body (malformed/truncated)
	listOmitETags bool          // responses carry hrefs but no getetag
	listPartial   bool          // one response carries only a failing propstat
	listDelay     time.Duration // delays the answer (timeout tests)

	blocker *putBlocker
}

func newMockCalDAV(t *testing.T) *mockCalDAV {
	t.Helper()
	m := &mockCalDAV{
		t:         t,
		resources: map[string]string{},
		etags:     map[string]string{},
		reports:   map[string]map[string]string{},
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

// URL is the server base URL (loopback http, which caldav accepts).
func (m *mockCalDAV) URL() string { return m.srv.URL }

func (m *mockCalDAV) handle(w http.ResponseWriter, r *http.Request) {
	body := ""
	if r.Body != nil {
		buf := make([]byte, 1<<16)
		n, _ := r.Body.Read(buf)
		body = string(buf[:n])
		_ = r.Body.Close()
	}
	m.mu.Lock()
	m.requests = append(m.requests, mockRequest{
		Method: r.Method, Path: r.URL.Path,
		Depth: r.Header.Get("Depth"), IfMatch: r.Header.Get("If-Match"), Body: body,
	})
	putStatus, deleteStatus, blocker := m.putStatus, m.deleteStatus, m.blocker
	m.mu.Unlock()

	switch r.Method {
	case caldav.MethodReport:
		m.serveReport(w, r)
	case caldav.MethodPropfind:
		m.servePropfind(w, r)
	case http.MethodGet:
		m.serveGet(w, r)
	case http.MethodPut:
		if blocker != nil {
			blocker.wait()
		}
		if putStatus != 0 {
			w.WriteHeader(putStatus)
			return
		}
		m.servePut(w, r.URL.Path, body)
	case http.MethodDelete:
		if deleteStatus != 0 {
			w.WriteHeader(deleteStatus)
			return
		}
		m.serveDelete(w, r.URL.Path)
	default:
		http.NotFound(w, r)
	}
}

const davXMLHeader = `<?xml version="1.0" encoding="utf-8"?>`

const mockPrincipalDoc = davXMLHeader + `
<D:multistatus xmlns:D="DAV:">
  <D:response><D:href>/</D:href>
    <D:propstat><D:prop><D:current-user-principal><D:href>/123/principal/</D:href></D:current-user-principal></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`

const mockHomeSetDoc = davXMLHeader + `
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response><D:href>/123/principal/</D:href>
    <D:propstat><D:prop><C:calendar-home-set><D:href>/123/calendars/</D:href></C:calendar-home-set></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`

const mockCalendarsDoc = davXMLHeader + `
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:CS="http://calendarserver.org/ns/">
  <D:response><D:href>/123/calendars/work/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/><C:calendar/></D:resourcetype>
      <D:displayname>work</D:displayname><CS:calendar-color>#FF2968FF</CS:calendar-color></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/123/calendars/sp-sync/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/><C:calendar/></D:resourcetype>
      <D:displayname>Sp Sync</D:displayname></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`

func writeXML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (m *mockCalDAV) servePropfind(w http.ResponseWriter, req *http.Request) {
	path, depth := req.URL.Path, req.Header.Get("Depth")
	switch {
	case depth == "1" && (path == "/123/calendars/" || path == "/calendar/"):
		writeXML(w, http.StatusMultiStatus, mockCalendarsDoc)
	case path == "/.well-known/caldav":
		writeXML(w, http.StatusMultiStatus, mockPrincipalDoc)
	case path == "/123/principal/":
		writeXML(w, http.StatusMultiStatus, mockHomeSetDoc)
	case depth == "1":
		// A calendar collection listing: href + getetag only, exactly what the
		// Phase 2 read-back asks for.
		m.serveCollectionList(w, req)
	default:
		m.mu.Lock()
		etag, hasETag := m.etags[path]
		m.mu.Unlock()
		if !hasETag {
			http.NotFound(w, req)
			return
		}
		writeXML(w, http.StatusMultiStatus, davXMLHeader+`
<D:multistatus xmlns:D="DAV:">
  <D:response><D:href>`+path+`</D:href>
    <D:propstat><D:prop><D:getetag>`+etag+`</D:getetag></D:prop>
    <D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`)
	}
}

// serveCollectionList answers PROPFIND Depth:1 on a calendar collection.
func (m *mockCalDAV) serveCollectionList(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path
	m.mu.Lock()
	status, rawBody := m.listStatus, m.listBody
	omitETags, partial, delay := m.listOmitETags, m.listPartial, m.listDelay
	prefix := strings.TrimSuffix(path, "/") + "/"
	resources := make([]string, 0, len(m.resources))
	etags := make(map[string]string, len(m.resources))
	for resPath := range m.resources {
		if strings.HasPrefix(resPath, prefix) {
			resources = append(resources, resPath)
			etags[resPath] = m.etags[resPath]
		}
	}
	m.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-req.Context().Done():
			return
		}
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if rawBody != "" {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, rawBody)
		return
	}
	sort.Strings(resources)
	var b strings.Builder
	b.WriteString(davXMLHeader + `<D:multistatus xmlns:D="DAV:">`)
	b.WriteString(`<D:response><D:href>` + path + `</D:href><D:propstat><D:prop></D:prop>` +
		`<D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`)
	for i, resPath := range resources {
		b.WriteString(`<D:response><D:href>` + resPath + `</D:href>`)
		if partial && i == 0 {
			b.WriteString(`<D:propstat><D:prop></D:prop>` +
				`<D:status>HTTP/1.1 404 Not Found</D:status></D:propstat></D:response>`)
			continue
		}
		b.WriteString(`<D:propstat><D:prop>`)
		if !omitETags {
			b.WriteString(`<D:getetag>` + etags[resPath] + `</D:getetag>`)
		}
		b.WriteString(`</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`)
	}
	b.WriteString(`</D:multistatus>`)
	writeXML(w, http.StatusMultiStatus, b.String())
}

func (m *mockCalDAV) serveReport(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path
	m.mu.Lock()
	status, hasStatus := m.reportStatuses[path]
	raw, hasRaw := m.reportBodies[path]
	getStatus := m.getStatus
	events, ok := m.reports[path]
	etags := map[string]string{}
	for href := range events {
		etags[href] = m.etags[href]
	}
	m.mu.Unlock()
	if hasStatus {
		w.WriteHeader(status)
		return
	}
	if hasRaw {
		writeXML(w, http.StatusMultiStatus, raw)
		return
	}
	if getStatus != 0 {
		// href-only answer: the read path then falls back to one GET per href,
		// which serveGet refuses with getStatus.
		var b strings.Builder
		b.WriteString(davXMLHeader + `<D:multistatus xmlns:D="DAV:">`)
		for href := range events {
			b.WriteString(`<D:response><D:href>` + href + `</D:href><D:propstat><D:prop>` +
				`<C:calendar-data></C:calendar-data></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`)
		}
		b.WriteString(`</D:multistatus>`)
		writeXML(w, http.StatusMultiStatus, b.String())
		return
	}
	if !ok {
		http.NotFound(w, req)
		return
	}
	hrefs := make([]string, 0, len(events))
	for href := range events {
		hrefs = append(hrefs, href)
	}
	sort.Strings(hrefs)

	var b strings.Builder
	b.WriteString(davXMLHeader + `<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">`)
	for _, href := range hrefs {
		b.WriteString(`<D:response><D:href>` + href + `</D:href><D:propstat><D:prop>`)
		b.WriteString(`<D:getetag>` + etags[href] + `</D:getetag>`)
		b.WriteString(`<C:calendar-data><![CDATA[` + events[href] + `]]></C:calendar-data>`)
		b.WriteString(`</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`)
	}
	b.WriteString(`</D:multistatus>`)
	writeXML(w, http.StatusMultiStatus, b.String())
}

func (m *mockCalDAV) serveGet(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path
	m.mu.Lock()
	body, ok := m.resources[path]
	etag := m.etags[path]
	getStatus := m.getStatus
	m.mu.Unlock()
	if getStatus != 0 {
		w.WriteHeader(getStatus)
		return
	}
	if !ok {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("ETag", etag)
	_, _ = io.WriteString(w, body)
}

func (m *mockCalDAV) servePut(w http.ResponseWriter, path, body string) {
	m.mu.Lock()
	m.nextETag++
	etag := fmt.Sprintf(`"m%d"`, m.nextETag)
	status := http.StatusCreated
	if _, exists := m.resources[path]; exists {
		status = http.StatusNoContent
	}
	m.resources[path] = body
	m.etags[path] = etag
	m.mu.Unlock()
	w.Header().Set("ETag", etag)
	w.WriteHeader(status)
}

func (m *mockCalDAV) serveDelete(w http.ResponseWriter, path string) {
	m.mu.Lock()
	delete(m.resources, path)
	delete(m.etags, path)
	m.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// ------------------------------------------------------------- mock helpers

func (m *mockCalDAV) setReport(calendarPath string, events map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reports[calendarPath] = events
	for href := range events {
		if _, ok := m.etags[href]; !ok {
			m.etags[href] = `"r-` + href + `"`
		}
	}
}

func (m *mockCalDAV) setStatus(put, del int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.putStatus, m.deleteStatus = put, del
}

// setReportStatus forces the REPORT of one calendar collection to answer status.
func (m *mockCalDAV) setReportStatus(calendarPath string, status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reportStatuses == nil {
		m.reportStatuses = map[string]int{}
	}
	m.reportStatuses[calendarPath] = status
}

// setReportBody forces the raw REPORT body of one calendar collection.
func (m *mockCalDAV) setReportBody(calendarPath, body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reportBodies == nil {
		m.reportBodies = map[string]string{}
	}
	m.reportBodies[calendarPath] = body
}

// setGetStatus forces the HTTP status of every resource GET.
func (m *mockCalDAV) setGetStatus(status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.getStatus = status
}

// setResource seeds one resource body: what the per-resource GET of the read-only
// (WeCom) path returns, without going through a PUT. A path that is NOT seeded
// answers 404, which is exactly how WeCom reports a deleted event.
func (m *mockCalDAV) setResource(path, body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resources[path] = body
	if _, ok := m.etags[path]; !ok {
		m.etags[path] = `"seed` + path + `"`
	}
}

func (m *mockCalDAV) blockPuts() *putBlocker {
	b := newPutBlocker()
	m.mu.Lock()
	m.blocker = b
	m.mu.Unlock()
	return b
}

func (m *mockCalDAV) releasePuts(b *putBlocker) {
	m.mu.Lock()
	m.blocker = nil
	m.mu.Unlock()
	close(b.release)
}

func (m *mockCalDAV) requestsSnapshot() []mockRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]mockRequest, len(m.requests))
	copy(out, m.requests)
	return out
}

func (m *mockCalDAV) count(method string) int {
	n := 0
	for _, req := range m.requestsSnapshot() {
		if req.Method == method {
			n++
		}
	}
	return n
}

// countDepth counts the requests of one method with a specific Depth header.
func (m *mockCalDAV) countDepth(method, depth string) int {
	n := 0
	for _, req := range m.requestsSnapshot() {
		if req.Method == method && req.Depth == depth {
			n++
		}
	}
	return n
}

// removeResource simulates a deletion made on another device (the phone).
func (m *mockCalDAV) removeResource(path string) {
	m.mu.Lock()
	delete(m.resources, path)
	delete(m.etags, path)
	m.mu.Unlock()
}

func (m *mockCalDAV) paths(method string) []string {
	var out []string
	for _, req := range m.requestsSnapshot() {
		if req.Method == method {
			out = append(out, req.Path)
		}
	}
	return out
}

func (m *mockCalDAV) resetCounters() {
	m.mu.Lock()
	m.requests = nil
	m.mu.Unlock()
}

func (m *mockCalDAV) resourcesSnapshot() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.resources))
	for path, body := range m.resources {
		out[path] = body
	}
	return out
}

// ------------------------------------------------------------ test fixtures

var cstZone = testNow().Location()

func allDayICS(uid, summary, day string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//mock//EN\r\nBEGIN:VEVENT\r\n" +
		"UID:" + uid + "\r\nSUMMARY:" + summary + "\r\n" +
		"DTSTART;VALUE=DATE:" + day + "\r\nDTEND;VALUE=DATE:" + nextDay(day) + "\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
}

func timedICS(uid, summary, startUTC, endUTC, rrule string) string {
	body := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//mock//EN\r\nBEGIN:VEVENT\r\n" +
		"UID:" + uid + "\r\nSUMMARY:" + summary + "\r\n" +
		"DTSTART:" + startUTC + "\r\nDTEND:" + endUTC + "\r\n"
	if rrule != "" {
		body += "RRULE:" + rrule + "\r\n"
	}
	return body + "END:VEVENT\r\nEND:VCALENDAR\r\n"
}

func nextDay(day string) string {
	t, err := time.Parse("20060102", day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, 1).Format("20060102")
}

func uidOf(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "UID:") {
			return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "UID:"), "\r"))
		}
	}
	return ""
}

// newSyncEngine builds an engine wired to the mock server.
func newSyncEngine(t *testing.T, st *store.Store, mock *mockCalDAV, writePath string) *Engine {
	t.Helper()
	engine := &Engine{
		Store:            st,
		WriteCalendarURL: mock.URL() + writePath,
		Now:              testNow,
		HTTPClient:       mock.srv.Client(),
		Credentials: func(context.Context, caldav.Source) (caldav.Credentials, error) {
			return caldav.Credentials{Username: "user@example.com", Password: "app-password"}, nil
		},
		ProviderURL: func(_ context.Context, source caldav.Source) (string, error) {
			if source == caldav.SourceWeCom {
				// WeCom enumerates its fixed entry point (PLAN 6.1).
				return mock.URL() + "/calendar/", nil
			}
			return mock.URL(), nil
		},
		ReadWindowWeeks: func() int { return 4 },
		Logf:            t.Logf,
	}
	return engine
}

// registerCalendar registers one calendar row (is_read/is_write are explicit).
func registerCalendar(t *testing.T, st *store.Store, source, url, name string, read, write bool) store.Calendar {
	t.Helper()
	cal := store.Calendar{
		ID:          store.CalendarID(source, url),
		Source:      source,
		URL:         url,
		DisplayName: name,
		IsRead:      read,
		IsWrite:     write,
	}
	if err := st.UpsertCalendar(context.Background(), cal); err != nil {
		t.Fatalf("UpsertCalendar(%s): %v", name, err)
	}
	return cal
}

// createSeries inserts one series (no materialization: the round does that).
func createSeries(t *testing.T, st *store.Store, series store.Series) store.Series {
	t.Helper()
	if series.Timezone == "" {
		series.Timezone = "Asia/Shanghai"
	}
	if series.ID == "" {
		series.ID = store.NewID()
	}
	series.IsActive = true
	created, err := st.CreateSeries(context.Background(), series)
	if err != nil {
		t.Fatalf("CreateSeries(%q): %v", series.Title, err)
	}
	return created
}

func occurrenceBySlot(t *testing.T, st *store.Store, seriesID, slot string) store.Occurrence {
	t.Helper()
	occs, err := st.ListOccurrencesBySeries(context.Background(), seriesID)
	if err != nil {
		t.Fatalf("ListOccurrencesBySeries: %v", err)
	}
	for _, o := range occs {
		if o.SlotDate == slot {
			return o
		}
	}
	t.Fatalf("occurrence %s of series %s not found", slot, seriesID)
	return store.Occurrence{}
}

func uniqueUIDs(resources map[string]string) map[string]string {
	out := map[string]string{}
	for path, body := range resources {
		out[uidOf(body)] = path
	}
	return out
}

// ------------------------------------------------------------------- AC-5

// TestThreeSyncsIdempotentNetwork is AC-5: three real rounds against an
// httptest CalDAV server. The first round writes the two expanded all-day
// events, the second and third send nothing, and a single title change updates
// exactly one existing resource.
func TestThreeSyncsIdempotentNetwork(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	registerCalendar(t, st, store.SourceICloud, mock.URL()+"/123/calendars/sp-sync/", "Sp Sync", false, true)

	first := createSeries(t, st, store.Series{Title: "月度复盘", StartDate: "2026-12-01", AllDay: true})
	second := createSeries(t, st, store.Series{Title: "体检", StartDate: "2026-12-03", AllDay: true})

	// ---- round 1 -----------------------------------------------------------
	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce #1: %v", err)
	}
	if got := mock.count(http.MethodPut); got != 2 {
		t.Fatalf("round #1 PUT count = %d; want 2 (12-01, 12-03)", got)
	}
	if got := mock.count(http.MethodDelete); got != 0 {
		t.Fatalf("round #1 DELETE count = %d; want 0", got)
	}
	t.Logf("round #1: PUT=%d DELETE=%d", mock.count(http.MethodPut), mock.count(http.MethodDelete))
	resources := mock.resourcesSnapshot()
	if len(resources) != 2 {
		t.Fatalf("mock resources = %d; want 2", len(resources))
	}
	for path, body := range resources {
		if !strings.HasPrefix(path, "/123/calendars/sp-sync/onelook-") || !strings.HasSuffix(path, ".ics") {
			t.Fatalf("PUT target %q is outside the onelook-* namespace", path)
		}
		if !strings.HasPrefix(uidOf(body), "onelook-") {
			t.Fatalf("PUT body UID = %q; want onelook-*", uidOf(body))
		}
		if strings.Contains(strings.ToUpper(body), "RRULE") {
			t.Fatalf("expanded occurrence must not carry RRULE:\n%s", body)
		}
		if !strings.Contains(body, "DTSTART;VALUE=DATE:") {
			t.Fatalf("all-day occurrence is not a DATE value:\n%s", body)
		}
	}
	if uids := uniqueUIDs(resources); len(uids) != 2 {
		t.Fatalf("UIDs are not unique: %+v", uids)
	}

	firstPath := "/123/calendars/sp-sync/" + store.OccurrenceUID(first.ID, "2026-12-01") + ".ics"
	firstUID := store.OccurrenceUID(first.ID, "2026-12-01")
	secondPath := "/123/calendars/sp-sync/" + store.OccurrenceUID(second.ID, "2026-12-03") + ".ics"
	if _, ok := resources[firstPath]; !ok {
		t.Fatalf("round #1 did not create %s (have %v)", firstPath, keysOf(resources))
	}
	if _, ok := resources[secondPath]; !ok {
		t.Fatalf("round #1 did not create %s (have %v)", secondPath, keysOf(resources))
	}

	// ---- rounds 2 and 3: nothing to send ----------------------------------
	for round := 2; round <= 3; round++ {
		mock.resetCounters()
		if _, err := engine.SyncOnce(ctx); err != nil {
			t.Fatalf("SyncOnce #%d: %v", round, err)
		}
		if puts := mock.count(http.MethodPut); puts != 0 {
			t.Fatalf("round #%d sent %d PUT(s); an unchanged state must send none", round, puts)
		}
		if deletes := mock.count(http.MethodDelete); deletes != 0 {
			t.Fatalf("round #%d sent %d DELETE(s); want 0", round, deletes)
		}
		after := mock.resourcesSnapshot()
		if len(after) != 2 {
			t.Fatalf("round #%d mock resources = %d; want 2 (no duplicates)", round, len(after))
		}
		if uids := uniqueUIDs(after); len(uids) != 2 {
			t.Fatalf("round #%d UIDs are not unique: %+v", round, uids)
		}
		if dirty, err := st.CountDirtyOccurrences(ctx); err != nil || dirty != 0 {
			t.Fatalf("round #%d left %d dirty occurrence(s) (err %v)", round, dirty, err)
		}
		t.Logf("round #%d: PUT=%d DELETE=%d resources=%d", round,
			mock.count(http.MethodPut), mock.count(http.MethodDelete), len(after))
	}

	// ---- one title change: exactly one PUT to the SAME resource -----------
	updated := first
	updated.Title = "月度复盘（新）"
	if _, err := st.UpdateSeries(ctx, updated); err != nil {
		t.Fatalf("UpdateSeries: %v", err)
	}
	window := recurrence.ComputeWindow(testNow(), cstZone)
	if err := st.WithTx(ctx, func(tx *sql.Tx) error {
		return recurrence.MarkWindowDirtyTx(tx, first.ID, window.StartDate, window.EndDateExclusive)
	}); err != nil {
		t.Fatalf("MarkWindowDirtyTx: %v", err)
	}

	mock.resetCounters()
	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce after rename: %v", err)
	}
	if puts := mock.count(http.MethodPut); puts != 1 {
		t.Fatalf("rename PUT count = %d; want exactly 1 (only the changed occurrence)", puts)
	}
	if deletes := mock.count(http.MethodDelete); deletes != 0 {
		t.Fatalf("rename DELETE count = %d; want 0", deletes)
	}
	renamePaths := mock.paths(http.MethodPut)
	if renamePaths[0] != firstPath {
		t.Fatalf("rename PUT went to %q; want the existing %q", renamePaths[0], firstPath)
	}
	after := mock.resourcesSnapshot()
	if len(after) != 2 {
		t.Fatalf("resources after rename = %d; a rename must not create a new resource", len(after))
	}
	if uid := uidOf(after[firstPath]); uid != firstUID {
		t.Fatalf("rename changed the UID to %q; want %q", uid, firstUID)
	}
	if !strings.Contains(after[firstPath], "SUMMARY:月度复盘（新）") {
		t.Fatalf("renamed resource does not carry the new title:\n%s", after[firstPath])
	}
	if !strings.Contains(after[firstPath], "SEQUENCE:1") {
		t.Fatalf("rename must bump SEQUENCE exactly once:\n%s", after[firstPath])
	}
	t.Logf("rename: PUT=%d target=%s resources=%d UID=%s",
		mock.count(http.MethodPut), renamePaths[0], len(after), firstUID)

	// ---- negative assertion: the fingerprint short-circuit is load-bearing
	//
	// A series save marks the window dirty even when nothing changed (PLAN 4.5).
	// The short-circuit turns those rows back into no-ops; with it disabled the
	// very same scenario re-PUTs every occurrence, so the "no extra PUT"
	// assertion above cannot pass by accident.
	t.Run("fingerprint-shortcut-is-load-bearing", func(t *testing.T) {
		withoutShortCircuit := touchedRoundPuts(t, true)
		withShortCircuit := touchedRoundPuts(t, false)
		if withShortCircuit != 0 {
			t.Fatalf("direction check: a touched but unchanged window sent %d PUT(s); want 0", withShortCircuit)
		}
		if withoutShortCircuit == 0 {
			t.Fatal("with the fingerprint short-circuit disabled the touched window must re-PUT; " +
				"otherwise the AC-5 'no extra PUT' assertion proves nothing")
		}
	})
}

// touchedRoundPuts runs one full round, then marks every occurrence dirty (as a
// series save does) and reports how many PUTs the next round sends.
func touchedRoundPuts(t *testing.T, disableShortCircuit bool) int {
	t.Helper()
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	engine.DisableFingerprintShortCircuit = disableShortCircuit
	createSeries(t, st, store.Series{Title: "月度复盘", StartDate: "2026-12-01", AllDay: true})
	createSeries(t, st, store.Series{Title: "体检", StartDate: "2026-12-03", AllDay: true})

	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce #1: %v", err)
	}
	if puts := mock.count(http.MethodPut); puts != 2 {
		t.Fatalf("round #1 PUT count = %d; want 2", puts)
	}
	if err := st.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE occurrences SET dirty = 1`)
		return err
	}); err != nil {
		t.Fatalf("mark window dirty: %v", err)
	}
	mock.resetCounters()
	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce #2: %v", err)
	}
	return mock.count(http.MethodPut)
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ------------------------------------------------------------------ AC-5b

func TestSkipDeletesRemote(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	series := seedSeries(t, st) // weekly, 12-01 and 12-08 inside the window

	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce #1: %v", err)
	}
	if puts := mock.count(http.MethodPut); puts != 2 {
		t.Fatalf("initial PUT count = %d; want 2", puts)
	}

	target := occurrenceBySlot(t, st, series.ID, "2026-12-08")
	if err := recurrence.Skip(&target, store.SkipReasonUser); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if err := st.SaveOccurrence(ctx, target); err != nil {
		t.Fatalf("SaveOccurrence: %v", err)
	}

	mock.resetCounters()
	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce after skip: %v", err)
	}
	if deletes := mock.count(http.MethodDelete); deletes != 1 {
		t.Fatalf("DELETE count after skip = %d; want exactly 1", deletes)
	}
	wantPath := "/123/calendars/sp-sync/" + target.ICloudUID + ".ics"
	if got := mock.paths(http.MethodDelete)[0]; got != wantPath {
		t.Fatalf("DELETE went to %q; want %q", got, wantPath)
	}
	if puts := mock.count(http.MethodPut); puts != 0 {
		t.Fatalf("skip round sent %d PUT(s); want 0", puts)
	}
	if n := mock.resourcesSnapshot(); len(n) != 1 {
		t.Fatalf("remote resources after skip = %d; want 1", len(n))
	}
	t.Logf("skip round: DELETE=%d target=%s resources=%d",
		mock.count(http.MethodDelete), mock.paths(http.MethodDelete)[0], len(mock.resourcesSnapshot()))

	// A skipped slot is never rebuilt, and its DELETE happens exactly once.
	for round := 0; round < 2; round++ {
		mock.resetCounters()
		if _, err := engine.SyncOnce(ctx); err != nil {
			t.Fatalf("post-skip SyncOnce #%d: %v", round, err)
		}
		if puts, deletes := mock.count(http.MethodPut), mock.count(http.MethodDelete); puts != 0 || deletes != 0 {
			t.Fatalf("post-skip round #%d sent puts=%d deletes=%d; want 0/0", round, puts, deletes)
		}
	}
	if n := len(mock.resourcesSnapshot()); n != 1 {
		t.Fatalf("the skipped occurrence was rebuilt: %d resource(s)", n)
	}
	occs, err := st.ListOccurrencesBySeries(ctx, series.ID)
	if err != nil {
		t.Fatalf("ListOccurrencesBySeries: %v", err)
	}
	if len(occs) != 2 {
		t.Fatalf("occurrence rows = %d; the skipped row must stay", len(occs))
	}
}

func TestPendingDeleteRetry(t *testing.T) {
	ctx := context.Background()

	t.Run("retry-then-success", func(t *testing.T) {
		st := openStore(t)
		mock := newMockCalDAV(t)
		engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
		series := seedSeries(t, st)

		if _, err := engine.SyncOnce(ctx); err != nil {
			t.Fatalf("SyncOnce #1: %v", err)
		}
		target := occurrenceBySlot(t, st, series.ID, "2026-12-08")
		if err := recurrence.Skip(&target, store.SkipReasonUser); err != nil {
			t.Fatalf("Skip: %v", err)
		}
		if err := st.SaveOccurrence(ctx, target); err != nil {
			t.Fatalf("SaveOccurrence: %v", err)
		}

		// The remote DELETE fails with a 5xx: it must be queued, not lost.
		mock.setStatus(0, http.StatusInternalServerError)
		res, err := engine.SyncOnce(ctx)
		if err == nil {
			t.Fatal("a failed DELETE must surface as a round error")
		}
		if res.QueuedDeletes != 1 {
			t.Fatalf("QueuedDeletes = %d; want 1", res.QueuedDeletes)
		}
		pending, err := st.ListPendingDeletes(ctx)
		if err != nil {
			t.Fatalf("ListPendingDeletes: %v", err)
		}
		if len(pending) != 1 || pending[0].ICloudUID != target.ICloudUID {
			t.Fatalf("pending_deletes = %+v; want the skipped UID", pending)
		}
		if dirty, err := st.CountDirtyOccurrences(ctx); err != nil || dirty != 0 {
			t.Fatalf("dirty after queueing = %d (err %v); the queue owns the delete now", dirty, err)
		}

		// Next round: the retry succeeds and clears the queue.
		mock.setStatus(0, 0)
		mock.resetCounters()
		if _, err := engine.SyncOnce(ctx); err != nil {
			t.Fatalf("retry SyncOnce: %v", err)
		}
		if deletes := mock.count(http.MethodDelete); deletes != 1 {
			t.Fatalf("retry DELETE count = %d; want 1", deletes)
		}
		pending, err = st.ListPendingDeletes(ctx)
		if err != nil {
			t.Fatalf("ListPendingDeletes after retry: %v", err)
		}
		if len(pending) != 0 {
			t.Fatalf("pending_deletes = %+v; want empty", pending)
		}
		if n := len(mock.resourcesSnapshot()); n != 1 {
			t.Fatalf("remote resources = %d; want 1", n)
		}
	})

	t.Run("abandoned-after-retry-budget", func(t *testing.T) {
		st := openStore(t)
		mock := newMockCalDAV(t)
		var logs []string
		var logMu sync.Mutex
		engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
		engine.Logf = func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logMu.Unlock()
		}
		series := createSeries(t, st, store.Series{Title: "一次计划", StartDate: "2026-12-01", AllDay: true})
		if _, err := engine.SyncOnce(ctx); err != nil {
			t.Fatalf("SyncOnce #1: %v", err)
		}
		target := occurrenceBySlot(t, st, series.ID, "2026-12-01")
		if err := recurrence.Skip(&target, store.SkipReasonUser); err != nil {
			t.Fatalf("Skip: %v", err)
		}
		if err := st.SaveOccurrence(ctx, target); err != nil {
			t.Fatalf("SaveOccurrence: %v", err)
		}

		mock.setStatus(0, http.StatusInternalServerError)
		var failedRounds int
		for round := 0; round < 10; round++ {
			if _, err := engine.SyncOnce(ctx); err != nil {
				failedRounds++
			}
		}
		if failedRounds < 7 {
			t.Fatalf("rounds reporting the 5xx = %d; want every retry to be reported", failedRounds)
		}
		// Initial attempt + retries until retry_count > store.MaxDeleteRetries.
		deletes := mock.count(http.MethodDelete)
		if deletes != 7 {
			t.Fatalf("DELETE attempts = %d; want 7 (1 initial + 6 retries, then the queue gives up)", deletes)
		}
		pending, err := st.ListPendingDeletes(ctx)
		if err != nil {
			t.Fatalf("ListPendingDeletes: %v", err)
		}
		if len(pending) != 1 {
			t.Fatalf("pending_deletes = %+v; the abandoned row must be kept for diagnostics", pending)
		}
		if pending[0].RetryCount <= store.MaxDeleteRetries {
			t.Fatalf("retry_count = %d; want > %d", pending[0].RetryCount, store.MaxDeleteRetries)
		}
		t.Logf("abandoned: DELETE attempts=%d retry_count=%d", deletes, pending[0].RetryCount)
		logMu.Lock()
		joined := strings.Join(logs, "\n")
		logMu.Unlock()
		if !strings.Contains(joined, "giving up") {
			t.Fatalf("no give-up log line; captured:\n%s", joined)
		}
	})
}

// ------------------------------------------------------------------- AC-6

func TestReadOnlySources(t *testing.T) {
	ctx := context.Background()

	t.Run("a-round-only-writes-the-write-calendar", func(t *testing.T) {
		st := openStore(t)
		mock := newMockCalDAV(t)
		wecomURL := mock.URL() + "/calendar/"
		workURL := mock.URL() + "/123/calendars/work/"
		spSyncURL := mock.URL() + "/123/calendars/sp-sync/"
		mock.setReport("/calendar/", map[string]string{
			"/calendar/w1.ics": allDayICS("wecom-1", "周报", "20261202"),
			"/calendar/w2.ics": timedICS("wecom-2", "站会", "20261203T020000Z", "20261203T023000Z", ""),
		})
		mock.setReport("/123/calendars/work/", map[string]string{
			"/123/calendars/work/a1.ics": timedICS("work-1", "值班", "20261201T010000Z",
				"20261201T020000Z", "FREQ=DAILY;INTERVAL=2;COUNT=5"),
		})
		registerCalendar(t, st, store.SourceWeCom, wecomURL, "企微日历", true, false)
		registerCalendar(t, st, store.SourceICloud, workURL, "work", true, false)
		write := registerCalendar(t, st, store.SourceICloud, spSyncURL, "Sp Sync", false, true)
		// A legacy SP event lives in the write calendar: Phase 2 must ignore it.
		const spPath = "/123/calendars/sp-sync/sp-update-nav-20261201.ics"
		mock.mu.Lock()
		mock.resources[spPath] = allDayICS("sp-update-nav-20261201", "更新净值", "20261201")
		mock.etags[spPath] = `"sp-legacy"`
		mock.mu.Unlock()

		engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
		engine.WriteCalendarID = write.ID
		seedSeries(t, st) // 12-01 and 12-08

		if _, err := engine.SyncOnce(ctx); err != nil {
			t.Fatalf("SyncOnce: %v", err)
		}

		// ---- the read-only calendars stay read-only -------------------------
		for _, req := range mock.requestsSnapshot() {
			switch req.Path {
			case "/calendar/", "/123/calendars/work/":
				if req.Method != caldav.MethodReport {
					t.Fatalf("read-only calendar %q received %s; only REPORT/GET/PROPFIND allowed",
						req.Path, req.Method)
				}
			}
		}

		// ---- the write calendar: href/getetag enumeration only -------------
		var enumerated, probed int
		for _, req := range mock.requestsSnapshot() {
			if req.Path != "/123/calendars/sp-sync/" &&
				!strings.HasPrefix(req.Path, "/123/calendars/sp-sync/") {
				continue
			}
			switch req.Method {
			case http.MethodPut, http.MethodDelete:
				if !strings.HasPrefix(req.Path, "/123/calendars/sp-sync/onelook-") {
					t.Fatalf("%s %q targets something other than an onelook-* resource",
						req.Method, req.Path)
				}
			case caldav.MethodPropfind:
				switch req.Depth {
				case "1":
					enumerated++
					if req.Path != "/123/calendars/sp-sync/" {
						t.Fatalf("Depth:1 enumeration went to %q; only the write calendar is listed", req.Path)
					}
					if !strings.Contains(req.Body, "getetag") {
						t.Fatalf("the read-back does not ask for getetag:\n%s", req.Body)
					}
				case "0":
					probed++
				default:
					t.Fatalf("write-calendar PROPFIND Depth = %q; only 0/1 exist", req.Depth)
				}
				if strings.Contains(req.Body, "calendar-data") {
					t.Fatalf("the read-back asked for calendar-data:\n%s", req.Body)
				}
			case caldav.MethodReport:
				t.Fatal("REPORT on Sp Sync is forbidden: OneLook never reads its events as data")
			case http.MethodGet:
				t.Fatal("GET on Sp Sync is forbidden: the read-back uses PROPFIND getetag only")
			}
		}
		if enumerated != 1 {
			t.Fatalf("Depth:1 enumerations = %d; want exactly one full listing per round", enumerated)
		}
		if probed != 0 {
			t.Fatalf("Depth:0 probes = %d; a healthy calendar needs none", probed)
		}

		if puts := mock.count(http.MethodPut); puts != 2 {
			t.Fatalf("PUT count = %d; want 2 local occurrences", puts)
		}
		for _, path := range mock.paths(http.MethodPut) {
			if !strings.HasPrefix(path, "/123/calendars/sp-sync/onelook-") {
				t.Fatalf("PUT %q escaped the write calendar namespace", path)
			}
		}
		if deletes := mock.count(http.MethodDelete); deletes != 0 {
			t.Fatalf("DELETE count = %d; nothing was skipped", deletes)
		}

		// ---- sp-* is neither written nor deleted ----------------------------
		if body, ok := mock.resourcesSnapshot()[spPath]; !ok || body == "" {
			t.Fatal("the legacy sp-* resource was touched")
		}
		for _, req := range mock.requestsSnapshot() {
			if strings.Contains(req.Path, "sp-update-nav") && req.Method != caldav.MethodPropfind {
				t.Fatalf("%s touched the legacy sp-* resource", req.Method)
			}
		}

		// ---- Sp Sync is never a cache/display source ------------------------
		if n, err := st.CountExternalEvents(ctx, write.ID); err != nil || n != 0 {
			t.Fatalf("write-calendar cache rows = %d (err %v); want 0", n, err)
		}
		// The external cache was refreshed per read-only calendar (master rows only).
		if n, err := st.CountExternalEvents(ctx, store.CalendarID(store.SourceWeCom, wecomURL)); err != nil || n != 2 {
			t.Fatalf("wecom cached rows = %d (err %v); want 2", n, err)
		}
		if n, err := st.CountExternalEvents(ctx, store.CalendarID(store.SourceICloud, workURL)); err != nil || n != 1 {
			t.Fatalf("work cached rows = %d (err %v); want 1", n, err)
		}
	})

	t.Run("legacy-sp-uid-is-rejected-before-any-request", func(t *testing.T) {
		st := openStore(t)
		mock := newMockCalDAV(t)
		engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
		series := createSeries(t, st, store.Series{Title: "一次计划", StartDate: "2026-12-01", AllDay: true})
		engine.WriteCalendarURL = "" // only the local planner runs first
		if _, err := engine.Prepare(ctx); err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		target := occurrenceBySlot(t, st, series.ID, "2026-12-01")
		target.ICloudUID = "sp-update-nav-20261201"
		target.Dirty = true
		if err := st.SaveOccurrence(ctx, target); err != nil {
			t.Fatalf("SaveOccurrence: %v", err)
		}
		engine.WriteCalendarURL = mock.URL() + "/123/calendars/sp-sync/"

		mock.resetCounters()
		if _, err := engine.SyncOnce(ctx); err == nil {
			t.Fatal("a sp-* UID must be rejected")
		}
		if n := mock.count(http.MethodPut) + mock.count(http.MethodDelete); n != 0 {
			t.Fatalf("%d write request(s) were sent for a rejected UID", n)
		}
		reloaded, err := st.GetOccurrence(ctx, target.ID)
		if err != nil {
			t.Fatalf("GetOccurrence: %v", err)
		}
		if !reloaded.Dirty {
			t.Fatal("the rejected occurrence must stay dirty for a later retry")
		}
	})

	t.Run("href-outside-the-write-calendar-is-rejected", func(t *testing.T) {
		st := openStore(t)
		mock := newMockCalDAV(t)
		engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
		series := createSeries(t, st, store.Series{Title: "一次计划", StartDate: "2026-12-01", AllDay: true})
		engine.WriteCalendarURL = ""
		if _, err := engine.Prepare(ctx); err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		target := occurrenceBySlot(t, st, series.ID, "2026-12-01")
		target.ICloudHref = mock.URL() + "/123/calendars/work/x.ics"
		syncedAt := testNow().UnixMilli()
		target.SyncedAt = &syncedAt
		if err := recurrence.Skip(&target, store.SkipReasonUser); err != nil {
			t.Fatalf("Skip: %v", err)
		}
		if err := st.SaveOccurrence(ctx, target); err != nil {
			t.Fatalf("SaveOccurrence: %v", err)
		}
		engine.WriteCalendarURL = mock.URL() + "/123/calendars/sp-sync/"

		mock.resetCounters()
		if _, err := engine.SyncOnce(ctx); err == nil {
			t.Fatal("an href outside the write calendar must be rejected")
		}
		if n := mock.count(http.MethodDelete) + mock.count(http.MethodPut); n != 0 {
			t.Fatalf("%d request(s) were sent for an out-of-bounds href", n)
		}
		pending, err := st.ListPendingDeletes(ctx)
		if err != nil {
			t.Fatalf("ListPendingDeletes: %v", err)
		}
		if len(pending) != 1 {
			t.Fatalf("pending_deletes = %+v; the rejected delete must be queued for retry", pending)
		}
	})
}

// ------------------------------------------------------------------- AC-7

// TestAuthFailureRedacted proves a 401 on the new network paths (sync round,
// LoadCalendars, TestConnection) never puts a password into a log line or the
// database, and that the redaction hook is actually wired.
func TestAuthFailureRedacted(t *testing.T) {
	const sentinel = "onlk-SENTINEL-9f3a2b7c4d"
	ctx := context.Background()

	st := openStore(t)
	// Everything answers 401: the server never accepts the credentials.
	reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(reject.Close)

	var (
		logMu sync.Mutex
		logs  []string
	)
	engine := &Engine{
		Store:            st,
		WriteCalendarURL: reject.URL + "/123/calendars/sp-sync/",
		Now:              testNow,
		HTTPClient:       reject.Client(),
		Credentials: func(context.Context, caldav.Source) (caldav.Credentials, error) {
			return caldav.Credentials{Username: "user@example.com", Password: sentinel}, nil
		},
		ProviderURL: func(context.Context, caldav.Source) (string, error) { return reject.URL, nil },
		RedactError: func(err error) error { return secret.RedactError(err, sentinel) },
		Logf: func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logMu.Unlock()
		},
	}
	registerCalendar(t, st, store.SourceICloud, reject.URL+"/123/calendars/work/", "work", true, false)
	seedSeries(t, st)

	// ---- the sync round hits 401 on the read calendar ----------------------
	if _, err := engine.SyncOnce(ctx); err == nil {
		t.Fatal("a 401 must fail the round")
	}
	if _, err := engine.LoadCalendars(ctx, caldav.SourceICloud); err == nil {
		t.Fatal("LoadCalendars must fail on 401")
	}
	check := engine.TestConnection(ctx, caldav.SourceICloud)
	if check.OK {
		t.Fatal("TestConnection must not report OK on 401")
	}
	if strings.Contains(check.Message, sentinel) {
		t.Fatal("TestConnection message leaks the password")
	}

	// ---- the DB must not hold the password --------------------------------
	assertStoreFreeOfSecret(t, st, sentinel)

	// ---- and the redaction hook is load-bearing --------------------------
	engine.Credentials = func(context.Context, caldav.Source) (caldav.Credentials, error) {
		return caldav.Credentials{}, fmt.Errorf("vault: corrupted record for %s", sentinel)
	}
	err := func() error {
		_, err := engine.LoadCalendars(ctx, caldav.SourceICloud)
		return err
	}()
	if err == nil {
		t.Fatal("the poisoned credential error must surface")
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Fatalf("LoadCalendars error leaks the password: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("LoadCalendars error was not redacted: %v", err)
	}
	check = engine.TestConnection(ctx, caldav.SourceICloud)
	if check.OK || strings.Contains(check.Message, sentinel) || !strings.Contains(check.Message, "***") {
		t.Fatalf("TestConnection message = %q; want a redacted failure", check.Message)
	}

	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if strings.Contains(joined, sentinel) {
		t.Fatalf("a log line leaks the password:\n%s", joined)
	}
	if !strings.Contains(joined, "***") {
		t.Fatalf("the redaction mask never reached the log; the test would be vacuous:\n%s", joined)
	}
	assertStoreFreeOfSecret(t, st, sentinel)
}

// assertStoreFreeOfSecret scans every text-bearing column the network paths can
// write (settings, calendars, sync_state, external_events).
func assertStoreFreeOfSecret(t *testing.T, st *store.Store, sentinel string) {
	t.Helper()
	queries := map[string]string{
		"settings":        `SELECT coalesce(key,'') || '=' || coalesce(value,'') FROM settings`,
		"calendars":       `SELECT coalesce(url,'') || coalesce(display_name,'') || coalesce(last_error,'') FROM calendars`,
		"sync_state":      `SELECT coalesce(calendar_id,'') || coalesce(last_error,'') FROM sync_state`,
		"external_events": `SELECT coalesce(uid,'') || coalesce(summary,'') || coalesce(raw_ics,'') FROM external_events`,
	}
	for table, query := range queries {
		rows, err := st.DB().Query(query)
		if err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		for rows.Next() {
			var cell string
			if err := rows.Scan(&cell); err != nil {
				_ = rows.Close()
				t.Fatalf("scan %s row: %v", table, err)
			}
			if strings.Contains(cell, sentinel) {
				_ = rows.Close()
				t.Fatalf("the password leaked into %s: %q", table, cell)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			t.Fatalf("iterate %s: %v", table, err)
		}
		_ = rows.Close()
	}
}

// ------------------------------------------------------- requirement 3 (412)

// TestConflictKeepsDirtyAndDoesNotLoop covers the 412 rule: the write client
// probes the single href once and retries once; a second conflict keeps dirty=1
// and records the error instead of looping. The only other read of the write
// calendar is the per-round Depth:1 href/getetag enumeration used by Phase 2
// deletion read-back; no REPORT and no calendar-data.
func TestConflictKeepsDirtyAndDoesNotLoop(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")
	series := createSeries(t, st, store.Series{Title: "月度复盘", StartDate: "2026-12-01", AllDay: true})

	if _, err := engine.SyncOnce(ctx); err != nil {
		t.Fatalf("initial round: %v", err)
	}
	updated := series
	updated.Title = "月度复盘（改）"
	if _, err := st.UpdateSeries(ctx, updated); err != nil {
		t.Fatalf("UpdateSeries: %v", err)
	}
	window := recurrence.ComputeWindow(testNow(), cstZone)
	if err := st.WithTx(ctx, func(tx *sql.Tx) error {
		return recurrence.MarkWindowDirtyTx(tx, series.ID, window.StartDate, window.EndDateExclusive)
	}); err != nil {
		t.Fatalf("MarkWindowDirtyTx: %v", err)
	}

	mock.mu.Lock()
	mock.putStatus = http.StatusPreconditionFailed
	mock.mu.Unlock()
	mock.resetCounters()

	res, err := engine.SyncOnce(ctx)
	if err == nil {
		t.Fatal("a persistent 412 must be reported")
	}
	if res.Failed != 1 {
		t.Fatalf("Failed = %d; want 1", res.Failed)
	}
	if puts := mock.count(http.MethodPut); puts != 2 {
		t.Fatalf("PUT count = %d; want 2 (initial + one retry, never more)", puts)
	}
	if probes := mock.countDepth(caldav.MethodPropfind, "0"); probes != 1 {
		t.Fatalf("etag probe count = %d; want exactly 1 (single href)", probes)
	}
	for _, req := range mock.requestsSnapshot() {
		switch req.Method {
		case caldav.MethodReport, http.MethodGet:
			t.Fatalf("%s on the write calendar is forbidden: the read-back uses PROPFIND only", req.Method)
		case caldav.MethodPropfind:
			switch req.Depth {
			case "0": // the 412 etag probe / 404 confirmation
			case "1": // the once-per-round read-back enumeration
				if req.Path != "/123/calendars/sp-sync/" {
					t.Fatalf("Depth:1 PROPFIND went to %q; only the write calendar may be enumerated", req.Path)
				}
				if strings.Contains(req.Body, "calendar-data") {
					t.Fatalf("the read-back must never ask for calendar-data:\n%s", req.Body)
				}
			default:
				t.Fatalf("PROPFIND Depth = %q; only 0 and 1 are allowed", req.Depth)
			}
		}
	}
	target := occurrenceBySlot(t, st, series.ID, "2026-12-01")
	if !target.Dirty {
		t.Fatal("a conflicting occurrence must stay dirty for the next round")
	}
	state, err := st.GetSyncState(ctx, WriteStateID)
	if err != nil {
		t.Fatalf("GetSyncState: %v", err)
	}
	if state.LastError == "" {
		t.Fatal("the conflict must be recorded in sync_state.last_error")
	}
}
