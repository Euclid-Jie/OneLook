package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"onelook/internal/netguard"
	"onelook/internal/recurrence"
	"onelook/internal/store"
)

// ------------------------------------------------------------- API DTO shapes

// apiOccurrenceView adds human-readable local start/end ("YYYY-MM-DD HH:MM")
// to the binding view. The millisecond fields stay authoritative; the strings
// are what an LLM reads.
//
// Times are rendered in the machine's local timezone (Asia/Shanghai on the
// typical install). An all-day occurrence ends at the exclusive midnight of the
// next day, mirroring the ICS convention.
type apiOccurrenceView struct {
	OccurrenceView
	Start string `json:"start"`
	End   string `json:"end"`
}

func formatAPILocalTime(ms int64) string {
	return time.UnixMilli(ms).In(time.Local).Format("2006-01-02 15:04")
}

func toAPIOccurrence(v OccurrenceView) apiOccurrenceView {
	out := apiOccurrenceView{OccurrenceView: v}
	if v.StartMS > 0 {
		out.Start = formatAPILocalTime(v.StartMS)
	}
	if v.EndMS > 0 {
		out.End = formatAPILocalTime(v.EndMS)
	}
	return out
}

func toAPIOccurrences(list []OccurrenceView) []apiOccurrenceView {
	out := make([]apiOccurrenceView, 0, len(list))
	for _, v := range list {
		out = append(out, toAPIOccurrence(v))
	}
	return out
}

// apiSeriesView re-renders the preview with human-readable times.
type apiSeriesView struct {
	SeriesView
	Preview []apiOccurrenceView `json:"preview"`
}

func toAPISeriesView(v SeriesView) apiSeriesView {
	return apiSeriesView{SeriesView: v, Preview: toAPIOccurrences(v.Preview)}
}

type apiUpdateSeriesResult struct {
	Series   apiSeriesView `json:"series"`
	Warnings []string      `json:"warnings"`
}

// apiCalendarView keeps the subscription URL redacted: an .ics link carries its
// access token in the query and the API output is meant to be pasted into chats.
type apiCalendarView struct {
	CalendarView
	URL string `json:"url"`
}

// -------------------------------------------------------------------- series

func (s *localAPI) handleListSeries(w http.ResponseWriter, r *http.Request) {
	summaries, err := s.app.ListSeries()
	if err != nil {
		writeBackendError(w, err)
		return
	}
	// The sidebar summary is too thin for a CLI/LLM (no start date, time or
	// rule ends); hand out the full definition of every series instead.
	out := make([]apiSeriesView, 0, len(summaries))
	for _, summary := range summaries {
		view, err := s.app.GetSeries(summary.ID)
		if err != nil {
			continue
		}
		out = append(out, toAPISeriesView(view))
	}
	writeAPIJSON(w, http.StatusOK, out)
}

