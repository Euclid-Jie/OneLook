//go:build !windows

// Package shell opens an already-validated URL with the platform handler.
package shell

import "errors"

// ErrUnsupported is returned on platforms without a URL launcher.
var ErrUnsupported = errors.New("shell: opening URLs is only supported on Windows")

// Open is unavailable outside Windows (OneLook is a Windows tray app).
func Open(rawURL string) error {
	_ = rawURL
	return ErrUnsupported
}
