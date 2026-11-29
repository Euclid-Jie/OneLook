// Package lifecycle holds the tray/window behaviours that must be testable
// without starting a GUI: single-instance identity, close-to-tray and the
// shutdown policy for still-dirty local changes (PLAN 2 / 12).
package lifecycle

import "fmt"

// AppName is the product name used by the window, tray and binary.
const AppName = "OneLook"

// SingleInstanceID is the Wails SingleInstanceLock id. A second launch must
// raise the existing window instead of opening another instance.
const SingleInstanceID = "onelook-single-instance"

// TrayTooltip is shown when hovering the tray icon.
const TrayTooltip = AppName + " — 本地计划 / 只读日历"

// CloseAction describes what the window close button does.
type CloseAction string

// Close to tray, never quit (PLAN 2 托盘行为).
const (
	HideToTray CloseAction = "hide-to-tray"
	QuitApp    CloseAction = "quit"
)

// CloseActionFor returns the action of the window close button.
func CloseActionFor() CloseAction { return HideToTray }

// TrayState is the tray icon state.
type TrayState string

// Tray icon states (PLAN 8.4).
const (
	TrayIdle    TrayState = "idle"
	TraySyncing TrayState = "syncing"
	TrayError   TrayState = "error"
)

// Valid reports whether s is a known tray state.
func (s TrayState) Valid() bool {
	switch s {
	case TrayIdle, TraySyncing, TrayError:
		return true
	}
	return false
}

// ShutdownInput describes the state at process shutdown.
type ShutdownInput struct {
	// DirtyOccurrences counts local rows still owing a remote write.
	DirtyOccurrences int
	// NetworkOK reports whether the last sync attempt could reach the server.
	NetworkOK bool
}

// ShutdownOutcome is the planned shutdown behaviour.
type ShutdownOutcome struct {
	// LogLine is written on shutdown (never contains credentials).
	LogLine string
	// SyncOnNextStart asks the next launch to sync before refreshing the UI
	// (PLAN 12 "退出时脏数据").
	SyncOnNextStart bool
}

// PlanShutdown decides what to do with unsynced local edits at exit.
func PlanShutdown(in ShutdownInput) ShutdownOutcome {
	if in.DirtyOccurrences <= 0 {
		return ShutdownOutcome{
			LogLine:         fmt.Sprintf("%s: shutdown, no unsynced changes", AppName),
			SyncOnNextStart: false,
		}
	}
	if in.NetworkOK {
		return ShutdownOutcome{
			LogLine:         fmt.Sprintf("%s: shutdown with %d unsynced change(s); will retry on start", AppName, in.DirtyOccurrences),
			SyncOnNextStart: true,
		}
	}
	return ShutdownOutcome{
		LogLine: fmt.Sprintf("%s: shutdown with %d unsynced change(s) and no network; retrying on next start",
			AppName, in.DirtyOccurrences),
		SyncOnNextStart: true,
	}
}
