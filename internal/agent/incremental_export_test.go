package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/schedule"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/verdict"
)

// incrementalSink records every successful batch so a test can assert both the
// flush shape and the probes that made it to storage.
type incrementalSink struct {
	mu      sync.Mutex
	all     []store.Probe
	batches []int
	calls   int
	failOn  int // 1-based Record call that fails; zero never fails.
}

func (s *incrementalSink) Record(_ context.Context, probes []store.Probe) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.failOn != 0 && s.calls == s.failOn {
		return errors.New("sink failed")
	}
	s.batches = append(s.batches, len(probes))
	s.all = append(s.all, probes...)
	return nil
}

func (s *incrementalSink) snapshot() ([]store.Probe, []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]store.Probe(nil), s.all...), append([]int(nil), s.batches...)
}

// clockRunner returns success and can advance the injected clock by one probe
// duration and record the probe order.
type clockRunner struct {
	clock *time.Time
	step  time.Duration
	order *[]string
}

func (r *clockRunner) Run(_ context.Context, t Target) probe.Result {
	if r.order != nil {
		*r.order = append(*r.order, t.ID)
	}
	if r.clock != nil && r.step != 0 {
		*r.clock = r.clock.Add(r.step)
	}
	return probe.Result{Status: http.StatusOK}
}

func incrementalTarget(id string, tier schedule.Tier, interval time.Duration) Target {
	return Target{
		ID:       id,
		Name:     id,
		Host:     id + ".com",
		URL:      "https://" + id + ".com/",
		Vantage:  "local",
		Tier:     tier,
		Interval: interval,
	}
}

func incrementalTargets(n int) []Target {
	out := make([]Target, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, incrementalTarget(fmt.Sprintf("t%03d", i), schedule.TierService, 5*time.Minute))
	}
	return out
}

// A step that runs for minutes must not wait for one end-of-step batch: it has
// to keep writing probes as they happen, with each probe's own timestamp.
func TestStepRecordsIncrementallyWithPerProbeTimestamps(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clock := base
	const n = 200
	const each = 2 * time.Second

	sink := &incrementalSink{}
	a := New(incrementalTargets(n), &clockRunner{clock: &clock, step: each}, sink)
	a.Now = func() time.Time { return clock }
	a.Rand = func() float64 { return 0 }

	ran, err := a.Step(context.Background())
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if ran != n {
		t.Fatalf("ran = %d, want %d", ran, n)
	}

	all, batches := sink.snapshot()
	if len(batches) <= 1 {
		t.Fatalf("Record calls = %d, want more than one incremental flush", len(batches))
	}
	if len(all) != n {
		t.Fatalf("recorded %d probes, want %d", len(all), n)
	}
	for i := 1; i < len(all); i++ {
		if !all[i].TS.After(all[i-1].TS) {
			t.Fatalf("probe %d TS = %v, want strictly after %v", i, all[i].TS, all[i-1].TS)
		}
	}
	if !all[len(all)-1].TS.After(base) {
		t.Fatalf("newest TS = %v, want later than the step start %v", all[len(all)-1].TS, base)
	}
	if gap := clock.Sub(all[len(all)-1].TS); gap > each {
		t.Fatalf("newest TS = %v, %v behind the step end %v", all[len(all)-1].TS, gap, clock)
	}
}

func TestStepFlushesEveryTwentyFiveProbes(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	const n = 60

	sink := &incrementalSink{}
	a := New(incrementalTargets(n), &clockRunner{}, sink)
	a.Now = func() time.Time { return base }
	a.Rand = func() float64 { return 0 }
	var flushed []int
	a.Flushed = func(count int) { flushed = append(flushed, count) }

	ran, err := a.Step(context.Background())
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if ran != n {
		t.Fatalf("ran = %d, want %d", ran, n)
	}

	all, batches := sink.snapshot()
	if want := []int{25, 25, 10}; !reflect.DeepEqual(batches, want) {
		t.Fatalf("batch sizes = %v, want %v", batches, want)
	}
	if !reflect.DeepEqual(flushed, batches) {
		t.Fatalf("Flushed calls = %v, want one per successful batch %v", flushed, batches)
	}
	if len(all) != n {
		t.Fatalf("recorded %d probes, want %d", len(all), n)
	}
	counts := map[string]int{}
	for _, p := range all {
		counts[p.TargetID]++
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("t%03d", i)
		if counts[id] != 1 {
			t.Fatalf("target %s recorded %d times, want once", id, counts[id])
		}
	}
}

