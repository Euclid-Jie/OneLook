package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"onelook/internal/store"
)

// decodeSeriesRequest models exactly what the Wails/JSON boundary does to the
// frontend payload: an absent key and a `null` both decode to nil, while `""`
// decodes to a pointer to the empty string. Every attribution test goes through
// it so the "旧请求缺字段" case is real and not a Go-literal shortcut.
func decodeSeriesRequest(t *testing.T, raw string) SeriesRequest {
	t.Helper()
	var req SeriesRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return req
}

// assignmentNow pins materialization inside one window.
func assignmentNow() time.Time {
	return time.Date(2026, 11, 28, 10, 30, 0, 0, time.FixedZone("Asia/Shanghai", 8*3600))
}

func mustProject(t *testing.T, app *App, name string) ProjectView {
	t.Helper()
	p, err := app.CreateProject(ProjectRequest{Name: name, Color: "#2f6fed"})
	if err != nil {
		t.Fatalf("CreateProject(%q): %v", name, err)
	}
	return p
}

func countSeriesRows(t *testing.T, app *App) int {
	t.Helper()
	var n int
	if err := app.st.DB().QueryRow(`SELECT count(*) FROM series`).Scan(&n); err != nil {
		t.Fatalf("count series: %v", err)
	}
	return n
}

const seriesBody = `"notes":"", "category":"", "rrule":"FREQ=WEEKLY;BYDAY=TU",` +
	`"startDate":"2026-11-17", "defaultTime":"", "durationMinutes":0, "allDay":true,` +
	`"timezone":"Asia/Shanghai"`

