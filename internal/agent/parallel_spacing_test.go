package agent_test

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/probe"
)

// startRecorder notes when each probe starts. The first wave is slow and every
// later probe is fast, so queued work would be released together once the slow
// probes finish.
type startRecorder struct {
	mu     sync.Mutex
	starts []time.Time
}

func (s *startRecorder) Run(_ context.Context, _ agent.Target) probe.Result {
	s.mu.Lock()
	s.starts = append(s.starts, time.Now())
	wave := len(s.starts)
	s.mu.Unlock()
	delay := 5 * time.Millisecond
	if wave <= 4 {
		delay = 600 * time.Millisecond
	}
	time.Sleep(delay)
	return probe.Result{Status: 200}
}

// Parallel workers must not start probes closer together than the global
// ceiling allows, even when slow probes hold every worker and later probes
// would otherwise pile up behind them.
func TestParallelWorkersKeepGlobalStartSpacing(t *testing.T) {
	t.Parallel()

	const n = 10
	const gap = 100 * time.Millisecond // 10 req/s
	targets := make([]agent.Target, n)
	for i := range targets {
		id := fmt.Sprintf("t%d", i)
		targets[i] = target(id, id+".example")
	}
	p := &startRecorder{}
	a := agent.New(targets, p, &fakeSink{})
	a.Rand = zeroRand
	a.Workers = 4
	a.RateCeiling = 10
	a.RateStart = 10
	a.RateSince = time.Now().Add(-time.Hour)

	ran, err := a.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ran != n {
		t.Fatalf("ran = %d, want %d", ran, n)
	}

	starts := append([]time.Time(nil), p.starts...)
	sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
	for i := 1; i < len(starts); i++ {
		// Allow a small scheduling tolerance below the nominal gap.
		if d := starts[i].Sub(starts[i-1]); d < gap-15*time.Millisecond {
			t.Fatalf("probes %d and %d started %v apart, want at least %v", i-1, i, d, gap)
		}
	}
}