func (s *localAPI) handleCreateSeries(w http.ResponseWriter, r *http.Request) {
	var req SeriesRequest
	if err := decodeAPIBody(r, &req, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.app.CreateSeries(req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusCreated, toAPISeriesView(created))
}

func (s *localAPI) handleGetSeries(w http.ResponseWriter, r *http.Request) {
	view, err := s.app.GetSeries(strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, toAPISeriesView(view))
}

// seriesPatch is the partial update payload: absent fields keep the stored value.
type seriesPatch struct {
	Title           *string `json:"title"`
	Notes           *string `json:"notes"`
	Category        *string `json:"category"`
	ProjectID       *string `json:"projectId"`
	RRule           *string `json:"rrule"`
	StartDate       *string `json:"startDate"`
	DefaultTime     *string `json:"defaultTime"`
	DurationMinutes *int    `json:"durationMinutes"`
	AllDay          *bool   `json:"allDay"`
	Timezone        *string `json:"timezone"`
}

func (s *localAPI) handlePatchSeries(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	current, err := s.app.GetSeries(id)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	var p seriesPatch
	if err := decodeAPIBody(r, &p, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	// UpdateSeries replaces the whole definition, so merge the patch onto the
	// stored row. ProjectID nil keeps the current attribution.
	req := SeriesRequest{
		Title:           current.Title,
		Notes:           current.Notes,
		Category:        current.Category,
		RRule:           current.RRule,
		StartDate:       current.StartDate,
		DefaultTime:     current.DefaultTime,
		DurationMinutes: current.DurationMinutes,
		AllDay:          current.AllDay,
		Timezone:        current.Timezone,
	}
	if p.Title != nil {
		req.Title = *p.Title
	}
	if p.Notes != nil {
		req.Notes = *p.Notes
	}
	if p.Category != nil {
		req.Category = *p.Category
	}
	if p.ProjectID != nil {
		req.ProjectID = p.ProjectID
	}
	if p.RRule != nil {
		req.RRule = *p.RRule
	}
	if p.StartDate != nil {
		req.StartDate = *p.StartDate
	}
	if p.DefaultTime != nil {
		req.DefaultTime = *p.DefaultTime
	}
	if p.DurationMinutes != nil {
		req.DurationMinutes = *p.DurationMinutes
	}
	if p.AllDay != nil {
		req.AllDay = *p.AllDay
	}
	if p.Timezone != nil {
		req.Timezone = *p.Timezone
	}
	result, err := s.app.UpdateSeries(id, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	warnings := result.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	writeAPIJSON(w, http.StatusOK, apiUpdateSeriesResult{
		Series:   toAPISeriesView(result.Series),
		Warnings: warnings,
	})
}

func (s *localAPI) handleDeleteSeries(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	// DeleteSeries is idempotent at the store level; a missing series is a 404
	// for the API so a wrong id never looks like a successful delete.
	if _, err := s.app.GetSeries(id); err != nil {
		writeBackendError(w, err)
		return
	}
	if err := s.app.DeleteSeries(id); err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

// --------------------------------------------------------------- occurrences

// occurrenceRange resolves the [start, end) query of the occurrence lists.
//
//	start / end      local strings: YYYY-MM-DD or YYYY-MM-DD HH:MM (end exclusive)
//	startMs / endMs  epoch milliseconds (take precedence when both are given)
//
// Defaults: today 00:00 local through seven days later.
func occurrenceRange(r *http.Request) (int64, int64, error) {
	q := r.URL.Query()
	var startMS, endMS int64
	if raw := strings.TrimSpace(q.Get("start")); raw != "" {
		ms, err := parseAPITime(raw, time.Local)
		if err != nil {
			return 0, 0, fmt.Errorf("start: %w", err)
		}
		startMS = ms
	}
	if raw := strings.TrimSpace(q.Get("end")); raw != "" {
		ms, err := parseAPITime(raw, time.Local)
		if err != nil {
			return 0, 0, fmt.Errorf("end: %w", err)
		}
		endMS = ms
	}
	if raw := strings.TrimSpace(q.Get("startMs")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("startMs: 无效的数字 %q", raw)
		}
		startMS = v
	}
	if raw := strings.TrimSpace(q.Get("endMs")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("endMs: 无效的数字 %q", raw)
		}
		endMS = v
	}
	if startMS == 0 {
		now := time.Now().In(time.Local)
		startMS = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).UnixMilli()
	}
	if endMS == 0 {
		endMS = time.UnixMilli(startMS).In(time.Local).AddDate(0, 0, 7).UnixMilli()
	}
	if endMS <= startMS {
		return 0, 0, fmt.Errorf("end (%d) must be after start (%d)", endMS, startMS)
	}
	return startMS, endMS, nil
}

// parseAPITime parses a date/datetime string in loc, or epoch milliseconds.
func parseAPITime(raw string, loc *time.Location) (int64, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0, fmt.Errorf("时间为空")
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return n, nil
	}
	if loc == nil {
		loc = time.Local
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02",
		"2006-01-02T15:04:05", "2006-01-02T15:04",
	} {
		if t, err := time.ParseInLocation(layout, text, loc); err == nil {
			return t.UnixMilli(), nil
		}
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t.UnixMilli(), nil
	}
	return 0, fmt.Errorf("时间格式无效 %q（用 YYYY-MM-DD、YYYY-MM-DD HH:MM 或 RFC3339）", raw)
}

