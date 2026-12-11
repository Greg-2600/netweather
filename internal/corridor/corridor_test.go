package corridor_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/corridor"
)

func baseSamples(n int, rtt, loss float64) []corridor.Sample {
	started := time.Date(2026, 11, 17, 6, 0, 0, 0, time.UTC)
	out := make([]corridor.Sample, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, corridor.Sample{
			TS:    started.Add(time.Duration(i) * 5 * time.Minute),
			RTTMS: rtt, Loss: loss, OK: true,
		})
	}
	return out
}

func TestFitIgnoresFailedRTTsButKeepsTheirLoss(t *testing.T) {
	t.Parallel()

	samples := []corridor.Sample{
		{RTTMS: 100, Loss: 0, OK: true},
		{RTTMS: 120, Loss: 0, OK: true},
		{RTTMS: 0, Loss: 100, OK: false},
		{RTTMS: 110, Loss: 20, OK: true},
	}
	got := corridor.Fit(samples)
	if got.N != 4 {
		t.Fatalf("N = %d, want every sample counted", got.N)
	}
	if got.MedianMS != 110 {
		t.Fatalf("median rtt = %v, want 110 (failures excluded)", got.MedianMS)
	}
	if got.MedianLoss != 10 {
		t.Fatalf("median loss = %v, want 10", got.MedianLoss)
	}
	if got.SigmaMS <= 0 {
		t.Fatalf("sigma = %v", got.SigmaMS)
	}
}

func TestEvaluateNeedsABaselineAndTwoSamples(t *testing.T) {
	t.Parallel()

	if got := corridor.Evaluate(nil); got.Step {
		t.Fatal("an empty history produced a step")
	}
	if got := corridor.Evaluate(baseSamples(4, 100, 0)); got.Step {
		t.Fatal("a short history produced a step")
	}

	// One spike is noise, not a step.
	history := baseSamples(corridor.MinSamples+1, 100, 0)
	history = append(history, corridor.Sample{RTTMS: 400, Loss: 0, OK: true})
	if got := corridor.Evaluate(history); got.Step {
		t.Fatalf("a single spike was a step: %+v", got)
	}
}

func TestEvaluateFlagsTwoConsecutiveRTTSteps(t *testing.T) {
	t.Parallel()

	history := baseSamples(corridor.MinSamples+2, 100, 0)
	history[len(history)-2] = corridor.Sample{RTTMS: 180, Loss: 0, OK: true}
	history[len(history)-1] = corridor.Sample{RTTMS: 190, Loss: 0, OK: true}

	got := corridor.Evaluate(history)
	if !got.Step || got.Kind != "rtt_step" {
		t.Fatalf("verdict = %+v, want an rtt step", got)
	}
	if got.Detail == "" {
		t.Fatal("step had no detail")
	}
}

func TestEvaluateIgnoresASmallStatisticallyLargeMove(t *testing.T) {
	t.Parallel()

	// A very stable path has a tiny sigma; a 5ms move must not alert.
	history := baseSamples(corridor.MinSamples+2, 100.0, 0)
	history[len(history)-2] = corridor.Sample{RTTMS: 105, Loss: 0, OK: true}
	history[len(history)-1] = corridor.Sample{RTTMS: 106, Loss: 0, OK: true}

	if got := corridor.Evaluate(history); got.Step {
		t.Fatalf("a 5ms move on a stable path alerted: %+v", got)
	}
}

func TestEvaluateFlagsTwoConsecutiveLossSteps(t *testing.T) {
	t.Parallel()

	history := baseSamples(corridor.MinSamples+2, 100, 0)
	history[len(history)-2] = corridor.Sample{RTTMS: 100, Loss: 20, OK: true}
	history[len(history)-1] = corridor.Sample{RTTMS: 100, Loss: 30, OK: true}

	got := corridor.Evaluate(history)
	if !got.Step || got.Kind != "loss_step" {
		t.Fatalf("verdict = %+v, want a loss step", got)
	}
}

