package lifecycle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSingleInstanceLockID(t *testing.T) {
	if SingleInstanceID != "onelook-single-instance" {
		t.Fatalf("SingleInstanceID = %q; PLAN 2 requires onelook-single-instance", SingleInstanceID)
	}
	if AppName != "OneLook" {
		t.Fatalf("AppName = %q; the artifact is OneLook.exe", AppName)
	}
	if !strings.Contains(TrayTooltip, AppName) {
		t.Fatalf("tray tooltip %q must mention the app name", TrayTooltip)
	}
}

// TestSingleInstanceInMain is a static check: main.go must wire the systray loop
// with runtime.LockOSThread and the shared single-instance id.
func TestSingleInstanceInMain(t *testing.T) {
	src := readRepoFile(t, "main.go")
	for _, want := range []string{
		"runtime.LockOSThread()",
		"lifecycle.SingleInstanceID",
		"systray.Run",
		"OnBeforeClose",
		"OnSecondInstanceLaunch",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("main.go is missing %q", want)
		}
	}
}

func TestCloseToTray(t *testing.T) {
	if got := CloseActionFor(); got != HideToTray {
		t.Fatalf("CloseActionFor = %q; closing the window must hide it, not quit", got)
	}
	if got := CloseActionFor(); got == QuitApp {
		t.Fatal("closing the window must never quit the app")
	}
}

func TestShutdown(t *testing.T) {
	// Nothing pending: plain shutdown, no forced sync.
	out := PlanShutdown(ShutdownInput{DirtyOccurrences: 0, NetworkOK: true})
	if out.SyncOnNextStart {
		t.Fatalf("outcome = %+v; a clean shutdown must not force a sync", out)
	}
	if !strings.Contains(out.LogLine, "no unsynced changes") {
		t.Fatalf("log line = %q", out.LogLine)
	}

	// Dirty edits with network: retry on start.
	out = PlanShutdown(ShutdownInput{DirtyOccurrences: 3, NetworkOK: true})
	if !out.SyncOnNextStart {
		t.Fatalf("outcome = %+v; dirty rows must trigger a sync on next start", out)
	}
	if !strings.Contains(out.LogLine, "3 unsynced") {
		t.Fatalf("log line = %q; must count the dirty rows", out.LogLine)
	}

	// Dirty edits without network: still retry, and say so.
	out = PlanShutdown(ShutdownInput{DirtyOccurrences: 2, NetworkOK: false})
	if !out.SyncOnNextStart {
		t.Fatalf("outcome = %+v; offline dirty rows must be retried on next start", out)
	}
	if !strings.Contains(out.LogLine, "no network") {
		t.Fatalf("log line = %q; must mention the missing network", out.LogLine)
	}
}

func TestTrayStates(t *testing.T) {
	for _, s := range []TrayState{TrayIdle, TraySyncing, TrayError} {
		if !s.Valid() {
			t.Fatalf("state %q must be valid", s)
		}
	}
	if TrayState("bogus").Valid() {
		t.Fatal("unknown tray state must be rejected")
	}
}

// readRepoFile reads a file relative to the repository root.
func readRepoFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("..", "..", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}
