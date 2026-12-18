package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"onelook/internal/apiconfig"
	"onelook/internal/store"
)

// newTestLocalAPI starts the loopback API on an ephemeral port for one test App.
func newTestLocalAPI(t *testing.T, app *App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	api := &localAPI{app: app, ln: ln, port: ln.Addr().(*net.TCPAddr).Port}
	api.srv = &http.Server{Handler: api.routes()}
	go func() { _ = api.srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = api.srv.Close()
		_ = ln.Close()
	})
	return "http://127.0.0.1:" + strconv.Itoa(api.port)
}

// apiDo performs one request against the loopback API. A non-nil body is sent
// as application/json (the content type the guard requires for writes).
func apiDo(t *testing.T, method, target string, body any) (int, []byte) {
	t.Helper()
	return apiDoRaw(t, method, target, body, true)
}

func apiDoRaw(t *testing.T, method, target string, body any, jsonContentType bool) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if jsonContentType && method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, raw
}

func mustStatus(t *testing.T, got, want int, raw []byte) {
	t.Helper()
	if got != want {
		t.Fatalf("status = %d, want %d; body=%s", got, want, string(raw))
	}
}

type occurrenceResp struct {
	ID             string `json:"id"`
	SeriesID       string `json:"seriesId"`
	Title          string `json:"title"`
	SlotDate       string `json:"slotDate"`
	Start          string `json:"start"`
	End            string `json:"end"`
	AllDay         bool   `json:"allDay"`
	Status         string `json:"status"`
	Source         string `json:"source"`
	ReadOnly       bool   `json:"readOnly"`
	DefaultStartMS int64  `json:"defaultStartMs"`
	DefaultEndMS   int64  `json:"defaultEndMs"`
}

func todayLocal(t *testing.T) time.Time {
	t.Helper()
	loc := shanghai(t)
	now := time.Now().In(loc)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
}