func TestEvaluateKeepsASustainedBaselineStable(t *testing.T) {
	t.Parallel()

	history := baseSamples(corridor.MinSamples+2, 100, 0)
	// Replace the whole window with the same value: no step, no noise.
	for i := range history {
		history[i].RTTMS = 100
	}
	if got := corridor.Evaluate(history); got.Step {
		t.Fatalf("a flat window alerted: %+v", got)
	}
}

type fakeProber struct {
	latencies map[string][]time.Duration
	fail      map[string]bool
	calls     []string
	idx       map[string]int
}

func (f *fakeProber) Probe(_ context.Context, address string) (time.Duration, bool) {
	f.calls = append(f.calls, address)
	if f.fail[address] {
		return 0, false
	}
	if f.idx == nil {
		f.idx = make(map[string]int)
	}
	values := f.latencies[address]
	if len(values) == 0 {
		return 0, false
	}
	i := f.idx[address]
	if i >= len(values) {
		i = len(values) - 1
	}
	f.idx[address] = i + 1
	return values[i], true
}

func TestEvaluateIgnoresFailedSamples(t *testing.T) {
	t.Parallel()

	// A failed sample carries no RTT to compare, so it can never be an rtt
	// step even when its placeholder RTT differs wildly from the baseline.
	history := baseSamples(corridor.MinSamples+2, 100, 0)
	history[len(history)-2] = corridor.Sample{RTTMS: 500, Loss: 0, OK: false}
	history[len(history)-1] = corridor.Sample{RTTMS: 500, Loss: 0, OK: false}

	if got := corridor.Evaluate(history); got.Step {
		t.Fatalf("failed samples produced a step: %+v", got)
	}
}

func TestEvaluateIgnoresAMoveInsideTheSigmaBand(t *testing.T) {
	t.Parallel()

	// A noisy baseline has a wide sigma band; a small move inside it is not
	// a step even though it clears the material floor's percentage.
	history := baseSamples(corridor.MinSamples+2, 100, 0)
	for i := 0; i < corridor.MinSamples; i++ {
		if i%2 == 0 {
			history[i].RTTMS = 80
		} else {
			history[i].RTTMS = 120
		}
	}
	history[len(history)-2] = corridor.Sample{RTTMS: 110, Loss: 0, OK: true}
	history[len(history)-1] = corridor.Sample{RTTMS: 111, Loss: 0, OK: true}

	if got := corridor.Evaluate(history); got.Step {
		t.Fatalf("a move inside the sigma band alerted: %+v", got)
	}
}

func TestMeasureRejectsAnIncompleteEndpointPair(t *testing.T) {
	t.Parallel()

	prober := &fakeProber{}
	for _, endpoints := range [][]string{nil, {"only.example:443"}} {
		got := corridor.Measure(context.Background(), endpoints, prober)
		if !got.VantageDown {
			t.Fatalf("endpoints %v were not flagged as a dead vantage: %+v", endpoints, got)
		}
		if got.OK || got.RTTMS != 0 || got.Loss != 0 {
			t.Fatalf("incomplete endpoints produced a sample: %+v", got)
		}
	}
	if len(prober.calls) != 0 {
		t.Fatalf("incomplete endpoints still probed %d times", len(prober.calls))
	}
}

type cancellingProber struct {
	cancel context.CancelFunc
	calls  []string
}

func (p *cancellingProber) Probe(_ context.Context, address string) (time.Duration, bool) {
	p.calls = append(p.calls, address)
	p.cancel()
	return 20 * time.Millisecond, true
}

func TestMeasureStopsBetweenEndpointsWhenCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	near, far := "near.example:443", "far.example:443"
	prober := &cancellingProber{cancel: cancel}

	got := corridor.Measure(ctx, []string{near, far}, prober)

	if len(prober.calls) != 1 || prober.calls[0] != near {
		t.Fatalf("calls = %v, want only the near endpoint", prober.calls)
	}
	if got.VantageDown {
		t.Fatalf("a successful near attempt was called a dead vantage: %+v", got)
	}
	if got.NearMS != 20 || got.FarMS != 0 || got.RTTMS != 0 || got.OK {
		t.Fatalf("sample = %+v, want the near median and no path estimate", got)
	}
}