// filterOccurrences applies the optional source / q filters of the list API.
func filterOccurrences(list []OccurrenceView, q url.Values) []OccurrenceView {
	source := strings.ToLower(strings.TrimSpace(q.Get("source")))
	needle := strings.ToLower(strings.TrimSpace(q.Get("q")))
	out := make([]OccurrenceView, 0, len(list))
	for _, v := range list {
		switch source {
		case "local":
			if v.Source != "local" {
				continue
			}
		case "external":
			if v.Source == "local" {
				continue
			}
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(v.Title), needle) &&
			!strings.Contains(strings.ToLower(v.Notes), needle) &&
			!strings.Contains(strings.ToLower(v.Location), needle) {
			continue
		}
		out = append(out, v)
	}
	return out
}

func (s *localAPI) handleListOccurrences(w http.ResponseWriter, r *http.Request) {
	startMS, endMS, err := occurrenceRange(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := s.app.GetOccurrences(startMS, endMS)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	list = filterOccurrences(list, r.URL.Query())
	writeAPIJSON(w, http.StatusOK, toAPIOccurrences(list))
}

func (s *localAPI) handleListSkippedOccurrences(w http.ResponseWriter, r *http.Request) {
	startMS, endMS, err := occurrenceRange(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := s.app.GetSkippedOccurrences(startMS, endMS)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	list = filterOccurrences(list, r.URL.Query())
	writeAPIJSON(w, http.StatusOK, toAPIOccurrences(list))
}

// moveOccurrencePayload moves one occurrence. start/end accept either a local
// string ("2026-12-06 14:00", "2026-12-06") or epoch milliseconds; allDay
// defaults to the occurrence's current all-day flag. An all-day move without an
// end spans one whole day.
type moveOccurrencePayload struct {
	Start   *json.RawMessage `json:"start"`
	End     *json.RawMessage `json:"end"`
	StartMS *int64           `json:"startMs"`
	EndMS   *int64           `json:"endMs"`
	AllDay  *bool            `json:"allDay"`
}

func resolveAPITimeValue(raw *json.RawMessage, ms *int64, loc *time.Location) (int64, error) {
	if ms != nil {
		return *ms, nil
	}
	if raw == nil {
		return 0, nil
	}
	trimmed := bytes.TrimSpace(*raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return 0, nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return 0, fmt.Errorf("时间必须是字符串或毫秒数")
		}
		if strings.TrimSpace(text) == "" {
			return 0, nil
		}
		return parseAPITime(text, loc)
	}
	var n int64
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return 0, fmt.Errorf("时间必须是字符串或毫秒数")
	}
	return n, nil
}

// occurrenceContext returns the series timezone and the current all-day flag of
// one occurrence, so the API can parse human-readable move payloads in the
// series' own timezone.
func (a *App) occurrenceContext(id string) (timezone string, allDay bool, err error) {
	st, err := a.storeReady()
	if err != nil {
		return "", false, err
	}
	ctx := context.Background()
	o, err := st.GetOccurrence(ctx, id)
	if err != nil {
		return "", false, err
	}
	series, err := st.GetSeries(ctx, o.SeriesID)
	if err != nil {
		return "", false, err
	}
	tz := series.Timezone
	if tz == "" {
		tz = store.DefaultTimezone
	}
	return tz, o.AllDay, nil
}

func (s *localAPI) handleMoveOccurrence(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "occurrence id is required")
		return
	}
	var p moveOccurrencePayload
	if err := decodeAPIBody(r, &p, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	tz, currentAllDay, err := s.app.occurrenceContext(id)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	loc, err := recurrence.LocFor(tz)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	startMS, err := resolveAPITimeValue(p.Start, p.StartMS, loc)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "start: "+err.Error())
		return
	}
	endMS, err := resolveAPITimeValue(p.End, p.EndMS, loc)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "end: "+err.Error())
		return
	}
	allDay := currentAllDay
	if p.AllDay != nil {
		allDay = *p.AllDay
	}
	if startMS == 0 {
		writeAPIError(w, http.StatusBadRequest, "start is required")
		return
	}
	if endMS == 0 {
		if !allDay {
			writeAPIError(w, http.StatusBadRequest, "end is required (or pass allDay for a whole-day move)")
			return
		}
		endMS = time.UnixMilli(startMS).In(loc).AddDate(0, 0, 1).UnixMilli()
	}
	view, err := s.app.OverrideOccurrence(id, OverrideRequest{StartMS: startMS, EndMS: endMS, AllDay: allDay})
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, toAPIOccurrence(view))
}