func TestAPISeriesAndOccurrenceLifecycle(t *testing.T) {
	app := newBindingTestApp(t)
	base := newTestLocalAPI(t, app)
	day := todayLocal(t)

	// health
	status, raw := apiDo(t, "GET", base+"/api/v1/health", nil)
	mustStatus(t, status, http.StatusOK, raw)
	var health struct {
		OK  bool   `json:"ok"`
		App string `json:"app"`
	}
	if err := json.Unmarshal(raw, &health); err != nil || !health.OK || health.App != "OneLook" {
		t.Fatalf("unexpected health: %s", raw)
	}

	// create a 3-day daily series (inside the materialization window)
	create := map[string]any{
		"title":           "站会",
		"notes":           "每日同步",
		"startDate":       day.Format("2006-01-02"),
		"defaultTime":     "09:00",
		"durationMinutes": 45,
		"rrule":           "FREQ=DAILY;COUNT=3",
		"allDay":          false,
		"timezone":        "Asia/Shanghai",
	}
	status, raw = apiDo(t, "POST", base+"/api/v1/series", create)
	mustStatus(t, status, http.StatusCreated, raw)
	var created struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		RRule   string `json:"rrule"`
		Preview []struct {
			Status string `json:"status"`
			Start  string `json:"start"`
		} `json:"preview"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode created: %v (%s)", err, raw)
	}
	if created.ID == "" || created.Title != "站会" || created.RRule != "FREQ=DAILY;COUNT=3" {
		t.Fatalf("unexpected created series: %s", raw)
	}
	if len(created.Preview) != 3 || created.Preview[0].Start != day.Format("2006-01-02")+" 09:00" {
		t.Fatalf("unexpected preview: %s", raw)
	}

	// list returns the full definition
	status, raw = apiDo(t, "GET", base+"/api/v1/series", nil)
	mustStatus(t, status, http.StatusOK, raw)
	var list []struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		RRule   string `json:"rrule"`
		Preview []any  `json:"preview"`
	}
	if err := json.Unmarshal(raw, &list); err != nil || len(list) != 1 || list[0].Title != "站会" {
		t.Fatalf("unexpected series list: %s", raw)
	}

	// partial update: only the title changes, the rule and time survive
	status, raw = apiDo(t, "PATCH", base+"/api/v1/series/"+created.ID, map[string]any{"title": "站会（改）"})
	mustStatus(t, status, http.StatusOK, raw)
	var updated struct {
		Series struct {
			Title       string `json:"title"`
			RRule       string `json:"rrule"`
			DefaultTime string `json:"defaultTime"`
		} `json:"series"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode update: %v (%s)", err, raw)
	}
	if updated.Series.Title != "站会（改）" || updated.Series.RRule != "FREQ=DAILY;COUNT=3" || updated.Series.DefaultTime != "09:00" {
		t.Fatalf("patch did not merge: %s", raw)
	}
	if updated.Warnings == nil {
		t.Fatalf("warnings must be an array, got null: %s", raw)
	}

	// occurrences of the next 3 days
	startParam := day.Format("2006-01-02")
	endParam := day.AddDate(0, 0, 3).Format("2006-01-02")
	status, raw = apiDo(t, "GET", base+"/api/v1/occurrences?start="+startParam+"&end="+endParam, nil)
	mustStatus(t, status, http.StatusOK, raw)
	var occs []occurrenceResp
	if err := json.Unmarshal(raw, &occs); err != nil {
		t.Fatalf("decode occurrences: %v (%s)", err, raw)
	}
	if len(occs) != 3 {
		t.Fatalf("want 3 occurrences, got %d: %s", len(occs), raw)
	}
	first := occs[0]
	if first.Title != "站会（改）" || first.Source != "local" || first.ReadOnly || first.Start != startParam+" 09:00" {
		t.Fatalf("unexpected first occurrence: %+v", first)
	}

	// move one occurrence to 11:00-12:00
	status, raw = apiDo(t, "PATCH", base+"/api/v1/occurrences/"+first.ID, map[string]any{
		"start": startParam + " 11:00",
		"end":   startParam + " 12:00",
	})
	mustStatus(t, status, http.StatusOK, raw)
	var moved occurrenceResp
	if err := json.Unmarshal(raw, &moved); err != nil {
		t.Fatalf("decode move: %v (%s)", err, raw)
	}
	if moved.Status != "overridden" || moved.Start != startParam+" 11:00" || moved.End != startParam+" 12:00" {
		t.Fatalf("unexpected moved occurrence: %+v", moved)
	}

	// skip hides it from the week list but shows it in the skipped list
	status, raw = apiDo(t, "POST", base+"/api/v1/occurrences/"+first.ID+"/skip", nil)
	mustStatus(t, status, http.StatusOK, raw)
	status, raw = apiDo(t, "GET", base+"/api/v1/occurrences?start="+startParam+"&end="+endParam, nil)
	mustStatus(t, status, http.StatusOK, raw)
	var afterSkip []occurrenceResp
	if err := json.Unmarshal(raw, &afterSkip); err != nil || len(afterSkip) != 2 {
		t.Fatalf("skipped occurrence should be hidden: %s", raw)
	}
	status, raw = apiDo(t, "GET", base+"/api/v1/skipped-occurrences?start="+startParam+"&end="+endParam, nil)
	mustStatus(t, status, http.StatusOK, raw)
	var skipped []occurrenceResp
	if err := json.Unmarshal(raw, &skipped); err != nil || len(skipped) != 1 || skipped[0].ID != first.ID {
		t.Fatalf("unexpected skipped list: %s", raw)
	}

	// restore keeps the override; reset drops it back to the series default
	status, raw = apiDo(t, "POST", base+"/api/v1/occurrences/"+first.ID+"/restore", nil)
	mustStatus(t, status, http.StatusOK, raw)
	var restored occurrenceResp
	if err := json.Unmarshal(raw, &restored); err != nil || restored.Status != "overridden" || restored.Start != startParam+" 11:00" {
		t.Fatalf("unexpected restore: %s", raw)
	}
	status, raw = apiDo(t, "POST", base+"/api/v1/occurrences/"+first.ID+"/reset", nil)
	mustStatus(t, status, http.StatusOK, raw)
	var reset occurrenceResp
	if err := json.Unmarshal(raw, &reset); err != nil {
		t.Fatalf("decode reset: %v (%s)", err, raw)
	}
	if reset.Status != "active" || reset.Start != formatAPILocalTime(reset.DefaultStartMS) {
		t.Fatalf("unexpected reset: %+v", reset)
	}

	// delete the series; a second read is 404
	status, raw = apiDo(t, "DELETE", base+"/api/v1/series/"+created.ID, nil)
	mustStatus(t, status, http.StatusOK, raw)
	status, raw = apiDo(t, "GET", base+"/api/v1/series/"+created.ID, nil)
	mustStatus(t, status, http.StatusNotFound, raw)
	status, raw = apiDo(t, "DELETE", base+"/api/v1/series/"+created.ID, nil)
	mustStatus(t, status, http.StatusNotFound, raw)
}

