package logo

import (
	"context"
	"log/slog"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// DefaultInterval is the polite fetch cadence: at most one target every twenty
// seconds, or about 180 an hour.
const DefaultInterval = 20 * time.Second

// Store is the cache and target selection behind the loop. *store.Store
// satisfies it.
type Store interface {
	TargetsNeedingLogo(ctx context.Context, now time.Time, limit int) ([]store.LogoTarget, error)
	SaveTargetLogo(ctx context.Context, row store.TargetLogo) error
}

// Loop fetches at most one due favicon per Interval. Clock, sleep, and pause
// are injectable so the rate and negative cache can be tested without waiting.
type Loop struct {
	Store          Store
	Fetcher        IconFetcher
	Logger         *slog.Logger
	Interval       time.Duration
	SuccessRefresh time.Duration
	FailureRefresh time.Duration
	Paused         func() bool
	Now            func() time.Time
	Sleep          func(time.Duration)
}

// Run processes due targets until ctx is cancelled. A blocked direct vantage
// pauses fetching without ending the loop.
func (l *Loop) Run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		if l.Paused == nil || !l.Paused() {
			if err := l.Once(ctx); err != nil {
				l.logger().Warn("logo fetch failed",
					"event", "logo_failed", "component", "logo", "error", err)
			}
		}
		if !l.wait(ctx) {
			return
		}
	}
}

// Once performs at most one fetch for the oldest due target.
func (l *Loop) Once(ctx context.Context) error {
	now := l.now()
	due, err := l.Store.TargetsNeedingLogo(ctx, now, 1)
	if err != nil || len(due) == 0 {
		return err
	}

	target := due[0]
	result := l.Fetcher.Fetch(ctx, Target{ID: target.ID, Host: target.Host, Port: target.Port})
	fetchedAt := l.now()
	row := store.TargetLogo{
		TargetID:    target.ID,
		Status:      result.Status,
		ContentType: result.ContentType,
		Bytes:       result.Bytes,
		FetchedAt:   fetchedAt,
	}
	if result.OK() {
		row.NextFetchAt = fetchedAt.Add(l.successRefresh())
		l.logger().Info("logo cached",
			"event", "logo_cached", "component", "logo",
			"target_id", target.ID, "host", target.Host,
			"content_type", result.ContentType, "bytes", len(result.Bytes))
	} else {
		row.NextFetchAt = fetchedAt.Add(l.failureRefresh())
		l.logger().Info("logo unavailable",
			"event", "logo_unavailable", "component", "logo",
			"target_id", target.ID, "host", target.Host, "status", result.Status)
	}
	return l.Store.SaveTargetLogo(ctx, row)
}

func (l *Loop) wait(ctx context.Context) bool {
	interval := l.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	if l.Sleep != nil {
		l.Sleep(interval)
		return ctx.Err() == nil
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (l *Loop) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Loop) successRefresh() time.Duration {
	if l.SuccessRefresh > 0 {
		return l.SuccessRefresh
	}
	return DefaultRefresh
}

func (l *Loop) failureRefresh() time.Duration {
	if l.FailureRefresh > 0 {
		return l.FailureRefresh
	}
	return FailureRefresh
}

func (l *Loop) logger() *slog.Logger {
	if l.Logger != nil {
		return l.Logger
	}
	return slog.Default()
}
