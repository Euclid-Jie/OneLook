package main

import (
	"context"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Event names pushed to the frontend (PLAN 2 event bus).
const (
	eventSyncStatus       = "sync:status"
	eventSyncError        = "sync:error"
	eventOccurrenceChange = "occurrence:changed"
	eventOpenSettings     = "ui:open-settings"
)

// showWindow raises and focuses the main window.
func showWindow(ctx context.Context) {
	if ctx == nil {
		return
	}
	wailsruntime.WindowShow(ctx)
	wailsruntime.WindowUnminimise(ctx)
}

// hideWindow hides the window to the tray (close button behaviour, PLAN 2).
func hideWindow(ctx context.Context) {
	if ctx == nil {
		return
	}
	wailsruntime.WindowHide(ctx)
}

// quitApp exits through Wails so OnShutdown runs (PLAN 2 tray "退出").
func quitApp(ctx context.Context) {
	if ctx == nil {
		return
	}
	wailsruntime.Quit(ctx)
}

// The two window actions below are reached through variables so the quit/close
// tests can observe them without a real Wails window. Production code always
// uses the runtime helpers.
var (
	// hideAppWindow hides the window to the tray (close button).
	hideAppWindow = hideWindow
	// quitAppFn ends the process (tray "退出" / App.Quit).
	quitAppFn = quitApp
)

// EmitStatus pushes an event to the frontend (PLAN 2 event bus).
func (a *App) EmitStatus(event string, payload any) {
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	if ctx == nil {
		return
	}
	wailsruntime.EventsEmit(ctx, event, payload)
}
