package anomaly_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/anomaly"
	"github.com/Greg-2600/netweather/internal/baseline"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

// learningSource is one scope with an unusable baseline, so the absolute-floor
// path is the only detector that can speak.
func learningSource(scope, value string, counts map[state.State]int) *fakeSource {
	key := scope + "|" + value
	return &fakeSource{
		scopes:    []store.ScopeRef{{Scope: scope, Value: value}},
		counts:    map[string]map[state.State]int{key: counts},
		judgeable: map[string]int{key: 40},
		history:   map[string][]float64{key: normalHistory()[:10]},
		coverage:  map[string][]float64{key: normalCoverage()},
	}
}

func TestEvaluateAppliesTheLearningFloor(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	// 34 of 40 healthy is 0.85, below the 0.90 global floor.
	src := learningSource("global", "", map[state.State]int{state.Up: 34, state.Down: 6})
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	// One bucket is not a pattern.
	if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
		t.Fatalf("first evaluation = (%d, %v)", n, err)
	}

	now = now.Add(5 * time.Minute)
	n, err := ev.Evaluate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(sink.anomalies) != 1 {
		t.Fatalf("second evaluation = (%d, %d anomalies)", n, len(sink.anomalies))
	}
	got := sink.anomalies[0]
	if got.Kind != "health_floor" || got.Buckets != 2 {
		t.Fatalf("anomaly = %+v, want a two-bucket health_floor", got)
	}
	if got.Baseline != 0.90 {
		t.Fatalf("baseline = %v, want the global floor 0.90", got.Baseline)
	}
	if diff := got.Observed - 0.85; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("observed = %v, want 0.85", got.Observed)
	}
}

func TestEvaluateLearningFloorIsScopeSpecific(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		scope    string
		value    string
		up       int
		down     int
		fires    bool
		baseline float64
	}{
		{"global below 0.90", "global", "", 34, 6, true, 0.90},
		{"global above 0.90", "global", "", 37, 3, false, 0},
		{"sector below 0.75", "sector", "airline", 28, 12, true, 0.75},
		{"sector above 0.75", "sector", "airline", 32, 8, false, 0},
		// No documented floor for a country or ASN during LEARNING, so the
		// detector stays silent rather than inventing one.
		{"country has no floor", "country", "US", 5, 35, false, 0},
		{"asn has no floor", "asn", "64500", 5, 35, false, 0},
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

			if n, _ := ev.Evaluate(context.Background()); n != 0 {
				t.Fatalf("first evaluation fired")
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
				if sink.anomalies[0].Kind != "health_floor" ||
					sink.anomalies[0].Baseline != tc.baseline {
					t.Fatalf("anomaly = %+v", sink.anomalies[0])
				}
				return
			}
			if n != 0 || len(sink.anomalies) != 0 {
				t.Fatalf("second evaluation emitted %+v", sink.anomalies)
			}
		})
	}
}

func TestEvaluateSingleSampleHistoryUsesTheFloor(t *testing.T) {
	t.Parallel()

	// One history sample is the smallest non-empty LEARNING window: it is
	// unusable (baseline.MinSamples is 21), so a documented floor still speaks
	// and a scope without one stays silent, exactly as with an empty window.
	// The one-sample coverage window keeps the coverage advisory quiet too, so
	// a fired anomaly can only be a health_floor.
	cases := []struct {
		name     string
		scope    string
		value    string
		fires    bool
		baseline float64
	}{
		{"global one sample falls back to the floor", "global", "", true, 0.90},
		{"country one sample stays silent", "country", "US", false, 0},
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
				history:   map[string][]float64{key: {0.8}},
				coverage:  map[string][]float64{key: {0.95}},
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
			if !tc.fires {
				if n != 0 || len(sink.anomalies) != 0 {
					t.Fatalf("second evaluation = (%d, %+v), want silence without a floor", n, sink.anomalies)
				}
				return
			}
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
		})
	}
}

func TestEvaluateZeroBaselineHistoryIsSilent(t *testing.T) {
	t.Parallel()

	// A window of all zeros is usable (28 samples) with median 0 and MAD 0:
	// the band's lower edge clamps to 0 and the comparison is inclusive, so no
	// health in [0, 1] is ever below it. Even a scope that is completely down
	// stays silent; only an unusable baseline reaches the absolute floor.
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := &fakeSource{
		scopes:    []store.ScopeRef{{Scope: "global", Value: ""}},
		counts:    map[string]map[state.State]int{"global|": {state.Up: 40, state.Down: 10}},
		judgeable: map[string]int{"global|": 50},
		history:   map[string][]float64{"global|": uniformHistory(0)},
		coverage:  map[string][]float64{"global|": uniformHistory(0)},
	}
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	// Two buckets at health 0.8 against the zero baseline.
	for i := 0; i < 2; i++ {
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d at health 0.8 = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}

	// Two buckets completely down: still never below the clamped edge.
	src.counts["global|"] = map[state.State]int{state.Down: 40}
	for i := 0; i < 2; i++ {
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d fully down = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}
	if len(sink.anomalies) != 0 {
		t.Fatalf("anomalies = %+v, want silence against a zero baseline", sink.anomalies)
	}
}

