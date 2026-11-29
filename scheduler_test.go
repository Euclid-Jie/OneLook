package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestSyncIntervalFromSettings(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]string
		want   time.Duration
	}{
		{name: "default", values: nil, want: 5 * time.Minute},
		{name: "empty-value", values: map[string]string{settingSyncInterval: "  "}, want: 5 * time.Minute},
		{name: "custom", values: map[string]string{settingSyncInterval: "2"}, want: 2 * time.Minute},
		{name: "garbage", values: map[string]string{settingSyncInterval: "soon"}, want: 5 * time.Minute},
		{name: "clamped-high", values: map[string]string{settingSyncInterval: "99999"}, want: 24 * time.Hour},
		{name: "clamped-low", values: map[string]string{settingSyncInterval: "0"}, want: 5 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := syncIntervalFromSettings(tc.values); got != tc.want {
				t.Fatalf("syncIntervalFromSettings(%v) = %s; want %s", tc.values, got, tc.want)
			}
		})
	}
}

func TestSyncSchedulerRunsAndStops(t *testing.T) {
	var runs int64
	reached := make(chan struct{}, 1)
	scheduler := &syncScheduler{
		interval: func() time.Duration { return 5 * time.Millisecond },
		run: func(context.Context) {
			if atomic.AddInt64(&runs, 1) == 2 {
				select {
				case reached <- struct{}{}:
				default:
				}
			}
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		scheduler.loop(ctx)
		close(done)
	}()

	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatalf("the scheduler ran %d time(s); want at least 2", atomic.LoadInt64(&runs))
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the scheduler did not stop when its context was cancelled")
	}
	stoppedAt := atomic.LoadInt64(&runs)
	time.Sleep(30 * time.Millisecond)
	if after := atomic.LoadInt64(&runs); after != stoppedAt {
		t.Fatalf("the scheduler kept running after cancel (%d -> %d)", stoppedAt, after)
	}
}

func TestSyncSchedulerFallsBackToDefaultPeriod(t *testing.T) {
	if got := (&syncScheduler{}).period(); got != defaultSyncInterval {
		t.Fatalf("period() = %s; want %s", got, defaultSyncInterval)
	}
	if got := (&syncScheduler{interval: func() time.Duration { return 0 }}).period(); got != defaultSyncInterval {
		t.Fatalf("period() with a non-positive interval = %s; want %s", got, defaultSyncInterval)
	}
}
