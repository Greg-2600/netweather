package ihi_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func at(minutes int) time.Time {
	return time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC).Add(time.Duration(minutes) * time.Minute)
}

func TestComputeWeightsAndRenormalises(t *testing.T) {
	t.Parallel()

	now := at(0)
	index := ihi.Compute([]ihi.Component{
		{Name: "Own health", Weight: 0.75, Score: 80, At: now, OK: true, Coverage: 1},
		{Name: "External", Weight: 0.25, Score: 40, At: now, OK: true, Coverage: 1},
	}, ihi.Options{Now: now})

	if index.Score != 70 {
		t.Fatalf("score = %v, want 70", index.Score)
	}
	if len(index.Parts) != 2 || len(index.Dropped) != 0 {
		t.Fatalf("parts = %+v dropped = %+v", index.Parts, index.Dropped)
	}
	if index.Parts[0].Name != "Own health" || index.Parts[0].Weight != 0.75 {
		t.Fatalf("first part = %+v, want the heavier one first", index.Parts[0])
	}

	// A dropped component must not drag the score toward zero: the rest is
	// renormalised over its own weights.
	stale := ihi.Compute([]ihi.Component{
		{Name: "Own health", Weight: 0.75, Score: 80, At: now, OK: true, Coverage: 1},
		{Name: "External", Weight: 0.25, Score: 40, At: now.Add(-2 * time.Hour), OK: true, Coverage: 1},
	}, ihi.Options{Now: now})
	if stale.Score != 80 {
		t.Fatalf("score with a stale component = %v, want 80", stale.Score)
	}
	if len(stale.Dropped) != 1 || stale.Dropped[0].Reason != "stale" {
		t.Fatalf("dropped = %+v, want one stale", stale.Dropped)
	}
}

func TestComputeDropsUnavailableComponents(t *testing.T) {
	t.Parallel()

	now := at(0)
	index := ihi.Compute([]ihi.Component{
		{Name: "a", Weight: 0.2, Score: 100, At: now, OK: false, Reason: "read failed"},
		{Name: "b", Weight: 0, Score: 100, At: now, OK: true},
		{Name: "c", Weight: 0.2, Score: 100, OK: true},
		{Name: "d", Weight: 0.2, Score: -1, At: now, OK: true},
		{Name: "e", Weight: 0.2, Score: 100, At: now, OK: true, Coverage: 1},
	}, ihi.Options{Now: now})

	if index.Score != 100 {
		t.Fatalf("score = %v, want only the usable component", index.Score)
	}
	reasons := map[string]string{}
	for _, d := range index.Dropped {
		reasons[d.Name] = d.Reason
	}
	for name, want := range map[string]string{
		"a": "read failed",
		"b": "no weight",
		"c": "no timestamp",
		"d": "no score",
	} {
		if reasons[name] != want {
			t.Errorf("drop %q = %q, want %q", name, reasons[name], want)
		}
	}
}

func TestOwnHealthCoverageRule(t *testing.T) {
	t.Parallel()

	now := at(0)

	// 60% measurable contributes 60% of its weight: 0.35 * 0.6 = 0.21, with the
	// other component at 0.25. Score = (0.21*100 + 0.25*0)/0.46.
	index := ihi.Compute([]ihi.Component{
		{Name: "Own health", Weight: 0.35, Score: 100, At: now, OK: true, Coverage: 0.6},
		{Name: "External", Weight: 0.25, Score: 0, At: now, OK: true, Coverage: 1},
	}, ihi.Options{Now: now})
	want := 100 * 0.21 / 0.46
	if diff := index.Score - want; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("score = %v, want %v", index.Score, want)
	}

	// Below 50% the component is dropped entirely, because the board cannot
	// see enough of the scope to speak for it.
	blind := ihi.Compute([]ihi.Component{
		{Name: "Own health", Weight: 0.35, Score: 100, At: now, OK: true, Coverage: 0.49},
		{Name: "External", Weight: 0.25, Score: 40, At: now, OK: true, Coverage: 1},
	}, ihi.Options{Now: now})
	if blind.Score != 40 {
		t.Fatalf("score = %v, want the external component alone", blind.Score)
	}
	if len(blind.Dropped) != 1 || blind.Dropped[0].Reason != "coverage below 50%" {
		t.Fatalf("dropped = %+v", blind.Dropped)
	}
}

func TestComputeWithNothingScoreable(t *testing.T) {
	t.Parallel()

	index := ihi.Compute(nil, ihi.Options{Now: at(0)})
	if index.Score != 0 || len(index.Parts) != 0 {
		t.Fatalf("empty index = %+v", index)
	}
}