func TestStepFlushesOnTheTimeThresholdAndFlushesTheRemainder(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clock := base
	const n = 7
	const each = 3 * time.Second

	sink := &incrementalSink{}
	a := New(incrementalTargets(n), &clockRunner{clock: &clock, step: each}, sink)
	a.Now = func() time.Time { return clock }
	a.Rand = func() float64 { return 0 }

	ran, err := a.Step(context.Background())
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if ran != n {
		t.Fatalf("ran = %d, want %d", ran, n)
	}

	all, batches := sink.snapshot()
	if want := []int{2, 2, 2, 1}; !reflect.DeepEqual(batches, want) {
		t.Fatalf("batch sizes = %v, want %v (time flush plus final remainder)", batches, want)
	}
	if len(all) != n {
		t.Fatalf("recorded %d probes, want %d", len(all), n)
	}
}

func TestStepUsesFlushThresholdOverrides(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	sink := &incrementalSink{}
	a := New(incrementalTargets(5), &clockRunner{}, sink)
	a.Now = func() time.Time { return base }
	a.Rand = func() float64 { return 0 }
	a.flushEvery = 2
	a.flushAge = time.Hour

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}

	if _, batches := sink.snapshot(); !reflect.DeepEqual(batches, []int{2, 2, 1}) {
		t.Fatalf("batch sizes = %v, want %v from the overridden threshold", batches, []int{2, 2, 1})
	}
}

func TestStepFlushesMeasuredProbesWhenCancelled(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clock := base

	sink := &incrementalSink{}
	ctx, cancel := context.WithCancel(context.Background())
	a := New(incrementalTargets(10), &clockRunner{}, sink)
	a.Now = func() time.Time { return clock }
	a.Rand = func() float64 { return 0 }
	a.RateCeiling = 1
	a.RateStart = 1
	a.RateSince = base
	waits := 0
	a.Sleep = func(d time.Duration) {
		waits++
		clock = clock.Add(d)
		if waits == 3 {
			cancel()
		}
	}

	ran, err := a.Step(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Step error = %v, want context.Canceled", err)
	}
	if ran != 3 {
		t.Fatalf("ran = %d, want the three probes measured before cancellation", ran)
	}
	all, _ := sink.snapshot()
	if len(all) != 3 {
		t.Fatalf("recorded %d probes, want the three measured before cancellation", len(all))
	}
}

func TestStepProbesReferenceTargetsFirst(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var order []string
	targets := []Target{
		incrementalTarget("svc1", schedule.TierService, 5*time.Minute),
		incrementalTarget("svc2", schedule.TierService, 5*time.Minute),
		incrementalTarget("ref1", schedule.TierReference, 30*time.Second),
		incrementalTarget("ref2", schedule.TierReference, 30*time.Second),
		incrementalTarget("svc3", schedule.TierService, 5*time.Minute),
		incrementalTarget("ref3", schedule.TierReference, 30*time.Second),
	}

	a := New(targets, &clockRunner{order: &order}, &incrementalSink{})
	a.Now = func() time.Time { return base }
	a.Rand = func() float64 { return 0 }

	a.mu.Lock()
	a.primed = true
	a.next = map[string]time.Time{
		// The service targets have been due for hours; the references are due
		// only minutes ago. Tier must still win.
		"svc1": base.Add(-3 * time.Hour),
		"svc2": base.Add(-2 * time.Hour),
		"svc3": base.Add(-time.Hour),
		"ref1": base.Add(-3 * time.Minute),
		"ref2": base.Add(-2 * time.Minute),
		"ref3": base.Add(-time.Minute),
	}
	a.refreshNextDueLocked()
	a.mu.Unlock()

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}

	want := []string{"ref1", "ref2", "ref3", "svc1", "svc2", "svc3"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("probe order = %v, want reference targets first: %v", order, want)
	}
}

