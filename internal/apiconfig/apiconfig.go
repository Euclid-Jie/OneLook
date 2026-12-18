// Package apiconfig holds the on-disk contract shared between the OneLook
// desktop app (which runs the loopback HTTP API) and onelook-cli (which
// discovers the listening port written here).
//
// The API is loopback-only and single-user: there is no token and no secret
// file. runtime.json only carries the port so the CLI can find a running
// instance. It lives in the same data directory as onelook.db.
package apiconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// DefaultPort is the loopback port the API tries first. When it is occupied the
// server falls back to an ephemeral port and runtime.json carries the real one.
const DefaultPort = 17322

// RuntimeInfo is written to runtime.json while the API server is listening.
type RuntimeInfo struct {
	PID       int    `json:"pid"`
	Port      int    `json:"port"`
	StartedAt string `json:"startedAt"`
}

// DataDir returns the per-user data directory of OneLook (the same directory as
// onelook.db). ONELOOK_DATA_DIR overrides it.
func DataDir() string {
	if dir := strings.TrimSpace(os.Getenv("ONELOOK_DATA_DIR")); dir != "" {
		return dir
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "OneLook")
	}
	return filepath.Join(os.TempDir(), "OneLook")
}

// RuntimeFilePath is where the running app publishes its listening port.
func RuntimeFilePath() string { return filepath.Join(DataDir(), "runtime.json") }

// WriteRuntime publishes the listening port.
func WriteRuntime(info RuntimeInfo) error {
	if err := os.MkdirAll(DataDir(), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return os.WriteFile(RuntimeFilePath(), b, 0o600)
}

// ReadRuntime reads the runtime file written by a running OneLook.
func ReadRuntime() (RuntimeInfo, error) {
	var info RuntimeInfo
	b, err := os.ReadFile(RuntimeFilePath())
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(b, &info); err != nil {
		return info, err
	}
	return info, nil
}

// RemoveRuntime drops the runtime file on shutdown.
func RemoveRuntime() { _ = os.Remove(RuntimeFilePath()) }
