// Builder edge tests: empty inputs, conflicting signals, and threshold
// boundaries for builder.go. Everything here is offline and deterministic —
// no network, no database, and a fixed injected clock — so the rule table is
// exercised exactly the same way on every run.
package verdict_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/verdict"
)

// edgeStore is a builder.Store whose every read is served from memory. OnlyErr
// makes one named method fail while the rest keep answering, so a test can say
// "this one query broke" instead of "everything broke".
type edgeStore struct {
	last      time.Time
	counts    map[state.State]int
	reference map[state.State]int
	sectors   int
	asns      int
	open      int
	tampers   []store.DNSDivergenceRecord
	cross     bool
	history   []float64
	err       error  // when set, every read fails
	onlyErr   string // method name whose read fails; empty means none
}

func (e *edgeStore) fails(method string) error {
	if e.err != nil {
		return e.err
	}
	if e.onlyErr == method {
		return errors.New("read failed: " + method)
	}
	return nil
}

func (e *edgeStore) LastProbeAt(context.Context, string) (time.Time, error) {
	return e.last, e.fails("LastProbeAt")
}

func (e *edgeStore) StateCounts(context.Context, string) (map[state.State]int, error) {
	return e.counts, e.fails("StateCounts")
}

func (e *edgeStore) ReferenceStates(context.Context, string) (map[state.State]int, error) {
	return e.reference, e.fails("ReferenceStates")
}

func (e *edgeStore) FailureSpread(context.Context, string) (int, int, error) {
	return e.sectors, e.asns, e.fails("FailureSpread")
}

func (e *edgeStore) OpenIncidentCount(context.Context) (int, error) {
	return e.open, e.fails("OpenIncidentCount")
}

func (e *edgeStore) RecentDNSDivergences(context.Context, int) ([]store.DNSDivergenceRecord, error) {
	return e.tampers, e.fails("RecentDNSDivergences")
}

func (e *edgeStore) CrossVantageDisagreement(context.Context) (bool, error) {
	return e.cross, e.fails("CrossVantageDisagreement")
}

func (e *edgeStore) ScopeHistory(context.Context, string, string, time.Time) ([]float64, error) {
	return e.history, e.fails("ScopeHistory")
}

// healthyEdgeStore is a vantage that has been up for an hour, probed ten
// seconds ago, with three healthy references and a full baseline.
func healthyEdgeStore(now time.Time) *edgeStore {
	return &edgeStore{
		last:      now.Add(-10 * time.Second),
		counts:    map[state.State]int{state.Up: 10},
		reference: map[state.State]int{state.Up: 3},
		history:   make([]float64, verdict.DefaultBaselineWindow),
	}
}

func buildEdge(src verdict.Store, now time.Time, mutate func(*verdict.Builder)) verdict.Result {
	b := verdict.Builder{
		Store:     src,
		Vantage:   "edge",
		StartedAt: now.Add(-time.Hour),
		Now:       func() time.Time { return now },
	}
	if mutate != nil {
		mutate(&b)
	}
	return b.Build(context.Background())
}

// TestBuildEmptyInputs walks the builder with stores that hold nothing: no
// probe time, nil maps, empty slices, failed reads. An empty evidence set must
// produce STARTING or STALE or LEARNING — never OK, INCIDENT, or a local-path
// claim invented out of absent data.
func TestBuildEmptyInputs(t *testing.T) {
	t.Parallel()

	now := base()

	tests := []struct {
		name       string
		src        *edgeStore
		startedAgo time.Duration
		want       verdict.Verdict
	}{
		{
			"fresh start with nothing observed",
			&edgeStore{},
			time.Second,
			verdict.Starting,
		},
		{
			"started exactly one interval ago with no probe is stale, not starting",
			&edgeStore{},
			verdict.DefaultReferenceInterval,
			verdict.Stale,
		},
		{
			"started a nanosecond under one interval is still starting",
			&edgeStore{},
			verdict.DefaultReferenceInterval - time.Nanosecond,
			verdict.Starting,
		},
		{
			"every store read fails",
			&edgeStore{err: errors.New("db offline")},
			time.Hour,
			verdict.Stale,
		},
		{
			"only the probe time is known",
			&edgeStore{last: now.Add(-10 * time.Second)},
			time.Hour,
			verdict.Learning,
		},
		{
			"zero counts mean nothing confirmed, not a full healthy set",
			&edgeStore{
				last:   now.Add(-10 * time.Second),
				counts: map[state.State]int{state.Up: 0, state.Down: 0},
			},
			time.Hour,
			verdict.Learning,
		},
		{
			"empty maps and empty slices are unknown, not evidence",
			&edgeStore{
				last:      now.Add(-10 * time.Second),
				counts:    map[state.State]int{},
				reference: map[state.State]int{},
				tampers:   []store.DNSDivergenceRecord{},
				history:   []float64{},
			},
			time.Hour,
			verdict.Learning,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := tc.src
			got := buildEdge(src, now, func(b *verdict.Builder) {
				b.StartedAt = now.Add(-tc.startedAgo)
			})
			if got.Verdict != tc.want {
				t.Fatalf("verdict = %s (%s), want %s", got.Verdict, got.Detail, tc.want)
			}
			if got.Detail == "" {
				t.Fatal("a verdict without a detail line is not explainable")
			}
		})
	}
}

