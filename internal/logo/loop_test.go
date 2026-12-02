package logo_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/logo"
	"github.com/Greg-2600/netweather/internal/store"
)

type fakeStore struct {
	mu    sync.Mutex
	due   []store.LogoTarget
	saved []store.TargetLogo
	err   error
}

func (f *fakeStore) TargetsNeedingLogo(context.Context, time.Time, int) ([]store.LogoTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.LogoTarget(nil), f.due...), f.err
}

func (f *fakeStore) SaveTargetLogo(_ context.Context, row store.TargetLogo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, row)
	return f.err
}

func (f *fakeStore) savedRows() []store.TargetLogo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.TargetLogo(nil), f.saved...)
}

type fakeFetcher struct {
	mu      sync.Mutex
	calls   int
	result  logo.Result
	results []logo.Result
}

func (f *fakeFetcher) Fetch(context.Context, logo.Target) logo.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.results) > 0 {
		result := f.results[0]
		f.results = f.results[1:]
		return result
	}
	return f.result
}

func (f *fakeFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestLoopFetchesAtMostOnePerInterval(t *testing.T) {
	t.Parallel()

	st := &fakeStore{due: []store.LogoTarget{{ID: "a", Host: "a.example", Port: 443}}}
	fetcher := &fakeFetcher{result: logo.Result{Status: logo.StatusOK, ContentType: "image/png", Bytes: []byte{1}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var sleeps []time.Duration
	loop := &logo.Loop{
		Store: st, Fetcher: fetcher, Interval: 20 * time.Second,
		Now: func() time.Time { return time.Unix(1_800_000_000, 0).UTC() },
		Sleep: func(d time.Duration) {
			sleeps = append(sleeps, d)
			if len(sleeps) == 3 {
				cancel()
			}
		},
	}
	loop.Run(ctx)

	if got := fetcher.callCount(); got != 3 {
		t.Fatalf("fetches = %d, want one per loop turn", got)
	}
	for _, d := range sleeps {
		if d != 20*time.Second {
			t.Fatalf("sleep = %v, want the 20s rate limit", d)
		}
	}
}

func TestLoopWithNoDueTargetMakesNoRequest(t *testing.T) {
	t.Parallel()

	st := &fakeStore{}
	fetcher := &fakeFetcher{result: logo.Result{Status: logo.StatusOK}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := &logo.Loop{
		Store: st, Fetcher: fetcher,
		Sleep: func(time.Duration) { cancel() },
	}
	loop.Run(ctx)
	if got := fetcher.callCount(); got != 0 {
		t.Fatalf("fetches = %d, want 0 when every cache is fresh", got)
	}
}

func TestLoopDoesNotFetchWhilePaused(t *testing.T) {
	t.Parallel()

	st := &fakeStore{due: []store.LogoTarget{{ID: "a", Host: "a.example", Port: 443}}}
	fetcher := &fakeFetcher{result: logo.Result{Status: logo.StatusOK}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := &logo.Loop{
		Store: st, Fetcher: fetcher, Paused: func() bool { return true },
		Sleep: func(time.Duration) { cancel() },
	}
	loop.Run(ctx)
	if got := fetcher.callCount(); got != 0 {
		t.Fatalf("fetches = %d, want 0 while the direct path is blocked", got)
	}
}

func TestLoopCachesSuccessForTheRefreshInterval(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	st := &fakeStore{due: []store.LogoTarget{{ID: "a", Host: "a.example", Port: 443}}}
	fetcher := &fakeFetcher{result: logo.Result{Status: logo.StatusOK, ContentType: "image/png", Bytes: pngBytes}}
	loop := &logo.Loop{
		Store: st, Fetcher: fetcher, SuccessRefresh: 30 * 24 * time.Hour,
		Now: func() time.Time { return now },
	}
	if err := loop.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows := st.savedRows()
	if len(rows) != 1 {
		t.Fatalf("saved rows = %d", len(rows))
	}
	if rows[0].Status != logo.StatusOK || rows[0].ContentType != "image/png" {
		t.Fatalf("row = %+v", rows[0])
	}
	if !rows[0].NextFetchAt.Equal(now.Add(30 * 24 * time.Hour)) {
		t.Fatalf("next fetch = %v, want 30 days", rows[0].NextFetchAt)
	}
}

func TestLoopNegativeCachesFailureForSevenDays(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	st := &fakeStore{due: []store.LogoTarget{{ID: "a", Host: "a.example", Port: 443}}}
	fetcher := &fakeFetcher{result: logo.Result{Status: logo.StatusBadType}}
	loop := &logo.Loop{Store: st, Fetcher: fetcher, Now: func() time.Time { return now }}
	if err := loop.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows := st.savedRows()
	if len(rows) != 1 {
		t.Fatalf("saved rows = %d", len(rows))
	}
	if rows[0].Status != logo.StatusBadType || len(rows[0].Bytes) != 0 || rows[0].ContentType != "" {
		t.Fatalf("failure row = %+v", rows[0])
	}
	if !rows[0].NextFetchAt.Equal(now.Add(7 * 24 * time.Hour)) {
		t.Fatalf("next fetch = %v, want 7 days", rows[0].NextFetchAt)
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("NETWEATHER_LOGOS", "")
	t.Setenv("NETWEATHER_LOGO_REFRESH_DAYS", "")
	cfg, err := logo.ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled || cfg.Refresh != logo.DefaultRefresh {
		t.Fatalf("default config = %+v", cfg)
	}

	t.Setenv("NETWEATHER_LOGOS", "false")
	t.Setenv("NETWEATHER_LOGO_REFRESH_DAYS", "2")
	cfg, err = logo.ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Enabled || cfg.Refresh != 7*24*time.Hour {
		t.Fatalf("clamped config = %+v", cfg)
	}

	t.Setenv("NETWEATHER_LOGO_REFRESH_DAYS", "999")
	cfg, err = logo.ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Refresh != 90*24*time.Hour {
		t.Fatalf("upper clamp = %v", cfg.Refresh)
	}

	t.Setenv("NETWEATHER_LOGOS", "not-a-bool")
	if _, err := logo.ConfigFromEnv(); err == nil {
		t.Fatal("malformed NETWEATHER_LOGOS did not fail")
	}
}

func TestLoopStopsImmediatelyOnCanceledContext(t *testing.T) {
	t.Parallel()

	fetcher := &fakeFetcher{result: logo.Result{Status: logo.StatusOK}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	loop := &logo.Loop{Store: &fakeStore{}, Fetcher: fetcher}
	loop.Run(ctx)
	if got := fetcher.callCount(); got != 0 {
		t.Fatalf("fetches = %d, want 0 after cancellation", got)
	}
}

func TestLoopLogsAndContinuesAfterStoreError(t *testing.T) {
	t.Parallel()

	st := &fakeStore{err: errStore}
	fetcher := &fakeFetcher{result: logo.Result{Status: logo.StatusOK}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs []string
	loop := &logo.Loop{
		Store: st, Fetcher: fetcher,
		Logger: slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
			logs = append(logs, string(p))
			return len(p), nil
		}), nil)),
		Sleep: func(time.Duration) { cancel() },
	}
	loop.Run(ctx)
	if got := fetcher.callCount(); got != 0 {
		t.Fatalf("fetches = %d, want 0 when target lookup fails", got)
	}
	if len(logs) == 0 {
		t.Fatal("store error was not logged")
	}
}

func TestLoopUsesInjectedFailureRefreshAndLogger(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	st := &fakeStore{due: []store.LogoTarget{{ID: "a", Host: "a.example", Port: 443}}}
	fetcher := &fakeFetcher{result: logo.Result{Status: logo.StatusBadType}}
	loop := &logo.Loop{
		Store: st, Fetcher: fetcher, FailureRefresh: 3 * 24 * time.Hour,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:    func() time.Time { return now },
	}
	if err := loop.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows := st.savedRows()
	if len(rows) != 1 {
		t.Fatalf("saved rows = %d", len(rows))
	}
	if !rows[0].NextFetchAt.Equal(now.Add(3 * 24 * time.Hour)) {
		t.Fatalf("next fetch = %v, want the injected three days", rows[0].NextFetchAt)
	}
}

type errStoreType struct{}

func (errStoreType) Error() string { return "store failed" }

var errStore error = errStoreType{}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestConfigFromEnvRejectsMalformedRefreshDays(t *testing.T) {
	t.Setenv("NETWEATHER_LOGOS", "")
	t.Setenv("NETWEATHER_LOGO_REFRESH_DAYS", "soon")
	if _, err := logo.ConfigFromEnv(); err == nil {
		t.Fatal("malformed NETWEATHER_LOGO_REFRESH_DAYS did not fail")
	}
}

type cancelStore struct {
	calls    int
	cancelOn int
	cancel   context.CancelFunc
}

func (s *cancelStore) TargetsNeedingLogo(context.Context, time.Time, int) ([]store.LogoTarget, error) {
	s.calls++
	if s.calls == s.cancelOn {
		s.cancel()
	}
	return nil, nil
}

func (s *cancelStore) SaveTargetLogo(context.Context, store.TargetLogo) error { return nil }

func TestLoopUsesTimerAndStopsWhenContextIsCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &cancelStore{cancelOn: 2, cancel: cancel}
	loop := &logo.Loop{Store: st, Fetcher: &fakeFetcher{}, Interval: time.Nanosecond}
	loop.Run(ctx)
	if st.calls != 2 {
		t.Fatalf("store calls = %d, want the timer then the cancelled wait", st.calls)
	}
}

func TestLoopStopsWhenContextIsCancelledDuringWait(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &cancelStore{cancelOn: 1, cancel: cancel}
	loop := &logo.Loop{Store: st, Fetcher: &fakeFetcher{}, Interval: time.Hour}
	loop.Run(ctx)
	if st.calls != 1 {
		t.Fatalf("store calls = %d, want a single turn before the cancelled wait", st.calls)
	}
}
