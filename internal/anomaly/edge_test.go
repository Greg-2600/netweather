package anomaly_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/anomaly"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

// uniformHistory is 28 identical samples: a zero-variance history whose band
// collapses onto its median, because MAD 0 makes the band edges equal it.
func uniformHistory(v float64) []float64 {
	h := make([]float64, 28)
	for i := range h {
		h[i] = v
	}
	return h
}

// twoScopeSource is one country scope with two values, both with a usable
// baseline, so per-scope detector state is the only difference between them.
func twoScopeSource(us, de map[state.State]int) *fakeSource {
	return &fakeSource{
		scopes: []store.ScopeRef{{Scope: "country", Value: "US"}, {Scope: "country", Value: "DE"}},
		counts: map[string]map[state.State]int{"country|US": us, "country|DE": de},
		judgeable: map[string]int{
			"country|US": 50,
			"country|DE": 50,
		},
		history: map[string][]float64{
			"country|US": normalHistory(),
			"country|DE": normalHistory(),
		},
		coverage: map[string][]float64{
			"country|US": normalCoverage(),
			"country|DE": normalCoverage(),
		},
	}
}

func TestEvaluateWithoutScopesIsNoOp(t *testing.T) {
	t.Parallel()

	// No scopes at all is not an error and not a detection: the pass is empty.
	src := &fakeSource{}
	sink := &fakeSink{}

	if n, err := anomaly.New(src, sink, "local").Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("empty scope list = (%d, %v)", n, err)
	}
	if len(sink.anomalies) != 0 {
		t.Fatalf("anomalies = %+v, want none", sink.anomalies)
	}
}

func TestIdenticalHistoryCollapsesBandToMedian(t *testing.T) {
	t.Parallel()

	// A zero-variance history has MAD 0, so the band collapses onto the
	// median: health equal to it is inside the band, and the absolute drop
	// gate (MinDrop) still applies below it.
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 90, state.Down: 10})
	src.judgeable["global|"] = 100
	src.history["global|"] = uniformHistory(0.9)
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	// Health exactly at the median: never below the collapsed band.
	for i := 0; i < 2; i++ {
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d at the median = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}

	// A one-point drop is below the band but under the 0.02 MinDrop gate.
	src.counts["global|"] = map[state.State]int{state.Up: 89, state.Down: 11}
	for i := 0; i < 2; i++ {
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d below the band but under MinDrop = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}

	// A two-point drop paired with the preceding 0.89 bucket (also below the
	// collapsed band) clears MinDrop and fires.
	src.counts["global|"] = map[state.State]int{state.Up: 88, state.Down: 12}
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 1 {
		t.Fatalf("the firing pair = (%d, %v), want the trigger", n, err)
	}
	if len(sink.anomalies) != 1 || sink.anomalies[0].Kind != "health_drop" {
		t.Fatalf("anomalies = %+v, want one health_drop", sink.anomalies)
	}
	if sink.anomalies[0].Baseline != 0.9 {
		t.Fatalf("baseline = %v, want the median 0.9", sink.anomalies[0].Baseline)
	}
}

func TestIdenticalCoverageHistoryIsSilentAtTheMedian(t *testing.T) {
	t.Parallel()

	// The coverage advisory against a zero-variance history behaves like the
	// health one: coverage equal to the median is inside the band, and only a
	// strictly lower pair that also clears MinDrop fires.
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 90})
	src.judgeable["global|"] = 100
	src.coverage["global|"] = uniformHistory(0.9)
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	// Coverage exactly at the median of the identical history: silent. The
	// health number is a perfect 1.0 here, so only the coverage line speaks.
	for i := 0; i < 2; i++ {
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d at the coverage median = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}

	// Two points of visibility lost: below the collapsed band for two
	// consecutive buckets, with the drop clearing MinDrop.
	src.counts["global|"] = map[state.State]int{state.Up: 88, state.Unknown: 12}
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("first bucket of the coverage pair = (%d, %v)", n, err)
	}
	now = now.Add(5 * time.Minute)
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 1 {
		t.Fatalf("second bucket of the coverage pair = (%d, %v)", n, err)
	}
	if len(sink.anomalies) != 1 || sink.anomalies[0].Kind != "coverage_drop" {
		t.Fatalf("anomalies = %+v, want one coverage_drop", sink.anomalies)
	}
}

