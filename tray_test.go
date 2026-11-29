package main

import (
	"os"
	"strings"
	"testing"
)

// This file pins the tray click contract, which no unit test can exercise: the
// dispatch lives in the Win32 window proc of the systray library.
//
// getlantern/systray v1.2.2 sent WM_LBUTTONUP and WM_RBUTTONUP to the same
// showMenu(), so a left click only ever opened the menu. fyne.io/systray (the
// maintained fork) dispatches them separately, but only while SetOnTapped is
// wired AND SetOnSecondaryTapped is not.

// TestTrayLeftClickShowsWindow: tray.go must claim the left click for
// ShowWindow, and must leave the right click on the library default.
func TestTrayLeftClickShowsWindow(t *testing.T) {
	src := readFile(t, "tray.go")
	if !strings.Contains(src, "systray.SetOnTapped(app.ShowWindow)") {
		t.Fatal("tray.go must wire systray.SetOnTapped to app.ShowWindow: left click shows the window")
	}
	if strings.Contains(src, "systray.SetOnSecondaryTapped(") {
		t.Fatal("tray.go must leave the right click alone: SetOnSecondaryTapped would replace the menu")
	}
	if strings.Contains(src, "getlantern/systray") {
		t.Fatal("tray.go must use fyne.io/systray: getlantern v1.2.2 has no click handler")
	}
}

// TestTrayHandlerSetBeforeRun: the handler is a plain variable inside the
// library, read by the message loop. Assigning it in onReady would race with
// a click that lands during startup; newTray runs before the loop starts.
func TestTrayHandlerSetBeforeRun(t *testing.T) {
	src := readFile(t, "tray.go")
	newTrayAt := strings.Index(src, "func newTray(")
	onReadyAt := strings.Index(src, "func (t *trayController) onReady(")
	if newTrayAt < 0 || onReadyAt < 0 {
		t.Fatal("tray.go must still define newTray and onReady")
	}
	handlerAt := strings.Index(src, "systray.SetOnTapped")
	if handlerAt < 0 || handlerAt > onReadyAt {
		t.Fatal("SetOnTapped belongs in newTray, before the message loop starts (see TestTrayLeftClickShowsWindow)")
	}

	mainSrc := readFile(t, "main.go")
	if !strings.Contains(mainSrc, "systray.Run(") {
		t.Fatal("main.go must still start the systray loop")
	}
	if strings.Index(mainSrc, "newTray(app)") > strings.Index(mainSrc, "systray.Run(") {
		t.Fatal("newTray must run before systray.Run so the click handler is in place")
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}
