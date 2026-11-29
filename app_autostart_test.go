package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"onelook/internal/lifecycle"
)

// TestStartupRegistrySaveSettings is the App half of the autostart rule: the settings switch
// drives the (fake) registry, a failure keeps the saved value and flags the
// switch as pending, and the startup reconciliation rewrites a moved exe path.
// The real registry is never touched: the fake is injected explicitly.
func TestStartupRegistrySaveSettings(t *testing.T) {
	h := newSettingsHarness(t)
	reg := lifecycle.NewMemoryRegistry()
	h.app.autostart = lifecycle.NewAutostart(reg)
	ctx := context.Background()

	exe, err := lifecycle.ExePath()
	if err != nil {
		t.Fatalf("ExePath: %v", err)
	}
	wantValue := `"` + exe + `"`

	// ---- enabling --------------------------------------------------------
	if err := h.app.SaveSettings(Settings{LaunchAtStartup: true}); err != nil {
		t.Fatalf("SaveSettings(enable): %v", err)
	}
	if got := reg.Values()[lifecycle.AutostartValueName]; got != wantValue {
		t.Fatalf("Run value = %q; want the quoted exe path %q", got, wantValue)
	}
	settings, err := h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !settings.LaunchAtStartup || settings.AutostartPending {
		t.Fatalf("settings after enable = launchAtStartup=%v pending=%v; want true/false",
			settings.LaunchAtStartup, settings.AutostartPending)
	}

	// ---- disabling -------------------------------------------------------
	if err := h.app.SaveSettings(Settings{LaunchAtStartup: false}); err != nil {
		t.Fatalf("SaveSettings(disable): %v", err)
	}
	if _, ok := reg.Values()[lifecycle.AutostartValueName]; ok {
		t.Fatalf("the Run value survived the disable: %v", reg.Values())
	}
	settings, err = h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if settings.LaunchAtStartup || settings.AutostartPending {
		t.Fatalf("settings after disable = %+v; want false/false", settings)
	}

	// ---- a denied registry write is reported, not hidden -----------------
	reg.FailSet = errors.New("access is denied")
	err = h.app.SaveSettings(Settings{LaunchAtStartup: true})
	if err == nil {
		t.Fatal("a denied registry write must reach the UI as an error")
	}
	if !strings.Contains(err.Error(), "开机启动") || !strings.Contains(err.Error(), "access is denied") {
		t.Fatalf("error = %v; want the launch-switch context plus the registry reason", err)
	}
	settings, err = h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !settings.LaunchAtStartup {
		t.Fatal("the saved switch value must survive a registry failure")
	}
	if !settings.AutostartPending {
		t.Fatal("a failed apply must leave the switch marked as pending")
	}

	// ---- clearing the failure makes the next click succeed ----------------
	reg.FailSet = nil
	if err := h.app.SaveSettings(Settings{LaunchAtStartup: true}); err != nil {
		t.Fatalf("SaveSettings(retry): %v", err)
	}
	if got := reg.Values()[lifecycle.AutostartValueName]; got != wantValue {
		t.Fatalf("Run value after retry = %q; want %q", got, wantValue)
	}
	settings, err = h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if settings.AutostartPending {
		t.Fatal("a successful retry must clear the pending flag")
	}

	// ---- startup self-heal: the exe moved, the value is stale ------------
	if err := reg.SetValue(lifecycle.AutostartValueName, `"C:\Old\Path\OneLook.exe"`); err != nil {
		t.Fatalf("seed stale value: %v", err)
	}
	h.app.reconcileAutostart(ctx, h.st)
	if got := reg.Values()[lifecycle.AutostartValueName]; got != wantValue {
		t.Fatalf("startup did not rewrite the moved exe path: %q; want %q", got, wantValue)
	}

	// A failing self-heal keeps the stale value, flags pending, and does not
	// pretend the entry is healthy.
	reg.FailSet = errors.New("access is denied")
	h.app.reconcileAutostart(ctx, h.st)
	settings, err = h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !settings.AutostartPending || !settings.LaunchAtStartup {
		t.Fatalf("failed startup self-heal = %+v; want launchAtStartup+pending", settings)
	}

	// Disabled: startup must not create a Run entry out of nowhere.
	reg.FailSet = nil
	if err := h.st.SetSetting(ctx, settingLaunchAtStartup, "0"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	h.app.reconcileAutostart(ctx, h.st)
	settings, err = h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if settings.AutostartPending {
		t.Fatal("a disabled switch must not stay pending")
	}
}

// TestStartupRegistryWithoutAutostartKeepsSettings proves the feature is inert
// when no registry is wired (tests, headless runs): the setting still round-trips
// and nothing panics on a nil receiver.
func TestStartupRegistryWithoutAutostartKeepsSettings(t *testing.T) {
	h := newSettingsHarness(t) // no autostart wired
	if err := h.app.SaveSettings(Settings{LaunchAtStartup: true}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	settings, err := h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !settings.LaunchAtStartup {
		t.Fatal("the launch switch was not persisted")
	}
	h.app.reconcileAutostart(context.Background(), h.st)
}
