package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"onelook/internal/secret"
	"onelook/internal/store"
)

// Sentinels: obviously fake, never a real credential. They exist only to prove
// the value cannot reach SQLite, the database file or a log line (PLAN 12).
const (
	wecomSentinel  = "onlk-sentinel-wecom-8f3a1c"
	icloudSentinel = "onlk-sentinel-icloud-c71d4e"
)

type settingsHarness struct {
	app    *App
	st     *store.Store
	vault  *secret.Memory
	logs   *bytes.Buffer
	dbPath string
}

func newSettingsHarness(t *testing.T) *settingsHarness {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "onelook.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	logs := &bytes.Buffer{}
	h := &settingsHarness{
		st:     st,
		vault:  secret.NewMemory(),
		logs:   logs,
		dbPath: dbPath,
	}
	h.app = &App{st: st, vault: h.vault, logger: secret.NewLogger(logs)}
	t.Cleanup(func() { _ = st.Close() })
	return h
}

// TestSaveSettings covers the happy path of the settings page: non-sensitive
// values land in the settings table, passwords only reach secret.Store.
func TestSaveSettings(t *testing.T) {
	h := newSettingsHarness(t)

	in := Settings{
		WeComURL:            "https://caldav.wecom.example/",
		WeComUsername:       "wecom-user",
		ICloudURL:           "https://caldav.icloud.com/",
		ICloudUsername:      "icloud-user",
		WeComPassword:       wecomSentinel,
		ICloudPassword:      icloudSentinel,
		SyncIntervalMinutes: 15,
		ReadWindowWeeks:     3,
		WindowDays:          21,
		LaunchAtStartup:     true,
		Theme:               "dark",
	}
	if err := h.app.SaveSettings(in); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	// Passwords are retrievable from the vault only.
	for account, want := range map[string]string{
		secret.AccountWeComPassword:  wecomSentinel,
		secret.AccountICloudPassword: icloudSentinel,
	} {
		got, err := h.vault.Get(account)
		if err != nil {
			t.Fatalf("vault.Get(%s): %v", account, err)
		}
		if got != want {
			t.Fatalf("vault value for %s is not the saved password", account)
		}
	}

	// Non-sensitive settings round-trip through the settings table.
	all, err := h.st.AllSettings(t.Context())
	if err != nil {
		t.Fatalf("AllSettings: %v", err)
	}
	for key, want := range map[string]string{
		settingWeComURL:        in.WeComURL,
		settingWeComUser:       in.WeComUsername,
		settingICloudURL:       in.ICloudURL,
		settingICloudUser:      in.ICloudUsername,
		settingSyncInterval:    "15",
		settingReadWindowWeeks: "3",
		settingWindowDays:      "21",
		settingLaunchAtStartup: "1",
		settingTheme:           "dark",
	} {
		if got := all[key]; got != want {
			t.Errorf("settings[%s] = %q; want %q", key, got, want)
		}
	}

	// The password columns must not exist as settings rows at all.
	for key, value := range all {
		if containsSentinel(key) || containsSentinel(value) {
			t.Fatalf("settings row %q carries a password", key)
		}
	}

	// Out-of-range numbers are clamped, not rejected (PLAN 8.3 defaults).
	if err := h.app.SaveSettings(Settings{SyncIntervalMinutes: 100000, ReadWindowWeeks: 99, WindowDays: 999}); err != nil {
		t.Fatalf("SaveSettings(clamped): %v", err)
	}
	clamped, err := h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if clamped.SyncIntervalMinutes != 24*60 || clamped.ReadWindowWeeks != 8 || clamped.WindowDays != 31 {
		t.Fatalf("clamps = %d/%d/%d; want 1440/8/31",
			clamped.SyncIntervalMinutes, clamped.ReadWindowWeeks, clamped.WindowDays)
	}
	// An empty password input means "keep the stored one".
	if got, err := h.vault.Get(secret.AccountICloudPassword); err != nil || got != icloudSentinel {
		t.Fatalf("a settings save without a password dropped it: %q / %v", got, err)
	}
}

