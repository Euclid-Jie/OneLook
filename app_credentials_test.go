package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"onelook/internal/caldav"
	"onelook/internal/secret"
	"onelook/internal/store"
	syncengine "onelook/internal/sync"
)

// TestProviderCredentialsComeFromTheVault pins the credential rule of PLAN 2/12:
// usernames come from the settings table, passwords only from secret.Store (never
// from key.txt, never from SQLite), and errors are redacted before leaving.
func TestProviderCredentialsComeFromTheVault(t *testing.T) {
	const password = "onlk-APP-PASSWORD-42"
	ctx := context.Background()

	st, err := store.Open(filepath.Join(t.TempDir(), "onelook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if err := st.SetSetting(ctx, settingICloudUser, "user@example.com"); err != nil {
		t.Fatalf("SetSetting(icloud user): %v", err)
	}
	if err := st.SetSetting(ctx, settingWeComUser, "wecom@example.com"); err != nil {
		t.Fatalf("SetSetting(wecom user): %v", err)
	}
	vault := secret.NewMemory()
	if err := vault.Set(secret.AccountICloudPassword, password); err != nil {
		t.Fatalf("vault.Set: %v", err)
	}

	app := &App{st: st, vault: vault, logger: secret.NewLogger(nil)}

	creds, err := app.providerCredentials(ctx, caldav.SourceICloud)
	if err != nil {
		t.Fatalf("providerCredentials(icloud): %v", err)
	}
	if creds.Username != "user@example.com" || creds.Password != password {
		t.Fatalf("credentials = %+v; want the settings username and the vaulted password", creds)
	}

	// A missing password is an explained error, not a silent anonymous request
	// and never a hint about the stored value.
	if _, err := app.providerCredentials(ctx, caldav.SourceWeCom); err == nil {
		t.Fatal("a missing WeCom password must be reported")
	} else if strings.Contains(err.Error(), password) {
		t.Fatalf("the credential error leaks the other provider's password: %v", err)
	}

	// The engine follows the calendars row the user selected as write calendar.
	const writeURL = "https://caldav.icloud.com/1/calendars/sp-sync/"
	cal := store.Calendar{
		ID:      store.CalendarID(store.SourceICloud, writeURL),
		Source:  store.SourceICloud,
		URL:     writeURL,
		IsWrite: true,
	}
	if err := st.UpsertCalendar(ctx, cal); err != nil {
		t.Fatalf("UpsertCalendar: %v", err)
	}
	engine := syncengine.New(st)
	app.applyWriteCalendar(ctx, st, engine)
	if engine.WriteCalendarURL != writeURL || engine.WriteCalendarID != cal.ID {
		t.Fatalf("engine target = %q / %q; want %q / %q",
			engine.WriteCalendarURL, engine.WriteCalendarID, writeURL, cal.ID)
	}

	// Errors that mention a password are masked before anyone can log or store
	// them (the app installs this as engine.RedactError).
	redacted := app.redactError(fmt.Errorf("vault exploded while reading %s", password))
	if redacted == nil || strings.Contains(redacted.Error(), password) {
		t.Fatalf("redactError leaked the password: %v", redacted)
	}
	if !strings.Contains(redacted.Error(), "***") {
		t.Fatalf("redactError did not mask: %v", redacted)
	}
	if !errors.Is(app.redactError(nil), nil) {
		t.Fatal("redactError(nil) must stay nil")
	}
}
