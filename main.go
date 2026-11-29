// OneLook — local-first weekly planner with a system tray, mirroring PLAN.md.
//
// Phase 1 MVP: local plans are written to the single iCloud "Sp Sync" calendar,
// WeCom and other iCloud calendars are read-only, and the window lives in the
// tray.
package main

import (
	"embed"
	"os"
	"runtime"

	"github.com/getlantern/systray"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	windowsopts "github.com/wailsapp/wails/v2/pkg/options/windows"

	"onelook/internal/lifecycle"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	app := NewApp()
	tray := newTray(app)
	app.tray = tray

	// systray needs its own OS thread with a locked message loop (PLAN 2).
	go func() {
		runtime.LockOSThread()
		systray.Run(tray.onReady, tray.onExit)
	}()

	err := wails.Run(&options.App{
		Title: lifecycle.AppName,
		// Compact desktop window: the week fits without maximize (AC-13).
		Width:     1100,
		Height:    720,
		MinWidth:  900,
		MinHeight: 600,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		// Closing the window hides it; the process keeps living in the tray.
		OnBeforeClose: app.beforeClose,
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: lifecycle.SingleInstanceID,
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				// A second launch raises the running instance instead of starting
				// a new process (PLAN 2).
				app.ShowWindow()
			},
		},
		Bind: []interface{}{app},
		Windows: &windowsopts.Options{
			Theme:             windowsopts.SystemDefault,
			DisableWindowIcon: false,
		},
	})
	if err != nil {
		app.logger.Printf("%s: wails exited with error: %v", lifecycle.AppName, err)
		os.Exit(1)
	}
	systray.Quit()
}
