package sync

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"onelook/internal/caldav"
	"onelook/internal/store"
)

// ConnectionCheck is the outcome of the "测试连接" binding (PLAN 2).
type ConnectionCheck struct {
	OK      bool
	Message string
}

// LoadCalendars runs the PLAN 6.0 discovery flow for one provider and registers
// every calendar it finds in the calendars table.
//
// The selection flags belong to the caller: existing is_read/is_write values are
// preserved, and the only automatic write selection is the initial "Sp Sync"
// candidate (at most one row, enforced by the schema index).
func (e *Engine) LoadCalendars(ctx context.Context, source caldav.Source) ([]store.Calendar, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := e.readClient(ctx, source)
	if err != nil {
		redacted := e.redact(err)
		e.logf("sync: load calendars of %s: %v", source, redacted)
		return nil, redacted
	}

	discovered, err := client.Discover(ctx)
	if err != nil {
		redacted := e.redact(err)
		e.logf("sync: discover %s: %v", source, redacted)
		return nil, redacted
	}

	err = e.Edit(func() error {
		return e.Store.WithTx(ctx, func(tx *sql.Tx) error {
			for _, cal := range discovered {
				if err := store.UpsertCalendarTx(tx, store.Calendar{
					ID:          store.CalendarID(string(source), cal.URL),
					Source:      string(source),
					URL:         cal.URL,
					DisplayName: cal.DisplayName,
					Color:       cal.Color,
				}); err != nil {
					return err
				}
			}
			if source != caldav.SourceICloud {
				return nil
			}
			return autoSelectWriteCalendarTx(tx)
		})
	})
	if err != nil {
		redacted := e.redact(err)
		e.logf("sync: register calendars of %s: %v", source, redacted)
		return nil, redacted
	}
	return e.listCalendars(ctx, source)
}

// autoSelectWriteCalendarTx picks the "Sp Sync" calendar when no write calendar
// is configured yet. It never overrides an explicit user choice.
func autoSelectWriteCalendarTx(tx *sql.Tx) error {
	var configured int
	if err := tx.QueryRow(`SELECT count(*) FROM calendars WHERE is_write = 1`).Scan(&configured); err != nil {
		return fmt.Errorf("sync: count write calendars: %w", err)
	}
	if configured > 0 {
		return nil
	}
	_, err := tx.Exec(`UPDATE calendars SET is_write = 1 WHERE id = (
			SELECT id FROM calendars
			WHERE source = ? AND lower(trim(coalesce(display_name, ''))) = lower(?)
			ORDER BY id LIMIT 1)`, store.SourceICloud, caldav.WriteCalendarName)
	if err != nil {
		return fmt.Errorf("sync: auto-select the write calendar: %w", err)
	}
	return nil
}

// TestConnection verifies ONE provider at discovery/PROPFIND level. The message
// is redacted before it leaves the engine; no password can reach the UI, the DB
// or a log line (PLAN 8.3 / AC-7).
func (e *Engine) TestConnection(ctx context.Context, source caldav.Source) ConnectionCheck {
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := e.readClient(ctx, source)
	if err != nil {
		return ConnectionCheck{Message: e.redactText(err.Error())}
	}
	cals, err := client.Discover(ctx)
	if err != nil {
		message := e.redactText(err.Error())
		e.logf("sync: test connection of %s failed: %s", source, message)
		return ConnectionCheck{Message: message}
	}
	return ConnectionCheck{
		OK:      true,
		Message: fmt.Sprintf("连接成功：发现 %d 个日历", len(cals)),
	}
}

// listCalendars returns the registered calendars of one provider.
func (e *Engine) listCalendars(ctx context.Context, source caldav.Source) ([]store.Calendar, error) {
	all, err := e.Store.ListCalendars(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.Calendar, 0, len(all))
	for _, cal := range all {
		if cal.Source != string(source) {
			continue
		}
		out = append(out, cal)
	}
	return out, nil
}

// readClient builds a read-only client for a provider (never writable, PLAN 6.1).
func (e *Engine) readClient(ctx context.Context, source caldav.Source) (*caldav.ReadClient, error) {
	base, err := e.providerURL(ctx, source)
	if err != nil {
		return nil, err
	}
	creds, err := e.credentials(ctx, source)
	if err != nil {
		return nil, err
	}
	client, err := caldav.NewReadClient(source, base, creds, e.clientOptions()...)
	if err != nil {
		return nil, err
	}
	return client, nil
}

// providerURL resolves the discovery base URL of a provider.
func (e *Engine) providerURL(ctx context.Context, source caldav.Source) (string, error) {
	if e.ProviderURL != nil {
		raw, err := e.ProviderURL(ctx, source)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(raw) != "" {
			return strings.TrimSpace(raw), nil
		}
	}
	if source == caldav.SourceWeCom {
		// WeCom has exactly one working entry point (PLAN 6.1).
		return caldav.WeComCalendarEntry, nil
	}
	return "", fmt.Errorf("%w: no URL for %s", ErrNotConfigured, source)
}