func TestMeasureAlternatesNearAndFarAndSubtractsTheNearMedian(t *testing.T) {
	t.Parallel()

	near, far := "near.example:443", "far.example:443"
	prober := &fakeProber{latencies: map[string][]time.Duration{
		near: {20 * time.Millisecond, 22 * time.Millisecond, 24 * time.Millisecond, 26 * time.Millisecond, 100 * time.Millisecond},
		far:  {180 * time.Millisecond, 182 * time.Millisecond, 184 * time.Millisecond, 186 * time.Millisecond, 188 * time.Millisecond},
	}}
	got := corridor.Measure(context.Background(), []string{near, far}, prober)

	if !got.OK {
		t.Fatalf("sample = %+v", got)
	}
	if got.NearMS != 24 || got.FarMS != 184 {
		t.Fatalf("near/far = %v/%v, want 24/184", got.NearMS, got.FarMS)
	}
	if got.RTTMS != 160 {
		t.Fatalf("rtt = %v, want |184-24| = 160", got.RTTMS)
	}
	if got.Loss != 0 {
		t.Fatalf("loss = %v, want 0", got.Loss)
	}
	if len(prober.calls) != 2*corridor.Attempts {
		t.Fatalf("calls = %d, want %d", len(prober.calls), 2*corridor.Attempts)
	}
	for i, call := range prober.calls {
		want := near
		if i%2 == 1 {
			want = far
		}
		if call != want {
			t.Fatalf("call %d = %q, want %q (near, far alternation)", i, call, want)
		}
	}
}

func TestMeasureCountsOnlyFarFailuresAsLoss(t *testing.T) {
	t.Parallel()

	near, far := "near.example:443", "far.example:443"
	prober := &fakeProber{
		latencies: map[string][]time.Duration{
			near: {20 * time.Millisecond},
			far:  {180 * time.Millisecond},
		},
		fail: map[string]bool{far: true},
	}
	got := corridor.Measure(context.Background(), []string{near, far}, prober)

	if got.VantageDown {
		t.Fatalf("a working near endpoint was called a dead vantage: %+v", got)
	}
	if got.OK {
		t.Fatalf("a total far failure produced a path estimate: %+v", got)
	}
	if got.Loss != 100 {
		t.Fatalf("loss = %v, want 100", got.Loss)
	}
	if got.NearMS != 20 || got.FarMS != 0 || got.RTTMS != 0 {
		t.Fatalf("sample = %+v", got)
	}
}

func TestMeasureTreatsADeadNearEndpointAsVantageDown(t *testing.T) {
	t.Parallel()

	near, far := "near.example:443", "far.example:443"
	prober := &fakeProber{
		latencies: map[string][]time.Duration{
			near: {20 * time.Millisecond},
			far:  {180 * time.Millisecond},
		},
		fail: map[string]bool{near: true},
	}
	got := corridor.Measure(context.Background(), []string{near, far}, prober)

	if !got.VantageDown {
		t.Fatalf("dead near endpoint was not flagged: %+v", got)
	}
	if got.OK || got.RTTMS != 0 || got.Loss != 0 {
		t.Fatalf("vantage-down sample counted as a corridor sample: %+v", got)
	}
}

func TestMeasureHonoursCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	prober := &fakeProber{latencies: map[string][]time.Duration{"a.example:443": {time.Millisecond}}}
	got := corridor.Measure(ctx, []string{"a.example:443", "b.example:443"}, prober)
	if len(prober.calls) != 0 {
		t.Fatalf("cancelled measurement still probed %d times", len(prober.calls))
	}
	if got.OK || !got.VantageDown {
		t.Fatalf("cancelled measurement = %+v, want vantage down and no sample", got)
	}
}

func TestSeriesIncludesVantageAndBothEndpoints(t *testing.T) {
	t.Parallel()

	got := corridor.Series("tor:US", []string{"us-nyc.example:443", "uk-lon.example:443"})
	want := "tor:US|us-nyc.example:443,uk-lon.example:443"
	if got != want {
		t.Fatalf("series = %q, want %q", got, want)
	}
}