// TestSettingsNoPasswordPersistence proves the sentinel never reaches the
// database, the database file on disk or any log line.
func TestSettingsNoPasswordPersistence(t *testing.T) {
	h := newSettingsHarness(t)

	if err := h.app.SaveSettings(Settings{
		WeComURL:       "https://caldav.wecom.example/",
		WeComUsername:  "wecom-user",
		ICloudURL:      "https://caldav.icloud.com/",
		ICloudUsername: "icloud-user",
		WeComPassword:  wecomSentinel,
		ICloudPassword: icloudSentinel,
		// A write calendar selection exercises the calendars write path too.
		ReadCalendarIDs: []string{},
	}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	// Everything the app logs is redacted, even a deliberately leaky line.
	h.app.logger.Printf("onelook: sync failed with %s / %s", wecomSentinel, icloudSentinel)
	for _, line := range h.app.logger.Lines() {
		if containsSentinel(line) {
			t.Fatalf("a log line leaked a password: %q", line)
		}
	}
	if len(h.app.logger.Lines()) == 0 {
		t.Fatal("expected at least one captured log line")
	}

	// Every settings row and object name stays clean.
	all, err := h.st.AllSettings(t.Context())
	if err != nil {
		t.Fatalf("AllSettings: %v", err)
	}
	for key, value := range all {
		if containsSentinel(value) {
			t.Fatalf("settings[%s] stores a password", key)
		}
	}

	// The on-disk database (plus WAL/SHM) must not contain the sentinel either.
	if err := h.st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	scanned := 0
	for _, suffix := range []string{"", "-wal", "-shm"} {
		path := h.dbPath + suffix
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		scanned++
		if bytes.Contains(data, []byte(wecomSentinel)) || bytes.Contains(data, []byte(icloudSentinel)) {
			t.Fatalf("%s contains a plaintext password", filepath.Base(path))
		}
	}
	if scanned == 0 {
		t.Fatal("no database file was scanned")
	}
}

// TestGetSettingsRedacts pins the read direction: the UI never receives a
// password, only the "a password is stored" flag.
func TestGetSettingsRedacts(t *testing.T) {
	h := newSettingsHarness(t)

	// Before anything is stored the flags are false and the fields empty.
	initial, err := h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings(empty): %v", err)
	}
	if initial.WeComPassword != "" || initial.ICloudPassword != "" ||
		initial.WeComPasswordStored || initial.ICloudPasswordStored {
		t.Fatalf("empty settings leaked state: %+v", initial)
	}
	if initial.WindowDays != 14 || initial.SyncIntervalMinutes != 5 || initial.ReadWindowWeeks != 4 {
		t.Fatalf("defaults = %d/%d/%d; want 14/5/4",
			initial.WindowDays, initial.SyncIntervalMinutes, initial.ReadWindowWeeks)
	}

	if err := h.app.SaveSettings(Settings{
		WeComUsername:  "wecom-user",
		ICloudUsername: "icloud-user",
		WeComPassword:  wecomSentinel,
		ICloudPassword: icloudSentinel,
	}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	got, err := h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if got.WeComPassword != "" || got.ICloudPassword != "" {
		t.Fatalf("GetSettings echoed a password: %+v", got)
	}
	if !got.WeComPasswordStored || !got.ICloudPasswordStored {
		t.Fatalf("GetSettings lost the stored flags: %+v", got)
	}
	if got.WeComUsername != "wecom-user" || got.ICloudUsername != "icloud-user" {
		t.Fatalf("GetSettings lost the usernames: %+v", got)
	}

	// Whatever crosses the bridge is JSON; it must stay clean there too.
	payload, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	if containsSentinel(string(payload)) {
		t.Fatal("the JSON payload of GetSettings contains a password")
	}
	if containsSentinel(fmt.Sprintf("%+v", got)) {
		t.Fatal("the struct of GetSettings contains a password")
	}
}

// TestSaveSettingsCalendarSelection pins the "勾选只读日历 / 单选写日历" wiring:
// a nil list keeps the selection, an explicit list replaces it, and only one
// iCloud calendar may be the write target (PLAN 6.0).
func TestSaveSettingsCalendarSelection(t *testing.T) {
	h := newSettingsHarness(t)
	wecom := store.Calendar{ID: "wecom-1", Source: store.SourceWeCom, URL: "https://wecom.example/c1/", IsRead: true}
	spSync := store.Calendar{ID: "sync-1", Source: store.SourceICloud, URL: "https://icloud.example/sp-sync/"}
	other := store.Calendar{ID: "other-1", Source: store.SourceICloud, URL: "https://icloud.example/other/"}
	for _, cal := range []store.Calendar{wecom, spSync, other} {
		if err := h.st.UpsertCalendar(t.Context(), cal); err != nil {
			t.Fatalf("UpsertCalendar(%s): %v", cal.ID, err)
		}
	}

	// nil list: the current selection (wecom is_read) survives.
	if err := h.app.SaveSettings(Settings{Theme: "light"}); err != nil {
		t.Fatalf("SaveSettings(nil selection): %v", err)
	}
	cals, err := h.app.GetCalendars()
	if err != nil {
		t.Fatalf("GetCalendars: %v", err)
	}
	if !calendarIsRead(cals, wecom.ID) {
		t.Fatal("a nil ReadCalendarIDs must not clear the read selection")
	}

	// Explicit selection: spSync becomes the only write calendar.
	if err := h.app.SaveSettings(Settings{
		ReadCalendarIDs: []string{other.ID},
		WriteCalendarID: spSync.ID,
	}); err != nil {
		t.Fatalf("SaveSettings(selection): %v", err)
	}
	cals, err = h.app.GetCalendars()
	if err != nil {
		t.Fatalf("GetCalendars: %v", err)
	}
	writes := 0
	for _, cal := range cals {
		if cal.IsWrite && cal.ID != spSync.ID {
			t.Fatalf("calendar %s is also marked write; only one is allowed", cal.ID)
		}
		if cal.IsWrite {
			writes++
		}
		if cal.ID == wecom.ID && cal.IsRead {
			t.Fatal("the previous read selection was not replaced")
		}
	}
	if writes != 1 {
		t.Fatalf("write calendars = %d; want 1", writes)
	}
	if !calendarIsRead(cals, other.ID) {
		t.Fatal("the selected read calendar is not marked read")
	}

	// The settings view reports the same selection it saved.
	settings, err := h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if settings.WriteCalendarID != spSync.ID {
		t.Fatalf("GetSettings write calendar = %q; want %q", settings.WriteCalendarID, spSync.ID)
	}
	if len(settings.ReadCalendarIDs) != 1 || settings.ReadCalendarIDs[0] != other.ID {
		t.Fatalf("GetSettings read calendars = %v; want [%s]", settings.ReadCalendarIDs, other.ID)
	}
}

func calendarIsRead(cals []CalendarView, id string) bool {
	for _, cal := range cals {
		if cal.ID == id {
			return cal.IsRead
		}
	}
	return false
}

// containsSentinel reports whether text carries either test password.
func containsSentinel(text string) bool {
	return strings.Contains(text, wecomSentinel) || strings.Contains(text, icloudSentinel)
}
