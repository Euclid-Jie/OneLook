//go:build windows

package secret

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// CRYPTPROTECT_UI_FORBIDDEN keeps DPAPI from ever showing a UI prompt.
const cryptProtectUIForbidden = 0x1

var (
	crypt32DLL             = syscall.NewLazyDLL("crypt32.dll")
	kernel32DLL            = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtectData   = crypt32DLL.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32DLL.NewProc("CryptUnprotectData")
	procLocalFree          = kernel32DLL.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func newBlob(data []byte) *dataBlob {
	if len(data) == 0 {
		return &dataBlob{}
	}
	return &dataBlob{cbData: uint32(len(data)), pbData: &data[0]}
}

func (b *dataBlob) bytes() []byte {
	if b == nil || b.pbData == nil || b.cbData == 0 {
		return nil
	}
	out := make([]byte, b.cbData)
	copy(out, unsafe.Slice(b.pbData, b.cbData))
	return out
}

func (b *dataBlob) free() {
	if b != nil && b.pbData != nil {
		_, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(b.pbData)))
		b.pbData = nil
		b.cbData = 0
	}
}

// DPAPI encrypts secrets with the current Windows user's master key and keeps
// the ciphertext as base64 files under a private directory. Plaintext never
// reaches the disk.
type DPAPI struct {
	dir string
}

// NewDPAPI creates a store rooted at dir (empty covers %LOCALAPPDATA%\OneLook\secrets).
func NewDPAPI(dir string) (*DPAPI, error) {
	if strings.TrimSpace(dir) == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("secret: resolve config dir: %w", err)
		}
		dir = filepath.Join(base, "OneLook", "secrets")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("secret: create dir: %w", err)
	}
	return &DPAPI{dir: dir}, nil
}

// Set encrypts and stores value under name.
func (d *DPAPI) Set(name, value string) error {
	if err := validateAccountName(name); err != nil {
		return err
	}
	encrypted, err := protect([]byte(value))
	if err != nil {
		return err
	}
	path := d.path(name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(base64.StdEncoding.EncodeToString(encrypted)), 0o600); err != nil {
		return fmt.Errorf("secret: write %s: %w", name, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("secret: commit %s: %w", name, err)
	}
	return nil
}

// Get decrypts the stored value.
func (d *DPAPI) Get(name string) (string, error) {
	if err := validateAccountName(name); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(d.path(name))
	if os.IsNotExist(err) {
		return "", fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err != nil {
		return "", fmt.Errorf("secret: read %s: %w", name, err)
	}
	encrypted, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return "", fmt.Errorf("secret: %s is corrupt: %w", name, err)
	}
	plain, err := unprotect(encrypted)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// Delete removes the stored secret (missing is fine).
func (d *DPAPI) Delete(name string) error {
	if err := validateAccountName(name); err != nil {
		return err
	}
	if err := os.Remove(d.path(name)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("secret: delete %s: %w", name, err)
	}
	return nil
}

func (d *DPAPI) path(name string) string {
	return filepath.Join(d.dir, sanitizeName(name)+".bin")
}

func protect(plain []byte) ([]byte, error) {
	in := newBlob(plain)
	var out dataBlob
	r, _, errno := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(in)),
		0, 0, 0, 0,
		uintptr(cryptProtectUIForbidden),
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("secret: DPAPI protect failed: %v", errno)
	}
	defer out.free()
	return out.bytes(), nil
}

func unprotect(cipher []byte) ([]byte, error) {
	in := newBlob(cipher)
	var out dataBlob
	r, _, errno := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(in)),
		0, 0, 0, 0,
		uintptr(cryptProtectUIForbidden),
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("secret: DPAPI unprotect failed: %v", errno)
	}
	defer out.free()
	return out.bytes(), nil
}

// sanitizeName maps an account name onto a safe file name.
func sanitizeName(name string) string {
	out := make([]rune, 0, len(name))
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			out = append(out, r)
		default:
			out = append(out, '_')
		}
	}
	return string(out)
}