func TestEvaluateNegativeHistorySamplesStaySilent(t *testing.T) {
	t.Parallel()

	// A window of negative samples is usable (28 samples) with a negative
	// median, but Stats.Lower clamps the band's lower edge to 0 and the
	// comparison is inclusive, so no health in [0, 1] is ever below it. Even a
	// scope that is completely down stays silent. The counts keep every target
	// measurable and the coverage history matches, so the coverage advisory
	// stays quiet and only the health band is under test.
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := &fakeSource{
		scopes:    []store.ScopeRef{{Scope: "global", Value: ""}},
		counts:    map[string]map[state.State]int{"global|": {state.Up: 40, state.Down: 10}},
		judgeable: map[string]int{"global|": 50},
		history:   map[string][]float64{"global|": uniformHistory(-0.5)},
		coverage:  map[string][]float64{"global|": uniformHistory(0.95)},
	}
	sink := &fakeSink{}

	ev := anomaly.New(src, sink, "local")
	ev.Now = func() time.Time { return now }

	// Two buckets at health 0.8 against the negative baseline.
	for i := 0; i < 2; i++ {
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d at health 0.8 = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}

	// Two buckets completely down: still never below the clamped edge. All 50
	// targets stay measurable, so the coverage share does not move.
	src.counts["global|"] = map[state.State]int{state.Down: 50}
	for i := 0; i < 2; i++ {
		if n, err := ev.Evaluate(context.Background()); err != nil || n != 0 {
			t.Fatalf("evaluation %d fully down = (%d, %v)", i, n, err)
		}
		now = now.Add(5 * time.Minute)
	}
	if len(sink.anomalies) != 0 {
		t.Fatalf("anomalies = %+v, want silence against a negative baseline", sink.anomalies)
	}
}

func TestEvaluateNaNHistorySamplesRecordANaNBand(t *testing.T) {
	t.Parallel()

	// A NaN-poisoned window is usable by sample count, so the band path runs
	// rather than the floor fallback. Every comparison against a NaN band edge
	// is false, which the trigger reads as below the band: two consecutive
	// buckets therefore record one health_drop whose baseline, MAD and sigma
	// are NaN. The evaluation must not error or panic, and the coverage
	// advisory against its normal window stays quiet.
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	src := &fakeSource{
		scopes:    []store.ScopeRef{{Scope: "global", Value: ""}},
		counts:    map[string]map[state.State]int{"global|": {state.Up: 40, state.Down: 10}},
		judgeable: map[string]int{"global|": 50},
		history:   map[string][]float64{"global|": uniformHistory(math.NaN())},
		coverage:  map[string][]float64{"global|": uniformHistory(0.95)},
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
	if n != 1 || len(sink.anomalies) != 1 {
		t.Fatalf("second evaluation = (%d, %d anomalies), want one NaN-band drop", n, len(sink.anomalies))
	}
	got := sink.anomalies[0]
	if got.Kind != "health_drop" {
		t.Fatalf("anomaly = %+v, want a health_drop", got)
	}
	if diff := got.Observed - 0.8; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("observed = %v, want 0.8", got.Observed)
	}
	if !math.IsNaN(got.Baseline) || !math.IsNaN(got.MAD) || !math.IsNaN(got.Sigma) {
		t.Fatalf("anomaly = %+v, want NaN baseline, MAD and sigma", got)
	}
}

func TestPushFloorDegenerateInputs(t *testing.T) {
	t.Parallel()

	// The floor trigger's contract on inputs the evaluator cannot synthesize
	// from counts: a health ratio is always finite in [0, 1], but the trigger
	// must still behave sanely if a zero floor, a negative value, or a NaN
	// reaches it.
	cases := []struct {
		name   string
		health float64
		floor  float64
		fires  bool
	}{
		// Nothing is strictly below zero, so a zero floor cannot fire.
		{"zero floor never fires", 0, 0, false},
		// A negative health below a floor is strictly below it.
		{"negative health fires below a zero floor", -0.5, 0, true},
		{"negative health fires below a positive floor", -0.25, 0.90, true},
		// NaN compares false against everything, including itself.
		{"NaN health never fires", math.NaN(), 0.90, false},
		{"NaN floor never fires", 0.5, math.NaN(), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			d := baseline.NewDetector()
			if fired, _ := d.PushFloor(tc.health, tc.floor); fired {
				t.Fatalf("first PushFloor(%v, %v) fired", tc.health, tc.floor)
			}
			if fired, _ := d.PushFloor(tc.health, tc.floor); fired != tc.fires {
				t.Fatalf("second PushFloor(%v, %v) fired = %v, want %v", tc.health, tc.floor, fired, tc.fires)
			}
		})
	}
}
