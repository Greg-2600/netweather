// Package corridor infers intercontinental path health from a pair of
// endpoints (DESIGN.md §9).
//
// There is no live cable-health API, so the only honest signal is a step change
// against a corridor's own rolling baseline: an absolute RTT says nothing, and
// comparing two corridors says even less. The package is pure: sampling is
// behind the Prober seam, and time is passed in on the samples.
package corridor

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	// Window is the documented baseline lookback.
	Window = 6 * time.Hour
	// MinSamples is the smallest baseline worth judging against.
	MinSamples = 6
	// LossAlertPercent is "loss jumps from ~0 to >= 5%" from DESIGN.md §9.
	LossAlertPercent = 5
	// Attempts is how many TCP connects each endpoint gets per sample. The
	// corridor's RTT is the median of those attempts.
	Attempts = 5
)

// Sample is one corridor observation. Loss is a percentage, not a fraction.
//
// NearMS and FarMS are the medians of the two endpoints' successful connects.
// RTTMS is the path estimate between them: |FarMS - NearMS|. Through a Tor exit
// near the from city, the circuit and exit overhead is common to both connects
// and therefore cancels. Directly from the monitor it is the extra time to
// reach the far city beyond the near city.
//
// VantageDown means not one near attempt succeeded: the vantage itself is
// unusable, so no sample is recorded and a Tor circuit failure can never open a
// corridor loss step.
type Sample struct {
	TS          time.Time
	RTTMS       float64
	Loss        float64
	OK          bool
	NearMS      float64
	FarMS       float64
	VantageDown bool
}

// Series is the like-with-like key for a corridor's samples. It includes the
// effective vantage and both endpoints, so an endpoint or vantage change starts
// a fresh baseline instead of mixing two different paths on one line.
func Series(vantage string, endpoints []string) string {
	return vantage + "|" + strings.Join(endpoints, ",")
}

// Plan is the resolved sampling plan for one configured corridor: the endpoint
// order (near, far), the effective vantage, and the series key derived from
// them. It is resolved once per process so a page and the sampler agree about
// what the current baseline is.
type Plan struct {
	Endpoints []string
	Vantage   string
	Series    string
}

// Baseline is the rolling reference a sample is judged against.
type Baseline struct {
	MedianMS   float64
	SigmaMS    float64
	MedianLoss float64
	N          int
}

// Fit computes the baseline over the provided history. Only successful samples
// contribute to the RTT statistic; loss uses every sample because a loss step is
// exactly the thing a success-only baseline would hide.
func Fit(samples []Sample) Baseline {
	b := Baseline{N: len(samples)}

	rtts := make([]float64, 0, len(samples))
	losses := make([]float64, 0, len(samples))
	for _, s := range samples {
		losses = append(losses, s.Loss)
		if s.OK {
			rtts = append(rtts, s.RTTMS)
		}
	}
	if len(rtts) > 0 {
		b.MedianMS = median(rtts)
		b.SigmaMS = stddev(rtts, b.MedianMS)
	}
	if len(losses) > 0 {
		b.MedianLoss = median(losses)
	}
	return b
}

// Verdict is a possible step change.
type Verdict struct {
	Step   bool
	Kind   string // "rtt_step" or "loss_step"
	Detail string
}

// Evaluate decides whether the newest sample is a step change. The last two
// samples must both be out of band: a single spike is noise, and a corridor
// alert that fires on one sample is a corridor alert nobody reads.
func Evaluate(history []Sample) Verdict {
	if len(history) < MinSamples+2 {
		return Verdict{}
	}

	baseline := Fit(history[:len(history)-2])
	prev := history[len(history)-2]
	current := history[len(history)-1]

	switch {
	case lossStep(prev, baseline) && lossStep(current, baseline):
		return Verdict{
			Step: true, Kind: "loss_step",
			Detail: fmt.Sprintf("loss %.1f%% for two samples against a %.1f%% baseline",
				current.Loss, baseline.MedianLoss),
		}
	case rttStep(prev, baseline) && rttStep(current, baseline):
		return Verdict{
			Step: true, Kind: "rtt_step",
			Detail: fmt.Sprintf("rtt %.0fms for two samples against a %.0fms baseline (±%.0fms)",
				current.RTTMS, baseline.MedianMS, 3*baseline.SigmaMS),
		}
	default:
		return Verdict{}
	}
}

func rttStep(s Sample, b Baseline) bool {
	if !s.OK || b.N < MinSamples {
		return false
	}
	delta := math.Abs(s.RTTMS - b.MedianMS)
	if b.SigmaMS > 0 && delta <= 3*b.SigmaMS {
		return false
	}
	// A statistically large move on a very stable path can still be
	// meaningless. Require a material change as well: 20ms and 25%. A flat
	// baseline has sigma 0, so the material floor is what decides there.
	return delta >= 20 && delta >= 0.25*b.MedianMS
}

func lossStep(s Sample, b Baseline) bool {
	return s.Loss >= LossAlertPercent && b.MedianLoss < 1
}

// Prober is the TCP connect seam. It returns the handshake latency and whether
// the attempt succeeded.
type Prober interface {
	Probe(ctx context.Context, address string) (time.Duration, bool)
}

// Measure samples the two endpoints by alternating near, far, near, far ...
// Both endpoints are expected to be reached over the same path prefix (the
// monitor, or one Tor circuit), so subtracting the near median from the far
// median leaves an estimate of the path between the two cities.
//
// Loss is the share of far attempts that failed, counted only when at least one
// near attempt succeeded. If every near attempt failed the vantage itself is
// unusable: the result is VantageDown and carries no sample, so a dead Tor
// circuit cannot look like corridor loss.
func Measure(ctx context.Context, endpoints []string, prober Prober) Sample {
	sample := Sample{TS: time.Now().UTC()}
	if len(endpoints) < 2 {
		sample.VantageDown = true
		return sample
	}
	near, far := endpoints[0], endpoints[1]

	nearRTTs := make([]float64, 0, Attempts)
	farRTTs := make([]float64, 0, Attempts)
	nearAttempts := 0
	farAttempts, farFailed := 0, 0

	for i := 0; i < Attempts; i++ {
		if ctx.Err() != nil {
			break
		}
		nearAttempts++
		if latency, ok := prober.Probe(ctx, near); ok {
			nearRTTs = append(nearRTTs, float64(latency.Microseconds())/1000)
		}

		if ctx.Err() != nil {
			break
		}
		farAttempts++
		if latency, ok := prober.Probe(ctx, far); ok {
			farRTTs = append(farRTTs, float64(latency.Microseconds())/1000)
		} else {
			farFailed++
		}
	}

	if nearAttempts == 0 || len(nearRTTs) == 0 {
		sample.VantageDown = true
		return sample
	}

	sample.NearMS = median(nearRTTs)
	if len(farRTTs) > 0 {
		sample.FarMS = median(farRTTs)
	}
	if farAttempts > 0 {
		sample.Loss = 100 * float64(farFailed) / float64(farAttempts)
	}
	if len(farRTTs) > 0 {
		sample.RTTMS = math.Abs(sample.FarMS - sample.NearMS)
		sample.OK = true
	}
	return sample
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func stddev(values []float64, centre float64) float64 {
	if len(values) < 2 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		d := v - centre
		sum += d * d
	}
	return math.Sqrt(sum / float64(len(values)-1))
}