func TestComputeUsesTheWallClockWhenNowIsZero(t *testing.T) {
	t.Parallel()

	// With no Now and no TTL, Compute falls back to the wall clock and the
	// default TTL. A component timestamped just before the call is fresh and
	// keeps the whole score.
	index := ihi.Compute([]ihi.Component{
		{Name: "fresh", Weight: 1, Score: 100, At: time.Now(), OK: true, Coverage: 1},
	}, ihi.Options{})
	if index.Score != 100 || len(index.Parts) != 1 || len(index.Dropped) != 0 {
		t.Fatalf("default options = %+v, want the fresh component scored", index)
	}
}

func TestComputeNamesAnUnstatedDropReason(t *testing.T) {
	t.Parallel()

	// An unavailable component without a specific reason still says why it was
	// dropped instead of rendering an empty explanation.
	index := ihi.Compute([]ihi.Component{
		{Name: "missing", Weight: 1, At: at(0), OK: false},
	}, ihi.Options{Now: at(0)})
	if len(index.Dropped) != 1 || index.Dropped[0].Reason != "not available" {
		t.Fatalf("dropped = %+v, want the generic reason", index.Dropped)
	}
}

func TestComputeClampsScores(t *testing.T) {
	t.Parallel()

	now := at(0)
	index := ihi.Compute([]ihi.Component{
		{Name: "too high", Weight: 1, Score: 140, At: now, OK: true, Coverage: 1},
	}, ihi.Options{Now: now})
	if index.Score != 100 {
		t.Fatalf("score = %v, want the clamp to 100", index.Score)
	}
}

type fakeStore struct {
	coverage    store.Coverage
	counts      map[state.State]int
	events      []store.ExternalEvent
	corridors   []store.CorridorStatus
	divergences []store.DNSDivergenceRecord
	feeds       []store.FeedState
	err         error
}

func (f *fakeStore) Coverage(context.Context, string, time.Time) (store.Coverage, error) {
	return f.coverage, f.err
}

func (f *fakeStore) StateCounts(context.Context, string) (map[state.State]int, error) {
	return f.counts, f.err
}

func (f *fakeStore) ExternalEvents(context.Context, int) ([]store.ExternalEvent, error) {
	return f.events, f.err
}

func (f *fakeStore) CorridorStatus(context.Context, ...map[string]string) ([]store.CorridorStatus, error) {
	return f.corridors, f.err
}

func (f *fakeStore) RecentDNSDivergences(context.Context, int) ([]store.DNSDivergenceRecord, error) {
	return f.divergences, f.err
}

func (f *fakeStore) FeedStates(context.Context) ([]store.FeedState, error) {
	return f.feeds, f.err
}

// healthyFeeds is the state of a deployment whose IODA and Radar pollers are
// answering. The index's external components require it.
func healthyFeeds(now time.Time) []store.FeedState {
	return []store.FeedState{
		{Feed: "ioda", LastOKAt: now.Add(-2 * time.Minute)},
		{Feed: "radar", LastOKAt: now.Add(-2 * time.Minute)},
	}
}

func TestBuildFromLiveState(t *testing.T) {
	t.Parallel()

	now := at(0)
	src := &fakeStore{
		coverage: store.Coverage{Totals: store.CoverageTotals{Total: 10, Measurable: 9, Unmeasurable: 1}},
		counts: map[state.State]int{
			state.Up: 6, state.UpReachability: 1, state.Degraded: 1, state.Down: 1,
			state.Blocked: 1,
		},
		events: []store.ExternalEvent{
			{Kind: "outage", Severity: 0.4, StartedAt: now.Add(-time.Hour)},
			{Kind: "hijack", Severity: 0.2, StartedAt: now.Add(-2 * time.Hour)},
		},
		corridors: []store.CorridorStatus{
			{Latest: &store.CorridorSample{TS: now.Add(-10 * time.Minute)}, Open: nil},
			{Latest: &store.CorridorSample{TS: now.Add(-5 * time.Minute)}, Open: &store.CorridorEvent{ID: "e1"}},
		},
		divergences: []store.DNSDivergenceRecord{
			{TS: now.Add(-time.Hour), Verdict: "TAMPER"},
		},
		feeds: healthyFeeds(now),
	}

	index := (&ihi.Builder{Store: src, Vantage: "local", Now: func() time.Time { return now }}).Build(context.Background())
	if len(index.Dropped) != 0 {
		t.Fatalf("dropped = %+v", index.Dropped)
	}
	if len(index.Parts) != 5 {
		t.Fatalf("parts = %+v, want five", index.Parts)
	}

	scores := map[string]float64{}
	for _, part := range index.Parts {
		scores[part.Name] = part.Score
	}
	// Own health: (6 + 1 + 0.5) / 9 = 83.3; coverage 9/10 weighs it to 0.315.
	if got := scores["Own health"]; got < 83.3 || got > 83.4 {
		t.Errorf("own health = %v, want 83.3", got)
	}
	if got := scores["External outage severity"]; got != 60 {
		t.Errorf("external = %v, want 60", got)
	}
	if got := scores["BGP stability"]; got != 80 {
		t.Errorf("bgp = %v, want 80", got)
	}
	if got := scores["Corridor stability"]; got != 50 {
		t.Errorf("corridors = %v, want 50", got)
	}
	if got := scores["Tamper signals"]; got != 80 {
		t.Errorf("tamper = %v, want 80", got)
	}
}

