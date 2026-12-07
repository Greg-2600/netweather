package anomaly_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/anomaly"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

// hookedSource lets a test run code at the top of each evaluation and then
// delegate to the ordinary fake source.
type hookedSource struct {
	*fakeSource
	onScopes func()
}

func (h *hookedSource) Scopes(ctx context.Context) ([]store.ScopeRef, error) {
	if h.onScopes != nil {
		h.onScopes()
	}
	return h.fakeSource.Scopes(ctx)
}

func TestEvaluatePropagatesCoverageHistoryFailure(t *testing.T) {
	t.Parallel()

	src := newSource(map[state.State]int{state.Up: 40, state.Down: 10})
	src.coverageErr = errors.New("coverage history down")

	if _, err := anomaly.New(src, &fakeSink{}, "local").Evaluate(context.Background()); err == nil {
		t.Fatal("a coverage-history read failure must surface")
	}
}

func TestEvaluateFloorCooldownAndZeroCooldownFallback(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 40, state.Down: 10}) // health 0.8
	src.history["global|"] = normalHistory()[:10]                       // still learning
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Cooldown = 0 // exercise the documented 30-minute fallback
	ev.Now = func() time.Time { return now }

	if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("first learning evaluation = (%d, %v)", n, err)
	}

	now = now.Add(5 * time.Minute)
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 1 {
		t.Fatalf("second learning evaluation = (%d, %v), want the absolute-floor trigger", n, err)
	}
	if len(sink.anomalies) != 1 || sink.anomalies[0].Kind != "health_floor" {
		t.Fatalf("anomalies = %+v, want one health_floor", sink.anomalies)
	}

	// The detector can reach a fresh two-bucket trigger before the fallback
	// cooldown expires; the repeat must be suppressed.
	now = now.Add(5 * time.Minute)
	for i := 0; i < 2; i++ {
		n, err := ev.Evaluate(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("evaluation %d inside the cooldown emitted %d anomalies", i, n)
		}
	}
	if len(sink.anomalies) != 1 {
		t.Fatalf("anomalies = %+v, want the cooldown to suppress the repeat", sink.anomalies)
	}
}

func TestEvaluatePropagatesFloorSinkFailure(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 40, state.Down: 10}) // health 0.8
	src.history["global|"] = normalHistory()[:10]                       // still learning
	sink := &fakeSink{err: errors.New("disk full")}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	_, _ = ev.Evaluate(context.Background())
	now = now.Add(5 * time.Minute)
	_, err := ev.Evaluate(context.Background())
	if err == nil || !strings.Contains(err.Error(), "anomaly: record floor") {
		t.Fatalf("error = %v, want the floor-record failure", err)
	}
}

func TestEvaluateCoverageCooldown(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 5, state.Unknown: 95})
	src.judgeable["global|"] = 100
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("first coverage evaluation = (%d, %v)", n, err)
	}
	now = now.Add(5 * time.Minute)
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 1 {
		t.Fatalf("second coverage evaluation = (%d, %v), want the coverage advisory", n, err)
	}
	if len(sink.anomalies) != 1 || sink.anomalies[0].Kind != "coverage_drop" {
		t.Fatalf("anomalies = %+v, want one coverage_drop", sink.anomalies)
	}

	// A second two-bucket collapse inside the cooldown is a repeat, not news.
	now = now.Add(5 * time.Minute)
	for i := 0; i < 2; i++ {
		n, err := ev.Evaluate(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("coverage evaluation %d inside the cooldown emitted %d anomalies", i, n)
		}
	}
	if len(sink.anomalies) != 1 {
		t.Fatalf("anomalies = %+v, want the cooldown to suppress the repeat", sink.anomalies)
	}
}

func TestEvaluatePropagatesCoverageSinkFailure(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 5, state.Unknown: 95})
	src.judgeable["global|"] = 100
	sink := &fakeSink{err: errors.New("disk full")}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	_, _ = ev.Evaluate(context.Background())
	now = now.Add(5 * time.Minute)
	_, err := ev.Evaluate(context.Background())
	if err == nil || !strings.Contains(err.Error(), "anomaly: record coverage") {
		t.Fatalf("error = %v, want the coverage-record failure", err)
	}
}

func TestLoopDefaultsZeroInterval(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		anomaly.Loop(ctx, newSource(healthy(50)), &fakeSink{}, "local", 0, nil, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Loop did not stop after cancel")
	}
}

func TestLoopLogsEvaluationFailure(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))

	ctx, cancel := context.WithCancel(context.Background())
	src := &hookedSource{
		fakeSource: &fakeSource{err: errors.New("db down")},
		onScopes:   cancel,
	}

	done := make(chan struct{})
	go func() {
		anomaly.Loop(ctx, src, &fakeSink{}, "local", time.Millisecond, logger, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Loop did not stop after the source failure")
	}
	if !strings.Contains(logs.String(), "anomaly evaluation failed") {
		t.Fatalf("logs = %q, want the evaluation warning", logs.String())
	}
}

func TestLoopLogsDetections(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))

	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	src := &hookedSource{
		fakeSource: newSource(map[state.State]int{state.Up: 40, state.Down: 10}),
		onScopes: func() {
			calls++
			if calls == 2 {
				cancel()
			}
		},
	}
	sink := &fakeSink{}

	done := make(chan struct{})
	go func() {
		anomaly.Loop(ctx, src, sink, "local", time.Millisecond, logger, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Loop did not stop after the second evaluation")
	}
	if !strings.Contains(logs.String(), "anomalies detected") {
		t.Fatalf("logs = %q, want the detection notice", logs.String())
	}
	if len(sink.anomalies) != 1 || sink.anomalies[0].Kind != "health_drop" {
		t.Fatalf("anomalies = %+v, want one health_drop", sink.anomalies)
	}
}