func TestHealthFloorBoundariesAreExclusive(t *testing.T) {
	t.Parallel()

	// The health detector runs only when at least 8 targets are measurable
	// and at least half the scope is measurable; both comparisons are
	// exclusive, so landing exactly on either floor still runs detection.
	cases := []struct {
		name         string
		judgeable    int
		counts       map[state.State]int
		coverageHist float64
		fires        bool
	}{
		{
			name:         "measurable 8 and coverage 0.5 exactly still run detection",
			judgeable:    16,
			counts:       map[state.State]int{state.Up: 7, state.Down: 1},
			coverageHist: 0.5,
			fires:        true,
		},
		{
			name:         "measurable below 8 skips detection",
			judgeable:    10,
			counts:       map[state.State]int{state.Up: 2, state.Down: 5},
			coverageHist: 0.7,
			fires:        false,
		},
		{
			name:         "coverage below 0.5 skips despite enough measurable",
			judgeable:    20,
			counts:       map[state.State]int{state.Up: 5, state.Down: 4},
			coverageHist: 0.45,
			fires:        false,
		},
		{
			name:         "measurable exactly 8 with coverage below 0.5 skips",
			judgeable:    20,
			counts:       map[state.State]int{state.Up: 4, state.Down: 4},
			coverageHist: 0.4,
			fires:        false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
			src := newSource(tc.counts)
			src.judgeable["global|"] = tc.judgeable
			// Keep the coverage advisory quiet by matching its history to the
			// current coverage; only the health floors are under test.
			src.coverage["global|"] = uniformHistory(tc.coverageHist)
			sink := &fakeSink{}

			ev := anomaly.New(src, sink, "local")
			ev.Now = func() time.Time { return now }

			if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
				t.Fatalf("first evaluation = (%d, %v)", n, err)
			}
			now = now.Add(5 * time.Minute)
			n, err := ev.Evaluate(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if tc.fires {
				if n != 1 || len(sink.anomalies) != 1 || sink.anomalies[0].Kind != "health_drop" {
					t.Fatalf("second evaluation = (%d, %+v), want one health_drop", n, sink.anomalies)
				}
				return
			}
			if n != 0 || len(sink.anomalies) != 0 {
				t.Fatalf("second evaluation = (%d, %+v), want silence below the floors", n, sink.anomalies)
			}
		})
	}
}

func TestWideningBoundaries(t *testing.T) {
	t.Parallel()

	// The band widens 1.5x below MinMeasurable targets or below a
	// LowCoverageShare measurable fraction; both comparisons are exclusive,
	// so landing exactly on the constant keeps the normal band. The history
	// spread (median 0.9, MAD 0.05) makes widening observable: the normal
	// lower edge is ~0.678 and the widened one ~0.566.
	cases := []struct {
		name         string
		judgeable    int
		up, down     int
		coverageHist float64
		fires        bool
	}{
		{
			name:         "measurable exactly at MinMeasurable uses the normal band",
			judgeable:    20,
			up:           12,
			down:         8,
			coverageHist: 1.0,
			fires:        true,
		},
		{
			name:         "measurable one below MinMeasurable widens the band",
			judgeable:    19,
			up:           11,
			down:         8,
			coverageHist: 1.0,
			fires:        false,
		},
		{
			name:         "coverage just below LowCoverageShare widens the band",
			judgeable:    50,
			up:           24,
			down:         15,
			coverageHist: 0.78,
			fires:        false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
			src := newSource(map[state.State]int{state.Up: tc.up, state.Down: tc.down})
			src.judgeable["global|"] = tc.judgeable
			src.history["global|"] = varyingHistory()
			src.coverage["global|"] = uniformHistory(tc.coverageHist)
			sink := &fakeSink{}

			ev := anomaly.New(src, sink, "local")
			ev.Now = func() time.Time { return now }

			if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
				t.Fatalf("first evaluation = (%d, %v)", n, err)
			}
			now = now.Add(5 * time.Minute)
			n, err := ev.Evaluate(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if tc.fires {
				if n != 1 || len(sink.anomalies) != 1 || sink.anomalies[0].Kind != "health_drop" {
					t.Fatalf("second evaluation = (%d, %+v), want one health_drop", n, sink.anomalies)
				}
				return
			}
			if n != 0 || len(sink.anomalies) != 0 {
				t.Fatalf("second evaluation = (%d, %+v), want the widened band to hold", n, sink.anomalies)
			}
		})
	}
}