func TestAPIOccurrenceAllDayMoveAndFilters(t *testing.T) {
	app := newBindingTestApp(t)
	base := newTestLocalAPI(t, app)
	day := todayLocal(t)

	// all-day one-off plan
	status, raw := apiDo(t, "POST", base+"/api/v1/series", map[string]any{
		"title":     "出差",
		"startDate": day.Format("2006-01-02"),
		"allDay":    true,
		"rrule":     "",
	})
	mustStatus(t, status, http.StatusCreated, raw)
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" {
		t.Fatalf("decode created: %v (%s)", err, raw)
	}

	startParam := day.Format("2006-01-02")
	endParam := day.AddDate(0, 0, 2).Format("2006-01-02")
	status, raw = apiDo(t, "GET", base+"/api/v1/occurrences?start="+startParam+"&end="+endParam, nil)
	mustStatus(t, status, http.StatusOK, raw)
	var occs []occurrenceResp
	if err := json.Unmarshal(raw, &occs); err != nil || len(occs) != 1 {
		t.Fatalf("unexpected occurrences: %s", raw)
	}
	if !occs[0].AllDay || occs[0].Start != startParam+" 00:00" || occs[0].End != day.AddDate(0, 0, 1).Format("2006-01-02")+" 00:00" {
		t.Fatalf("unexpected all-day occurrence: %+v", occs[0])
	}

	// all-day move with only a start: spans one whole day (tomorrow)
	tomorrow := day.AddDate(0, 0, 1)
	status, raw = apiDo(t, "PATCH", base+"/api/v1/occurrences/"+occs[0].ID, map[string]any{
		"start":  tomorrow.Format("2006-01-02"),
		"allDay": true,
	})
	mustStatus(t, status, http.StatusOK, raw)
	var moved occurrenceResp
	if err := json.Unmarshal(raw, &moved); err != nil {
		t.Fatalf("decode move: %v (%s)", err, raw)
	}
	if moved.Status != "overridden" || !moved.AllDay ||
		moved.Start != tomorrow.Format("2006-01-02")+" 00:00" ||
		moved.End != tomorrow.AddDate(0, 0, 1).Format("2006-01-02")+" 00:00" {
		t.Fatalf("unexpected all-day move: %+v", moved)
	}

	// q filter and source filter
	status, raw = apiDo(t, "GET", base+"/api/v1/occurrences?startMs=abc", nil)
	mustStatus(t, status, http.StatusBadRequest, raw)
	rangeStart := tomorrow.Add(-24 * time.Hour).UnixMilli()
	rangeEnd := tomorrow.Add(48 * time.Hour).UnixMilli()
	status, raw = apiDo(t, "GET", base+"/api/v1/occurrences?source=local&q=出差&startMs="+strconv.FormatInt(rangeStart, 10)+"&endMs="+strconv.FormatInt(rangeEnd, 10), nil)
	mustStatus(t, status, http.StatusOK, raw)
	var filtered []occurrenceResp
	if err := json.Unmarshal(raw, &filtered); err != nil || len(filtered) != 1 || filtered[0].ID != moved.ID {
		t.Fatalf("unexpected filtered occurrences: %s", raw)
	}
	status, raw = apiDo(t, "GET", base+"/api/v1/occurrences?q=出差&source=external", nil)
	mustStatus(t, status, http.StatusOK, raw)
	var external []occurrenceResp
	if err := json.Unmarshal(raw, &external); err != nil || len(external) != 0 {
		t.Fatalf("external filter should be empty: %s", raw)
	}
}

