// Package secret stores CalDAV passwords outside the database and provides the
// redaction helpers used everywhere a password could leak into a log line.
//
// Rules:
//   - passwords never land in SQLite, the JSON export or any log;
//   - errors are redacted before they are shown or logged;
//   - the Store interface is injectable so tests never touch real credentials.
package secret

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// ErrNotFound is returned when an account has no stored secret.
var ErrNotFound = errors.New("secret: not found")

// ErrUnsupported is returned on platforms without a usable DPAPI backend.
var ErrUnsupported = errors.New("secret: DPAPI is only available on Windows")

// Account names used by OneLook.
const (
	AccountWeComPassword  = "onelook/wecom/password"
	AccountICloudPassword = "onelook/icloud/password"
	AccountAIApiKey       = "onelook/ai/api_key"
)

// Store is the minimal credential backend (DPAPI on Windows, Memory in tests).
type Store interface {
	Set(name, value string) error
	Get(name string) (string, error)
	Delete(name string) error
}

// Memory is an in-memory Store for tests and for platforms without DPAPI.
type Memory struct {
	mu      sync.Mutex
	secrets map[string]string
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{secrets: map[string]string{}}
}

// Set stores value under name.
func (m *Memory) Set(name, value string) error {
	if err := validateAccountName(name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secrets == nil {
		m.secrets = map[string]string{}
	}
	m.secrets[name] = value
	return nil
}

// Get returns the stored value.
func (m *Memory) Get(name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.secrets[name]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return v, nil
}

// Delete removes an account.
func (m *Memory) Delete(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.secrets, name)
	return nil
}

// Names lists stored accounts (test helper; never returns values).
func (m *Memory) Names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.secrets))
	for k := range m.secrets {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// validateAccountName guards the account key namespace.
func validateAccountName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("secret: empty account name")
	}
	if strings.ContainsAny(name, "\r\n\x00") {
		return fmt.Errorf("secret: account name contains a control character")
	}
	return nil
}

// Redact replaces every non-empty secret in s with a fixed mask.
func Redact(s string, secrets ...string) string {
	return RedactMask(s, "***", secrets...)
}

// RedactMask is Redact with a custom mask.
func RedactMask(s, mask string, secrets ...string) string {
	// Longest first so overlapping secrets cannot leave a suffix behind.
	ordered := make([]string, 0, len(secrets))
	for _, sec := range secrets {
		if sec != "" {
			ordered = append(ordered, sec)
		}
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, sec := range ordered {
		s = strings.ReplaceAll(s, sec, mask)
	}
	return s
}

// RedactError redacts a message while preserving the wrapped error chain shape
// (errors.Is on the original sentinel still works when err is a wrapper).
func RedactError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	return &redactedError{msg: Redact(err.Error(), secrets...), cause: err}
}

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

// Logger writes redacted lines and keeps them in memory for diagnostics.
// The captured buffer is bounded so a long-running app cannot grow forever.
type Logger struct {
	mu      sync.Mutex
	out     io.Writer
	secrets []string
	lines   []string
	limit   int
}

// NewLogger builds a redacting logger. out may be nil (capture only).
func NewLogger(out io.Writer, secrets ...string) *Logger {
	return &Logger{out: out, secrets: secrets, limit: 500}
}

// SetSecrets updates the set of values that must never appear in a log line.
func (l *Logger) SetSecrets(secrets ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.secrets = append([]string(nil), secrets...)
}

// Printf logs one redacted line.
func (l *Logger) Printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	line := Redact(fmt.Sprintf(format, args...), l.secrets...)
	l.lines = append(l.lines, line)
	if len(l.lines) > l.limit {
		l.lines = l.lines[len(l.lines)-l.limit:]
	}
	if l.out != nil {
		_, _ = io.WriteString(l.out, line+"\n")
	}
}

// Lines returns a copy of the captured lines.
func (l *Logger) Lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.lines))
	copy(out, l.lines)
	return out
}