// TestProjectAssignmentSemantics is AC-P3's core rule:
//
//	create:      absent/null → 未分组, ""  → 未分组, unknown → error, no partial write
//	update:      absent/null → keep,     ""  → clear,   unknown → error, no partial write
//
// plus the persistence of the assignment across a reopen.
func TestProjectAssignmentSemantics(t *testing.T) {
	app := newBindingTestApp(t)
	app.nowFn = assignmentNow
	ctx := context.Background()

	nav := mustProject(t, app, "净值")
	if nav.ID == "" || nav.SeriesCount != 0 {
		t.Fatalf("created project = %+v", nav)
	}
	if got, err := app.ListProjects(); err != nil || len(got) != 2 || !got[1].IsUngrouped {
		t.Fatalf("ListProjects = %+v, %v; want one project + the 未分组 bucket", got, err)
	}

	// ---- create -----------------------------------------------------------
	ungrouped, err := app.CreateSeries(decodeSeriesRequest(t,
		`{"title":"缺字段的旧客户端",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("CreateSeries without projectId: %v", err)
	}
	if ungrouped.ProjectID != "" || ungrouped.ProjectName != "" {
		t.Fatalf("create without projectId = %+v; want 未分组", ungrouped)
	}
	explicitNull, err := app.CreateSeries(decodeSeriesRequest(t,
		`{"title":"显式 null","projectId":null,`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("CreateSeries with null projectId: %v", err)
	}
	if explicitNull.ProjectID != "" {
		t.Fatalf("create with null projectId = %+v; want 未分组", explicitNull)
	}
	explicitEmpty, err := app.CreateSeries(decodeSeriesRequest(t,
		`{"title":"空字符串","projectId":"",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("CreateSeries with \"\" projectId: %v", err)
	}
	if explicitEmpty.ProjectID != "" {
		t.Fatalf("create with \"\" projectId = %+v; want 未分组", explicitEmpty)
	}

	grouped, err := app.CreateSeries(decodeSeriesRequest(t,
		`{"title":"更新净值","projectId":"`+nav.ID+`",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("CreateSeries with a project: %v", err)
	}
	if grouped.ProjectID != nav.ID || grouped.ProjectName != "净值" {
		t.Fatalf("create with a project = %+v; want id %s / name 净值", grouped, nav.ID)
	}
	// The materialized occurrences inherit the project id.
	occs, err := app.st.ListOccurrencesBySeries(ctx, grouped.ID)
	if err != nil || len(occs) == 0 {
		t.Fatalf("materialized occurrences = %d, %v", len(occs), err)
	}

	// ---- create with an unknown project: error, no partial write ----------
	before := countSeriesRows(t, app)
	if _, err := app.CreateSeries(decodeSeriesRequest(t,
		`{"title":"坏项目","projectId":"missing-project",`+seriesBody+`}`)); err == nil {
		t.Fatal("create with an unknown project must fail")
	} else if !strings.Contains(err.Error(), "项目不存在") {
		t.Fatalf("error = %v; want a 项目不存在 message", err)
	}
	if after := countSeriesRows(t, app); after != before {
		t.Fatalf("failed create wrote %d series row(s)", after-before)
	}
	var orphanOccurrences int
	if err := app.st.DB().QueryRow(`SELECT count(*) FROM occurrences WHERE series_id NOT IN (SELECT id FROM series)`).
		Scan(&orphanOccurrences); err != nil {
		t.Fatalf("count orphan occurrences: %v", err)
	}
	if orphanOccurrences != 0 {
		t.Fatalf("failed create left %d orphan occurrence row(s)", orphanOccurrences)
	}

	// ---- update: absent / null keep the attribution -----------------------
	stored, err := app.GetSeries(grouped.ID)
	if err != nil {
		t.Fatalf("GetSeries: %v", err)
	}
	oldPayload := `{"title":"改名但没带项目",` + seriesBody + `}`
	kept, err := app.UpdateSeries(stored.ID, decodeSeriesRequest(t, oldPayload))
	if err != nil {
		t.Fatalf("UpdateSeries without projectId: %v", err)
	}
	if kept.Series.ProjectID != nav.ID {
		t.Fatalf("an update without projectId cleared the project: %+v", kept.Series)
	}
	nullKept, err := app.UpdateSeries(stored.ID, decodeSeriesRequest(t,
		`{"title":"null 也保持","projectId":null,`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("UpdateSeries with null projectId: %v", err)
	}
	if nullKept.Series.ProjectID != nav.ID {
		t.Fatalf("an update with projectId=null cleared the project: %+v", nullKept.Series)
	}

	// ---- update: "" clears ------------------------------------------------
	cleared, err := app.UpdateSeries(stored.ID, decodeSeriesRequest(t,
		`{"title":"清除项目","projectId":"",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("UpdateSeries with \"\": %v", err)
	}
	if cleared.Series.ProjectID != "" || cleared.Series.ProjectName != "" {
		t.Fatalf("an update with projectId=\"\" did not clear: %+v", cleared.Series)
	}
	var dbProject sql.NullString
	if err := app.st.DB().QueryRow(`SELECT project_id FROM series WHERE id = ?`, stored.ID).Scan(&dbProject); err != nil {
		t.Fatalf("read project_id: %v", err)
	}
	if dbProject.Valid {
		t.Fatalf("cleared series stored project_id = %q; want NULL", dbProject.String)
	}

	// ---- update: unknown project fails and writes nothing -----------------
	restored, err := app.UpdateSeries(stored.ID, decodeSeriesRequest(t,
		`{"title":"回到净值","projectId":"`+nav.ID+`",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("UpdateSeries back onto 净值: %v", err)
	}
	_, err = app.UpdateSeries(stored.ID, decodeSeriesRequest(t,
		`{"title":"不该保存的标题","projectId":"missing-project",`+seriesBody+`}`))
	if err == nil {
		t.Fatal("update with an unknown project must fail")
	}
	unchanged, err := app.GetSeries(stored.ID)
	if err != nil {
		t.Fatalf("GetSeries after the failed update: %v", err)
	}
	if unchanged.Title != restored.Series.Title || unchanged.ProjectID != nav.ID {
		t.Fatalf("the failed update was partially written: %+v", unchanged)
	}

	// A whitespace-only id is a client bug, not a clear request: it must not
	// silently unbind the series.
	if _, err := app.UpdateSeries(stored.ID, decodeSeriesRequest(t,
		`{"title":"空白项目","projectId":"   ",`+seriesBody+`}`)); err == nil {
		t.Fatal("a whitespace-only projectId must be rejected")
	}
	stillGrouped, err := app.GetSeries(stored.ID)
	if err != nil || stillGrouped.ProjectID != nav.ID || stillGrouped.Title != restored.Series.Title {
		t.Fatalf("a whitespace-only projectId changed the series: %+v, %v", stillGrouped, err)
	}

	// ---- archived projects still accept their series ----------------------
	archived, err := app.UpdateProject(nav.ID, ProjectRequest{Name: nav.Name, Color: nav.Color, IsArchived: true})
	if err != nil {
		t.Fatalf("archive project: %v", err)
	}
	if !archived.IsArchived {
		t.Fatalf("archived project = %+v", archived)
	}
	viaArchive, err := app.UpdateSeries(stored.ID, decodeSeriesRequest(t,
		`{"title":"归档项目下仍可编辑","projectId":"`+nav.ID+`",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("editing a series of an archived project: %v", err)
	}
	if viaArchive.Series.ProjectName != "净值" {
		t.Fatalf("archived project name lost: %+v", viaArchive.Series)
	}

	// ---- persistence across a reopen --------------------------------------
	path := app.st.Path()
	if err := app.st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	reloaded, err := reopened.GetSeries(context.Background(), stored.ID)
	if err != nil {
		t.Fatalf("GetSeries after reopen: %v", err)
	}
	if reloaded.ProjectID != nav.ID {
		t.Fatalf("project attribution lost across reopen: %+v", reloaded)
	}
	project, err := reopened.GetProject(context.Background(), nav.ID)
	if err != nil || project.Name != "净值" || !project.IsArchived {
		t.Fatalf("project lost across reopen: %+v, %v", project, err)
	}
}

// TestProjectCompatibility is AC-P3's compatibility half: GetOccurrences keeps
// its signature and every pre-existing field, external events keep no project,
// and the skipped list keeps working. The project id is additive only.
func TestProjectCompatibility(t *testing.T) {
	app := newBindingTestApp(t)
	app.nowFn = assignmentNow
	ctx := context.Background()

	// The binding signature must not have changed.
	method, ok := reflect.TypeOf(&App{}).MethodByName("GetOccurrences")
	if !ok {
		t.Fatal("App.GetOccurrences disappeared")
	}
	wantIn := []reflect.Type{
		reflect.TypeOf(&App{}), reflect.TypeOf(int64(0)), reflect.TypeOf(int64(0)),
	}
	if method.Type.NumIn() != len(wantIn) {
		t.Fatalf("GetOccurrences has %d params; want %d", method.Type.NumIn(), len(wantIn))
	}
	for i, want := range wantIn {
		if method.Type.In(i) != want {
			t.Fatalf("GetOccurrences param %d = %v; want %v", i, method.Type.In(i), want)
		}
	}
	if method.Type.NumOut() != 2 ||
		method.Type.Out(0) != reflect.TypeOf([]OccurrenceView{}) ||
		method.Type.Out(1) != reflect.TypeOf((*error)(nil)).Elem() {
		t.Fatalf("GetOccurrences returns %v %v; want []OccurrenceView, error",
			method.Type.Out(0), method.Type.Out(1))
	}

	nav := mustProject(t, app, "净值")
	grouped, err := app.CreateSeries(decodeSeriesRequest(t,
		`{"title":"更新净值","projectId":"`+nav.ID+`",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	loose, err := app.CreateSeries(decodeSeriesRequest(t, `{"title":"未分组的一次性",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("CreateSeries (ungrouped): %v", err)
	}

	// A read-only external calendar event in the same window.
	loc := time.FixedZone("CST", 8*3600)
	extStart := time.Date(2026, 12, 1, 15, 0, 0, 0, loc).UnixMilli()
	extEnd := extStart + 30*60*1000
	cal := store.Calendar{ID: "cal-wecom", Source: store.SourceWeCom, URL: "https://caldav.wecom.work/x/",
		DisplayName: "企业微信", IsRead: true}
	if err := app.st.UpsertCalendar(ctx, cal); err != nil {
		t.Fatalf("UpsertCalendar: %v", err)
	}
	if err := app.st.WithTx(ctx, func(tx *sql.Tx) error {
		return store.UpsertExternalEventTx(tx, store.ExternalEvent{
			CalendarID: cal.ID, UID: "ext-1", Summary: "外部会议",
			StartMS: &extStart, EndMS: &extEnd, FetchedAt: 1,
		})
	}); err != nil {
		t.Fatalf("seed external event: %v", err)
	}

	startMS := time.Date(2026, 11, 30, 0, 0, 0, 0, loc).UnixMilli()
	endMS := time.Date(2026, 12, 14, 0, 0, 0, 0, loc).UnixMilli()
	views, err := app.GetOccurrences(startMS, endMS)
	if err != nil {
		t.Fatalf("GetOccurrences: %v", err)
	}

	// The pre-existing fields are all still populated for a local row.
	var (
		localGrouped, localLoose, external *OccurrenceView
	)
	for i := range views {
		v := &views[i]
		switch {
		case v.Source == "local" && v.SeriesID == grouped.ID:
			localGrouped = v
		case v.Source == "local" && v.SeriesID == loose.ID:
			localLoose = v
		case v.Source != "local":
			external = v
		}
	}
	if localGrouped == nil || localLoose == nil || external == nil {
		t.Fatalf("GetOccurrences is missing rows: grouped=%v loose=%v external=%v", localGrouped, localLoose, external)
	}
	if localGrouped.ProjectID != nav.ID {
		t.Fatalf("grouped occurrence projectId = %q; want %q", localGrouped.ProjectID, nav.ID)
	}
	if localLoose.ProjectID != "" {
		t.Fatalf("ungrouped occurrence projectId = %q; want \"\"", localLoose.ProjectID)
	}
	if external.ProjectID != "" || !external.ReadOnly {
		t.Fatalf("external occurrence = %+v; want no project and read-only", external)
	}
	for _, field := range []string{
		"ID", "SeriesID", "Title", "SlotDate", "StartMS", "EndMS", "AllDay", "Status",
		"Source", "ReadOnly", "DefaultStartMS", "DefaultEndMS", "ProjectID",
	} {
		if _, ok := reflect.TypeOf(OccurrenceView{}).FieldByName(field); !ok {
			t.Errorf("OccurrenceView lost the %s field", field)
		}
	}
	// ...and the JSON names the old frontend already reads are untouched.
	viewType := reflect.TypeOf(OccurrenceView{})
	for field, tag := range map[string]string{
		"StartMS": "startMs", "EndMS": "endMs", "SlotDate": "slotDate",
		"DefaultStartMS": "defaultStartMs", "SeriesID": "seriesId", "ProjectID": "projectId",
	} {
		f, _ := viewType.FieldByName(field)
		if f.Tag.Get("json") != tag {
			t.Errorf("OccurrenceView.%s json tag = %q; want %q", field, f.Tag.Get("json"), tag)
		}
	}

	// A skipped row stays out of GetOccurrences and shows up in the skipped list.
	if err := app.SkipOccurrence(localGrouped.ID); err != nil {
		t.Fatalf("SkipOccurrence: %v", err)
	}
	afterSkip, err := app.GetOccurrences(startMS, endMS)
	if err != nil {
		t.Fatalf("GetOccurrences after skip: %v", err)
	}
	for _, v := range afterSkip {
		if v.ID == localGrouped.ID {
			t.Fatal("a skipped occurrence came back through GetOccurrences")
		}
	}
	skipped, err := app.GetSkippedOccurrences(startMS, endMS)
	if err != nil {
		t.Fatalf("GetSkippedOccurrences: %v", err)
	}
	found := false
	for _, v := range skipped {
		if v.ID == localGrouped.ID {
			found = true
			if v.ProjectID != nav.ID {
				t.Fatalf("skipped occurrence projectId = %q; want %q", v.ProjectID, nav.ID)
			}
		}
	}
	if !found {
		t.Fatal("the skipped occurrence is missing from the skipped list")
	}
}

// TestProjectImport is AC-P3's import rule: ImportSPRules never creates or
// guesses a project, and the imported series stay 未分组.
func TestProjectImport(t *testing.T) {
	app := newBindingTestApp(t)
	app.nowFn = importNow
	ctx := context.Background()

	// An existing project must not attract the import.
	existing := mustProject(t, app, "净值")

	result, err := app.ImportSPRules()
	if err != nil {
		t.Fatalf("ImportSPRules: %v", err)
	}
	if result.Created != 3 {
		t.Fatalf("import = %+v; want 3 created", result)
	}
	projects, err := app.ListProjects()
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	// Only the project created above plus the 未分组 bucket.
	if len(projects) != 2 {
		t.Fatalf("projects after import = %+v; the import must not create projects", projects)
	}
	if projects[1].SeriesCount != 3 {
		t.Fatalf("未分组 count = %d; want 3 imported series", projects[1].SeriesCount)
	}
	if projects[0].ID != existing.ID || projects[0].SeriesCount != 0 {
		t.Fatalf("existing project = %+v; want 0 series", projects[0])
	}
	series, err := app.st.ListSeries(ctx)
	if err != nil {
		t.Fatalf("ListSeries: %v", err)
	}
	for _, s := range series {
		if s.ProjectID != "" {
			t.Fatalf("imported series %q was put into project %q", s.Title, s.ProjectID)
		}
		if s.Category != "" {
			t.Fatalf("imported series %q has category %q; the import must not guess one", s.Title, s.Category)
		}
	}
}

// TestProjectBoundaries is AC-P5 on the Go side: empty/blank/unknown input is
// rejected explicitly, duplicate names are allowed (documented), a project
// delete only unbinds, and a malformed project view request never deletes data.
func TestProjectBoundaries(t *testing.T) {
	app := newBindingTestApp(t)
	app.nowFn = assignmentNow
	ctx := context.Background()

	// Empty list.
	empty, err := app.ListProjects()
	if err != nil {
		t.Fatalf("ListProjects on an empty store: %v", err)
	}
	if len(empty) != 1 || !empty[0].IsUngrouped || empty[0].SeriesCount != 0 {
		t.Fatalf("empty store projects = %+v; want a single empty 未分组 bucket", empty)
	}

	// Blank / oversized / bad colour names are rejected.
	for _, req := range []ProjectRequest{
		{Name: ""},
		{Name: "   "},
		{Name: strings.Repeat("长", 61)},
		{Name: "颜色坏了", Color: "blue"},
		{Name: "颜色坏了", Color: "#12345"},
	} {
		if _, err := app.CreateProject(req); err == nil {
			t.Fatalf("CreateProject(%+v) must be rejected", req)
		}
	}
	if rows, err := app.ListProjects(); err != nil || len(rows) != 1 {
		t.Fatalf("rejected creates left rows behind: %+v, %v", rows, err)
	}

	// Duplicate names are allowed; the ids differ (documented contract).
	one := mustProject(t, app, "净值")
	two := mustProject(t, app, "净值")
	if one.ID == two.ID || one.Name != two.Name {
		t.Fatalf("duplicate names must be two distinct projects: %+v %+v", one, two)
	}

	// Blank / unknown ids are rejected on update and delete.
	if _, err := app.UpdateProject("", ProjectRequest{Name: "x"}); err == nil {
		t.Fatal("UpdateProject(\"\") must be rejected")
	}
	if _, err := app.UpdateProject("missing", ProjectRequest{Name: "x"}); err == nil {
		t.Fatal("UpdateProject(missing) must be rejected")
	}
	if err := app.DeleteProject("  "); err == nil {
		t.Fatal("DeleteProject(\"  \") must be rejected")
	}
	if err := app.DeleteProject("missing"); err == nil {
		t.Fatal("DeleteProject(missing) must be rejected")
	}

	// Deleting a project keeps the series and the occurrences, and the view
	// afterwards shows them under 未分组.
	grouped, err := app.CreateSeries(decodeSeriesRequest(t,
		`{"title":"更新净值","projectId":"`+one.ID+`",`+seriesBody+`}`))
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	occs, err := app.st.ListOccurrencesBySeries(ctx, grouped.ID)
	if err != nil || len(occs) == 0 {
		t.Fatalf("materialized occurrences = %d, %v", len(occs), err)
	}
	beforeUID := occs[0].ICloudUID
	if err := app.DeleteProject(one.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	kept, err := app.GetSeries(grouped.ID)
	if err != nil {
		t.Fatalf("the series was deleted with its project: %v", err)
	}
	if kept.ProjectID != "" || kept.Title != "更新净值" {
		t.Fatalf("series after DeleteProject = %+v; want ungrouped and unchanged", kept)
	}
	after, err := app.st.ListOccurrencesBySeries(ctx, grouped.ID)
	if err != nil || len(after) != len(occs) {
		t.Fatalf("occurrences after DeleteProject = %d, %v; want %d", len(after), err, len(occs))
	}
	if after[0].ID != occs[0].ID || after[0].ICloudUID != beforeUID || after[0].Status != occs[0].Status {
		t.Fatalf("occurrence changed by DeleteProject:\nbefore %+v\nafter  %+v", occs[0], after[0])
	}
	var pending int
	if err := app.st.DB().QueryRow(`SELECT count(*) FROM pending_deletes`).Scan(&pending); err != nil {
		t.Fatalf("count pending_deletes: %v", err)
	}
	if pending != 0 {
		t.Fatalf("DeleteProject queued %d remote delete(s); it must only unbind", pending)
	}
	rows, err := app.ListProjects()
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	// The deleted project is gone, the same-named one stays, and 未分组 now holds
	// the unbound series.
	if len(rows) != 2 {
		t.Fatalf("projects after delete = %+v; want 1 name + ungrouped", rows)
	}
	if rows[0].ID != two.ID || rows[0].SeriesCount != 0 {
		t.Fatalf("surviving project = %+v", rows[0])
	}
	if !rows[1].IsUngrouped || rows[1].SeriesCount != 1 {
		t.Fatalf("未分组 bucket after delete = %+v; want 1 series", rows[1])
	}
}

// TestProjectBindingSurface pins the additive Wails surface of the feature.
func TestProjectBindingSurface(t *testing.T) {
	errType := reflect.TypeOf((*error)(nil)).Elem()
	want := map[string]struct {
		params  []reflect.Type
		returns []reflect.Type
	}{
		"ListProjects": {
			params:  nil,
			returns: []reflect.Type{reflect.TypeOf([]ProjectView{}), errType},
		},
		"CreateProject": {
			params:  []reflect.Type{reflect.TypeOf(ProjectRequest{})},
			returns: []reflect.Type{reflect.TypeOf(ProjectView{}), errType},
		},
		"UpdateProject": {
			params:  []reflect.Type{reflect.TypeOf(""), reflect.TypeOf(ProjectRequest{})},
			returns: []reflect.Type{reflect.TypeOf(ProjectView{}), errType},
		},
		"DeleteProject": {
			params:  []reflect.Type{reflect.TypeOf("")},
			returns: []reflect.Type{errType},
		},
	}
	app := reflect.TypeOf(&App{})
	for name, shape := range want {
		method, ok := app.MethodByName(name)
		if !ok {
			t.Errorf("App is missing the binding %s", name)
			continue
		}
		mt := method.Type
		gotParams := make([]reflect.Type, 0, mt.NumIn()-1)
		for i := 1; i < mt.NumIn(); i++ {
			gotParams = append(gotParams, mt.In(i))
		}
		if !sameTypes(gotParams, shape.params) {
			t.Errorf("%s params = %v; want %v", name, gotParams, shape.params)
		}
		gotReturns := make([]reflect.Type, 0, mt.NumOut())
		for i := 0; i < mt.NumOut(); i++ {
			gotReturns = append(gotReturns, mt.Out(i))
		}
		if !sameTypes(gotReturns, shape.returns) {
			t.Errorf("%s returns = %v; want %v", name, gotReturns, shape.returns)
		}
		for i := 0; i < mt.NumIn(); i++ {
			if !wailsBindable(mt.In(i)) {
				t.Errorf("%s argument %d (%v) is not Wails-bindable", name, i, mt.In(i))
			}
		}
	}

	// SeriesRequest/SeriesView carry the optional attribution and the resolved
	// name; OccurrenceView carries the id only (GetOccurrences is unchanged).
	req, _ := reflect.TypeOf(SeriesRequest{}).FieldByName("ProjectID")
	if req.Type != reflect.TypeOf((*string)(nil)) {
		t.Fatalf("SeriesRequest.ProjectID = %v; want *string so absent/null keep the project", req.Type)
	}
	if req.Tag.Get("json") != "projectId,omitempty" {
		t.Fatalf("SeriesRequest.ProjectID json tag = %q", req.Tag.Get("json"))
	}
	for _, field := range []string{"ProjectID", "ProjectName"} {
		if _, ok := reflect.TypeOf(SeriesView{}).FieldByName(field); !ok {
			t.Errorf("SeriesView is missing %s", field)
		}
	}
	if _, ok := reflect.TypeOf(ProjectView{}).FieldByName("SeriesCount"); !ok {
		t.Error("ProjectView is missing SeriesCount")
	}
}
