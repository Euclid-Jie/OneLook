package lifecycle

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// RunKeyPath is the HKCU key the Windows "Run" entries live in (PLAN 8.3).
// Per-user (HKCU) is enough: OneLook never needs administrator rights.
const RunKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`

// AutostartValueName is the Run value OneLook owns. Using the product name keeps
// the entry recognisable in Task Manager's startup list.
const AutostartValueName = AppName

// Registry is the minimal HKCU Run surface the autostart feature needs.
//
// It is an interface so tests can use a fake and never touch the real registry;
// DeleteValue must treat a missing value as success (idempotent disable).
type Registry interface {
	SetValue(name, value string) error
	DeleteValue(name string) error
	GetValue(name string) (string, error)
}

// Autostart writes/removes the OneLook Run entry.
type Autostart struct {
	reg Registry
}

// NewAutostart wraps a registry implementation.
func NewAutostart(reg Registry) *Autostart {
	return &Autostart{reg: reg}
}

// Apply makes the machine match the setting: enabled writes (or rewrites) the
// quoted absolute exe path, disabled removes the value.
//
// A nil *Autostart (tests, headless builds) is a no-op so the caller does not
// have to branch; a real registry failure is returned verbatim so the UI can
// report it instead of pretending the switch worked.
func (a *Autostart) Apply(enabled bool, exePath string) error {
	if a == nil || a.reg == nil {
		return nil
	}
	if !enabled {
		// Deleting a value that is not there is success: the state already matches.
		return a.reg.DeleteValue(AutostartValueName)
	}
	path, err := cleanExePath(exePath)
	if err != nil {
		return err
	}
	if err := a.reg.SetValue(AutostartValueName, QuoteExePath(path)); err != nil {
		return fmt.Errorf("lifecycle: enable autostart: %w", err)
	}
	return nil
}

// Current returns the registered command line ("" when the value is absent).
func (a *Autostart) Current() (string, error) {
	if a == nil || a.reg == nil {
		return "", nil
	}
	value, err := a.reg.GetValue(AutostartValueName)
	if err != nil {
		return "", fmt.Errorf("lifecycle: read autostart: %w", err)
	}
	return value, nil
}

// QuoteExePath wraps an absolute executable path in double quotes. Windows
// splits Run command lines on spaces, so an unquoted "C:\Program Files\..."
// would start the wrong binary.
func QuoteExePath(path string) string {
	return `"` + path + `"`
}

// cleanExePath validates the executable path before it reaches the registry.
func cleanExePath(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("lifecycle: autostart needs the executable path")
	}
	if strings.ContainsAny(trimmed, "\"\r\n\x00") {
		return "", fmt.Errorf("lifecycle: executable path %q contains an illegal character", trimmed)
	}
	if !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("lifecycle: executable path %q is not absolute", trimmed)
	}
	return filepath.Clean(trimmed), nil
}

// ExePath returns the absolute path of the running executable. It is read on
// every apply, which is what makes "exe moved" heal itself on startup.
func ExePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("lifecycle: resolve executable: %w", err)
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return "", fmt.Errorf("lifecycle: make executable path absolute: %w", err)
	}
	return filepath.Clean(abs), nil
}

// MemoryRegistry is an in-memory Registry for tests. It is never wired into
// DefaultRegistry, so no test can reach the real HKCU Run key by accident.
// FailSet / FailDelete inject the permission errors the UI has to survive.
type MemoryRegistry struct {
	FailSet    error
	FailDelete error

	mu      sync.Mutex
	values  map[string]string
	sets    []string
	deletes []string
}

// NewMemoryRegistry returns an empty in-memory registry.
func NewMemoryRegistry() *MemoryRegistry {
	return &MemoryRegistry{values: map[string]string{}}
}

// SetValue records one write.
func (m *MemoryRegistry) SetValue(name, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailSet != nil {
		return m.FailSet
	}
	m.sets = append(m.sets, name+"="+value)
	if m.values == nil {
		m.values = map[string]string{}
	}
	m.values[name] = value
	return nil
}

// DeleteValue removes a value; a missing value is not an error.
func (m *MemoryRegistry) DeleteValue(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailDelete != nil {
		return m.FailDelete
	}
	m.deletes = append(m.deletes, name)
	delete(m.values, name)
	return nil
}

// GetValue returns the stored value ("" when absent).
func (m *MemoryRegistry) GetValue(name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.values[name], nil
}

// Values returns a copy of the stored values.
func (m *MemoryRegistry) Values() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.values))
	for k, v := range m.values {
		out[k] = v
	}
	return out
}

// Writes returns every recorded write ("name=value", in order).
func (m *MemoryRegistry) Writes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.sets))
	copy(out, m.sets)
	return out
}

// Deletes returns every recorded delete, in order.
func (m *MemoryRegistry) Deletes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.deletes))
	copy(out, m.deletes)
	return out
}