func TestAPIProjectsAndSeriesAttribution(t *testing.T) {
	app := newBindingTestApp(t)
	base := newTestLocalAPI(t, app)
	day := todayLocal(t)

	status, raw := apiDo(t, "POST", base+"/api/v1/projects", map[string]any{"name": "工作", "color": "#3366ff"})
	mustStatus(t, status, http.StatusCreated, raw)
	var project struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Color      string `json:"color"`
		IsArchived bool   `json:"isArchived"`
	}
	if err := json.Unmarshal(raw, &project); err != nil || project.ID == "" {
		t.Fatalf("decode project: %v (%s)", err, raw)
	}

	status, raw = apiDo(t, "PATCH", base+"/api/v1/projects/"+project.ID, map[string]any{"isArchived": true})
	mustStatus(t, status, http.StatusOK, raw)
	var archived struct {
		IsArchived  bool `json:"isArchived"`
		Name        string `json:"name"`
		SeriesCount int  `json:"seriesCount"`
	}
	if err := json.Unmarshal(raw, &archived); err != nil || !archived.IsArchived || archived.Name != "工作" {
		t.Fatalf("unexpected archive patch: %s", raw)
	}

	// series filed under the project
	status, raw = apiDo(t, "POST", base+"/api/v1/series", map[string]any{
		"title":       "写周报",
		"startDate":   day.Format("2006-01-02"),
		"defaultTime": "17:00",
		"projectId":   project.ID,
	})
	mustStatus(t, status, http.StatusCreated, raw)
	var series struct {
		ID          string `json:"id"`
		ProjectID   string `json:"projectId"`
		ProjectName string `json:"projectName"`
	}
	if err := json.Unmarshal(raw, &series); err != nil || series.ProjectID != project.ID || series.ProjectName != "工作" {
		t.Fatalf("unexpected series: %v (%s)", err, raw)
	}

	// unknown project id fails the whole create (404: the project does not exist)
	status, raw = apiDo(t, "POST", base+"/api/v1/series", map[string]any{
		"title": "坏归属", "startDate": day.Format("2006-01-02"), "defaultTime": "08:00", "projectId": "nope",
	})
	mustStatus(t, status, http.StatusNotFound, raw)

	// clearing the project with an empty string
	status, raw = apiDo(t, "PATCH", base+"/api/v1/series/"+series.ID, map[string]any{"projectId": ""})
	mustStatus(t, status, http.StatusOK, raw)
	var cleared struct {
		Series struct {
			ProjectID   string `json:"projectId"`
			ProjectName string `json:"projectName"`
		} `json:"series"`
	}
	if err := json.Unmarshal(raw, &cleared); err != nil || cleared.Series.ProjectID != "" {
		t.Fatalf("projectId should be cleared: %s", raw)
	}

	// deleting the project leaves the series in 未分组
	status, raw = apiDo(t, "DELETE", base+"/api/v1/projects/"+project.ID, nil)
	mustStatus(t, status, http.StatusOK, raw)
	status, raw = apiDo(t, "GET", base+"/api/v1/series/"+series.ID, nil)
	mustStatus(t, status, http.StatusOK, raw)
	status, raw = apiDo(t, "PATCH", base+"/api/v1/projects/"+project.ID, map[string]any{"name": "x"})
	mustStatus(t, status, http.StatusNotFound, raw)
	status, raw = apiDo(t, "DELETE", base+"/api/v1/projects/"+project.ID, nil)
	mustStatus(t, status, http.StatusNotFound, raw)
}

