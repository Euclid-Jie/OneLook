package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"onelook/internal/apiconfig"
	"onelook/internal/caldav"
	"onelook/internal/lifecycle"
	"onelook/internal/netguard"
	"onelook/internal/recurrence"
	"onelook/internal/secret"
	"onelook/internal/store"
	syncengine "onelook/internal/sync"
)

// ErrNotReady reports that startup failed (see GetStartupError).
var ErrNotReady = errors.New("onelook: app is not ready")

// ---------------------------------------------------------------- view types

// OccurrenceView is what the week grid renders.
type OccurrenceView struct {
	ID         string `json:"id"`
	SeriesID   string `json:"seriesId"`
	Title      string `json:"title"`
	Notes      string `json:"notes,omitempty"`
	Location   string `json:"location"` // external events only; empty for local plans
	SlotDate   string `json:"slotDate"`
	StartMS    int64  `json:"startMs"`
	EndMS      int64  `json:"endMs"`
	AllDay     bool   `json:"allDay"`
	Status     string `json:"status"`
	SkipReason string `json:"skipReason,omitempty"`
	// ProjectID is the local project of the series; "" means 未分组 and every
	// external event. GetOccurrences keeps its signature and field set: a project
	// is an archive folder in the UI, never a filter, so the week is always the
	// whole week.
	ProjectID string `json:"projectId"`
	// PhoneDeletedAt is the epoch-ms of a confirmed phone-side deletion; 0 for
	// every other occurrence. The "已跳过" list shows it so the user
	// can tell "我跳过的" from "手机上删掉的".
	PhoneDeletedAt int64  `json:"phoneDeletedAt,omitempty"`
	Source         string `json:"source"` // local | wecom | icloud
	CalendarID     string `json:"calendarId,omitempty"`
	ReadOnly       bool   `json:"readOnly"`
	// DefaultStartMS/DefaultEndMS are the series default times of SlotDate.
	// The week view compares a drop against them to decide between
	// OverrideOccurrence and ResetOccurrence.
	DefaultStartMS int64 `json:"defaultStartMs"`
	DefaultEndMS   int64 `json:"defaultEndMs"`
}

// SeriesRequest is the create/update payload.
//
// ProjectID is optional on purpose:
//
//	nil (absent or JSON null) → creation: 未分组; update: keep the current project
//	""                       → explicitly clear (未分组)
//	non-empty                → that project, which must exist
type SeriesRequest struct {
	Title           string  `json:"title"`
	Notes           string  `json:"notes"`
	Category        string  `json:"category"`
	ProjectID       *string `json:"projectId,omitempty"`
	RRule           string  `json:"rrule"`
	StartDate       string  `json:"startDate"`
	DefaultTime     string  `json:"defaultTime"`
	DurationMinutes int     `json:"durationMinutes"`
	AllDay          bool    `json:"allDay"`
	Timezone        string  `json:"timezone"`
}

// SeriesView is the stored series plus the next-3 preview.
type SeriesView struct {
	ID              string           `json:"id"`
	Title           string           `json:"title"`
	Notes           string           `json:"notes"`
	Category        string           `json:"category"`
	ProjectID       string           `json:"projectId"`
	ProjectName     string           `json:"projectName"`
	RRule           string           `json:"rrule"`
	StartDate       string           `json:"startDate"`
	DefaultTime     string           `json:"defaultTime"`
	DurationMinutes int              `json:"durationMinutes"`
	AllDay          bool             `json:"allDay"`
	Timezone        string           `json:"timezone"`
	IsActive        bool             `json:"isActive"`
	Preview         []OccurrenceView `json:"preview"`
}

// SeriesSummary is one task of the sidebar shelf. It carries just enough to
// render the title and the 循环 tag: the next-3 preview stays in SeriesView, so
// expanding a project costs one light query instead of one per series.
type SeriesSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	ProjectID string `json:"projectId"`
	RRule     string `json:"rrule"`
	IsActive  bool   `json:"isActive"`
}

// ProjectRequest is the create/update payload of a project.
type ProjectRequest struct {
	Name       string `json:"name"`
	Color      string `json:"color"`
	SortOrder  int    `json:"sortOrder"`
	IsArchived bool   `json:"isArchived"`
}

// ProjectView is one sidebar project plus its size.
//
// ListProjects returns every project (archived included) and then ONE synthetic
// row for the 未分组 bucket (ID "", IsUngrouped true, SeriesCount of the series
// without a project). The count comes from the same aggregate query, so the
// query count never grows with the number of projects.
type ProjectView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	SortOrder   int    `json:"sortOrder"`
	IsArchived  bool   `json:"isArchived"`
	SeriesCount int    `json:"seriesCount"`
	IsUngrouped bool   `json:"isUngrouped,omitempty"`
}

// UpdateSeriesResult carries the rule-change warnings.
type UpdateSeriesResult struct {
	Series   SeriesView `json:"series"`
	Warnings []string   `json:"warnings"`
}

// OverrideRequest moves a single occurrence.
type OverrideRequest struct {
	StartMS int64 `json:"startMs"`
	EndMS   int64 `json:"endMs"`
	AllDay  bool  `json:"allDay"`
}

// SyncStatus feeds the tray state and the header.
type SyncStatus struct {
	State          string `json:"state"`
	LastSyncAt     int64  `json:"lastSyncAt"`
	LastError      string `json:"lastError"`
	PendingChanges int    `json:"pendingChanges"`
	// Warnings are the degradations of the last round: a read-only calendar the
	// server refused to REPORT. It is additive (an older frontend simply ignores
	// it) and never sets LastError.
	Warnings []string `json:"warnings"`
}

// CalendarView is one registered calendar.
type CalendarView struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	URL         string `json:"url"`
	DisplayName string `json:"displayName"`
	// Color is the swatch the UI paints: the user's override when set, otherwise
	// the colour the server publishes.
	Color         string `json:"color"`
	ColorOverride string `json:"colorOverride"`
	IsRead        bool   `json:"isRead"`
	IsWrite       bool   `json:"isWrite"`
	LastSyncAt    int64  `json:"lastSyncAt"`
	LastError     string `json:"lastError"`
}

// Settings is the non-sensitive configuration. Password fields are write-only:
// they are routed to the DPAPI store and never echoed back.
type Settings struct {
	WeComURL            string `json:"wecomUrl"`
	WeComUsername       string `json:"wecomUsername"`
	ICloudURL           string `json:"icloudUrl"`
	ICloudUsername      string `json:"icloudUsername"`
	WriteCalendarID     string `json:"writeCalendarId"`
	SyncIntervalMinutes int    `json:"syncIntervalMinutes"`
	ReadWindowWeeks     int    `json:"readWindowWeeks"`
	WindowDays          int    `json:"windowDays"`
	LaunchAtStartup     bool   `json:"launchAtStartup"`
	Theme               string `json:"theme"`
	// AutostartPending is true when the saved switch does not match the machine
	// yet (registry write failed). The UI must not show it as active.
	AutostartPending bool `json:"autostartPending"`
	// ReadCalendarIDs is the set of calendars ticked as read-only (is_read).
	// A nil list leaves the current selection untouched; an empty list clears it.
	ReadCalendarIDs []string `json:"readCalendarIds"`
	// Write-only inputs (json tag keeps them accepted from the UI).
	WeComPassword  string `json:"wecomPassword,omitempty"`
	ICloudPassword string `json:"icloudPassword,omitempty"`
	// PasswordStored reports whether a password exists, without revealing it.
	WeComPasswordStored  bool `json:"wecomPasswordStored"`
	ICloudPasswordStored bool `json:"icloudPasswordStored"`
	// AI chat endpoint (OpenAI-compatible). APIKey is write-only and goes
	// to the DPAPI vault; AIKeyStored reports its existence.
	AIBaseURL   string `json:"aiBaseUrl"`
	AIModel     string `json:"aiModel"`
	AIKeyStored bool   `json:"aiKeyStored"`
	AIAPIKey    string `json:"aiApiKey,omitempty"`
}

