//go:build windows

package lifecycle

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows/registry"
)

// windowsRegistry is the real HKCU\...\Run implementation.
//
// It is the only place in OneLook that touches the registry, and it is never
// constructed by tests: they inject a fake Registry through NewAutostart.
type windowsRegistry struct{}

// DefaultRegistry returns the platform registry implementation.
func DefaultRegistry() Registry { return windowsRegistry{} }

// SetValue creates/updates the Run value.
func (windowsRegistry) SetValue(name, value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, RunKeyPath,
		registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("lifecycle: open HKCU\\%s: %w", RunKeyPath, err)
	}
	defer func() { _ = key.Close() }()
	if err := key.SetStringValue(name, value); err != nil {
		return fmt.Errorf("lifecycle: write Run value %q: %w", name, err)
	}
	return nil
}

// DeleteValue removes the Run value; a missing key/value counts as success.
func (windowsRegistry) DeleteValue(name string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, RunKeyPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lifecycle: open HKCU\\%s: %w", RunKeyPath, err)
	}
	defer func() { _ = key.Close() }()
	if err := key.DeleteValue(name); err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("lifecycle: delete Run value %q: %w", name, err)
	}
	return nil
}

// GetValue reads the Run value ("" when it does not exist).
func (windowsRegistry) GetValue(name string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, RunKeyPath, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lifecycle: open HKCU\\%s: %w", RunKeyPath, err)
	}
	defer func() { _ = key.Close() }()
	value, _, err := key.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lifecycle: read Run value %q: %w", name, err)
	}
	return value, nil
}
