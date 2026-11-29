package sync

import (
	"context"
	"strings"
	"testing"

	"onelook/internal/caldav"
	"onelook/internal/store"
)

// TestLoadCalendarsRegistersDiscovery covers PLAN 6.0 + requirement 5: discovery
// writes the calendars table, auto-selects "Sp Sync" exactly once, leaves the
// read selection to the caller, and returns the registered rows.
func TestLoadCalendarsRegistersDiscovery(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mock := newMockCalDAV(t)
	engine := newSyncEngine(t, st, mock, "/123/calendars/sp-sync/")

	cals, err := engine.LoadCalendars(ctx, caldav.SourceICloud)
	if err != nil {
		t.Fatalf("LoadCalendars: %v", err)
	}
	if len(cals) != 2 {
		t.Fatalf("discovered calendars = %d; want 2 (work, Sp Sync)", len(cals))
	}
	byName := map[string]store.Calendar{}
	for _, cal := range cals {
		byName[cal.DisplayName] = cal
	}
	spSync, ok := byName["Sp Sync"]
	if !ok {
		t.Fatalf("discovery lost Sp Sync: %+v", cals)
	}
	work, ok := byName["work"]
	if !ok {
		t.Fatalf("discovery lost work: %+v", cals)
	}
	if !spSync.IsWrite {
		t.Fatal("the Sp Sync candidate must become the write calendar on first discovery")
	}
	if work.IsWrite {
		t.Fatal("work must never be selected as the write calendar")
	}
	if spSync.IsRead || work.IsRead {
		t.Fatal("is_read is the caller's decision; discovery must not select it")
	}
	if spSync.ID != store.CalendarID(store.SourceICloud, spSync.URL) {
		t.Fatalf("calendar id %q is not the stable source+url hash", spSync.ID)
	}

	// Re-discovery keeps exactly one write row and does not clear a selection.
	if err := st.SetCalendarSelection(ctx, []string{work.ID}, spSync.ID); err != nil {
		t.Fatalf("SetCalendarSelection: %v", err)
	}
	if _, err := engine.LoadCalendars(ctx, caldav.SourceICloud); err != nil {
		t.Fatalf("second LoadCalendars: %v", err)
	}
	all, err := st.ListCalendars(ctx)
	if err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	var writes int
	for _, cal := range all {
		if cal.IsWrite {
			writes++
			if cal.ID != spSync.ID {
				t.Fatalf("write calendar changed to %q", cal.DisplayName)
			}
		}
	}
	if writes != 1 {
		t.Fatalf("is_write rows = %d; want exactly 1", writes)
	}
	for _, cal := range all {
		if cal.ID == work.ID && !cal.IsRead {
			t.Fatal("re-discovery cleared the read selection")
		}
	}

	// TestConnection only runs the discovery/PROPFIND level and reports counts.
	check := engine.TestConnection(ctx, caldav.SourceICloud)
	if !check.OK {
		t.Fatalf("TestConnection(icloud) = %+v; want OK", check)
	}
	if !strings.Contains(check.Message, "2") {
		t.Fatalf("TestConnection message = %q; want the discovered count", check.Message)
	}
	wecomCheck := engine.TestConnection(ctx, caldav.SourceWeCom)
	if !wecomCheck.OK {
		t.Fatalf("TestConnection(wecom) = %+v; want OK", wecomCheck)
	}
	// Discovery is read-only: no PUT/DELETE may have been sent.
	if n := mock.count("PUT") + mock.count("DELETE"); n != 0 {
		t.Fatalf("discovery sent %d write request(s)", n)
	}
}

// TestLoadCalendarsWithoutURL keeps the missing-configuration path quiet and
// non-destructive.
func TestLoadCalendarsWithoutURL(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	engine := &Engine{
		Store: st,
		Now:   testNow,
		ProviderURL: func(context.Context, caldav.Source) (string, error) {
			return "", ErrNotConfigured
		},
		Credentials: func(context.Context, caldav.Source) (caldav.Credentials, error) {
			return caldav.Credentials{}, nil
		},
	}
	if _, err := engine.LoadCalendars(ctx, caldav.SourceICloud); err == nil {
		t.Fatal("LoadCalendars without a configured URL must fail")
	}
	cals, err := st.ListCalendars(ctx)
	if err != nil {
		t.Fatalf("ListCalendars: %v", err)
	}
	if len(cals) != 0 {
		t.Fatalf("calendars = %+v; a failed discovery must not register anything", cals)
	}
	check := engine.TestConnection(ctx, caldav.SourceICloud)
	if check.OK || check.Message == "" {
		t.Fatalf("TestConnection = %+v; want an explained failure", check)
	}
}