func TestCooldownFiresAtExactlyTheCooldown(t *testing.T) {
	t.Parallel()

	// The cooldown comparison is exclusive: a repeat exactly 30 minutes after
	// the previous record is a new event, not a suppressed one.
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 40, state.Down: 10})
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("first evaluation = (%d, %v)", n, err)
	}
	now = now.Add(5 * time.Minute)
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 1 {
		t.Fatalf("second evaluation = (%d, %v), want the first trigger", n, err)
	}

	// The detector was reset after firing, so the next two buckets form a
	// fresh pair; the second lands exactly on the cooldown boundary.
	now = now.Add(25 * time.Minute)
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("first bucket after the trigger = (%d, %v)", n, err)
	}
	now = now.Add(5 * time.Minute) // exactly 30m after the recorded trigger
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 1 {
		t.Fatalf("repeat exactly at the cooldown = (%d, %v), want it recorded", n, err)
	}
	if len(sink.anomalies) != 2 {
		t.Fatalf("anomalies = %+v, want both records", sink.anomalies)
	}
}

func TestLearningFloorIsCrossedStrictly(t *testing.T) {
	t.Parallel()

	// The absolute floor is crossed strictly: health equal to the floor for
	// two buckets is not below it, so nothing fires.
	cases := []struct {
		name  string
		scope string
		value string
		up    int
		down  int
	}{
		{"global exactly at 0.90", "global", "", 36, 4},
		{"sector exactly at 0.75", "sector", "airline", 30, 10},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
			src := learningSource(tc.scope, tc.value, map[state.State]int{
				state.Up: tc.up, state.Down: tc.down,
			})
			sink := &fakeSink{}

			ev := anomaly.New(src, sink, "local")
			ev.Now = func() time.Time { return now }

			for i := 0; i < 2; i++ {
				if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
					t.Fatalf("evaluation %d at the floor = (%d, %v)", i, n, err)
				}
				now = now.Add(5 * time.Minute)
			}
			if len(sink.anomalies) != 0 {
				t.Fatalf("anomalies = %+v, want none at the floor", sink.anomalies)
			}
		})
	}
}

func TestScopesAreEvaluatedIndependently(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// One scope drops while the other stays healthy: only the dropping scope
	// reports, with its own scope and value on the record.
	src := twoScopeSource(
		map[state.State]int{state.Up: 40, state.Down: 10}, // US: 0.80, below
		map[state.State]int{state.Up: 48, state.Down: 2},  // DE: 0.96, inside
	)
	sink := &fakeSink{}
	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("first evaluation = (%d, %v)", n, err)
	}
	now = now.Add(5 * time.Minute)
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 1 {
		t.Fatalf("second evaluation = (%d, %v), want the one dropping scope", n, err)
	}
	if len(sink.anomalies) != 1 ||
		sink.anomalies[0].Scope != "country" ||
		sink.anomalies[0].ScopeValue != "US" ||
		sink.anomalies[0].Kind != "health_drop" {
		t.Fatalf("anomalies = %+v, want one health_drop for country/US", sink.anomalies)
	}

	// A fresh evaluator with both scopes dropping counts both, proving the
	// return value sums across scopes and detector state does not leak
	// between keys.
	src2 := twoScopeSource(
		map[state.State]int{state.Up: 40, state.Down: 10},
		map[state.State]int{state.Up: 40, state.Down: 10},
	)
	sink2 := &fakeSink{}
	ev2 := anomaly.New(src2, sink2, "local")
	ev2.Now = func() time.Time { return now }

	if n, err := ev2.Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("first evaluation = (%d, %v)", n, err)
	}
	now = now.Add(5 * time.Minute)
	if n, err := ev2.Evaluate(context.Background()); err != nil || n != 2 {
		t.Fatalf("second evaluation = (%d, %v), want both scopes", n, err)
	}
	if len(sink2.anomalies) != 2 {
		t.Fatalf("anomalies = %+v, want two records", sink2.anomalies)
	}
	seen := map[string]bool{}
	for _, a := range sink2.anomalies {
		if a.Kind != "health_drop" {
			t.Fatalf("anomaly = %+v, want health_drop", a)
		}
		seen[a.ScopeValue] = true
	}
	if !seen["US"] || !seen["DE"] {
		t.Fatalf("anomalies = %+v, want one record per scope", sink2.anomalies)
	}
}