// ConnectionResult is the "测试连接" outcome.
type ConnectionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// ICSSubscriptionRequest adds one subscribed .ics feed. Name and color are
// optional: an empty name falls back to the URL host, an empty colour follows
// the palette fallback of the week view.
type ICSSubscriptionRequest struct {
	URL   string `json:"url"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// Settings keys stored in the settings table.
const (
	settingWeComURL         = "wecom.url"
	settingWeComUser        = "wecom.username"
	settingICloudURL        = "icloud.url"
	settingICloudUser       = "icloud.username"
	settingWriteCalendarID  = "icloud.write_calendar_id"
	settingSyncInterval     = "sync.interval_minutes"
	settingReadWindowWeeks  = "sync.read_window_weeks"
	settingWindowDays       = "materialize.window_days"
	settingLaunchAtStartup  = "app.launch_at_startup"
	settingAutostartPending = "app.autostart_pending"
	settingTheme            = "app.theme"
	settingNeedsStartupSync = "app.needs_startup_sync"
	settingAIBaseURL        = "ai.base_url"
	settingAIModel          = "ai.model"
	settingLastSyncAt       = "sync.last_sync_at"
	settingLastError        = "sync.last_error"
)

// syncSkipNotice is the warning shown when "立即同步" lands on a round that is
// still running. It is a skip, never an error: the frontend renders it in the
// warning list, lastError stays empty and the tray does not turn red.
const syncSkipNotice = "已有一轮同步在进行，本次请求已跳过"

// appendWarning adds one notice to a warning list without duplicating it (two
// clicks on "立即同步" during the same round must not stack up).
func appendWarning(list []string, warning string) []string {
	for _, existing := range list {
		if existing == warning {
			return list
		}
	}
	return append(append([]string(nil), list...), warning)
}

// App is the Wails binding surface.
type App struct {
	mu        sync.Mutex
	ctx       context.Context
	st        *store.Store
	vault     secret.Store
	logger    *secret.Logger
	engine    *syncengine.Engine
	startupEr error
	syncing   bool
	lastError string
	lastSync  int64
	// warnings are the per-calendar degradations of the last round.
	warnings []string
	// quitting is set by an explicit "退出" and lets beforeClose release the
	// window instead of hiding it.
	quitting bool
	tray     *trayController
	// diag is the log sink (stderr + the bounded onelook.log once startup
	// attached it).
	diag *diagWriter
	// logFile is the attached log file, closed at shutdown.
	logFile *rotatingFile
	// autostart owns the HKCU Run entry; nil disables the feature (tests, other
	// platforms) instead of touching a real registry.
	autostart *lifecycle.Autostart
	// nowFn is the injectable clock (zero value = time.Now).
	nowFn func() time.Time

	syncCancel context.CancelFunc
	syncWG     sync.WaitGroup

	// api is the loopback HTTP surface used by onelook-cli (see api_server.go).
	apiMu sync.Mutex
	api   *localAPI
}

// NewApp builds the app shell; real resources are opened in startup.
func NewApp() *App {
	diag := newDiagWriter(os.Stderr)
	return &App{
		logger:    secret.NewLogger(diag),
		diag:      diag,
		autostart: lifecycle.NewAutostart(lifecycle.DefaultRegistry()),
	}
}

// now is the app clock; tests pin it through nowFn.
func (a *App) now() time.Time {
	if a.nowFn != nil {
		return a.nowFn()
	}
	return time.Now()
}

// dataDir resolves the writable data directory (override: ONELOOK_DATA_DIR).
//
// It is the same directory onelook-cli reads runtime.json from, so the app and
// the CLI can never disagree about where the database lives.
func dataDir() string {
	return apiconfig.DataDir()
}

// startup opens the database, the credential vault and materializes the window.
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	dir := dataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		a.startupEr = fmt.Errorf("onelook: create data dir: %w", err)
		return
	}
	st, err := store.Open(filepath.Join(dir, "onelook.db"))
	if err != nil {
		a.startupEr = fmt.Errorf("onelook: open database: %w", err)
		return
	}
	a.st = st

	// Diagnostics: onelook.log inside the data directory (%APPDATA%\OneLook on
	// Windows). The file is bounded and redacted; failing to open it only costs
	// the file copy, never the start.
	if err := a.attachLogFile(dir); err != nil {
		a.logger.Printf("%s: log file unavailable (%v); logging to stderr only", lifecycle.AppName, err)
	}

	vault, vaultErr := secret.NewDPAPI(filepath.Join(dir, "secrets"))
	var vaultStore secret.Store = vault
	if vaultErr != nil {
		// Without DPAPI the app still runs, but passwords cannot be stored.
		a.logger.Printf("%s: credential store unavailable (%v); passwords will not be saved", lifecycle.AppName, vaultErr)
		vaultStore = secret.NewMemory()
	}
	a.vault = vaultStore
	a.logger.SetSecrets(a.loadSecretValues()...)

	engine := syncengine.New(st)
	engine.Now = time.Now
	engine.Logf = a.logger.Printf
	engine.RedactError = a.redactError
	engine.Credentials = a.providerCredentials
	engine.ProviderURL = a.providerURL
	engine.ReadWindowWeeks = a.readWindowWeeks
	a.applyWriteCalendar(ctx, st, engine)
	a.engine = engine

	// Restore the previous round's status so the tray matches GetSyncStatus
	// before the first round of this session.
	if all, err := st.AllSettings(ctx); err == nil {
		a.lastError = all[settingLastError]
		if v, parseErr := strconv.ParseInt(strings.TrimSpace(all[settingLastSyncAt]), 10, 64); parseErr == nil {
			a.lastSync = v
		}
	}

	// Materialize the window on start before the UI asks for data.
	if _, err := recurrence.MaterializeAll(ctx, st, time.Now()); err != nil {
		a.logger.Printf("%s: startup materialize failed: %v", lifecycle.AppName, err)
		a.lastError = err.Error()
	} else {
		a.refreshTray()
	}

	// The Run entry follows the saved switch. Rewriting it on every
	// start is the self-heal path for a moved executable.
	a.reconcileAutostart(ctx, st)

	// The timer keeps the tray in sync with the settings (default every 5 min)
	// and stops with the app's context.
	a.startScheduler(ctx)

	// The local CLI API is always on: loopback only, no token (single-user).
	// A bind failure must not stop the app, only lose the CLI surface.
	if err := a.startAPIServer(); err != nil {
		a.logger.Printf("%s: local API unavailable: %v", lifecycle.AppName, err)
	}

	// A previous shutdown with unsynced changes asks for an early round.
	if v, ok, err := st.GetSetting(ctx, settingNeedsStartupSync); err == nil && ok && v == "1" {
		// Tracked like the scheduler so shutdown waits for it before the
		// database closes.
		a.syncWG.Add(1)
		go func() {
			defer a.syncWG.Done()
			if _, err := a.runSyncRound(ctx); err != nil && !errors.Is(err, syncengine.ErrSyncInProgress) {
				a.logger.Printf("%s: startup sync: %v", lifecycle.AppName, err)
			}
		}()
	}
}

// shutdown applies the exit policy.
func (a *App) shutdown(_ context.Context) {
	a.stopAPIServer()
	a.stopScheduler()
	if a.st == nil {
		return
	}
	// Give an in-flight manual round a moment to finish before the database
	// closes; the scheduler is already stopped at this point.
	a.waitForIdleSync(2 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dirty, err := a.st.CountDirtyOccurrences(ctx)
	if err != nil {
		a.logger.Printf("%s: shutdown could not count unsynced changes: %v", lifecycle.AppName, err)
	}
	a.mu.Lock()
	lastError := a.lastError
	a.mu.Unlock()
	outcome := lifecycle.PlanShutdown(lifecycle.ShutdownInput{
		DirtyOccurrences: dirty,
		NetworkOK:        lastError == "",
	})
	a.logger.Printf("%s", outcome.LogLine)
	if outcome.SyncOnNextStart {
		_ = a.st.SetSetting(ctx, settingNeedsStartupSync, "1")
	} else {
		_ = a.st.SetSetting(ctx, settingNeedsStartupSync, "0")
	}
	_ = a.st.ExportToFile(ctx, filepath.Join(dataDir(), "onelook-export.json"))
	// Take the handle out of the app before closing it: a late caller then gets
	// ErrNotReady from storeReady instead of a closed database.
	a.mu.Lock()
	closing := a.st
	a.st = nil
	a.mu.Unlock()
	if err := closing.Close(); err != nil {
		a.logger.Printf("%s: close database: %v", lifecycle.AppName, err)
	}
	a.closeLogFile()
}

// beforeClose hides the window instead of quitting.
//
// An explicit quit (tray "退出" / App.Quit) must NOT be swallowed here: Wails asks
// beforeClose first, so hiding and returning true would leave the process alive
// without a tray icon.
func (a *App) beforeClose(ctx context.Context) bool {
	a.mu.Lock()
	quitting := a.quitting
	a.mu.Unlock()
	if quitting {
		return false
	}
	if lifecycle.CloseActionFor() == lifecycle.HideToTray {
		hideAppWindow(ctx)
		return true
	}
	return false
}

// ShowWindow raises the main window (tray menu / second instance).
func (a *App) ShowWindow() {
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	showWindow(ctx)
}

// Quit terminates the process through the normal Wails shutdown path.
//
// The flag is set BEFORE asking Wails to quit: the quit request runs
// OnBeforeClose again, and beforeClose must see the intent or it would hide the
// window and abort the exit. A second click (tray + UI) is a no-op.
func (a *App) Quit() {
	a.mu.Lock()
	if a.quitting {
		a.mu.Unlock()
		return
	}
	a.quitting = true
	ctx := a.ctx
	a.mu.Unlock()
	quitAppFn(ctx)
}

// openSettings raises the window and asks the UI to switch to the settings page.
func (a *App) openSettings() {
	a.ShowWindow()
	a.EmitStatus(eventOpenSettings, map[string]any{"at": time.Now().UnixMilli()})
}

// refreshTray repaints the tray icon from the current state.
func (a *App) refreshTray() {
	a.mu.Lock()
	tray := a.tray
	syncing := a.syncing
	lastErr := a.lastError
	a.mu.Unlock()
	if tray == nil {
		return
	}
	switch {
	case syncing:
		tray.SetState(lifecycle.TraySyncing)
	case lastErr != "":
		tray.SetState(lifecycle.TrayError)
	default:
		tray.SetState(lifecycle.TrayIdle)
	}
}

// storeReady returns the database or a startup error.
func (a *App) storeReady() (*store.Store, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st == nil {
		if a.startupEr != nil {
			return nil, a.startupEr
		}
		return nil, ErrNotReady
	}
	return a.st, nil
}

// GetStartupError lets the UI explain a broken start (e.g. locked database).
func (a *App) GetStartupError() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.startupEr == nil {
		return ""
	}
	return a.startupEr.Error()
}

// ------------------------------------------------------------------ bindings

// GetOccurrences returns local occurrences plus the expanded external events in
// [startMs, endMs).
func (a *App) GetOccurrences(startMs, endMs int64) ([]OccurrenceView, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	if endMs <= startMs {
		return nil, fmt.Errorf("onelook: end (%d) must be after start (%d)", endMs, startMs)
	}
	ctx := context.Background()

	local, err := st.ListOccurrencesInRange(ctx, startMs, endMs)
	if err != nil {
		return nil, err
	}
	// Local occurrences are always shown; hidden statuses are filtered here so a
	// skipped row keeps its place in the "已跳过" list.
	out, err := a.localOccurrenceViews(ctx, st, local, true)
	if err != nil {
		return nil, err
	}

	external, err := st.ListExternalEvents(ctx, startMs, endMs)
	if err != nil {
		return nil, err
	}
	calendarSources, err := a.calendarSources(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range external {
		views, err := expandExternal(e, startMs, endMs, calendarSources[e.CalendarID])
		if err != nil {
			// A broken RRULE in a cached row must not blank the whole week view.
			a.logger.Printf("%s: skip cached event %s: %v", lifecycle.AppName, e.UID, err)
			continue
		}
		out = append(out, views...)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartMS != out[j].StartMS {
			return out[i].StartMS < out[j].StartMS
		}
		return out[i].Title < out[j].Title
	})
	return out, nil
}

// localOccurrenceViews maps stored rows to views, resolving each series once.
// hideClosed drops the statuses the week grid does not render (skipped/deleted).
func (a *App) localOccurrenceViews(ctx context.Context, st *store.Store,
	rows []store.Occurrence, hideClosed bool) ([]OccurrenceView, error) {
	titles := map[string]store.Series{}
	out := make([]OccurrenceView, 0, len(rows))
	for _, o := range rows {
		if hideClosed && (o.Status == store.StatusSkipped || o.Status == store.StatusDeleted) {
			continue
		}
		series, ok := titles[o.SeriesID]
		if !ok {
			loaded, err := st.GetSeries(ctx, o.SeriesID)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					continue
				}
				return nil, err
			}
			series = loaded
			titles[o.SeriesID] = series
		}
		out = append(out, occurrenceView(o, series))
	}
	return out, nil
}

// GetSkippedOccurrences returns the "已跳过" rows of [startMs, endMs).
//
// It is additive: GetOccurrences keeps hiding skipped occurrences, while this
// list makes RestoreOccurrence reachable.
func (a *App) GetSkippedOccurrences(startMs, endMs int64) ([]OccurrenceView, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	if endMs <= startMs {
		return nil, fmt.Errorf("onelook: end (%d) must be after start (%d)", endMs, startMs)
	}
	ctx := context.Background()
	rows, err := st.ListSkippedOccurrences(ctx, startMs, endMs)
	if err != nil {
		return nil, err
	}
	views, err := a.localOccurrenceViews(ctx, st, rows, false)
	if err != nil {
		return nil, err
	}
	if views == nil {
		views = []OccurrenceView{}
	}
	return views, nil
}

func (a *App) calendarSources(ctx context.Context) (map[string]string, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	cals, err := st.ListCalendars(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(cals))
	for _, c := range cals {
		out[c.ID] = c.Source
	}
	return out, nil
}

func occurrenceView(o store.Occurrence, series store.Series) OccurrenceView {
	v := OccurrenceView{
		ID:        o.ID,
		SeriesID:  o.SeriesID,
		Title:     series.Title,
		Notes:     series.Notes,
		SlotDate:  o.SlotDate,
		Status:    o.Status,
		Source:    "local",
		ProjectID: series.ProjectID,
	}
	if o.StartMS != nil {
		v.StartMS = *o.StartMS
	}
	if o.EndMS != nil {
		v.EndMS = *o.EndMS
	}
	v.AllDay = o.AllDay
	v.SkipReason = o.SkipReason
	if o.PhoneDeletedAt != nil {
		v.PhoneDeletedAt = *o.PhoneDeletedAt
	}
	// The series default of this slot lets the week view tell "dropped back on
	// the default" (→ ResetOccurrence) from "moved" (→ OverrideOccurrence).
	if loc, err := recurrence.LocFor(series.Timezone); err == nil {
		if startMS, endMS, err := recurrence.SlotTimes(series.AllDay, series.DefaultTime,
			series.DefaultDurationMinutes, o.SlotDate, loc); err == nil {
			v.DefaultStartMS, v.DefaultEndMS = startMS, endMS
		}
	}
	return v
}

// expandExternal turns one cached master row into display occurrences, expanding
// RRULE in memory only.
func expandExternal(e store.ExternalEvent, startMs, endMs int64, source string) ([]OccurrenceView, error) {
	if e.StartMS == nil {
		return nil, nil
	}
	if source == "" {
		source = "external"
	}
	duration := int64(0)
	if e.EndMS != nil && *e.EndMS > *e.StartMS {
		duration = *e.EndMS - *e.StartMS
	}
	loc, err := recurrence.LocFor("Asia/Shanghai")
	if err != nil {
		return nil, err
	}
	starts, err := recurrence.ExpandRule(*e.StartMS, duration, e.RRule, loc,
		time.UnixMilli(startMs), time.UnixMilli(endMs))
	if err != nil {
		return nil, err
	}
	out := make([]OccurrenceView, 0, len(starts))
	for _, start := range starts {
		out = append(out, OccurrenceView{
			ID:         fmt.Sprintf("ext-%d-%d", e.ID, start),
			Title:      e.Summary,
			Notes:      e.Description,
			Location:   e.Location,
			StartMS:    start,
			EndMS:      start + duration,
			AllDay:     e.AllDay,
			Status:     "external",
			Source:     source,
			CalendarID: e.CalendarID,
			ReadOnly:   true,
		})
	}
	return out, nil
}

// CreateSeries creates a series and materializes it immediately.
//
// The project is resolved INSIDE the transaction: an unknown project id fails the
// whole transaction, so a half-created series can never reach the database.
func (a *App) CreateSeries(req SeriesRequest) (SeriesView, error) {
	st, err := a.storeReady()
	if err != nil {
		return SeriesView{}, err
	}
	series, err := buildSeries("", req, a.now())
	if err != nil {
		return SeriesView{}, err
	}
	ctx := context.Background()
	var result store.Series
	err = a.edit(func() error {
		return st.WithTx(ctx, func(tx *sql.Tx) error {
			projectID, err := resolveProjectID(tx, req.ProjectID, "")
			if err != nil {
				return err
			}
			series.ProjectID = projectID
			created, err := store.InsertSeriesTx(tx, series)
			if err != nil {
				return err
			}
			result = created
			_, err = recurrence.MaterializeSeriesTx(tx, created, a.now())
			return err
		})
	})
	if err != nil {
		return SeriesView{}, err
	}
	return a.seriesView(ctx, result)
}

// UpdateSeries applies a new definition, warns about destroyed adjustments and
// re-materializes the window.
//
// The project attribution keeps its meaning even under concurrency: the OLD row
// is read inside the same transaction that writes the new one, so a concurrent
// UI change of the project can never be silently overwritten by an unrelated
// title edit that omitted projectId.
func (a *App) UpdateSeries(id string, req SeriesRequest) (UpdateSeriesResult, error) {
	st, err := a.storeReady()
	if err != nil {
		return UpdateSeriesResult{}, err
	}
	ctx := context.Background()
	updated, err := buildSeries(id, req, a.now())
	if err != nil {
		return UpdateSeriesResult{}, err
	}

	loc, err := recurrence.LocFor(updated.Timezone)
	if err != nil {
		return UpdateSeriesResult{}, err
	}
	window := recurrence.ComputeWindow(a.now(), loc)

	var (
		warnings []string
		stored   store.Series
	)
	err = a.edit(func() error {
		return st.WithTx(ctx, func(tx *sql.Tx) error {
			old, err := store.GetSeriesQ(tx, id)
			if err != nil {
				return err
			}
			projectID, err := resolveProjectID(tx, req.ProjectID, old.ProjectID)
			if err != nil {
				return err
			}
			updated.ProjectID = projectID

			inWindow, err := store.ListOccurrencesInSlots(tx, id, window.StartDate, window.EndDateExclusive)
			if err != nil {
				return err
			}
			warnings = recurrence.RuleChangeWarnings(old, updated, inWindow)

			stored, err = store.UpdateSeriesTx(tx, updated)
			if err != nil {
				return err
			}
			// A title/notes edit must reach iCloud without touching the schedule.
			if err := recurrence.MarkWindowDirtyTx(tx, id, window.StartDate, window.EndDateExclusive); err != nil {
				return err
			}
			_, err = recurrence.MaterializeSeriesTx(tx, stored, a.now())
			return err
		})
	})
	if err != nil {
		return UpdateSeriesResult{}, err
	}
	view, err := a.seriesView(ctx, stored)
	if err != nil {
		return UpdateSeriesResult{}, err
	}
	return UpdateSeriesResult{Series: view, Warnings: warnings}, nil
}

// resolveProjectID applies the project attribution semantics shared by
// CreateSeries and UpdateSeries:
//
//	attribution == nil → keep `current` ("" on creation → 未分组)
//	*attribution == "" → clear (未分组)
//	non-empty          → must exist, else the caller's transaction aborts
//
// A whitespace-only value is rejected instead of being treated as "clear": a
// buggy client must not silently drop an attribution.
func resolveProjectID(q store.Querier, attribution *string, current string) (string, error) {
	if attribution == nil {
		return current, nil
	}
	if *attribution == "" {
		return "", nil
	}
	id := strings.TrimSpace(*attribution)
	if id == "" {
		return "", fmt.Errorf("onelook: 项目 ID 不能是空白（清除归属请传空字符串）")
	}
	if err := store.RequireProjectQ(q, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", fmt.Errorf("onelook: 项目不存在: %s", id)
		}
		return "", err
	}
	return id, nil
}

// DeleteSeries deletes every remote event and the local rows.
func (a *App) DeleteSeries(id string) error {
	st, err := a.storeReady()
	if err != nil {
		return err
	}
	ctx := context.Background()
	return a.edit(func() error {
		return st.WithTx(ctx, func(tx *sql.Tx) error {
			if err := recurrence.QueueSeriesDeletesTx(tx, id); err != nil {
				return err
			}
			return store.DeleteSeriesTx(tx, id)
		})
	})
}

// ------------------------------------------------------- project bindings (v3)

// UngroupedProjectName is the synthetic sidebar/dropdown bucket.
const UngroupedProjectName = "未分组"

// projectColorPattern keeps the project colour a plain #RGB / #RRGGBB value so
// the frontend can drop it straight into a style attribute.
var projectColorPattern = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// ListProjects returns every project (archived included) plus the 未分组 bucket
// as one synthetic trailing row (id "", isUngrouped true).
func (a *App) ListProjects() ([]ProjectView, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	counts, err := st.ProjectCounts(context.Background())
	if err != nil {
		return nil, err
	}
	views := make([]ProjectView, 0, len(counts))
	for _, c := range counts {
		views = append(views, projectView(c))
	}
	return views, nil
}

// CreateProject adds a project. Duplicate names are allowed (the id is the
// identity); an empty or too long name is rejected.
func (a *App) CreateProject(req ProjectRequest) (ProjectView, error) {
	st, err := a.storeReady()
	if err != nil {
		return ProjectView{}, err
	}
	name, color, err := validateProjectRequest(req)
	if err != nil {
		return ProjectView{}, err
	}
	ctx := context.Background()
	created, err := st.CreateProject(ctx, store.Project{
		ID:         store.NewID(),
		Name:       name,
		Color:      color,
		SortOrder:  req.SortOrder,
		IsArchived: req.IsArchived,
	})
	if err != nil {
		return ProjectView{}, err
	}
	return a.projectViewFor(ctx, st, created)
}

// UpdateProject renames/recolours/reorders/archives one project.
func (a *App) UpdateProject(id string, req ProjectRequest) (ProjectView, error) {
	st, err := a.storeReady()
	if err != nil {
		return ProjectView{}, err
	}
	if strings.TrimSpace(id) == "" {
		return ProjectView{}, fmt.Errorf("onelook: 项目 ID 不能为空")
	}
	name, color, err := validateProjectRequest(req)
	if err != nil {
		return ProjectView{}, err
	}
	ctx := context.Background()
	updated, err := st.UpdateProject(ctx, store.Project{
		ID:         id,
		Name:       name,
		Color:      color,
		SortOrder:  req.SortOrder,
		IsArchived: req.IsArchived,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ProjectView{}, fmt.Errorf("onelook: 项目不存在: %s", id)
		}
		return ProjectView{}, err
	}
	return a.projectViewFor(ctx, st, updated)
}

// DeleteProject unbinds the project and deletes only the project row itself:
// series, occurrences, UIDs, statuses and the remote events are untouched — the
// series simply become 未分组. Deleting the schedule is DeleteSeries' job.
func (a *App) DeleteProject(id string) error {
	st, err := a.storeReady()
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("onelook: 项目 ID 不能为空")
	}
	ctx := context.Background()
	err = a.edit(func() error {
		return st.WithTx(ctx, func(tx *sql.Tx) error {
			return store.DeleteProjectTx(tx, id)
		})
	})
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("onelook: 项目不存在: %s", id)
	}
	return err
}

// validateProjectRequest mirrors the store guard with the user-facing messages.
func validateProjectRequest(req ProjectRequest) (name, color string, err error) {
	name = strings.TrimSpace(req.Name)
	if name == "" {
		return "", "", fmt.Errorf("onelook: 项目名不能为空")
	}
	if len([]rune(name)) > 60 {
		return "", "", fmt.Errorf("onelook: 项目名过长（最多 60 字）")
	}
	color = strings.TrimSpace(req.Color)
	if color != "" && !projectColorPattern.MatchString(color) {
		return "", "", fmt.Errorf("onelook: 颜色必须是 #RGB 或 #RRGGBB")
	}
	return name, color, nil
}

// projectView maps one aggregate row to the binding shape.
func projectView(c store.ProjectCount) ProjectView {
	v := ProjectView{
		ID:          c.ID,
		Name:        c.Name,
		Color:       c.Color,
		SortOrder:   c.SortOrder,
		IsArchived:  c.IsArchived,
		SeriesCount: c.SeriesCount,
		IsUngrouped: c.Ungrouped,
	}
	if c.Ungrouped {
		v.Name = UngroupedProjectName
		v.IsArchived = false
		v.SortOrder = 0
	}
	return v
}

// projectViewFor builds one project view with its series count.
func (a *App) projectViewFor(ctx context.Context, st *store.Store, p store.Project) (ProjectView, error) {
	count, err := st.CountProjectSeries(ctx, p.ID)
	if err != nil {
		return ProjectView{}, err
	}
	return ProjectView{
		ID:          p.ID,
		Name:        p.Name,
		Color:       p.Color,
		SortOrder:   p.SortOrder,
		IsArchived:  p.IsArchived,
		SeriesCount: count,
	}, nil
}

// OverrideOccurrence moves one occurrence; dropping it back on the series default
// returns it to active.
func (a *App) OverrideOccurrence(id string, req OverrideRequest) (OccurrenceView, error) {
	st, err := a.storeReady()
	if err != nil {
		return OccurrenceView{}, err
	}
	if req.EndMS <= req.StartMS {
		return OccurrenceView{}, fmt.Errorf("onelook: end must be after start")
	}
	ctx := context.Background()
	var view OccurrenceView
	err = a.edit(func() error {
		return st.WithTx(ctx, func(tx *sql.Tx) error {
			o, err := store.GetOccurrenceQ(tx, id)
			if err != nil {
				return err
			}
			series, err := store.GetSeriesQ(tx, o.SeriesID)
			if err != nil {
				return err
			}
			loc, err := recurrence.LocFor(series.Timezone)
			if err != nil {
				return err
			}
			slot, err := slotOf(series, o.SlotDate, loc)
			if err != nil {
				return err
			}

			startMS, endMS := req.StartMS, req.EndMS
			if req.AllDay {
				// An all-day occurrence is a whole-date range with an exclusive
				// DTEND. Snap here so a mid-day or sub-day payload can never reach
				// the ICS writer, where it would fail the entire sync round.
				startMS, endMS = recurrence.AllDaySpan(startMS, endMS, loc)
			}

			sameAsDefault := slot.StartMS == startMS && slot.EndMS == endMS && slot.AllDay == req.AllDay
			if sameAsDefault {
				err = recurrence.ResetToDefault(&o, slot)
			} else {
				err = recurrence.Move(&o, startMS, endMS, req.AllDay)
			}
			if err != nil {
				return err
			}
			if err := store.SaveOccurrenceTx(tx, o); err != nil {
				return err
			}
			view = occurrenceView(o, series)
			return nil
		})
	})
	return view, err
}

// SkipOccurrence marks one occurrence skipped.
func (a *App) SkipOccurrence(id string) error {
	st, err := a.storeReady()
	if err != nil {
		return err
	}
	ctx := context.Background()
	return a.edit(func() error {
		return st.WithTx(ctx, func(tx *sql.Tx) error {
			o, err := store.GetOccurrenceQ(tx, id)
			if err != nil {
				return err
			}
			if err := recurrence.Skip(&o, store.SkipReasonUser); err != nil {
				return err
			}
			return store.UpdateOccurrenceTx(tx, o)
		})
	})
}

// RestoreOccurrence un-skips one occurrence, keeping any override.
func (a *App) RestoreOccurrence(id string) (OccurrenceView, error) {
	st, err := a.storeReady()
	if err != nil {
		return OccurrenceView{}, err
	}
	ctx := context.Background()
	var view OccurrenceView
	err = a.edit(func() error {
		return st.WithTx(ctx, func(tx *sql.Tx) error {
			o, err := store.GetOccurrenceQ(tx, id)
			if err != nil {
				return err
			}
			series, err := store.GetSeriesQ(tx, o.SeriesID)
			if err != nil {
				return err
			}
			loc, err := recurrence.LocFor(series.Timezone)
			if err != nil {
				return err
			}
			slot, err := slotOf(series, o.SlotDate, loc)
			if err != nil {
				return err
			}
			if err := recurrence.Restore(&o, slot); err != nil {
				return err
			}
			if err := store.UpdateOccurrenceTx(tx, o); err != nil {
				return err
			}
			view = occurrenceView(o, series)
			return nil
		})
	})
	return view, err
}

// ResetOccurrence returns one occurrence to its series default (status=active,
// override cleared) — the "拖回默认位置" action. It is additive: the
// binding surface keeps every method it lists.
func (a *App) ResetOccurrence(id string) (OccurrenceView, error) {
	st, err := a.storeReady()
	if err != nil {
		return OccurrenceView{}, err
	}
	ctx := context.Background()
	var view OccurrenceView
	err = a.edit(func() error {
		return st.WithTx(ctx, func(tx *sql.Tx) error {
			o, err := store.GetOccurrenceQ(tx, id)
			if err != nil {
				return err
			}
			series, err := store.GetSeriesQ(tx, o.SeriesID)
			if err != nil {
				return err
			}
			loc, err := recurrence.LocFor(series.Timezone)
			if err != nil {
				return err
			}
			slot, err := slotOf(series, o.SlotDate, loc)
			if err != nil {
				return err
			}
			if err := recurrence.ResetToDefault(&o, slot); err != nil {
				return err
			}
			if err := store.UpdateOccurrenceTx(tx, o); err != nil {
				return err
			}
			view = occurrenceView(o, series)
			return nil
		})
	})
	return view, err
}

// ListSeries returns every series (inactive ones included), so the sidebar can
// expand a project into the tasks filed under it.
func (a *App) ListSeries() ([]SeriesSummary, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	rows, err := st.ListSeries(context.Background())
	if err != nil {
		return nil, err
	}
	out := make([]SeriesSummary, 0, len(rows))
	for _, s := range rows {
		out = append(out, SeriesSummary{
			ID: s.ID, Title: s.Title, ProjectID: s.ProjectID,
			RRule: s.RRule, IsActive: s.IsActive,
		})
	}
	return out, nil
}

// GetSeries returns one series definition with its next-3 preview, which is what
// the "编辑整个系列" dialog loads. Additive to the binding surface.
func (a *App) GetSeries(id string) (SeriesView, error) {
	st, err := a.storeReady()
	if err != nil {
		return SeriesView{}, err
	}
	series, err := st.GetSeries(context.Background(), id)
	if err != nil {
		return SeriesView{}, err
	}
	return a.seriesView(context.Background(), series)
}

// TriggerSync runs one real synchronisation round now.
//
// Errors are also pushed as sync:error so the UI can show them without polling;
// a failed round leaves the local data intact and the next round retries.
func (a *App) TriggerSync() error {
	if _, err := a.storeReady(); err != nil {
		return err
	}
	_, err := a.runSyncRound(context.Background())
	return err
}

// runSyncRound drives the tray state and the frontend events around one round.
func (a *App) runSyncRound(ctx context.Context) (syncengine.SyncResult, error) {
	a.mu.Lock()
	engine := a.engine
	a.mu.Unlock()
	if engine == nil {
		return syncengine.SyncResult{}, ErrNotReady
	}

	a.mu.Lock()
	a.syncing = true
	a.mu.Unlock()
	a.refreshTray()
	if status, err := a.GetSyncStatus(); err == nil {
		a.EmitStatus(eventSyncStatus, status)
	}

	result, err := engine.SyncOnce(ctx)
	if errors.Is(err, syncengine.ErrSyncInProgress) {
		// Another round already owns the round gate and the tray. "立即同步"
		// landing on a running round is a skip, not a failure: no error, no red
		// tray, no lastError write — just a warning so the click has feedback.
		a.mu.Lock()
		a.warnings = appendWarning(a.warnings, syncSkipNotice)
		a.mu.Unlock()
		a.logger.Printf("%s: %s", lifecycle.AppName, syncSkipNotice)
		if status, statusErr := a.GetSyncStatus(); statusErr == nil {
			a.EmitStatus(eventSyncStatus, status)
		}
		return result, nil
	}

	finished := result.FinishedAt
	if finished.IsZero() {
		finished = time.Now()
	}
	message := ""
	if err != nil {
		message = err.Error()
	}
	a.mu.Lock()
	a.syncing = false
	a.lastError = message
	a.lastSync = finished.UnixMilli()
	a.warnings = append([]string(nil), result.Warnings...)
	a.mu.Unlock()

	a.persistSyncStatus(message, finished)
	a.refreshTray()

	status, statusErr := a.GetSyncStatus()
	if statusErr != nil {
		a.logger.Printf("%s: read sync status: %v", lifecycle.AppName, statusErr)
	}
	if err != nil {
		a.EmitStatus(eventSyncError, status)
	} else {
		a.EmitStatus(eventSyncStatus, status)
	}
	if result.OccurrencesChanged {
		// Step 6: the materialized occurrence list changed.
		a.EmitStatus(eventOccurrenceChange, map[string]any{"at": finished.UnixMilli()})
	}
	return result, err
}

// persistSyncStatus stores the last round so GetSyncStatus survives a restart.
func (a *App) persistSyncStatus(message string, at time.Time) {
	st, err := a.storeReady()
	if err != nil {
		return
	}
	ctx := context.Background()
	if err := st.SetSetting(ctx, settingLastSyncAt, strconv.FormatInt(at.UnixMilli(), 10)); err != nil {
		a.logger.Printf("%s: store last sync time: %v", lifecycle.AppName, err)
	}
	if err := st.SetSetting(ctx, settingLastError, message); err != nil {
		a.logger.Printf("%s: store last sync error: %v", lifecycle.AppName, err)
	}
}

// GetSyncStatus reports the tray state, the last round and the pending queue.
func (a *App) GetSyncStatus() (SyncStatus, error) {
	st, err := a.storeReady()
	if err != nil {
		return SyncStatus{}, err
	}
	ctx := context.Background()
	pending, err := st.CountDirtyOccurrences(ctx)
	if err != nil {
		return SyncStatus{}, err
	}
	deletes, err := st.ListPendingDeletes(ctx)
	if err != nil {
		return SyncStatus{}, err
	}
	all, err := st.AllSettings(ctx)
	if err != nil {
		return SyncStatus{}, err
	}

	a.mu.Lock()
	syncing := a.syncing
	lastErr := a.lastError
	lastSync := a.lastSync
	warnings := append([]string(nil), a.warnings...)
	a.mu.Unlock()
	if lastSync == 0 {
		if v, parseErr := strconv.ParseInt(strings.TrimSpace(all[settingLastSyncAt]), 10, 64); parseErr == nil {
			lastSync = v
		}
	}
	if lastErr == "" {
		lastErr = all[settingLastError]
	}
	if warnings == nil {
		// Always a list: the UI treats null and [] the same, but a stable shape
		// keeps the JSON contract simple.
		warnings = []string{}
	}

	state := string(lifecycle.TrayIdle)
	switch {
	case syncing:
		state = string(lifecycle.TraySyncing)
	case lastErr != "":
		state = string(lifecycle.TrayError)
	}
	return SyncStatus{
		State:          state,
		LastSyncAt:     lastSync,
		LastError:      lastErr,
		PendingChanges: pending + len(deletes),
		Warnings:       warnings,
	}, nil
}

// GetCalendars lists the registered calendars.
func (a *App) GetCalendars() ([]CalendarView, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	cals, err := st.ListCalendars(context.Background())
	if err != nil {
		return nil, err
	}
	return calendarViews(cals), nil
}

// LoadCalendars runs the real discovery flow and registers what it finds.
// Selection (is_read / is_write) stays a user decision; the first
// run auto-selects the "Sp Sync" write candidate.
func (a *App) LoadCalendars(source string) ([]CalendarView, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	src, err := parseCalendarSource(source)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	engine := a.engine
	a.mu.Unlock()
	if engine == nil {
		return nil, ErrNotReady
	}
	cals, err := engine.LoadCalendars(context.Background(), src)
	if err != nil {
		return nil, err
	}
	// Discovery may have produced the first write calendar.
	a.applyWriteCalendar(context.Background(), st, engine)
	return calendarViews(cals), nil
}

// SetCalendarColor stores (or clears) the user's colour for one calendar.
//
// iCloud answers its colour in the Apple namespace and some providers answer
// none at all, so the user can always pick a colour in Settings. The override
// lives in its own column: a later discovery refreshes the server colour but can
// never overwrite the choice. "" means "follow the server".
func (a *App) SetCalendarColor(id, color string) ([]CalendarView, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("onelook: empty calendar id")
	}
	color = strings.TrimSpace(color)
	if color != "" && !projectColorPattern.MatchString(color) {
		return nil, fmt.Errorf("onelook: 颜色必须是 #RGB 或 #RRGGBB")
	}
	if err := st.SetCalendarColor(context.Background(), id, color); err != nil {
		return nil, err
	}
	return a.GetCalendars()
}

// TestConnection verifies one provider at discovery level; the result is already
// redacted by the engine.
func (a *App) TestConnection(source string) (ConnectionResult, error) {
	src, err := parseCalendarSource(source)
	if err != nil {
		return ConnectionResult{Message: err.Error()}, nil
	}
	if _, err := a.storeReady(); err != nil {
		return ConnectionResult{}, err
	}
	a.mu.Lock()
	engine := a.engine
	a.mu.Unlock()
	if engine == nil {
		return ConnectionResult{Message: ErrNotReady.Error()}, nil
	}
	check := engine.TestConnection(context.Background(), src)
	return ConnectionResult{OK: check.OK, Message: check.Message}, nil
}

// ------------------------------------------------------------------ 订阅 ICS

// AddICSSubscription registers one read-only .ics feed and ticks it as a read
// calendar, so the next round caches it. Re-subscribing the same URL updates the
// name/colour instead of registering a second row (calendars.id is derived from
// source+url).
//
// The URL is validated here as well as in the fetcher: this is the boundary that
// refuses a non-http(s) address or one with credentials inside it before anything
// reaches SQLite (and therefore the JSON export).
func (a *App) AddICSSubscription(req ICSSubscriptionRequest) ([]CalendarView, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	target, err := subscriptionURL(req.URL)
	if err != nil {
		return nil, err
	}
	color := strings.TrimSpace(req.Color)
	if color != "" && !projectColorPattern.MatchString(color) {
		return nil, fmt.Errorf("onelook: 颜色必须是 #RGB 或 #RRGGBB")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = subscriptionHost(target)
	}
	cal := store.Calendar{
		ID:          store.CalendarID(store.SourceICS, target),
		Source:      store.SourceICS,
		URL:         target,
		DisplayName: name,
		IsRead:      true,
	}
	ctx := context.Background()
	if err := a.edit(func() error { return st.UpsertCalendar(ctx, cal) }); err != nil {
		return nil, err
	}
	if color != "" {
		// A feed publishes no colour of its own, so the user's pick is always the
		// override column: discovery can never overwrite it.
		if err := a.edit(func() error { return st.SetCalendarColor(ctx, cal.ID, color) }); err != nil {
			return nil, err
		}
	}
	return a.GetCalendars()
}

// DeleteCalendar unsubscribes one ICS feed, dropping its cached events with it.
//
// CalDAV registrations are only unticked, never deleted: they are the product of a
// discovery round and can come back at any moment, while a subscription exists
// only because the user pasted it.
func (a *App) DeleteCalendar(id string) ([]CalendarView, error) {
	st, err := a.storeReady()
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("onelook: empty calendar id")
	}
	ctx := context.Background()
	cals, err := st.ListCalendars(ctx)
	if err != nil {
		return nil, err
	}
	found := false
	for _, cal := range cals {
		if cal.ID == id && cal.Source == store.SourceICS {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("onelook: 只有 ICS 订阅可以删除")
	}
	if err := a.edit(func() error { return st.DeleteCalendar(ctx, id) }); err != nil {
		return nil, err
	}
	return a.GetCalendars()
}

// TestICSFeed is the "测试订阅" button: one GET plus the real parse, no writes.
func (a *App) TestICSFeed(url string) (ConnectionResult, error) {
	if _, err := a.storeReady(); err != nil {
		return ConnectionResult{}, err
	}
	target, err := subscriptionURL(url)
	if err != nil {
		return ConnectionResult{Message: err.Error()}, nil
	}
	a.mu.Lock()
	engine := a.engine
	a.mu.Unlock()
	if engine == nil {
		return ConnectionResult{Message: ErrNotReady.Error()}, nil
	}
	check := engine.TestFeedURL(context.Background(), target)
	return ConnectionResult{OK: check.OK, Message: check.Message}, nil
}

// subscriptionURL is the config boundary of a subscription address.
func subscriptionURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("onelook: 请填写订阅地址")
	}
	if err := netguard.Validate(trimmed); err != nil {
		return "", fmt.Errorf("onelook: 订阅地址不可用：%v", err)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("onelook: 订阅地址无法解析：%v", err)
	}
	if parsed.User != nil {
		// Credentials would land in SQLite and in the JSON export.
		return "", fmt.Errorf("onelook: 订阅地址里不能带账号密码")
	}
	return trimmed, nil
}

// subscriptionHost is the default name of a feed: the host, which is always
// readable and never a 16-char hash.
func subscriptionHost(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return raw
	}
	return parsed.Hostname()
}

func parseCalendarSource(source string) (caldav.Source, error) {
	switch caldav.Source(strings.TrimSpace(source)) {
	case caldav.SourceWeCom:
		return caldav.SourceWeCom, nil
	case caldav.SourceICloud:
		return caldav.SourceICloud, nil
	}
	return "", fmt.Errorf("onelook: unknown source %q", source)
}

func calendarViews(cals []store.Calendar) []CalendarView {
	out := make([]CalendarView, 0, len(cals))
	for _, c := range cals {
		color := c.Color
		if c.ColorOverride != "" {
			color = c.ColorOverride
		}
		v := CalendarView{
			ID: c.ID, Source: c.Source, URL: c.URL,
			DisplayName: c.DisplayName, Color: color, ColorOverride: c.ColorOverride,
			IsRead: c.IsRead, IsWrite: c.IsWrite, LastError: c.LastError,
		}
		if c.LastSyncAt != nil {
			v.LastSyncAt = *c.LastSyncAt
		}
		out = append(out, v)
	}
	return out
}

// GetSettings returns the non-sensitive settings; passwords are never echoed.
func (a *App) GetSettings() (Settings, error) {
	st, err := a.storeReady()
	if err != nil {
		return Settings{}, err
	}
	ctx := context.Background()
	all, err := st.AllSettings(ctx)
	if err != nil {
		return Settings{}, err
	}
	s := Settings{
		WeComURL:            all[settingWeComURL],
		WeComUsername:       all[settingWeComUser],
		ICloudURL:           all[settingICloudURL],
		ICloudUsername:      all[settingICloudUser],
		WriteCalendarID:     all[settingWriteCalendarID],
		SyncIntervalMinutes: intSetting(all, settingSyncInterval, 5),
		ReadWindowWeeks:     intSetting(all, settingReadWindowWeeks, 4),
		WindowDays:          intSetting(all, settingWindowDays, recurrence.WindowDays),
		LaunchAtStartup:     all[settingLaunchAtStartup] == "1",
		Theme:               all[settingTheme],
		AutostartPending:    all[settingAutostartPending] == "1",
		AIBaseURL:           all[settingAIBaseURL],
		AIModel:             all[settingAIModel]}
	// The calendars table is the source of truth for the read/write selection;
	// the settings row only mirrors the write calendar for diagnostics.
	if cals, listErr := st.ListCalendars(ctx); listErr == nil {
		read := make([]string, 0, len(cals))
		for _, c := range cals {
			if c.IsRead {
				read = append(read, c.ID)
			}
			if c.IsWrite && s.WriteCalendarID == "" {
				s.WriteCalendarID = c.ID
			}
		}
		s.ReadCalendarIDs = read
	}
	if a.vault != nil {
		if _, err := a.vault.Get(secret.AccountWeComPassword); err == nil {
			s.WeComPasswordStored = true
		}
		if _, err := a.vault.Get(secret.AccountICloudPassword); err == nil {
			s.ICloudPasswordStored = true
		}
		if _, err := a.vault.Get(secret.AccountAIApiKey); err == nil {
			s.AIKeyStored = true
		}
	}
	return s, nil
}

// SaveSettings persists configuration; passwords go to DPAPI only.
func (a *App) SaveSettings(s Settings) error {
	st, err := a.storeReady()
	if err != nil {
		return err
	}
	ctx := context.Background()

	// The launch switch also owns a registry value, so its previous state and the
	// "still owed" flag decide whether the OS has to be touched.
	previousStartup, _, err := st.GetSetting(ctx, settingLaunchAtStartup)
	if err != nil {
		return err
	}
	pendingStartup, _, err := st.GetSetting(ctx, settingAutostartPending)
	if err != nil {
		return err
	}

	values := map[string]string{
		settingWeComURL:        strings.TrimSpace(s.WeComURL),
		settingWeComUser:       strings.TrimSpace(s.WeComUsername),
		settingICloudURL:       strings.TrimSpace(s.ICloudURL),
		settingICloudUser:      strings.TrimSpace(s.ICloudUsername),
		settingWriteCalendarID: strings.TrimSpace(s.WriteCalendarID),
		settingSyncInterval:    strconv.Itoa(clampInt(s.SyncIntervalMinutes, 1, 24*60, 5)),
		settingReadWindowWeeks: strconv.Itoa(clampInt(s.ReadWindowWeeks, 1, 8, 4)),
		settingWindowDays:      strconv.Itoa(clampInt(s.WindowDays, 7, 31, recurrence.WindowDays)),
		settingLaunchAtStartup: boolSetting(s.LaunchAtStartup),
		settingTheme:           strings.TrimSpace(s.Theme),
		settingAIBaseURL:       strings.TrimSpace(s.AIBaseURL),
		settingAIModel:         strings.TrimSpace(s.AIModel),
	}
	err = st.WithTx(ctx, func(tx *sql.Tx) error {
		for k, v := range values {
			if err := store.SetSettingTx(tx, k, v); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Calendar selection is a user decision: only one iCloud calendar
	// can be the write target. A nil list means "the caller does not manage the
	// selection" and leaves is_read/is_write alone.
	if s.ReadCalendarIDs != nil {
		if err := st.SetCalendarSelection(ctx, s.ReadCalendarIDs, strings.TrimSpace(s.WriteCalendarID)); err != nil {
			return err
		}
	}

	if a.vault != nil {
		if s.WeComPassword != "" {
			if err := a.vault.Set(secret.AccountWeComPassword, s.WeComPassword); err != nil {
				return fmt.Errorf("onelook: store WeCom password: %w", err)
			}
		}
		if s.ICloudPassword != "" {
			if err := a.vault.Set(secret.AccountICloudPassword, s.ICloudPassword); err != nil {
				return fmt.Errorf("onelook: store iCloud password: %w", err)
			}
		}
		if s.AIAPIKey != "" {
			if err := a.vault.Set(secret.AccountAIApiKey, s.AIAPIKey); err != nil {
				return fmt.Errorf("onelook: store AI API key: %w", err)
			}
		}
	}
	// Keep the write calendar target in sync with the engine.
	a.mu.Lock()
	engine := a.engine
	a.mu.Unlock()
	if engine != nil {
		a.applyWriteCalendar(ctx, st, engine)
	}
	// Apply the launch switch to the real machine. Enabling always
	// re-writes the value (self-heal after a move); disabling only touches the
	// registry when it can be on; a pending failure is retried on every save.
	previousEnabled := previousStartup == "1"
	if s.LaunchAtStartup || previousEnabled || pendingStartup == "1" {
		if err := a.applyAutostart(ctx, st, s.LaunchAtStartup); err != nil {
			// The setting itself is saved; the error tells the UI the machine still
			// owes the change instead of pretending it worked.
			return fmt.Errorf("onelook: 开机启动未生效（设置已保存，会在下次保存或启动时重试）: %w", err)
		}
	}
	// The logger redacts whatever the two provider passwords are, so a botched
	// error message can never print them.
	a.logger.SetSecrets(a.loadSecretValues()...)
	return nil
}

// --------------------------------------------------------------- internals

// edit serialises a UI write with the sync rounds whatever the surface: the
// engine gate is the same mutex SyncOnce holds.
func (a *App) edit(fn func() error) error {
	a.mu.Lock()
	engine := a.engine
	a.mu.Unlock()
	if engine == nil {
		return fn()
	}
	return engine.Edit(fn)
}

// applyWriteCalendar points the engine at the currently selected write calendar.
// The engine fields are read inside a sync round, so the update takes the same
// gate the round holds.
func (a *App) applyWriteCalendar(ctx context.Context, st *store.Store, engine *syncengine.Engine) {
	_ = engine.Edit(func() error {
		cal, err := st.WriteCalendar(ctx)
		if err != nil {
			engine.WriteCalendarURL = ""
			engine.WriteCalendarID = ""
			return nil
		}
		engine.WriteCalendarURL = cal.URL
		engine.WriteCalendarID = cal.ID
		return nil
	})
}

// ------------------------------------------------------------- autostart

// applyAutostart makes the machine match the saved launch switch and records
// whether the switch is still owed.
//
// The setting row is written by SaveSettings before this runs, so a registry
// failure never loses the user's choice: it only marks it as pending.
func (a *App) applyAutostart(ctx context.Context, st *store.Store, enabled bool) error {
	var applyErr error
	if enabled {
		exe, err := lifecycle.ExePath()
		if err != nil {
			applyErr = err
		} else {
			applyErr = a.autostart.Apply(true, exe)
		}
	} else {
		applyErr = a.autostart.Apply(false, "")
	}
	pending := "0"
	if applyErr != nil {
		pending = "1"
	}
	if err := st.SetSetting(ctx, settingAutostartPending, pending); err != nil {
		a.logger.Printf("%s: record autostart state: %v", lifecycle.AppName, err)
	}
	return applyErr
}

// reconcileAutostart re-applies the saved switch at startup. Rewriting an
// enabled entry is the self-heal path for a moved executable; a disabled switch
// never touches the registry.
func (a *App) reconcileAutostart(ctx context.Context, st *store.Store) {
	value, ok, err := st.GetSetting(ctx, settingLaunchAtStartup)
	if err != nil {
		a.logger.Printf("%s: read launch setting: %v", lifecycle.AppName, err)
		return
	}
	if !ok || value != "1" {
		if err := st.SetSetting(ctx, settingAutostartPending, "0"); err != nil {
			a.logger.Printf("%s: record autostart state: %v", lifecycle.AppName, err)
		}
		return
	}
	if err := a.applyAutostart(ctx, st, true); err != nil {
		a.logger.Printf("%s: autostart entry still pending: %v", lifecycle.AppName, err)
	}
}

// waitForIdleSync waits (bounded) until no sync round is running.
func (a *App) waitForIdleSync(budget time.Duration) {
	deadline := time.Now().Add(budget)
	for {
		a.mu.Lock()
		syncing := a.syncing
		a.mu.Unlock()
		if !syncing || time.Now().After(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// loadSecretValues returns the stored provider passwords for redaction. It never
// logs or echoes them (only the logger's mask survives).
func (a *App) loadSecretValues() []string {
	a.mu.Lock()
	vault := a.vault
	a.mu.Unlock()
	if vault == nil {
		return nil
	}
	out := make([]string, 0, 3)
	for _, account := range []string{secret.AccountWeComPassword, secret.AccountICloudPassword, secret.AccountAIApiKey} {
		if value, err := vault.Get(account); err == nil && value != "" {
			out = append(out, value)
		}
	}
	return out
}

// redactError masks the provider passwords in an error before it is logged or
// stored.
func (a *App) redactError(err error) error {
	if err == nil {
		return nil
	}
	return secret.RedactError(err, a.loadSecretValues()...)
}

// providerCredentials resolves one provider's credentials from the settings and
// the DPAPI vault. The password never leaves this process.
func (a *App) providerCredentials(ctx context.Context, source caldav.Source) (caldav.Credentials, error) {
	st, err := a.storeReady()
	if err != nil {
		return caldav.Credentials{}, err
	}
	userKey, account := settingWeComUser, secret.AccountWeComPassword
	if source == caldav.SourceICloud {
		userKey, account = settingICloudUser, secret.AccountICloudPassword
	}
	username, _, err := st.GetSetting(ctx, userKey)
	if err != nil {
		return caldav.Credentials{}, err
	}
	creds := caldav.Credentials{Username: strings.TrimSpace(username)}
	a.mu.Lock()
	vault := a.vault
	a.mu.Unlock()
	if vault == nil {
		return creds, fmt.Errorf("onelook: credential store unavailable; save the %s password again", source)
	}
	password, err := vault.Get(account)
	if err != nil {
		return creds, fmt.Errorf("onelook: no stored %s password; save it in the settings first", source)
	}
	creds.Password = password
	return creds, nil
}

// providerURL resolves the discovery base URL of a provider.
func (a *App) providerURL(ctx context.Context, source caldav.Source) (string, error) {
	st, err := a.storeReady()
	if err != nil {
		return "", err
	}
	switch source {
	case caldav.SourceWeCom:
		value, _, err := st.GetSetting(ctx, settingWeComURL)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(value) == "" {
			return caldav.WeComCalendarEntry, nil
		}
		return strings.TrimSpace(value), nil
	case caldav.SourceICloud:
		value, _, err := st.GetSetting(ctx, settingICloudURL)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(value) == "" {
			return "", fmt.Errorf("onelook: iCloud 地址未配置")
		}
		return strings.TrimSpace(value), nil
	}
	return "", fmt.Errorf("onelook: unknown source %q", source)
}

// readWindowWeeks is the ±weeks window of the external cache.
func (a *App) readWindowWeeks() int {
	st, err := a.storeReady()
	if err != nil {
		return 4
	}
	all, err := st.AllSettings(context.Background())
	if err != nil {
		return 4
	}
	return clampInt(intSetting(all, settingReadWindowWeeks, 4), 1, 8, 4)
}

// syncInterval is the timer period of the scheduler (settings, default 5 min).
func (a *App) syncInterval() time.Duration {
	st, err := a.storeReady()
	if err != nil {
		return defaultSyncInterval
	}
	all, err := st.AllSettings(context.Background())
	if err != nil {
		return defaultSyncInterval
	}
	return syncIntervalFromSettings(all)
}

// seriesView builds the view (with the next 3 slots) from stored data.
func (a *App) seriesView(ctx context.Context, s store.Series) (SeriesView, error) {
	st, err := a.storeReady()
	if err != nil {
		return SeriesView{}, err
	}
	loc, err := recurrence.LocFor(s.Timezone)
	if err != nil {
		return SeriesView{}, err
	}
	now := time.Now()
	slots, err := recurrence.Slots(s, recurrence.WindowFrom(now, 120, loc))
	if err != nil {
		return SeriesView{}, err
	}
	occs, err := st.ListOccurrencesBySeries(ctx, s.ID)
	if err != nil {
		return SeriesView{}, err
	}
	bySlot := make(map[string]store.Occurrence, len(occs))
	for _, o := range occs {
		bySlot[o.SlotDate] = o
	}
	view := SeriesView{
		ID: s.ID, Title: s.Title, Notes: s.Notes, Category: s.Category,
		ProjectID: s.ProjectID,
		RRule:     s.RRule, StartDate: s.StartDate, DefaultTime: s.DefaultTime,
		DurationMinutes: s.DefaultDurationMinutes, AllDay: s.AllDay,
		Timezone: s.Timezone, IsActive: s.IsActive,
	}
	// The project name feeds the sidebar/dialog label; an archived or deleted
	// project simply leaves it empty (the id still identifies the grouping).
	if s.ProjectID != "" {
		if project, err := st.GetProject(ctx, s.ProjectID); err == nil {
			view.ProjectName = project.Name
		}
	}
	for _, slot := range slots {
		if len(view.Preview) == 3 {
			break
		}
		if o, ok := bySlot[slot.Date]; ok {
			if o.Status == store.StatusSkipped || o.Status == store.StatusDeleted {
				continue
			}
			view.Preview = append(view.Preview, occurrenceView(o, s))
			continue
		}
		view.Preview = append(view.Preview, OccurrenceView{
			ID:        "preview-" + slot.Date,
			SeriesID:  s.ID,
			Title:     s.Title,
			SlotDate:  slot.Date,
			StartMS:   slot.StartMS,
			EndMS:     slot.EndMS,
			AllDay:    slot.AllDay,
			Status:    "preview",
			Source:    "local",
			ProjectID: s.ProjectID,
		})
	}
	return view, nil
}

// buildSeries validates a request and returns the row to store.
func buildSeries(id string, req SeriesRequest, now time.Time) (store.Series, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return store.Series{}, fmt.Errorf("onelook: 标题不能为空")
	}
	if len([]rune(title)) > 200 {
		return store.Series{}, fmt.Errorf("onelook: 标题过长")
	}
	startDate := strings.TrimSpace(req.StartDate)
	if _, err := time.Parse("2006-01-02", startDate); err != nil {
		return store.Series{}, fmt.Errorf("onelook: 开始日期必须是 YYYY-MM-DD: %w", err)
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = store.DefaultTimezone
	}
	if _, err := recurrence.LocFor(tz); err != nil {
		return store.Series{}, err
	}
	if id == "" {
		id = store.NewID()
	}
	series := store.Series{
		ID:                     id,
		Title:                  title,
		Notes:                  strings.TrimSpace(req.Notes),
		Category:               strings.TrimSpace(req.Category),
		RRule:                  strings.TrimSpace(req.RRule),
		StartDate:              startDate,
		DefaultTime:            "",
		DefaultDurationMinutes: 0,
		AllDay:                 req.AllDay,
		Timezone:               tz,
		IsActive:               true,
		CreatedAt:              now.UnixMilli(),
	}
	if !req.AllDay {
		hour, minute, err := recurrence.ParseClock(strings.TrimSpace(req.DefaultTime))
		if err != nil {
			return store.Series{}, fmt.Errorf("onelook: 定时计划必须提供 HH:MM 时间: %w", err)
		}
		series.DefaultTime = recurrence.FormatClock(hour, minute)
		duration := req.DurationMinutes
		if duration <= 0 {
			duration = recurrence.DefaultDurationMinutes
		}
		if duration > 24*60 {
			return store.Series{}, fmt.Errorf("onelook: 时长不能超过 24 小时")
		}
		series.DefaultDurationMinutes = duration
	}

	// Dry-run the rule inside a throwaway window so a broken RRULE never reaches
	// the database.
	loc, err := recurrence.LocFor(tz)
	if err != nil {
		return store.Series{}, err
	}
	if _, err := recurrence.Slots(series, recurrence.WindowFrom(now, 60, loc)); err != nil {
		return store.Series{}, fmt.Errorf("onelook: 循环规则无效: %w", err)
	}
	return series, nil
}

// slotOf recomputes the series default times of one slot date.
func slotOf(series store.Series, slotDate string, loc *time.Location) (recurrence.Slot, error) {
	startMS, endMS, err := recurrence.SlotTimes(series.AllDay, series.DefaultTime,
		series.DefaultDurationMinutes, slotDate, loc)
	if err != nil {
		return recurrence.Slot{}, fmt.Errorf("onelook: 计算槽位 %s 失败: %w", slotDate, err)
	}
	return recurrence.Slot{Date: slotDate, StartMS: startMS, EndMS: endMS, AllDay: series.AllDay}, nil
}

func intSetting(values map[string]string, key string, fallback int) int {
	if raw, ok := values[key]; ok {
		if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			return v
		}
	}
	return fallback
}

func clampInt(v, min, max, fallback int) int {
	if v == 0 {
		return fallback
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func boolSetting(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