// TestBuildOneBrokenReadStaysAbsent pins the contract from builder.go: a failed
// read is an absent signal, never evidence. Each case breaks exactly one query
// and requires the verdict to come from the remaining signals alone.
func TestBuildOneBrokenReadStaysAbsent(t *testing.T) {
	t.Parallel()

	now := base()

	tests := []struct {
		name string
		src  *edgeStore
		want verdict.Verdict
	}{
		{
			"OpenIncidentCount fails while everything else is healthy",
			&edgeStore{
				last:      now.Add(-10 * time.Second),
				counts:    map[state.State]int{state.Up: 10},
				reference: map[state.State]int{state.Up: 3},
				history:   make([]float64, verdict.DefaultBaselineWindow),
				open:      5,
				onlyErr:   "OpenIncidentCount",
			},
			verdict.OK,
		},
		{
			"ReferenceStates fails, so the failing references stay invisible",
			&edgeStore{
				last:      now.Add(-10 * time.Second),
				counts:    map[state.State]int{state.Up: 10},
				reference: map[state.State]int{state.Down: 3},
				history:   make([]float64, verdict.DefaultBaselineWindow),
				onlyErr:   "ReferenceStates",
			},
			verdict.OK,
		},
		{
			"RecentDNSDivergences fails, so no tamper can be claimed",
			&edgeStore{
				last:      now.Add(-10 * time.Second),
				counts:    map[state.State]int{state.Up: 10},
				reference: map[state.State]int{state.Up: 3},
				tampers:   []store.DNSDivergenceRecord{{TS: now.Add(-time.Minute), Verdict: "TAMPER"}},
				history:   make([]float64, verdict.DefaultBaselineWindow),
				onlyErr:   "RecentDNSDivergences",
			},
			verdict.OK,
		},
		{
			"LastProbeAt fails while the counts say plenty was probed",
			&edgeStore{
				last:      now.Add(-10 * time.Second),
				counts:    map[state.State]int{state.Up: 10},
				reference: map[state.State]int{state.Up: 3},
				history:   make([]float64, verdict.DefaultBaselineWindow),
				onlyErr:   "LastProbeAt",
			},
			verdict.Stale,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := buildEdge(tc.src, now, nil)
			if got.Verdict != tc.want {
				t.Fatalf("verdict = %s (%s), want %s", got.Verdict, got.Detail, tc.want)
			}
		})
	}
}