func TestAPIGuardsAndValidation(t *testing.T) {
	app := newBindingTestApp(t)
	base := newTestLocalAPI(t, app)
	day := todayLocal(t)

	// DNS-rebinding style Host header is refused before routing
	req, err := http.NewRequest("GET", base+"/api/v1/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad host status = %d, want 403", resp.StatusCode)
	}

	// writes require application/json (browsers cannot send it cross-origin
	// without a preflight this server never answers)
	status, raw := apiDoRaw(t, "POST", base+"/api/v1/series", map[string]any{"title": "x"}, false)
	mustStatus(t, status, http.StatusUnsupportedMediaType, raw)

	// malformed JSON and unknown fields are 400
	req, _ = http.NewRequest("POST", base+"/api/v1/series", strings.NewReader("{not json"))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	mustStatus(t, resp.StatusCode, http.StatusBadRequest, raw)

	status, raw = apiDo(t, "POST", base+"/api/v1/series", map[string]any{"title": "x", "bogus": 1})
	mustStatus(t, status, http.StatusBadRequest, raw)

	// validation errors from the App surface are 400 with the App message
	status, raw = apiDo(t, "POST", base+"/api/v1/series", map[string]any{
		"title": "", "startDate": day.Format("2006-01-02"), "defaultTime": "09:00",
	})
	mustStatus(t, status, http.StatusBadRequest, raw)
	if !strings.Contains(string(raw), "标题不能为空") {
		t.Fatalf("expected App validation message, got %s", raw)
	}
	status, raw = apiDo(t, "POST", base+"/api/v1/series", map[string]any{
		"title": "坏规则", "startDate": day.Format("2006-01-02"), "defaultTime": "09:00", "rrule": "FREQ=NOPE",
	})
	mustStatus(t, status, http.StatusBadRequest, raw)

	// missing ids are 404
	status, raw = apiDo(t, "PATCH", base+"/api/v1/series/nope", map[string]any{"title": "x"})
	mustStatus(t, status, http.StatusNotFound, raw)
	status, raw = apiDo(t, "PATCH", base+"/api/v1/occurrences/nope", map[string]any{"start": day.Format("2006-01-02 10:00"), "end": day.Format("2006-01-02 11:00")})
	mustStatus(t, status, http.StatusNotFound, raw)
	status, raw = apiDo(t, "POST", base+"/api/v1/occurrences/nope/skip", nil)
	mustStatus(t, status, http.StatusNotFound, raw)

	// occurrence list range validation
	status, raw = apiDo(t, "GET", base+"/api/v1/occurrences?start=bad", nil)
	mustStatus(t, status, http.StatusBadRequest, raw)
	status, raw = apiDo(t, "GET", base+"/api/v1/occurrences?start=2026-12-08&end=2026-12-01", nil)
	mustStatus(t, status, http.StatusBadRequest, raw)

	// sync status works without an engine; triggering a round without a store
	// engine is a 503 (not a crash)
	status, raw = apiDo(t, "GET", base+"/api/v1/sync", nil)
	mustStatus(t, status, http.StatusOK, raw)
	var syncStatus struct {
		State          string   `json:"state"`
		PendingChanges int      `json:"pendingChanges"`
		Warnings       []string `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &syncStatus); err != nil || syncStatus.Warnings == nil {
		t.Fatalf("unexpected sync status: %s", raw)
	}
	status, raw = apiDo(t, "POST", base+"/api/v1/sync", nil)
	mustStatus(t, status, http.StatusServiceUnavailable, raw)
}

func TestAPICalendarsRedactSubscriptionURL(t *testing.T) {
	app := newBindingTestApp(t)
	base := newTestLocalAPI(t, app)
	err := app.st.UpsertCalendar(t.Context(), store.Calendar{
		ID:          store.CalendarID(store.SourceICS, "https://example.com/feed.ics?token=secret"),
		Source:      store.SourceICS,
		URL:         "https://example.com/feed.ics?token=secret",
		DisplayName: "节假日",
		IsRead:      true,
	})
	if err != nil {
		t.Fatalf("UpsertCalendar: %v", err)
	}
	status, raw := apiDo(t, "GET", base+"/api/v1/calendars", nil)
	mustStatus(t, status, http.StatusOK, raw)
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("calendar URL must be redacted: %s", raw)
	}
	var cals []struct {
		URL  string `json:"url"`
		Name string `json:"displayName"`
	}
	if err := json.Unmarshal(raw, &cals); err != nil || len(cals) != 1 || cals[0].URL != "https://example.com/feed.ics" {
		t.Fatalf("unexpected calendars: %s", raw)
	}
}

func TestAPIServerPublishesRuntimeFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ONELOOK_DATA_DIR", dir)
	t.Setenv("ONELOOK_API_PORT", "0")
	app := newBindingTestApp(t)
	if err := app.startAPIServer(); err != nil {
		t.Fatalf("startAPIServer: %v", err)
	}
	info, err := apiconfig.ReadRuntime()
	if err != nil {
		t.Fatalf("ReadRuntime: %v", err)
	}
	if info.Port <= 0 {
		t.Fatalf("runtime port = %d", info.Port)
	}
	status, raw := apiDo(t, "GET", "http://127.0.0.1:"+strconv.Itoa(info.Port)+"/api/v1/health", nil)
	mustStatus(t, status, http.StatusOK, raw)
	app.stopAPIServer()
	if _, err := apiconfig.ReadRuntime(); err == nil {
		t.Fatal("runtime file should be removed on stop")
	}
}