func (s *localAPI) occurrenceAction(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "occurrence id is required")
		return "", false
	}
	if err := decodeEmptyBody(r); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return "", false
	}
	return id, true
}

func (s *localAPI) handleSkipOccurrence(w http.ResponseWriter, r *http.Request) {
	id, ok := s.occurrenceAction(w, r)
	if !ok {
		return
	}
	if err := s.app.SkipOccurrence(id); err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"skipped": id})
}

func (s *localAPI) handleRestoreOccurrence(w http.ResponseWriter, r *http.Request) {
	id, ok := s.occurrenceAction(w, r)
	if !ok {
		return
	}
	view, err := s.app.RestoreOccurrence(id)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, toAPIOccurrence(view))
}

func (s *localAPI) handleResetOccurrence(w http.ResponseWriter, r *http.Request) {
	id, ok := s.occurrenceAction(w, r)
	if !ok {
		return
	}
	view, err := s.app.ResetOccurrence(id)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, toAPIOccurrence(view))
}

// ------------------------------------------------------------------ projects

func (s *localAPI) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.app.ListProjects()
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if projects == nil {
		projects = []ProjectView{}
	}
	writeAPIJSON(w, http.StatusOK, projects)
}

func (s *localAPI) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var req ProjectRequest
	if err := decodeAPIBody(r, &req, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.app.CreateProject(req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusCreated, created)
}

// projectPatch is the partial update payload of a project.
type projectPatch struct {
	Name       *string `json:"name"`
	Color      *string `json:"color"`
	SortOrder  *int    `json:"sortOrder"`
	IsArchived *bool   `json:"isArchived"`
}

func (s *localAPI) handlePatchProject(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "project id is required")
		return
	}
	projects, err := s.app.ListProjects()
	if err != nil {
		writeBackendError(w, err)
		return
	}
	var current *ProjectView
	for i := range projects {
		if projects[i].ID == id && !projects[i].IsUngrouped {
			copied := projects[i]
			current = &copied
			break
		}
	}
	if current == nil {
		writeAPIError(w, http.StatusNotFound, "onelook: 项目不存在: "+id)
		return
	}
	var p projectPatch
	if err := decodeAPIBody(r, &p, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	req := ProjectRequest{
		Name:       current.Name,
		Color:      current.Color,
		SortOrder:  current.SortOrder,
		IsArchived: current.IsArchived,
	}
	if p.Name != nil {
		req.Name = *p.Name
	}
	if p.Color != nil {
		req.Color = *p.Color
	}
	if p.SortOrder != nil {
		req.SortOrder = *p.SortOrder
	}
	if p.IsArchived != nil {
		req.IsArchived = *p.IsArchived
	}
	updated, err := s.app.UpdateProject(id, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, updated)
}

func (s *localAPI) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "project id is required")
		return
	}
	if err := decodeEmptyBody(r); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.app.DeleteProject(id); err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

// --------------------------------------------------------------- calendars/sync

func (s *localAPI) handleListCalendars(w http.ResponseWriter, r *http.Request) {
	cals, err := s.app.GetCalendars()
	if err != nil {
		writeBackendError(w, err)
		return
	}
	out := make([]apiCalendarView, 0, len(cals))
	for _, c := range cals {
		out = append(out, apiCalendarView{CalendarView: c, URL: netguard.Redact(c.URL)})
	}
	writeAPIJSON(w, http.StatusOK, out)
}

func (s *localAPI) handleGetSyncStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.app.GetSyncStatus()
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, status)
}

func (s *localAPI) handleTriggerSync(w http.ResponseWriter, r *http.Request) {
	if err := decodeEmptyBody(r); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.app.TriggerSync(); err != nil {
		writeBackendError(w, err)
		return
	}
	status, err := s.app.GetSyncStatus()
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, status)
}