// TestBuildConflictingSignals feeds the builder evidence that points at more
// than one label at once and pins the documented priority: a blind monitor
// outranks everything, a tamper outranks a plain outage, the local path outranks
// the cluster it may be casting, and cross-vantage disagreement outranks an
// open incident.
func TestBuildConflictingSignals(t *testing.T) {
	t.Parallel()

	now := base()

	tests := []struct {
		name    string
		mutate  func(*edgeStore)
		want    verdict.Verdict
		detail  string
		mutator func(*verdict.Builder)
	}{
		{
			name: "tamper outranks local, spread, regional and incident at once",
			mutate: func(src *edgeStore) {
				src.tampers = []store.DNSDivergenceRecord{{TS: now.Add(-5 * time.Minute), Verdict: "TAMPER"}}
				src.reference = map[state.State]int{state.Down: 3}
				src.sectors, src.asns = 6, 12
				src.cross = true
				src.open = 1
			},
			want: verdict.Tamper,
		},
		{
			name: "the reference set outranks the spread heuristic",
			mutate: func(src *edgeStore) {
				src.reference = map[state.State]int{state.Up: 1, state.Down: 2}
				src.sectors, src.asns = 9, 20
			},
			want:   verdict.Local,
			detail: "reference targets failing",
		},
		{
			name: "the spread heuristic outranks cross-vantage disagreement",
			mutate: func(src *edgeStore) {
				src.sectors, src.asns = 5, 10
				src.cross = true
			},
			want:   verdict.Local,
			detail: "possibly your connection",
		},
		{
			name: "cross-vantage disagreement outranks an open incident",
			mutate: func(src *edgeStore) {
				src.cross = true
				src.open = 3
			},
			want: verdict.Regional,
		},
		{
			name: "an open incident outranks a young baseline",
			mutate: func(src *edgeStore) {
				src.open = 1
				src.history = nil
			},
			want: verdict.Incident,
		},
		{
			name: "a tamper outside the window loses to the local path",
			mutate: func(src *edgeStore) {
				src.tampers = []store.DNSDivergenceRecord{{TS: now.Add(-2 * time.Hour), Verdict: "TAMPER"}}
				src.reference = map[state.State]int{state.Down: 3}
			},
			want: verdict.Local,
		},
		{
			name: "tamper matching is case-insensitive",
			mutate: func(src *edgeStore) {
				src.tampers = []store.DNSDivergenceRecord{{TS: now.Add(-time.Minute), Verdict: "tamper"}}
			},
			want: verdict.Tamper,
		},
		{
			name: "a near-miss verdict string is not a tamper",
			mutate: func(src *edgeStore) {
				src.tampers = []store.DNSDivergenceRecord{{TS: now.Add(-time.Minute), Verdict: "TAMPERED"}}
			},
			want: verdict.OK,
		},
		{
			name: "the newest tamper record wins even when stored out of order",
			mutate: func(src *edgeStore) {
				src.tampers = []store.DNSDivergenceRecord{
					{TS: now.Add(-50 * time.Minute), Verdict: "TAMPER"},
					{TS: now.Add(-5 * time.Minute), Verdict: "TAMPER"},
					{TS: now.Add(-10 * time.Minute), Verdict: "TAMPER"},
				}
			},
			want:   verdict.Tamper,
			detail: "11:55",
		},
		{
			name: "an out-of-window tamper is ignored even beside healthy references",
			mutate: func(src *edgeStore) {
				src.tampers = []store.DNSDivergenceRecord{{TS: now.Add(-90 * time.Minute), Verdict: "TAMPER"}}
			},
			want: verdict.OK,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := healthyEdgeStore(now)
			tc.mutate(src)
			got := buildEdge(src, now, tc.mutator)
			if got.Verdict != tc.want {
				t.Fatalf("verdict = %s (%s), want %s", got.Verdict, got.Detail, tc.want)
			}
			if tc.detail != "" && !strings.Contains(got.Detail, tc.detail) {
				t.Fatalf("detail = %q, want it to contain %q", got.Detail, tc.detail)
			}
		})
	}
}

