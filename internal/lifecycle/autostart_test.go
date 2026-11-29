package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStartupRegistry is AC-3: the autostart feature is exercised through a fake
// registry only, so the real HKCU\...\Run key is never touched. It pins the
// quoted path, the value name, the idempotent disable, the exe-move rewrite and
// the failure/retry contract.
func TestStartupRegistry(t *testing.T) {
	const exe = `C:\Program Files\OneLook\OneLook.exe`

	t.Run("enable-writes-quoted-absolute-path", func(t *testing.T) {
		reg := NewMemoryRegistry()
		as := NewAutostart(reg)
		if err := as.Apply(true, exe); err != nil {
			t.Fatalf("Apply(true): %v", err)
		}
		values := reg.Values()
		got, ok := values[AutostartValueName]
		if !ok {
			t.Fatalf("Run value %q missing; have %v", AutostartValueName, values)
		}
		if got != `"`+exe+`"` {
			t.Fatalf("Run value = %q; want the quoted absolute path %q", got, `"`+exe+`"`)
		}
		if AutostartValueName != AppName {
			t.Fatalf("Run value name = %q; want the product name %q", AutostartValueName, AppName)
		}
		if RunKeyPath != `Software\Microsoft\Windows\CurrentVersion\Run` {
			t.Fatalf("Run key path = %q", RunKeyPath)
		}
		if len(reg.Writes()) != 1 {
			t.Fatalf("recorded writes = %v; want 1", reg.Writes())
		}
		if current, err := as.Current(); err != nil || current != got {
			t.Fatalf("Current() = %q, %v; want %q", current, err, got)
		}
	})

	t.Run("disable-deletes-and-missing-value-is-success", func(t *testing.T) {
		reg := NewMemoryRegistry()
		as := NewAutostart(reg)
		if err := as.Apply(true, exe); err != nil {
			t.Fatalf("Apply(true): %v", err)
		}
		if err := as.Apply(false, ""); err != nil {
			t.Fatalf("Apply(false): %v", err)
		}
		if _, ok := reg.Values()[AutostartValueName]; ok {
			t.Fatalf("the Run value survived the disable: %v", reg.Values())
		}
		if deletes := reg.Deletes(); len(deletes) != 1 || deletes[0] != AutostartValueName {
			t.Fatalf("recorded deletes = %v; want [%s]", deletes, AutostartValueName)
		}
		// Disabling again must be a no-op success (nothing to remove).
		if err := as.Apply(false, ""); err != nil {
			t.Fatalf("second Apply(false) = %v; a missing value must count as success", err)
		}
		if current, err := as.Current(); err != nil || current != "" {
			t.Fatalf("Current() after disable = %q, %v; want empty", current, err)
		}
	})

	t.Run("moved-exe-rewrites-the-value", func(t *testing.T) {
		reg := NewMemoryRegistry()
		as := NewAutostart(reg)
		if err := as.Apply(true, exe); err != nil {
			t.Fatalf("Apply(true): %v", err)
		}
		moved := `D:\Tools\OneLook\OneLook.exe`
		if err := as.Apply(true, moved); err != nil {
			t.Fatalf("Apply(true, moved): %v", err)
		}
		if got := reg.Values()[AutostartValueName]; got != `"`+moved+`"` {
			t.Fatalf("Run value after move = %q; want %q", got, `"`+moved+`"`)
		}
		if writes := reg.Writes(); len(writes) != 2 {
			t.Fatalf("recorded writes = %v; want the old and the new path", writes)
		}
	})

	t.Run("permission-failure-is-reported-and-retryable", func(t *testing.T) {
		reg := NewMemoryRegistry()
		reg.FailSet = errors.New("access is denied")
		as := NewAutostart(reg)
		err := as.Apply(true, exe)
		if err == nil {
			t.Fatal("a denied registry write must surface as an error")
		}
		if !strings.Contains(err.Error(), "access is denied") {
			t.Fatalf("error = %v; want the registry error to be preserved", err)
		}
		if _, ok := reg.Values()[AutostartValueName]; ok {
			t.Fatal("a failed write must not leave a value behind")
		}

		// The same call succeeds once the machine allows it.
		reg.FailSet = nil
		if err := as.Apply(true, exe); err != nil {
			t.Fatalf("retry with Apply(true) = %v; want success", err)
		}
		if got := reg.Values()[AutostartValueName]; got != `"`+exe+`"` {
			t.Fatalf("Run value after retry = %q", got)
		}

		reg.FailDelete = errors.New("access is denied")
		if err := as.Apply(false, ""); err == nil {
			t.Fatal("a denied registry delete must surface as an error")
		}
	})

	t.Run("invalid-paths-never-reach-the-registry", func(t *testing.T) {
		for _, path := range []string{"", "   ", `OneLook.exe`, `relative\OneLook.exe`, `C:\a"b\OneLook.exe`} {
			reg := NewMemoryRegistry()
			as := NewAutostart(reg)
			if err := as.Apply(true, path); err == nil {
				t.Fatalf("Apply(true, %q) succeeded; want a validation error", path)
			}
			if writes := reg.Writes(); len(writes) != 0 {
				t.Fatalf("Apply(true, %q) wrote %v; validation must happen first", path, writes)
			}
		}
	})

	t.Run("nil-autostart-is-a-no-op", func(t *testing.T) {
		var as *Autostart
		if err := as.Apply(true, exe); err != nil {
			t.Fatalf("nil Autostart returned %v; want nil", err)
		}
		if current, err := as.Current(); err != nil || current != "" {
			t.Fatalf("nil Autostart Current() = %q, %v", current, err)
		}
	})

	t.Run("exe-path-is-absolute-and-quoted", func(t *testing.T) {
		path, err := ExePath()
		if err != nil {
			t.Fatalf("ExePath: %v", err)
		}
		if !filepath.IsAbs(path) {
			t.Fatalf("ExePath() = %q; want an absolute path", path)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("ExePath() does not exist: %v", err)
		}
		quoted := QuoteExePath(path)
		if !strings.HasPrefix(quoted, `"`) || !strings.HasSuffix(quoted, `"`) {
			t.Fatalf("QuoteExePath(%q) = %q", path, quoted)
		}
	})

	t.Run("real-registry-is-never-the-test-double", func(t *testing.T) {
		// A sanity check for the test harness itself: the fake keeps its state in
		// memory, and DefaultRegistry is a different implementation type.
		reg := NewMemoryRegistry()
		if _, ok := interface{}(DefaultRegistry()).(*MemoryRegistry); ok {
			t.Fatal("DefaultRegistry must not be the in-memory double")
		}
		if got := reg.Values(); len(got) != 0 {
			t.Fatalf("a fresh MemoryRegistry is not empty: %v", got)
		}
	})
}
