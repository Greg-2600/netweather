package baseline_test

import (
	"math"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/baseline"
)

func TestKeyMidweekBucket(t *testing.T) {
	t.Parallel()

	// Wednesday 13:00 UTC: day 2 (Monday=0) * 24 + 13 = 61.
	wed := time.Date(2026, 11, 18, 13, 0, 0, 0, time.UTC)
	if got := baseline.Key(wed); got != 61 {
		t.Fatalf("Wednesday 13:00 = %d, want 61", got)
	}
	// Sunday 00:00 UTC starts the last day bucket: 6*24 = 144.
	sunMid := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	if got := baseline.Key(sunMid); got != 144 {
		t.Fatalf("Sunday 00:00 = %d, want 144", got)
	}
}

func TestComputeMADValueAndSigma(t *testing.T) {
	t.Parallel()

	// Samples 1..8: median 4.5; absolute deviations sorted are
	// 0.5,0.5,1.5,1.5,2.5,2.5,3.5,3.5 -> the two middle deviations are 1.5
	// and 2.5, MAD 2.
	got := baseline.Compute([]float64{1, 2, 3, 4, 5, 6, 7, 8})
	if math.Abs(got.MAD-2) > 1e-9 {
		t.Fatalf("MAD = %v, want 2", got.MAD)
	}
	if math.Abs(got.Sigma()-baseline.MADToSigma*2) > 1e-9 {
		t.Fatalf("Sigma = %v", got.Sigma())
	}
}

func TestComputeDoesNotMutateInput(t *testing.T) {
	t.Parallel()

	samples := []float64{7, 1, 5, 3, 2, 8, 4, 6}
	got := baseline.Compute(samples)
	if got.Median != 4.5 {
		t.Fatalf("median = %v, want 4.5", got.Median)
	}
	want := []float64{7, 1, 5, 3, 2, 8, 4, 6}
	for i := range samples {
		if samples[i] != want[i] {
			t.Fatalf("Compute reordered its input: %v", samples)
		}
	}
}

func TestComputeSingleSampleAndAllDuplicates(t *testing.T) {
	t.Parallel()

	one := baseline.Compute([]float64{0.7})
	if one.N != 1 || one.Median != 0.7 || one.MAD != 0 {
		t.Fatalf("single sample = %+v", one)
	}
	if one.Usable() {
		t.Fatal("one sample should not be usable")
	}
	// With MAD 0 the band collapses onto the median.
	if lo, hi := one.Lower(3), one.Upper(3); lo != 0.7 || hi != 0.7 {
		t.Fatalf("degenerate band = [%v, %v], want [0.7, 0.7]", lo, hi)
	}

	dup := baseline.Compute([]float64{0.5, 0.5, 0.5, 0.5, 0.5})
	if dup.N != 5 || dup.Median != 0.5 || dup.MAD != 0 {
		t.Fatalf("duplicates = %+v", dup)
	}
}

func TestComputeEmptyStatsNotUsable(t *testing.T) {
	t.Parallel()

	empty := baseline.Compute(nil)
	if empty.Usable() {
		t.Fatal("empty samples must not be usable")
	}
	if empty.N != 0 || empty.Median != 0 || empty.MAD != 0 {
		t.Fatalf("empty stats = %+v", empty)
	}
	if empty.Sigma() != 0 {
		t.Fatalf("empty sigma = %v", empty.Sigma())
	}
}

func TestBandInsidePossibleRangeIsNotClamped(t *testing.T) {
	t.Parallel()

	// Median 0.5, MAD 0.01: the band [0.5 - 3*1.4826*0.01, 0.5 + ...] sits
	// inside [0,1] and must be returned unchanged.
	s := baseline.Stats{N: 28, Median: 0.5, MAD: 0.01}
	wantSigma := baseline.MADToSigma * 0.01
	if lo, want := s.Lower(3), 0.5-3*wantSigma; math.Abs(lo-want) > 1e-9 {
		t.Fatalf("lower = %v, want %v", lo, want)
	}
	if hi, want := s.Upper(3), 0.5+3*wantSigma; math.Abs(hi-want) > 1e-9 {
		t.Fatalf("upper = %v, want %v", hi, want)
	}
}