func TestAtypicalDayRollsOverAtMidnight(t *testing.T) {
	t.Parallel()

	// The both-direction rule is per UTC day: a day already marked atypical
	// does not carry over, and the next day can be marked on its own.
	day1 := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	day2 := day1.AddDate(0, 0, 1)
	src := newSource(map[state.State]int{state.Up: 40, state.Down: 10})
	sink := &fakeSink{}

	var days []string
	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return day1 }
	ev.OnAtypicalDay = func(day string) { days = append(days, day) }

	// Day one: below, above, below straddles the band within its first three
	// evaluations and marks the day.
	for i, counts := range []map[state.State]int{
		{state.Up: 40, state.Down: 10}, // 0.80, below
		{state.Up: 48, state.Down: 2},  // 0.96, above
		{state.Up: 40, state.Down: 10}, // 0.80, below again
	} {
		src.counts["global|"] = counts
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("day-one evaluation %d = (%d, %v)", i, n, err)
		}
		day1 = day1.Add(5 * time.Minute)
	}
	if len(days) != 1 || days[0] != "2026-11-17" {
		t.Fatalf("days = %v, want 2026-11-17 once", days)
	}

	// Day two starts with a fresh three-evaluation window: above, below,
	// above marks it as well.
	ev.Now = func() time.Time { return day2 }
	for i, counts := range []map[state.State]int{
		{state.Up: 48, state.Down: 2},  // 0.96, above
		{state.Up: 40, state.Down: 10}, // 0.80, below
		{state.Up: 48, state.Down: 2},  // 0.96, above again
	} {
		src.counts["global|"] = counts
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("day-two evaluation %d = (%d, %v)", i, n, err)
		}
		day2 = day2.Add(5 * time.Minute)
	}
	if len(days) != 2 || days[0] != "2026-11-17" || days[1] != "2026-11-18" {
		t.Fatalf("days = %v, want one record per UTC day", days)
	}
	if len(sink.anomalies) != 0 {
		t.Fatalf("anomalies = %+v, want none: every consecutive pair straddles the band", sink.anomalies)
	}
}

func TestAtypicalDayWithoutCallbackIsSafe(t *testing.T) {
	t.Parallel()

	// The callback is optional bookkeeping: a day that straddles the band in
	// both directions with no callback set must not panic and must not fail
	// the evaluation.
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 40, state.Down: 10})
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }
	// OnAtypicalDay deliberately left nil.

	for i, counts := range []map[state.State]int{
		{state.Up: 40, state.Down: 10}, // below
		{state.Up: 48, state.Down: 2},  // above
		{state.Up: 40, state.Down: 10}, // below again: the day widens here
	} {
		src.counts["global|"] = counts
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}
	if len(sink.anomalies) != 0 {
		t.Fatalf("anomalies = %+v, want none", sink.anomalies)
	}
}