func TestBuildDropsWhatItCannotSee(t *testing.T) {
	t.Parallel()

	now := at(0)
	src := &fakeStore{
		coverage: store.Coverage{Totals: store.CoverageTotals{Total: 4, Measurable: 1}},
		counts:   map[state.State]int{state.Down: 1},
		// No corridors and no divergences: the corridor component must say so,
		// and tamper is a quiet 100 rather than a missing panel.
	}
	index := (&ihi.Builder{Store: src, Vantage: "local", Now: func() time.Time { return now }}).Build(context.Background())

	reasons := map[string]string{}
	for _, d := range index.Dropped {
		reasons[d.Name] = d.Reason
	}
	if reasons["Corridor stability"] != "no corridors configured" {
		t.Errorf("corridor drop = %q", reasons["Corridor stability"])
	}
	// 25% measurable is below the floor, so own health is dropped too.
	if reasons["Own health"] != "coverage below 50%" {
		t.Errorf("own health drop = %q", reasons["Own health"])
	}
	// No feed states: the external evidence is absent, not quiet.
	for _, name := range []string{"External outage severity", "BGP stability"} {
		if reasons[name] != "feed is not enabled" {
			t.Errorf("%s drop = %q, want the missing feed named", name, reasons[name])
		}
	}

	// A read error drops the component with its reason and leaves the rest.
	src.err = errors.New("disk gone")
	broken := (&ihi.Builder{Store: src, Vantage: "local", Now: func() time.Time { return now }}).Build(context.Background())
	if len(broken.Parts) != 0 || broken.Score != 0 {
		t.Fatalf("broken index = %+v, want an empty, stated answer", broken)
	}
	found := false
	for _, d := range broken.Dropped {
		if d.Name == "Own health" && d.Reason == "unavailable: disk gone" {
			found = true
		}
	}
	if !found {
		t.Fatalf("a read error was not named: %+v", broken.Dropped)
	}
}

func TestBuildCoversWindowAndFilterBranches(t *testing.T) {
	t.Parallel()

	now := at(0)
	src := &fakeStore{
		coverage: store.Coverage{Totals: store.CoverageTotals{Total: 10, Measurable: 10}},
		// Nothing judgeable: only states that are not evidence.
		counts: map[state.State]int{state.Blocked: 2, state.Unmeasurable: 1},
		events: []store.ExternalEvent{
			// Only an end time: the ended-at branch of the window check.
			{Kind: "outage", Severity: 1.7, EndedAt: now.Add(-time.Hour)},
			// Only an observation time.
			{Kind: "leak", Severity: 0.1, ObservedAt: now.Add(-2 * time.Hour)},
			// Outside the window entirely.
			{Kind: "outage", Severity: 0.9, EndedAt: now.Add(-48 * time.Hour)},
		},
		corridors: []store.CorridorStatus{
			// No newest sample: a configured corridor the sampler has not
			// reached must drop the component.
			{Open: nil},
		},
		divergences: []store.DNSDivergenceRecord{
			// Older than the window, and a verdict that is not a signal.
			{TS: now.Add(-48 * time.Hour), Verdict: "TAMPER"},
			{TS: now.Add(-time.Hour), Verdict: "CONSISTENT"},
			{TS: now.Add(-time.Hour), Verdict: "DNS_ANOMALY"},
		},
		feeds: healthyFeeds(now),
	}

	index := (&ihi.Builder{Store: src, Vantage: "local", Now: func() time.Time { return now }}).Build(context.Background())

	reasons := map[string]string{}
	for _, d := range index.Dropped {
		reasons[d.Name] = d.Reason
	}
	if reasons["Own health"] != "no judgeable targets" {
		t.Errorf("own health = %q", reasons["Own health"])
	}
	if reasons["Corridor stability"] != "no corridor samples" {
		t.Errorf("corridors = %q", reasons["Corridor stability"])
	}

	scores := map[string]float64{}
	for _, part := range index.Parts {
		scores[part.Name] = part.Score
	}
	// The 1.7 severity is clamped to 1, so the component floors at 0.
	if got := scores["External outage severity"]; got != 0 {
		t.Errorf("external = %v, want the clamped 0", got)
	}
	// A leak observed two hours ago is inside the window.
	if got := scores["BGP stability"]; got != 90 {
		t.Errorf("bgp = %v, want 90", got)
	}
	// One DNS_ANOMALY in the window: 100 - 20.
	if got := scores["Tamper signals"]; got != 80 {
		t.Errorf("tamper = %v, want 80", got)
	}
}

