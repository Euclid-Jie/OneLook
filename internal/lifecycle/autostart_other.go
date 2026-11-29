//go:build !windows

package lifecycle

import "fmt"

// errAutostartUnsupported is the non-Windows stub answer: there is no HKCU Run
// key here, and OneLook does not silently pretend the switch works.
var errAutostartUnsupported = fmt.Errorf("lifecycle: autostart is only available on Windows")

// unsupportedRegistry keeps the build green on non-Windows platforms.
type unsupportedRegistry struct{}

// DefaultRegistry returns the non-Windows stub.
func DefaultRegistry() Registry { return unsupportedRegistry{} }

func (unsupportedRegistry) SetValue(string, string) error { return errAutostartUnsupported }

func (unsupportedRegistry) DeleteValue(string) error { return errAutostartUnsupported }

func (unsupportedRegistry) GetValue(string) (string, error) { return "", errAutostartUnsupported }
