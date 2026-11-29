package main

import (
	"context"
	"testing"

	"onelook/internal/store"
)

// TestSetCalendarColor proves the manual colour is a real preference:
//   - it wins over the server colour in every view;
//   - a later discovery (UpsertCalendar with a fresh server colour) cannot
//     overwrite it, because it lives in its own column;
//   - clearing it returns to whatever the server says.
func TestSetCalendarColor(t *testing.T) {
	h := newSettingsHarness(t)
	ctx := context.Background()

	withColor := store.Calendar{
		ID: "cal-work", Source: store.SourceICloud, URL: "https://caldav.icloud.com/1/calendars/work/",
		DisplayName: "工作", Color: "#1badf8", IsRead: true,
	}
	noColor := store.Calendar{
		ID: "cal-wecom", Source: store.SourceWeCom, URL: "https://caldav.wecom.work/calendar/",
		DisplayName: "企业微信日程", IsRead: true,
	}
	for _, c := range []store.Calendar{withColor, noColor} {
		if err := h.st.UpsertCalendar(ctx, c); err != nil {
			t.Fatalf("UpsertCalendar(%s): %v", c.ID, err)
		}
	}

	views, err := h.app.GetCalendars()
	if err != nil {
		t.Fatalf("GetCalendars: %v", err)
	}
	if len(views) != 2 {
		t.Fatalf("calendars = %d; want 2", len(views))
	}

	// Set an override on the calendar that has no server colour at all.
	views, err = h.app.SetCalendarColor("cal-wecom", "#2F6FED")
	if err != nil {
		t.Fatalf("SetCalendarColor: %v", err)
	}
	wecom := findCalendar(t, views, "cal-wecom")
	if wecom.Color != "#2F6FED" || wecom.ColorOverride != "#2F6FED" {
		t.Fatalf("wecom view = %+v; want the override", wecom)
	}

	// Discovery refreshes the server colour; the override survives untouched.
	refreshed := noColor
	refreshed.Color = "#ea4335"
	if err := h.st.UpsertCalendar(ctx, refreshed); err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	stored, err := h.st.ListCalendars(ctx)
	if err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	for _, c := range stored {
		if c.ID == "cal-wecom" {
			if c.Color != "#ea4335" || c.ColorOverride != "#2F6FED" {
				t.Fatalf("stored wecom = %+v; want server colour + override", c)
			}
		}
	}
	views, err = h.app.GetCalendars()
	if err != nil {
		t.Fatalf("GetCalendars: %v", err)
	}
	if got := findCalendar(t, views, "cal-wecom").Color; got != "#2F6FED" {
		t.Fatalf("view colour after discovery = %q; want the override", got)
	}

	// Clearing the override falls back to the server colour.
	views, err = h.app.SetCalendarColor("cal-wecom", "")
	if err != nil {
		t.Fatalf("clear colour: %v", err)
	}
	wecom = findCalendar(t, views, "cal-wecom")
	if wecom.Color != "#ea4335" || wecom.ColorOverride != "" {
		t.Fatalf("wecom after clear = %+v; want the server colour", wecom)
	}

	// The write calendar keeps its colour untouched.
	if got := findCalendar(t, views, "cal-work").Color; got != "#1badf8" {
		t.Fatalf("work colour = %q; want #1badf8", got)
	}

	// Validation: bad hex, blank id and unknown id are rejected.
	for _, c := range []struct{ id, color string }{
		{"cal-wecom", "blue"},
		{"cal-wecom", "#12345"},
		{"", "#2f6fed"},
		{"missing", "#2f6fed"},
	} {
		if _, err := h.app.SetCalendarColor(c.id, c.color); err == nil {
			t.Fatalf("SetCalendarColor(%q, %q) must fail", c.id, c.color)
		}
	}
}

func findCalendar(t *testing.T, list []CalendarView, id string) CalendarView {
	t.Helper()
	for _, c := range list {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("calendar %q not found in %+v", id, list)
	return CalendarView{}
}

// TestListSeries feeds the sidebar: every task of a project, recurring or not,
// archived project included, with the loop flag the sidebar renders.
func TestListSeries(t *testing.T) {
	h := newSettingsHarness(t)
	ctx := context.Background()
	if _, err := h.st.CreateProject(ctx, store.Project{ID: "p-nav", Name: "净值", SortOrder: 1}); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	series := []store.Series{
		{ID: "s-nav", Title: "更新净值", ProjectID: "p-nav", StartDate: "2026-12-01", DefaultTime: "09:00", DefaultDurationMinutes: 30, RRule: "FREQ=WEEKLY;BYDAY=TU", IsActive: true},
		{ID: "s-report", Title: "周报", ProjectID: "", StartDate: "2026-12-02", DefaultTime: "10:00", DefaultDurationMinutes: 60, RRule: "FREQ=WEEKLY;BYDAY=WE", IsActive: true},
		{ID: "s-once", Title: "年度总结", ProjectID: "p-nav", StartDate: "2026-12-31", AllDay: true, IsActive: false},
	}
	for _, s := range series {
		if _, err := h.st.CreateSeries(ctx, s); err != nil {
			t.Fatalf("CreateSeries(%s): %v", s.ID, err)
		}
	}

	list, err := h.app.ListSeries()
	if err != nil {
		t.Fatalf("ListSeries: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("series = %d; want 3", len(list))
	}
	byID := map[string]SeriesSummary{}
	for _, s := range list {
		byID[s.ID] = s
	}
	if got := byID["s-nav"]; got.Title != "更新净值" || got.ProjectID != "p-nav" || got.RRule == "" || !got.IsActive {
		t.Fatalf("s-nav = %+v", got)
	}
	if got := byID["s-once"]; got.ProjectID != "p-nav" || got.RRule != "" || got.IsActive {
		t.Fatalf("s-once = %+v", got)
	}
	if got := byID["s-report"]; got.ProjectID != "" {
		t.Fatalf("s-report project = %q; want 未分组", got.ProjectID)
	}
}