func TestStepSchedulesFromThePerProbeTime(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clock := base
	const each = 10 * time.Second
	targets := incrementalTargets(3)

	a := New(targets, &clockRunner{clock: &clock, step: each}, &incrementalSink{})
	a.Now = func() time.Time { return clock }
	a.Rand = func() float64 { return 0 }

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}

	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("t%03d", i)
		ranAt := base.Add(time.Duration(i) * each)
		want := ranAt.Add(5 * time.Minute)
		if got := a.NextRun(id); !got.Equal(want) {
			t.Fatalf("NextRun(%s) = %v, want %v (probe time plus interval)", id, got, want)
		}
	}
}

func TestFlushFailureIsReturnedAndRecordedProbesAreNotRepeated(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	const n = 60

	sink := &incrementalSink{failOn: 2}
	a := New(incrementalTargets(n), &clockRunner{}, sink)
	a.Now = func() time.Time { return base }
	a.Rand = func() float64 { return 0 }

	ran, err := a.Step(context.Background())
	if err == nil {
		t.Fatal("a flush failure must surface")
	}
	if !strings.Contains(err.Error(), "agent: record:") {
		t.Fatalf("Step error = %v, want an agent: record wrap", err)
	}
	if ran != 50 {
		t.Fatalf("ran = %d, want the 50 probes up to the failed flush", ran)
	}
	first, batches := sink.snapshot()
	if len(first) != 25 || !reflect.DeepEqual(batches, []int{25}) {
		t.Fatalf("first step recorded %d probes in batches %v, want the first 25", len(first), batches)
	}

	// The probes written before the failure must not be written again when the
	// next step picks up the targets that were never probed.
	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("second Step: %v", err)
	}
	all, _ := sink.snapshot()
	counts := map[string]int{}
	for _, p := range all {
		counts[p.TargetID]++
	}
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("t%03d", i)
		if counts[id] != 1 {
			t.Fatalf("already recorded target %s recorded %d times", id, counts[id])
		}
	}
	for id, count := range counts {
		if count != 1 {
			t.Fatalf("target %s recorded %d times, want once", id, count)
		}
	}
}

// A long step must leave the store and the verdict with a fresh last-probe
// time. This uses the real store and the real builder rather than a mock.
func TestLongStepKeepsTheStoreFreshForTheVerdict(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "verdict.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clock := base
	const n = 40
	const each = 6 * time.Second

	targets := make([]Target, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("t%03d", i)
		host := fmt.Sprintf("t%03d.com", i)
		targets = append(targets, incrementalTarget(id, schedule.TierService, 5*time.Minute))
		if err := st.UpsertTarget(ctx, store.Target{
			ID: id, Host: host, Port: 443, Probe: "http",
			Name: id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatalf("UpsertTarget(%s): %v", id, err)
		}
	}

	a := New(targets, &clockRunner{clock: &clock, step: each}, st)
	a.Now = func() time.Time { return clock }
	a.Rand = func() float64 { return 0 }

	if _, err := a.Step(ctx); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if elapsed := clock.Sub(base); elapsed < 4*time.Minute {
		t.Fatalf("fake step lasted %v, want at least four minutes", elapsed)
	}

	last, err := st.LastProbeAt(ctx, "local")
	if err != nil {
		t.Fatalf("LastProbeAt: %v", err)
	}
	if age := clock.Sub(last); age > 30*time.Second {
		t.Fatalf("LastProbeAt = %v, %v behind fake now %v; the verdict would read STALE", last, age, clock)
	}

	b := &verdict.Builder{
		Store: st, Vantage: "local",
		StartedAt: base.Add(-time.Hour),
		Now:       func() time.Time { return clock },
	}
	if got := b.Build(ctx); got.Verdict == verdict.Stale {
		t.Fatalf("verdict = STALE (%s) after a long step; LastProbeAt=%v now=%v",
			got.Detail, last, clock)
	}
}
