package corridor_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/corridor"
)

func TestFitOfNoSamplesIsZero(t *testing.T) {
	t.Parallel()

	for _, samples := range [][]corridor.Sample{nil, {}} {
		if got := corridor.Fit(samples); got != (corridor.Baseline{}) {
			t.Fatalf("Fit(%v) = %+v, want the zero baseline", samples, got)
		}
	}
}

func TestFitOfOneSample(t *testing.T) {
	t.Parallel()

	got := corridor.Fit([]corridor.Sample{{RTTMS: 120, Loss: 3, OK: true}})
	want := corridor.Baseline{MedianMS: 120, SigmaMS: 0, MedianLoss: 3, N: 1}
	if got != want {
		t.Fatalf("Fit = %+v, want %+v", got, want)
	}
}

func TestFitOfTwoSamplesAveragesTheMiddleAndUsesTheSampleStddev(t *testing.T) {
	t.Parallel()

	got := corridor.Fit([]corridor.Sample{
		{RTTMS: 100, Loss: 0, OK: true},
		{RTTMS: 120, Loss: 0, OK: true},
	})
	if got.MedianMS != 110 {
		t.Fatalf("median = %v, want 110 (mean of the two values)", got.MedianMS)
	}
	// Sample stddev: sqrt(((100-110)^2 + (120-110)^2) / (2-1)).
	if want := math.Sqrt(200); got.SigmaMS != want {
		t.Fatalf("sigma = %v, want %v", got.SigmaMS, want)
	}
}

func TestFitOfOnlyFailedSamplesHasNoRTTStatistics(t *testing.T) {
	t.Parallel()

	samples := []corridor.Sample{
		{RTTMS: 0, Loss: 100, OK: false},
		{RTTMS: 0, Loss: 80, OK: false},
	}
	got := corridor.Fit(samples)
	want := corridor.Baseline{MedianMS: 0, SigmaMS: 0, MedianLoss: 90, N: 2}
	if got != want {
		t.Fatalf("Fit = %+v, want %+v", got, want)
	}
}