func TestHistoryMissingBucketHasZeroStats(t *testing.T) {
	t.Parallel()

	h := baseline.NewHistory()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	h.Add(now, 0.9)

	other := now.Add(time.Hour) // a different hour-of-week bucket
	stats, ok := h.Stats(other)
	if ok {
		t.Fatal("a bucket with no samples must not be usable")
	}
	if stats.N != 0 || stats.Median != 0 || stats.MAD != 0 {
		t.Fatalf("missing bucket stats = %+v, want zero value", stats)
	}
}

func TestHistoryWindowKeepsMostRecentSamples(t *testing.T) {
	t.Parallel()

	h := baseline.NewHistory()
	base := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	// 28 weekly samples of 0.5, then 14 of 1.0: after trimming, the window
	// holds 14 of each and the median is 0.75. Without trimming the 28 old
	// samples would dominate and the median would stay 0.5.
	for i := 0; i < 28; i++ {
		h.Add(base.AddDate(0, 0, 7*i), 0.5)
	}
	for i := 0; i < 14; i++ {
		h.Add(base.AddDate(0, 0, 7*(28+i)), 1.0)
	}

	stats, ok := h.Stats(base.AddDate(0, 0, 7*41))
	if !ok {
		t.Fatal("42 samples should be usable")
	}
	if stats.N != baseline.Window {
		t.Fatalf("N = %d, want %d", stats.N, baseline.Window)
	}
	if math.Abs(stats.Median-0.75) > 1e-9 {
		t.Fatalf("median = %v, want 0.75 (the trimmed window)", stats.Median)
	}
}

func TestDetectorDropAtMinDropBoundary(t *testing.T) {
	t.Parallel()

	// The drop gate is `median-health < MinDrop`, so a drop exactly equal to
	// MinDrop triggers while a fractionally smaller one does not. 0.75, 0.5
	// and 0.25 are exact in binary, making the boundary observable.
	s := baseline.Stats{N: 28, Median: 0.75, MAD: 0.001}

	d := &baseline.Detector{K: baseline.DefaultK, MinDrop: 0.25}
	d.Push(0.5, s) // seeds the run; one bucket alone cannot fire
	if ok, _ := d.Push(0.5, s); !ok {
		t.Fatal("a drop exactly at MinDrop did not trigger")
	}

	// 0.75 - 0.501 is strictly under the 0.25 floor and must not fire.
	d = &baseline.Detector{K: baseline.DefaultK, MinDrop: 0.25}
	d.Push(0.4, s)
	if ok, _ := d.Push(0.501, s); ok {
		t.Fatal("a drop below MinDrop triggered")
	}
}

func TestDetectorHealthExactlyAtLowerDoesNotTrigger(t *testing.T) {
	t.Parallel()

	// The trigger requires health strictly below the lower edge; a health
	// equal to it is inside the band even though the drop is large.
	s := baseline.Stats{N: 28, Median: 0.90, MAD: 0.02}
	d := baseline.NewDetector()
	edge := s.Lower(baseline.DefaultK)

	d.Push(edge, s)
	if ok, reason := d.Push(edge, s); ok {
		t.Fatalf("triggered with health exactly at the lower edge (%s)", reason)
	}
}

func TestDetectorCustomKWidensTheBand(t *testing.T) {
	t.Parallel()

	// 0.80 is outside the default band around 0.90 with MAD 0.01, but inside
	// a K=10 band, so the custom detector must stay silent.
	s := baseline.Stats{N: 28, Median: 0.90, MAD: 0.01}
	d := &baseline.Detector{K: 10, MinDrop: 0.01}

	d.Push(0.80, s)
	if ok, reason := d.Push(0.80, s); ok {
		t.Fatalf("a wide K still triggered (%s)", reason)
	}

	// The same pushes on a default detector do trigger, proving the K is what
	// changed the outcome.
	def := baseline.NewDetector()
	def.Push(0.80, s)
	if ok, _ := def.Push(0.80, s); !ok {
		t.Fatal("default detector did not trigger on the same input")
	}
}

