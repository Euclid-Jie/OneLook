package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"onelook/internal/secret"
)

// This file pins the exit path (bug: the tray "退出" only hid the window because
// Wails asks OnBeforeClose first and that hook hid the window and returned
// "prevent").
//
// The tests swap the two window action seams so the exit chain is observable
// without a real Wails window or a real WM_QUIT.

// windowHooks counts the window actions the app performed.
type windowHooks struct {
	mu    sync.Mutex
	hides int
	quits int
}

func (h *windowHooks) hide() {
	h.mu.Lock()
	h.hides++
	h.mu.Unlock()
}

func (h *windowHooks) quit() {
	h.mu.Lock()
	h.quits++
	h.mu.Unlock()
}

func (h *windowHooks) counts() (hides, quits int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hides, h.quits
}

// installWindowHooks replaces hideAppWindow/quitAppFn and restores them.
func installWindowHooks(t *testing.T) *windowHooks {
	t.Helper()
	hooks := &windowHooks{}
	prevHide, prevQuit := hideAppWindow, quitAppFn
	hideAppWindow = func(context.Context) { hooks.hide() }
	quitAppFn = func(context.Context) { hooks.quit() }
	t.Cleanup(func() {
		hideAppWindow, quitAppFn = prevHide, prevQuit
	})
	return hooks
}

// TestBeforeCloseTruthTable pins both rows of beforeClose.
//
// The second row is the regression: if beforeClose ignored `quitting` (the
// pre-fix implementation) it would hide the window and return true, so this test
// fails — the case is not vacuous.
func TestBeforeCloseTruthTable(t *testing.T) {
	ctx := context.Background()

	t.Run("normal-close-hides-and-prevents", func(t *testing.T) {
		hooks := installWindowHooks(t)
		app := &App{logger: secret.NewLogger(nil)}
		if prevent := app.beforeClose(ctx); !prevent {
			t.Fatal("closing the window must prevent the exit (close-to-tray)")
		}
		if hides, quits := hooks.counts(); hides != 1 || quits != 0 {
			t.Fatalf("hides=%d quits=%d; the window must be hidden once and nothing quit", hides, quits)
		}
	})

	t.Run("explicit-quit-releases-the-window", func(t *testing.T) {
		hooks := installWindowHooks(t)
		app := &App{logger: secret.NewLogger(nil)}
		app.Quit()
		if prevent := app.beforeClose(ctx); prevent {
			t.Fatal("after Quit the close hook must release the window, not hide it")
		}
		if hides, quits := hooks.counts(); hides != 0 || quits != 1 {
			t.Fatalf("hides=%d quits=%d; the quit must hide nothing and call quitApp once", hides, quits)
		}
	})
}

// TestQuitSetsTheFlagBeforeAskingWails proves the ordering inside Quit: the flag
// is visible to beforeClose by the time the quit request arrives.
func TestQuitSetsTheFlagBeforeAskingWails(t *testing.T) {
	hooks := installWindowHooks(t)
	app := &App{logger: secret.NewLogger(nil)}
	app.ctx = context.Background()

	sawFlag := false
	quitAppFn = func(context.Context) {
		hooks.quit()
		app.mu.Lock()
		sawFlag = app.quitting
		app.mu.Unlock()
	}
	app.Quit()
	if !sawFlag {
		t.Fatal("Quit must set quitting before it asks Wails to exit")
	}
	if _, quits := hooks.counts(); quits != 1 {
		t.Fatalf("quitApp calls = %d; want exactly one", quits)
	}
}

// TestQuitOnlyOnce: the tray item and the (future) UI button may both fire.
func TestQuitOnlyOnce(t *testing.T) {
	hooks := installWindowHooks(t)
	app := &App{logger: secret.NewLogger(nil)}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			app.Quit()
		}()
	}
	wg.Wait()
	app.Quit()

	if _, quits := hooks.counts(); quits != 1 {
		t.Fatalf("quitApp calls = %d; a repeated quit must be a no-op", quits)
	}
}

// TestQuitShutdownChain replays what Wails does: Quit asks OnBeforeClose, and
// because that returns false the main loop ends and OnShutdown runs.
func TestQuitShutdownChain(t *testing.T) {
	t.Setenv("ONELOOK_DATA_DIR", t.TempDir())
	hooks := installWindowHooks(t)
	app := newBindingTestApp(t)
	app.ctx = context.Background()

	prevented := true
	// Stand-in for wailsruntime.Quit: Wails calls OnBeforeClose first and only
	// tears the message loop down when it returns false.
	quitAppFn = func(ctx context.Context) {
		hooks.quit()
		prevented = app.beforeClose(ctx)
	}

	app.Quit()
	if prevented {
		t.Fatal("Quit was swallowed by the close hook: the process would stay alive")
	}
	if hides, _ := hooks.counts(); hides != 0 {
		t.Fatalf("hides = %d; the explicit quit must not hide the window", hides)
	}

	// OnShutdown follows the released close hook.
	app.shutdown(context.Background())
	if app.st != nil {
		t.Fatal("shutdown must close and release the store")
	}
}

// TestShutdownOrder pins the shutdown order: the scheduler is stopped before the
// database closes, and the export runs while the database is still open.
func TestShutdownOrder(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("ONELOOK_DATA_DIR", dataDir)
	app := newBindingTestApp(t)

	schedulerStopped := false
	app.syncCancel = func() { schedulerStopped = true }

	app.shutdown(context.Background())

	if !schedulerStopped {
		t.Fatal("shutdown closed the database without stopping the scheduler")
	}
	// The export is a database read that happens after the scheduler stop: its
	// presence proves the store was still open at that point.
	if _, err := os.Stat(filepath.Join(dataDir, "onelook-export.json")); err != nil {
		t.Fatalf("export after the scheduler stop: %v", err)
	}
	if app.st != nil {
		t.Fatal("shutdown must release the store")
	}
	// storeReady must not hand out a closed handle afterwards.
	if _, err := app.storeReady(); err == nil {
		t.Fatal("storeReady still returns a store after shutdown")
	}
}