func TestBuildDropsComponentsOnReadErrors(t *testing.T) {
	t.Parallel()

	now := at(0)
	src := &readErrorStore{fakeStore: fakeStore{feeds: healthyFeeds(now)}, err: errors.New("read failed")}
	index := (&ihi.Builder{Store: src, Vantage: "local", Now: func() time.Time { return now }}).Build(context.Background())

	reasons := map[string]string{}
	for _, d := range index.Dropped {
		reasons[d.Name] = d.Reason
	}
	for _, name := range []string{"Corridor stability", "Tamper signals"} {
		if !strings.HasPrefix(reasons[name], "unavailable: read failed") {
			t.Errorf("%s reason = %q, want the read error", name, reasons[name])
		}
	}
	// The embedded fake still answers the event reads, so those components
	// keep a quiet score: one failed reader must not take the others down.
	scores := map[string]float64{}
	for _, part := range index.Parts {
		scores[part.Name] = part.Score
	}
	if len(scores) != 2 || scores["External outage severity"] != 100 || scores["BGP stability"] != 100 {
		t.Fatalf("parts = %+v, want the two event components at 100", index.Parts)
	}
}

// readErrorStore fails the corridor and tamper reads specifically, so their
// error branches are reached without hiding the others.
type readErrorStore struct {
	fakeStore
	err error
}

func (r *readErrorStore) CorridorStatus(context.Context, ...map[string]string) ([]store.CorridorStatus, error) {
	return nil, r.err
}

func (r *readErrorStore) RecentDNSDivergences(context.Context, int) ([]store.DNSDivergenceRecord, error) {
	return nil, r.err
}

// selectiveErrorStore fails only the read named by its fields, so one failed
// panel can be checked without hiding the components that still answer.
type selectiveErrorStore struct {
	fakeStore
	countsErr error
	eventsErr error
}

func (s *selectiveErrorStore) StateCounts(ctx context.Context, vantage string) (map[state.State]int, error) {
	if s.countsErr != nil {
		return nil, s.countsErr
	}
	return s.fakeStore.StateCounts(ctx, vantage)
}

func (s *selectiveErrorStore) ExternalEvents(ctx context.Context, limit int) ([]store.ExternalEvent, error) {
	if s.eventsErr != nil {
		return nil, s.eventsErr
	}
	return s.fakeStore.ExternalEvents(ctx, limit)
}

func TestBuildDropsWhatAFailedReaderCannotProvide(t *testing.T) {
	t.Parallel()

	now := at(0)
	src := &selectiveErrorStore{
		fakeStore: fakeStore{
			coverage: store.Coverage{Totals: store.CoverageTotals{Total: 10, Measurable: 6}},
			counts:   map[state.State]int{state.Up: 6},
			corridors: []store.CorridorStatus{
				{Latest: &store.CorridorSample{TS: now.Add(-time.Minute)}},
			},
			feeds: healthyFeeds(now),
		},
		countsErr: errors.New("counts failed"),
		eventsErr: errors.New("events failed"),
	}

	index := (&ihi.Builder{Store: src, Vantage: "local", Now: func() time.Time { return now }}).Build(context.Background())

	reasons := map[string]string{}
	for _, d := range index.Dropped {
		reasons[d.Name] = d.Reason
	}
	if reasons["Own health"] != "unavailable: counts failed" {
		t.Errorf("own health = %q, want the failed counts read", reasons["Own health"])
	}
	for _, name := range []string{"External outage severity", "BGP stability"} {
		if reasons[name] != "unavailable: events failed" {
			t.Errorf("%s = %q, want the failed events read", name, reasons[name])
		}
	}

	// The corridor and tamper readers still answer, so those components stay
	// in the score instead of being dropped with the failed ones.
	scores := map[string]float64{}
	for _, part := range index.Parts {
		scores[part.Name] = part.Score
	}
	if len(scores) != 2 || scores["Corridor stability"] != 100 || scores["Tamper signals"] != 100 {
		t.Fatalf("parts = %+v, want corridor and tamper at 100", index.Parts)
	}
}

