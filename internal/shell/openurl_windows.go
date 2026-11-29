//go:build windows

// Package shell opens an already-validated URL with the Windows shell.
//
// It exists so the Tencent Meeting jump cannot turn event text into a command
// line: the caller rebuilds and validates the URL, this package only hands it to
// ShellExecuteW (no cmd.exe, no quoting, no metacharacters).
package shell

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

// ErrUnsupported is returned on platforms without a URL launcher.
var ErrUnsupported = errors.New("shell: opening URLs is only supported on Windows")

var procShellExecuteW = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")

// Open launches rawURL with its registered protocol handler.
func Open(rawURL string) error {
	if rawURL == "" {
		return fmt.Errorf("shell: empty url")
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return fmt.Errorf("shell: encode verb: %w", err)
	}
	target, err := syscall.UTF16PtrFromString(rawURL)
	if err != nil {
		return fmt.Errorf("shell: encode url: %w", err)
	}
	// SW_SHOWNORMAL = 1. ShellExecuteW returns a value > 32 on success.
	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		1,
	)
	if ret <= 32 {
		return fmt.Errorf("shell: open %q failed (code %d): %v", rawURL, ret, callErr)
	}
	return nil
}
