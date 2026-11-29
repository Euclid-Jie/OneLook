package main

import (
	"fyne.io/systray"

	"onelook/internal/lifecycle"
	"onelook/internal/trayicon"
)

// trayController owns the tray menu. The systray message loop itself is started
// in main.go on a runtime.LockOSThread goroutine.
type trayController struct {
	app *App
}

func newTray(app *App) *trayController {
	// Left click raises the window instead of opening the menu; right click keeps
	// the default (SetOnSecondaryTapped stays unset, so systray shows the menu).
	//
	// Set here rather than in onReady: onReady runs on a separate goroutine while
	// the tray message loop reads this handler, and only the goroutine start in
	// main.go (after newTray returns) gives the write a happens-before edge.
	systray.SetOnTapped(app.ShowWindow)
	return &trayController{app: app}
}

// onReady builds the menu. It is called on the locked systray thread.
func (t *trayController) onReady() {
	systray.SetIcon(trayicon.For(trayicon.StateIdle))
	systray.SetTooltip(lifecycle.TrayTooltip)
	systray.SetTitle(lifecycle.AppName)

	showItem := systray.AddMenuItem("显示主窗口", "打开 OneLook 周视图")
	syncItem := systray.AddMenuItem("立即同步", "立刻刷新只读日历并推送本地计划")
	settingsItem := systray.AddMenuItem("设置", "打开设置页")
	systray.AddSeparator()
	quitItem := systray.AddMenuItem("退出", "退出 OneLook")

	for {
		select {
		case <-showItem.ClickedCh:
			t.app.ShowWindow()
		case <-settingsItem.ClickedCh:
			t.app.openSettings()
		case <-syncItem.ClickedCh:
			go func() {
				if err := t.app.TriggerSync(); err != nil {
					t.app.logger.Printf("%s: manual sync: %v", lifecycle.AppName, err)
				}
			}()
		case <-quitItem.ClickedCh:
			t.app.Quit()
			return
		}
	}
}

// onExit is called when the tray loop ends.
func (t *trayController) onExit() {}

// SetState repaints the tray icon for idle / syncing / error.
func (t *trayController) SetState(state lifecycle.TrayState) {
	switch state {
	case lifecycle.TraySyncing:
		systray.SetIcon(trayicon.For(trayicon.StateSyncing))
		systray.SetTooltip(lifecycle.TrayTooltip + " — 同步中")
	case lifecycle.TrayError:
		systray.SetIcon(trayicon.For(trayicon.StateError))
		systray.SetTooltip(lifecycle.TrayTooltip + " — 同步失败")
	default:
		systray.SetIcon(trayicon.For(trayicon.StateIdle))
		systray.SetTooltip(lifecycle.TrayTooltip)
	}
}