func TestPushFloorBoundaryAtFloorDoesNotFire(t *testing.T) {
	t.Parallel()

	// The floor is crossed strictly: a health equal to the floor is not below
	// it, so evaluations at exactly 0.90 must not fire. The pair below fires
	// only once two consecutive buckets are strictly under the floor.
	d := baseline.NewDetector()
	if fired, _ := d.PushFloor(0.90, 0.90); fired {
		t.Fatal("health equal to the floor fired")
	}
	if fired, _ := d.PushFloor(0.90, 0.90); fired {
		t.Fatal("two evaluations equal to the floor fired")
	}
	if fired, _ := d.PushFloor(0.899, 0.90); fired {
		t.Fatal("a single strictly-below bucket after an equal one fired")
	}
	if fired, _ := d.PushFloor(0.898, 0.90); !fired {
		t.Fatal("two consecutive strictly-below buckets did not fire")
	}
}

func TestDetectorSharesStateBetweenPushAndPushFloor(t *testing.T) {
	t.Parallel()

	// Push and PushFloor feed the same consecutive-bucket run: a low Push
	// with a usable baseline, followed by a PushFloor below the floor,
	// completes the pair even though the first bucket of the pair never went
	// through PushFloor.
	s := baseline.Stats{N: 28, Median: 0.90, MAD: 0.01}
	d := baseline.NewDetector()

	if ok, _ := d.Push(0.5, s); ok {
		t.Fatal("a single Push fired")
	}
	if fired, _ := d.PushFloor(0.5, 0.6); !fired {
		t.Fatal("Push did not feed the consecutive-bucket run of PushFloor")
	}
}

func TestDayWidenerWidenedBandValue(t *testing.T) {
	t.Parallel()

	s := baseline.Stats{N: 28, Median: 0.90, MAD: 0.01}
	var w baseline.DayWidener
	day := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	_, _ = w.Observe(day, 0.80, s)
	_, _ = w.Observe(day.Add(time.Hour), 0.80, s)
	band, widened := w.Observe(day.Add(2*time.Hour), 0.99, s)
	if !widened {
		t.Fatal("both directions did not widen the day")
	}
	if band.MAD != 2*s.MAD {
		t.Fatalf("widened MAD = %v, want exactly 2x the original", band.MAD)
	}
	if band.N != s.N || band.Median != s.Median {
		t.Fatalf("widening changed N or Median: %+v", band)
	}
	if band.Upper(baseline.DefaultK) <= s.Upper(baseline.DefaultK) {
		t.Fatal("widened band does not reach higher than the original")
	}
}

func TestDayWidenerHighThenLowWidens(t *testing.T) {
	t.Parallel()

	// The order of the excursions does not matter, only the directions.
	s := baseline.Stats{N: 28, Median: 0.90, MAD: 0.01}
	var w baseline.DayWidener
	day := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	if _, widened := w.Observe(day, 0.99, s); widened {
		t.Fatal("widened on a single high excursion")
	}
	if _, widened := w.Observe(day.Add(time.Hour), 0.80, s); widened {
		t.Fatal("widened on two opposite excursions")
	}
	if _, widened := w.Observe(day.Add(2*time.Hour), 0.90, s); !widened {
		t.Fatal("a high then a low excursion on the third bucket did not widen")
	}
}

func TestDayWidenerInsideBandOnlyNeverWidens(t *testing.T) {
	t.Parallel()

	// Every observation inside the band: no excursion in either direction.
	s := baseline.Stats{N: 28, Median: 0.90, MAD: 0.01}
	var w baseline.DayWidener
	day := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	for i := 0; i < 4; i++ {
		if _, widened := w.Observe(day.Add(time.Duration(i)*time.Hour), 0.90, s); widened {
			t.Fatal("an all-inside-band day widened")
		}
	}
	if w.Widened() {
		t.Fatal("Widened() reports true without any excursion")
	}
}