func TestTamperScoreFloorsAtZero(t *testing.T) {
	t.Parallel()

	now := at(0)
	divergences := make([]store.DNSDivergenceRecord, 6)
	for i := range divergences {
		divergences[i] = store.DNSDivergenceRecord{TS: now.Add(-time.Hour), Verdict: "TAMPER"}
	}
	src := &fakeStore{
		coverage:    store.Coverage{Totals: store.CoverageTotals{Total: 10, Measurable: 10}},
		counts:      map[state.State]int{state.Up: 10},
		corridors:   []store.CorridorStatus{{Latest: &store.CorridorSample{TS: now.Add(-time.Minute)}}},
		divergences: divergences,
		feeds:       healthyFeeds(now),
	}

	index := (&ihi.Builder{Store: src, Vantage: "local", Now: func() time.Time { return now }}).Build(context.Background())
	scores := map[string]float64{}
	for _, part := range index.Parts {
		scores[part.Name] = part.Score
	}
	if got := scores["Tamper signals"]; got != 0 {
		t.Fatalf("tamper = %v, want the six-signal penalty clamped at zero", got)
	}
}

func TestExternalComponentsRequireAHealthyFeed(t *testing.T) {
	t.Parallel()

	now := at(0)
	cases := []struct {
		name      string
		feeds     []store.FeedState
		want      map[string]string
		scored    []string
		wantScore float64
	}{
		{
			name: "a stale IODA feed drops the external component",
			feeds: []store.FeedState{
				{Feed: "ioda", LastOKAt: now.Add(-2 * time.Hour)},
				{Feed: "radar", LastOKAt: now.Add(-2 * time.Minute)},
			},
			want:      map[string]string{"External outage severity": "feed is stale"},
			scored:    []string{"BGP stability"},
			wantScore: 100,
		},
		{
			name: "a feed that never succeeded is not quiet",
			feeds: []store.FeedState{
				{Feed: "ioda"},
				{Feed: "radar", LastOKAt: now.Add(-2 * time.Minute)},
			},
			want:      map[string]string{"External outage severity": "feed has never succeeded"},
			scored:    []string{"BGP stability"},
			wantScore: 100,
		},
		{
			name: "a failing feed drops its component even when recent",
			feeds: []store.FeedState{
				{Feed: "ioda", LastOKAt: now.Add(-time.Minute), ConsecutiveFailures: 3},
				{Feed: "radar", LastOKAt: now.Add(-2 * time.Minute)},
			},
			want:      map[string]string{"External outage severity": "feed is failing"},
			scored:    []string{"BGP stability"},
			wantScore: 100,
		},
		{
			name: "Radar's health gates BGP, not IODA's",
			feeds: []store.FeedState{
				{Feed: "ioda", LastOKAt: now.Add(-2 * time.Minute)},
				{Feed: "radar", LastOKAt: now.Add(-3 * time.Hour)},
			},
			want:      map[string]string{"BGP stability": "feed is stale"},
			scored:    []string{"External outage severity"},
			wantScore: 100,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := &fakeStore{
				coverage: store.Coverage{Totals: store.CoverageTotals{Total: 10, Measurable: 10}},
				counts:   map[state.State]int{state.Up: 10},
				feeds:    tc.feeds,
			}
			index := (&ihi.Builder{
				Store: src, Vantage: "local", Now: func() time.Time { return now },
			}).Build(context.Background())

			reasons := map[string]string{}
			for _, d := range index.Dropped {
				reasons[d.Name] = d.Reason
			}
			for name, reason := range tc.want {
				if reasons[name] != reason {
					t.Errorf("%s drop = %q, want %q", name, reasons[name], reason)
				}
			}
			scores := map[string]float64{}
			for _, part := range index.Parts {
				scores[part.Name] = part.Score
			}
			for _, name := range tc.scored {
				if got, ok := scores[name]; !ok || got != tc.wantScore {
					t.Errorf("%s = %v (present %v), want %v", name, got, ok, tc.wantScore)
				}
			}
			if _, dropped := reasons[tc.scored[0]]; dropped {
				t.Errorf("%s was dropped despite a healthy feed", tc.scored[0])
			}
		})
	}
}
