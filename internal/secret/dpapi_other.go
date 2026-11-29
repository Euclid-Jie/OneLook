//go:build !windows

package secret

// DPAPI is a stub on non-Windows builds so the rest of the tree still compiles.
type DPAPI struct{}

// NewDPAPI always fails off Windows.
func NewDPAPI(_ string) (*DPAPI, error) { return nil, ErrUnsupported }

// Set always fails off Windows.
func (*DPAPI) Set(_, _ string) error { return ErrUnsupported }

// Get always fails off Windows.
func (*DPAPI) Get(_ string) (string, error) { return "", ErrUnsupported }

// Delete always fails off Windows.
func (*DPAPI) Delete(_ string) error { return ErrUnsupported }