func TestSeriesOfMissingOrSingleEndpoints(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		vantage   string
		endpoints []string
		want      string
	}{
		{"nil endpoints", "tor:US", nil, "tor:US|"},
		{"empty endpoints", "tor:US", []string{}, "tor:US|"},
		{"single endpoint", "tor:US", []string{"us-nyc.example:443"}, "tor:US|us-nyc.example:443"},
		{"empty vantage", "", []string{"us-nyc.example:443", "uk-lon.example:443"}, "|us-nyc.example:443,uk-lon.example:443"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := corridor.Series(tc.vantage, tc.endpoints); got != tc.want {
				t.Fatalf("series = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSeriesJoinsMalformedPartsVerbatim(t *testing.T) {
	t.Parallel()

	// Series performs no validation or escaping: separator characters inside
	// the vantage or the endpoints end up in the key unchanged.
	got := corridor.Series("tor:US|odd", []string{"a,b.example:443", "", "c.example:443"})
	want := "tor:US|odd|a,b.example:443,,c.example:443"
	if got != want {
		t.Fatalf("series = %q, want %q", got, want)
	}
}

func TestEvaluateIgnoresASingleLossSpike(t *testing.T) {
	t.Parallel()

	history := baseSamples(corridor.MinSamples+2, 100, 0)
	history[len(history)-2] = corridor.Sample{RTTMS: 100, Loss: 4, OK: true}
	history[len(history)-1] = corridor.Sample{RTTMS: 100, Loss: 100, OK: true}

	if got := corridor.Evaluate(history); got.Step {
		t.Fatalf("one in-band and one out-of-band loss alerted: %+v", got)
	}
}

func TestEvaluateLossStepAtExactlyTheThreshold(t *testing.T) {
	t.Parallel()

	history := baseSamples(corridor.MinSamples+2, 100, 0)
	history[len(history)-2] = corridor.Sample{RTTMS: 100, Loss: corridor.LossAlertPercent, OK: true}
	history[len(history)-1] = corridor.Sample{RTTMS: 100, Loss: corridor.LossAlertPercent, OK: true}

	got := corridor.Evaluate(history)
	if !got.Step || got.Kind != "loss_step" {
		t.Fatalf("verdict = %+v, want a loss step at exactly %d%% loss", got, corridor.LossAlertPercent)
	}
}

func TestEvaluateIgnoresLossStepsAgainstALossyBaseline(t *testing.T) {
	t.Parallel()

	history := baseSamples(corridor.MinSamples+2, 100, 2)
	history[len(history)-2] = corridor.Sample{RTTMS: 100, Loss: 100, OK: true}
	history[len(history)-1] = corridor.Sample{RTTMS: 100, Loss: 100, OK: true}

	// The corridor already loses ~2% of the time, so a 100% sample is not a
	// step against a baseline at or above the 1% mark.
	if got := corridor.Evaluate(history); got.Step {
		t.Fatalf("a lossy baseline produced a step: %+v", got)
	}
}

func TestEvaluateRttStepMaterialFloors(t *testing.T) {
	t.Parallel()

	// Both floors are inclusive: a step needs delta >= 20ms AND delta >= 25%
	// of the median. Flat baselines have sigma 0, so the floors decide.
	cases := []struct {
		name     string
		baseline float64
		last2    [2]float64
		want     bool
	}{
		{"exactly 20ms on a low baseline", 40, [2]float64{60, 60}, true},
		{"one ms under the 20ms floor", 40, [2]float64{59, 59}, false},
		{"20ms is only 20% of a 100ms baseline", 100, [2]float64{120, 120}, false},
		{"exactly 25% of the baseline", 400, [2]float64{500, 500}, true},
		{"a hair under 25% of the baseline", 400, [2]float64{499, 499}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			history := baseSamples(corridor.MinSamples+2, tc.baseline, 0)
			history[len(history)-2] = corridor.Sample{RTTMS: tc.last2[0], Loss: 0, OK: true}
			history[len(history)-1] = corridor.Sample{RTTMS: tc.last2[1], Loss: 0, OK: true}

			got := corridor.Evaluate(history)
			if got.Step != tc.want {
				t.Fatalf("Evaluate = %+v, want step = %v", got, tc.want)
			}
			if tc.want && got.Kind != "rtt_step" {
				t.Fatalf("verdict = %+v, want an rtt step", got)
			}
		})
	}
}

func TestEvaluatePrefersTheLossStepWhenBothFire(t *testing.T) {
	t.Parallel()

	history := baseSamples(corridor.MinSamples+2, 100, 0)
	history[len(history)-2] = corridor.Sample{RTTMS: 300, Loss: 10, OK: true}
	history[len(history)-1] = corridor.Sample{RTTMS: 310, Loss: 20, OK: true}

	got := corridor.Evaluate(history)
	if !got.Step || got.Kind != "loss_step" {
		t.Fatalf("verdict = %+v, want the loss step to win over the rtt step", got)
	}
}

func TestEvaluateFlagsALossStepFromTwoUnreachableFarSamples(t *testing.T) {
	t.Parallel()

	history := baseSamples(corridor.MinSamples+2, 100, 0)
	// A far endpoint that fails every attempt records an OK=false sample
	// carrying the loss; two in a row are a real corridor loss step even
	// though neither sample produced a path estimate.
	history[len(history)-2] = corridor.Sample{RTTMS: 0, Loss: 100, OK: false}
	history[len(history)-1] = corridor.Sample{RTTMS: 0, Loss: 100, OK: false}

	got := corridor.Evaluate(history)
	if !got.Step || got.Kind != "loss_step" {
		t.Fatalf("verdict = %+v, want a loss step from the failed far samples", got)
	}
}

type scriptedAttempt struct {
	ok      bool
	latency time.Duration
}

// scriptProber replays a fixed script of attempt outcomes and records every
// address it was asked about, in order.
type scriptProber struct {
	attempts []scriptedAttempt
	calls    []string
}

func (p *scriptProber) Probe(_ context.Context, address string) (time.Duration, bool) {
	p.calls = append(p.calls, address)
	if len(p.attempts) == 0 {
		return 0, false
	}
	a := p.attempts[0]
	p.attempts = p.attempts[1:]
	if !a.ok {
		return 0, false
	}
	return a.latency, true
}

func TestMeasureIgnoresEndpointsBeyondThePair(t *testing.T) {
	t.Parallel()

	near, far, extra := "near.example:443", "far.example:443", "extra.example:443"
	prober := &fakeProber{latencies: map[string][]time.Duration{
		near:  {20 * time.Millisecond},
		far:   {180 * time.Millisecond},
		extra: {999 * time.Millisecond},
	}}
	got := corridor.Measure(context.Background(), []string{near, far, extra}, prober)

	if !got.OK || got.NearMS != 20 || got.FarMS != 180 || got.RTTMS != 160 {
		t.Fatalf("sample = %+v, want a measurement of the first two endpoints", got)
	}
	if len(prober.calls) != 2*corridor.Attempts {
		t.Fatalf("calls = %d, want %d", len(prober.calls), 2*corridor.Attempts)
	}
	for _, call := range prober.calls {
		if call != near && call != far {
			t.Fatalf("endpoint beyond the pair was probed: %q", call)
		}
	}
}

func TestMeasureTreatsIdenticalEndpointsAsAZeroPath(t *testing.T) {
	t.Parallel()

	same := "same.example:443"
	prober := &fakeProber{latencies: map[string][]time.Duration{same: {20 * time.Millisecond}}}
	got := corridor.Measure(context.Background(), []string{same, same}, prober)

	if got.VantageDown {
		t.Fatalf("identical endpoints were flagged as a dead vantage: %+v", got)
	}
	if !got.OK || got.NearMS != 20 || got.FarMS != 20 || got.RTTMS != 0 || got.Loss != 0 {
		t.Fatalf("sample = %+v, want a usable zero-length path", got)
	}
}

func TestMeasureCountsPartialFarFailures(t *testing.T) {
	t.Parallel()

	near, far := "near.example:443", "far.example:443"
	farOK := scriptedAttempt{ok: true, latency: 180 * time.Millisecond}
	farFail := scriptedAttempt{}
	nearOK := scriptedAttempt{ok: true, latency: 20 * time.Millisecond}
	prober := &scriptProber{attempts: []scriptedAttempt{
		nearOK, farOK,
		nearOK, farFail,
		nearOK, farOK,
		nearOK, farFail,
		nearOK, farOK,
	}}
	got := corridor.Measure(context.Background(), []string{near, far}, prober)

	if got.VantageDown {
		t.Fatalf("a working near endpoint was called a dead vantage: %+v", got)
	}
	if !got.OK || got.NearMS != 20 || got.FarMS != 180 {
		t.Fatalf("sample = %+v, want the medians of the successful attempts", got)
	}
	if got.RTTMS != 160 {
		t.Fatalf("rtt = %v, want 160", got.RTTMS)
	}
	if got.Loss != 40 {
		t.Fatalf("loss = %v, want 40 (2 of 5 far attempts failed)", got.Loss)
	}
}

func TestMeasureSurvivesPartialNearFailures(t *testing.T) {
	t.Parallel()

	near, far := "near.example:443", "far.example:443"
	farOK := scriptedAttempt{ok: true, latency: 180 * time.Millisecond}
	nearAttempts := []scriptedAttempt{
		{}, // the first near attempt fails
		{ok: true, latency: 20 * time.Millisecond},
		{ok: true, latency: 22 * time.Millisecond},
		{ok: true, latency: 24 * time.Millisecond},
		{ok: true, latency: 26 * time.Millisecond},
	}
	attempts := make([]scriptedAttempt, 0, 2*len(nearAttempts))
	for _, a := range nearAttempts {
		attempts = append(attempts, a)
		attempts = append(attempts, farOK)
	}
	prober := &scriptProber{attempts: attempts}
	got := corridor.Measure(context.Background(), []string{near, far}, prober)

	if got.VantageDown {
		t.Fatalf("one failed near attempt was called a dead vantage: %+v", got)
	}
	if got.NearMS != 23 {
		t.Fatalf("near = %v, want the median of the four successes = 23", got.NearMS)
	}
	if got.Loss != 0 || !got.OK || got.RTTMS != 157 {
		t.Fatalf("sample = %+v, want no loss and a 157ms path estimate", got)
	}
}

func TestMeasureCountsZeroLatencyAsSuccess(t *testing.T) {
	t.Parallel()

	near, far := "near.example:443", "far.example:443"
	attempts := make([]scriptedAttempt, 0, 2*corridor.Attempts)
	for i := 0; i < 2*corridor.Attempts; i++ {
		attempts = append(attempts, scriptedAttempt{ok: true})
	}
	got := corridor.Measure(context.Background(), []string{near, far}, &scriptProber{attempts: attempts})

	// A zero-duration success is a latency of 0ms, not a failed attempt.
	if !got.OK || got.Loss != 0 || got.NearMS != 0 || got.FarMS != 0 || got.RTTMS != 0 {
		t.Fatalf("sample = %+v, want an all-success zero-latency measurement", got)
	}
}