func TestDegradedAndUpReachabilityCountAsHealthy(t *testing.T) {
	t.Parallel()

	// Degraded and Up (reachability only) belong to the healthy numerator.
	// With a spread history, a 0.8 health ratio sits inside the normal band,
	// so counting either state as unhealthy instead would fire the detector.
	cases := []struct {
		name   string
		counts map[state.State]int
	}{
		{
			name:   "degraded counts as healthy",
			counts: map[state.State]int{state.UpReachability: 30, state.Degraded: 10, state.Down: 10},
		},
		{
			name:   "up reachability counts as healthy",
			counts: map[state.State]int{state.Up: 20, state.UpReachability: 20, state.Down: 10},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
			src := newSource(tc.counts)
			src.history["global|"] = varyingHistory()
			sink := &fakeSink{}

			ev := anomaly.New(src, sink, "local")
			ev.Now = func() time.Time { return now }

			for i := 0; i < 2; i++ {
				if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
					t.Fatalf("evaluation %d = (%d, %v)", i, n, err)
				}
				now = now.Add(5 * time.Minute)
			}
			if len(sink.anomalies) != 0 {
				t.Fatalf("anomalies = %+v, want silence at health 0.8", sink.anomalies)
			}
		})
	}
}

func TestBlockedIsNotMeasurable(t *testing.T) {
	t.Parallel()

	// Blocked targets are neither measurable nor healthy. Counting them in
	// the denominator would drag a 0.8 health ratio down to 0.667 and fire
	// the normal band, so the scope must stay silent.
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := newSource(map[state.State]int{state.Up: 40, state.Down: 10, state.Blocked: 10})
	src.judgeable["global|"] = 60
	src.history["global|"] = varyingHistory()
	// Measurable coverage is 50 of 60; keep the coverage advisory quiet by
	// matching its history to that same share.
	src.coverage["global|"] = uniformHistory(50.0 / 60.0)
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	for i := 0; i < 2; i++ {
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}
	if len(sink.anomalies) != 0 {
		t.Fatalf("anomalies = %+v, want silence: blocked targets are not measurable", sink.anomalies)
	}
}

func TestEmptyHistoriesFallBackOrStaySilent(t *testing.T) {
	t.Parallel()

	// A scope with no history samples at all is the extreme LEARNING shape:
	// Compute(nil) is unusable, so a scope with a documented floor falls back
	// to it and a scope without one stays silent.
	cases := []struct {
		name     string
		scope    string
		value    string
		fires    bool
		baseline float64
	}{
		{"global empty history uses the absolute floor", "global", "", true, 0.90},
		{"country empty history stays silent", "country", "US", false, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
			key := tc.scope + "|" + tc.value
			src := &fakeSource{
				scopes:    []store.ScopeRef{{Scope: tc.scope, Value: tc.value}},
				counts:    map[string]map[state.State]int{key: {state.Up: 40, state.Down: 10}},
				judgeable: map[string]int{key: 50},
				// history and coverage deliberately have no entry: zero
				// samples for both the health and the coverage window.
			}
			sink := &fakeSink{}

			ev := anomaly.New(src, sink, "local")
			ev.Now = func() time.Time { return now }

			if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
				t.Fatalf("first evaluation = (%d, %v)", n, err)
			}
			now = now.Add(5 * time.Minute)
			n, err := ev.Evaluate(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if tc.fires {
				if n != 1 || len(sink.anomalies) != 1 {
					t.Fatalf("second evaluation = (%d, %d anomalies), want one", n, len(sink.anomalies))
				}
				got := sink.anomalies[0]
				if got.Kind != "health_floor" || got.Baseline != tc.baseline {
					t.Fatalf("anomaly = %+v, want a health_floor at %v", got, tc.baseline)
				}
				if diff := got.Observed - 0.8; diff > 1e-9 || diff < -1e-9 {
					t.Fatalf("observed = %v, want 0.8", got.Observed)
				}
				return
			}
			if n != 0 || len(sink.anomalies) != 0 {
				t.Fatalf("second evaluation = (%d, %+v), want silence without a floor", n, sink.anomalies)
			}
		})
	}
}
