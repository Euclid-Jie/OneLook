package secret

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"onelook/internal/store"
)

// sentinelPassword is the synthetic secret used by every leak assertion below.
// It is deliberately shaped like a real app-specific password.
const sentinelPassword = "onlk-SENTINEL-9f3a2b7c4d"

// TestNoSecretPersistence scans a real SQLite database, the JSON export and the
// captured log lines for the sentinel password.
func TestNoSecretPersistence(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	st, err := store.Open(filepath.Join(dir, "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	// Configuration goes to SQLite; the password goes to the secret store only.
	for k, v := range map[string]string{
		"wecom.url":                "https://caldav.wecom.work/calendar/",
		"wecom.username":           "user@example.com",
		"icloud.url":               "https://caldav.icloud.com",
		"icloud.username":          "user@example.com",
		"icloud.write_calendar_id": "abc123",
	} {
		if err := st.SetSetting(ctx, k, v); err != nil {
			t.Fatalf("SetSetting(%s): %v", k, err)
		}
	}

	vault := NewMemory()
	if err := vault.Set(AccountICloudPassword, sentinelPassword); err != nil {
		t.Fatalf("vault.Set: %v", err)
	}
	if got, err := vault.Get(AccountICloudPassword); err != nil || got != sentinelPassword {
		t.Fatalf("vault.Get = %q, %v", got, err)
	}

	// A careless error message that embeds the password must be redacted before
	// it is logged.
	rawErr := fmt.Errorf("caldav: login for user@example.com failed with password %s", sentinelPassword)
	logger := NewLogger(nil, sentinelPassword)
	logger.Printf("sync failed: %v", RedactError(rawErr, sentinelPassword))
	logger.Printf("retrying in 5m for account %s", AccountICloudPassword)

	// The store must not have created side tables or extra columns for secrets.
	var passwordKeys int
	if err := st.DB().QueryRow(
		`SELECT count(*) FROM settings WHERE lower(key) LIKE '%password%' OR value LIKE ?`,
		"%"+sentinelPassword+"%").Scan(&passwordKeys); err != nil {
		t.Fatalf("scan settings for secrets: %v", err)
	}
	if passwordKeys != 0 {
		t.Fatalf("%d settings rows mention the password", passwordKeys)
	}

	exportPath := filepath.Join(dir, "export.json")
	if err := st.ExportToFile(ctx, exportPath); err != nil {
		t.Fatalf("ExportToFile: %v", err)
	}
	logPath := filepath.Join(dir, "one look.log")
	if err := os.WriteFile(logPath, []byte(strings.Join(logger.Lines(), "\n")), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}

	targets := []string{
		filepath.Join(dir, "onelook.db"),
		filepath.Join(dir, "onelook.db-wal"),
		filepath.Join(dir, "onelook.db-shm"),
		exportPath,
		logPath,
	}
	for _, path := range targets {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if bytes.Contains(data, []byte(sentinelPassword)) {
			t.Fatalf("sentinel password found in %s", path)
		}
	}

	// The export must not carry credential-shaped keys at all.
	exported, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	var payload store.Export
	if err := json.Unmarshal(exported, &payload); err != nil {
		t.Fatalf("export is not valid JSON: %v", err)
	}
	for key := range payload.Settings {
		if strings.Contains(strings.ToLower(key), "password") || strings.Contains(strings.ToLower(key), "secret") {
			t.Fatalf("exported settings contain credential key %q", key)
		}
	}
	if len(payload.Settings) == 0 {
		t.Fatal("export has no settings; the test would be vacuous")
	}

	// The captured log must show the redaction actually happened.
	logged := strings.Join(logger.Lines(), "\n")
	if !strings.Contains(logged, "***") {
		t.Fatalf("log lines were not redacted: %q", logged)
	}
	if strings.Contains(logged, sentinelPassword) {
		t.Fatal("log lines contain the raw sentinel password")
	}
}

func TestRedaction(t *testing.T) {
	err := fmt.Errorf("dial tcp: auth rejected for user=u password=%s", sentinelPassword)

	redacted := RedactError(err, sentinelPassword)
	if strings.Contains(redacted.Error(), sentinelPassword) {
		t.Fatalf("redacted error still contains the password: %v", redacted)
	}
	if !strings.Contains(redacted.Error(), "***") {
		t.Fatalf("redacted error lost the mask: %v", redacted)
	}

	// Wrapping preserves errors.Is so sentinel checks keep working.
	sentinel := errors.New("caldav: authentication failed")
	wrapped := RedactError(fmt.Errorf("%w: pw=%s", sentinel, sentinelPassword), sentinelPassword)
	if !errors.Is(wrapped, sentinel) {
		t.Fatal("RedactError broke the error chain")
	}
	if strings.Contains(wrapped.Error(), sentinelPassword) {
		t.Fatal("wrapped redacted error leaks the password")
	}

	// Overlapping secrets: the longer one must win.
	long, short := "abcdef", "abc"
	if got := Redact("abcdef/abc", short, long); strings.Contains(got, long) || strings.Contains(got, short) {
		t.Fatalf("overlapping secrets not fully redacted: %q", got)
	}

	// Empty secrets must not turn into a global replace of "".
	if got := Redact("hello", "", ""); got != "hello" {
		t.Fatalf("Redact with empty secrets = %q", got)
	}

	// RedactError(nil) stays nil.
	if got := RedactError(nil, sentinelPassword); got != nil {
		t.Fatalf("RedactError(nil) = %v", got)
	}

	// The logger applies redaction and bounds its buffer.
	logger := NewLogger(nil, sentinelPassword)
	for i := 0; i < 600; i++ {
		logger.Printf("line %d with %s", i, sentinelPassword)
	}
	lines := logger.Lines()
	if len(lines) != 500 {
		t.Fatalf("logger kept %d lines; want the 500-line bound", len(lines))
	}
	for _, line := range lines {
		if strings.Contains(line, sentinelPassword) {
			t.Fatalf("logger line leaks the password: %q", line)
		}
	}
}

func TestMemoryStoreContract(t *testing.T) {
	m := NewMemory()
	if _, err := m.Get("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(missing) = %v; want ErrNotFound", err)
	}
	if err := m.Set(" ", "x"); err == nil {
		t.Fatal("empty account name must be rejected")
	}
	if err := m.Set("a\nb", "x"); err == nil {
		t.Fatal("control characters in the account name must be rejected")
	}
	if err := m.Set("a", "v1"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got, _ := m.Get("a"); got != "v1" {
		t.Fatalf("Get = %q", got)
	}
	if err := m.Delete("a"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := m.Get("a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v; want ErrNotFound", err)
	}
}

// TestWindowsDPAPIRoundTrip runs only on Windows. It never touches a real
// account: it uses a temporary directory and a throwaway secret.
func TestWindowsDPAPIRoundTrip(t *testing.T) {
	if os.Getenv("ONELOOK_SKIP_DPAPI_TEST") != "" {
		t.Skip("ONELOOK_SKIP_DPAPI_TEST set")
	}
	dir := t.TempDir()
	vault, err := NewDPAPI(dir)
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			t.Skip("DPAPI unavailable on this platform")
		}
		t.Fatalf("NewDPAPI: %v", err)
	}
	value := "dpapi-roundtrip-" + time.Now().Format("150405.000")
	if err := vault.Set(AccountWeComPassword, value); err != nil {
		t.Skipf("DPAPI protect unavailable in this environment: %v", err)
	}
	got, err := vault.Get(AccountWeComPassword)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != value {
		t.Fatalf("Get = %q; want %q", got, value)
	}
	// The on-disk artifact must not contain the plaintext.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("secret files = %d; want 1", len(entries))
	}
	raw, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatalf("read ciphertext: %v", err)
	}
	if bytes.Contains(raw, []byte(value)) {
		t.Fatal("plaintext secret was written to disk")
	}
	if err := vault.Delete(AccountWeComPassword); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := vault.Delete(AccountWeComPassword); err != nil {
		t.Fatalf("Delete missing = %v; want nil", err)
	}
}
