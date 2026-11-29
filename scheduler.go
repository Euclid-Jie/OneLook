package main

import (
	"context"
	"strconv"
	"strings"
	"time"

	"onelook/internal/lifecycle"
)

// defaultSyncInterval is the default cadence when the setting is absent.
const defaultSyncInterval = 5 * time.Minute

// syncIntervalFromSettings turns the non-sensitive settings map into a period.
// The interval is re-read on every tick, so a settings change applies without a
// restart.
func syncIntervalFromSettings(values map[string]string) time.Duration {
	minutes := int(defaultSyncInterval / time.Minute)
	if raw := strings.TrimSpace(values[settingSyncInterval]); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			minutes = clampInt(parsed, 1, 24*60, minutes)
		}
	}
	return time.Duration(minutes) * time.Minute
}

// syncScheduler runs one sync round per period until its context ends.
//
// It is a plain timer loop rather than a time.Ticker so the period can follow
// the settings and so shutdown is deterministic: cancelling the context ends
// the loop after the in-flight round returns.
type syncScheduler struct {
	// interval resolves the period (settings, default 5m).
	interval func() time.Duration
	// run executes one round; it must honour ctx cancellation.
	run func(ctx context.Context)
	// logf is optional (the app passes its redacting logger).
	logf func(format string, args ...any)
}

// loop blocks until ctx is cancelled.
func (s *syncScheduler) loop(ctx context.Context) {
	timer := time.NewTimer(s.period())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.run(ctx)
			if ctx.Err() != nil {
				return
			}
			timer.Reset(s.period())
		}
	}
}

func (s *syncScheduler) period() time.Duration {
	if s.interval != nil {
		if d := s.interval(); d > 0 {
			return d
		}
	}
	return defaultSyncInterval
}

// startScheduler launches the periodic sync loop.
func (a *App) startScheduler(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	a.mu.Lock()
	a.syncCancel = cancel
	a.mu.Unlock()

	scheduler := &syncScheduler{
		interval: a.syncInterval,
		run: func(runCtx context.Context) {
			if _, err := a.runSyncRound(runCtx); err != nil {
				a.logger.Printf("%s: scheduled sync: %v", lifecycle.AppName, err)
			}
		},
		logf: a.logger.Printf,
	}
	a.syncWG.Add(1)
	go func() {
		defer a.syncWG.Done()
		scheduler.loop(ctx)
	}()
}

// stopScheduler cancels the timer and waits for the goroutine (bounded, so a
// stuck HTTP request cannot hang the shutdown).
func (a *App) stopScheduler() {
	a.mu.Lock()
	cancel := a.syncCancel
	a.syncCancel = nil
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		a.syncWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		a.logger.Printf("%s: sync scheduler did not stop in time", lifecycle.AppName)
	}
}