// TestBuildThresholdBoundaries sits one nanosecond on each side of every
// threshold the builder can be configured with: the reference cadence, the
// tamper window, the baseline window, the reference-set rule, and the spread
// heuristic. Each boundary uses the configured value, not just the default.
func TestBuildThresholdBoundaries(t *testing.T) {
	t.Parallel()

	now := base()

	tests := []struct {
		name    string
		mutate  func(*edgeStore)
		options func(*verdict.Builder)
		want    verdict.Verdict
	}{
		// Reference cadence: 3 * interval is allowed, one nanosecond more is
		// STALE. A custom interval must be honoured, not the default.
		{
			name: "probe exactly three custom intervals late is not stale",
			mutate: func(src *edgeStore) {
				src.last = now.Add(-60 * time.Second)
			},
			options: func(b *verdict.Builder) { b.ReferenceInterval = 20 * time.Second },
			want:    verdict.OK,
		},
		{
			name: "probe one nanosecond beyond three custom intervals is stale",
			mutate: func(src *edgeStore) {
				src.last = now.Add(-60*time.Second - time.Nanosecond)
			},
			options: func(b *verdict.Builder) { b.ReferenceInterval = 20 * time.Second },
			want:    verdict.Stale,
		},
		// Tamper window: exactly at the window is still a tamper.
		{
			name: "tamper exactly at a custom window boundary",
			mutate: func(src *edgeStore) {
				src.tampers = []store.DNSDivergenceRecord{{TS: now.Add(-10 * time.Minute), Verdict: "TAMPER"}}
			},
			options: func(b *verdict.Builder) { b.TamperWindow = 10 * time.Minute },
			want:    verdict.Tamper,
		},
		{
			name: "tamper one nanosecond beyond a custom window is ignored",
			mutate: func(src *edgeStore) {
				src.tampers = []store.DNSDivergenceRecord{{TS: now.Add(-10*time.Minute - time.Nanosecond), Verdict: "TAMPER"}}
			},
			options: func(b *verdict.Builder) { b.TamperWindow = 10 * time.Minute },
			want:    verdict.OK,
		},
		// Baseline window: one sample short is LEARNING, the target is OK.
		{
			name: "one sample short of a custom baseline window is learning",
			mutate: func(src *edgeStore) {
				src.history = make([]float64, 4)
			},
			options: func(b *verdict.Builder) { b.BaselineWindow = 5 },
			want:    verdict.Learning,
		},
		{
			name: "exactly a custom baseline window is ok",
			mutate: func(src *edgeStore) {
				src.history = make([]float64, 5)
			},
			options: func(b *verdict.Builder) { b.BaselineWindow = 5 },
			want:    verdict.OK,
		},
		// Reference-set rule: at least three references with at least two
		// failing (DOWN or UNKNOWN) is LOCAL; one short of either is not.
		{
			name: "three references with two unknowns are a local path",
			mutate: func(src *edgeStore) {
				src.reference = map[state.State]int{state.Up: 1, state.Unknown: 2}
			},
			want: verdict.Local,
		},
		{
			name: "three references with one failure is not a local path",
			mutate: func(src *edgeStore) {
				src.reference = map[state.State]int{state.Up: 2, state.Down: 1}
			},
			want: verdict.OK,
		},
		{
			name: "two failing references out of two is too small a set",
			mutate: func(src *edgeStore) {
				src.reference = map[state.State]int{state.Down: 2}
			},
			want: verdict.OK,
		},
		{
			name: "four references with two failures is a local path",
			mutate: func(src *edgeStore) {
				src.reference = map[state.State]int{state.Up: 2, state.Down: 2}
			},
			want: verdict.Local,
		},
		// Spread heuristic: five sectors and ten ASNs at once, one short of
		// either is not.
		{
			name: "four sectors and ten ASNs is not the spread heuristic",
			mutate: func(src *edgeStore) {
				src.sectors, src.asns = 4, 10
			},
			want: verdict.OK,
		},
		{
			name: "five sectors and nine ASNs is not the spread heuristic",
			mutate: func(src *edgeStore) {
				src.sectors, src.asns = 5, 9
			},
			want: verdict.OK,
		},
		{
			name: "five sectors and ten ASNs is the spread heuristic",
			mutate: func(src *edgeStore) {
				src.sectors, src.asns = 5, 10
			},
			want: verdict.Local,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := healthyEdgeStore(now)
			tc.mutate(src)
			got := buildEdge(src, now, tc.options)
			if got.Verdict != tc.want {
				t.Fatalf("verdict = %s (%s), want %s", got.Verdict, got.Detail, tc.want)
			}
		})
	}
}

// TestBuildCountsAnyConfirmedStateAsProbed pins the STARTING boundary from the
// other side: a process inside its first interval that has confirmed even one
// target is no longer a skeleton, so it must be STALE about the missing probe
// cycle rather than STARTING.
func TestBuildCountsAnyConfirmedStateAsProbed(t *testing.T) {
	t.Parallel()

	now := base()

	src := &edgeStore{counts: map[state.State]int{state.Down: 1}}
	got := buildEdge(src, now, func(b *verdict.Builder) {
		b.StartedAt = now.Add(-time.Second)
	})
	if got.Verdict != verdict.Stale {
		t.Fatalf("verdict = %s (%s), want STALE with one confirmed target and no probe", got.Verdict, got.Detail)
	}
}

// TestBuildNilStoreReadsAreAbsentSignals checks the zero-value builder shape:
// no clock injected means the wall clock, no vantage, no thresholds. It must
// not panic and must not claim health; with a zero StartedAt the wall clock is
// far past one interval, so the honest answer is STALE.
func TestBuildNilStoreReadsAreAbsentSignals(t *testing.T) {
	t.Parallel()

	got := (&verdict.Builder{Store: &edgeStore{}}).Build(context.Background())
	if got.Verdict != verdict.Stale {
		t.Fatalf("verdict = %s (%s), want STALE for an unconfigured builder", got.Verdict, got.Detail)
	}
}
