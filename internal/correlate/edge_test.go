package correlate_test

import (
	"math"
	"testing"

	"github.com/Greg-2600/netweather/internal/correlate"
)

// Edge cases the main suite and recount_test.go leave open: empty and
// single-entry inputs, clusters with no failures, duplicate observations, the
// exact gate boundaries through the full pipeline, negative ASN values, and
// the value tie-break. Everything here is offline and deterministic.

func TestRankEmptyAndSingleEntryInputs(t *testing.T) {
	t.Parallel()

	// An empty, non-nil slice behaves like nil.
	if got := correlate.Rank([]correlate.Observation{}); len(got) != 0 {
		t.Fatalf("Rank(empty) = %v, want no candidates", got)
	}
	if _, ok := correlate.Winner([]correlate.Observation{}); ok {
		t.Fatal("no observations cannot produce a winner")
	}

	// A single failing observation is still ranked (the cluster has a
	// failure) but cannot clear the three-failure gate.
	single := []correlate.Observation{{CDN: "akamai", Failing: true}}
	ranked := correlate.Rank(single)
	if len(ranked) != 1 || ranked[0].Failing != 1 || ranked[0].Total != 1 {
		t.Fatalf("Rank(single) = %+v, want one 1-of-1 candidate", ranked)
	}
	if ranked[0].Passes() {
		t.Fatal("a single failure must not pass the gates")
	}
	if _, ok := correlate.Winner(single); ok {
		t.Fatal("a single failure must not produce a winner")
	}
}

func TestClusterWithNoFailuresIsNotRanked(t *testing.T) {
	t.Parallel()

	// Healthy clusters are the denominator only: they must not appear in the
	// output at all.
	observations := []correlate.Observation{
		{CDN: "akamai", Failing: false},
		{CDN: "akamai", Failing: false},
		{CDN: "akamai", Failing: false},
		{Sector: "airline", Failing: false},
	}
	if got := correlate.Rank(observations); len(got) != 0 {
		t.Fatalf("Rank(all healthy) = %+v, want no candidates", got)
	}
	if _, ok := correlate.Winner(observations); ok {
		t.Fatal("healthy observations cannot produce a winner")
	}
}

func TestGateBoundariesThroughThePipeline(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		failing    int
		healthy    int
		wantWinner bool
	}{
		{name: "exactly at both gates (3 of 5)", failing: 3, healthy: 2, wantWinner: true},
		{name: "all failing but only three (3 of 3)", failing: 3, healthy: 0, wantWinner: true},
		{name: "share just under 0.60 (3 of 6)", failing: 3, healthy: 3, wantWinner: false},
		{name: "share 1.0 but two failures short of the gate", failing: 2, healthy: 0, wantWinner: false},
		{name: "one below the failure gate (2 of 3)", failing: 2, healthy: 1, wantWinner: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var observations []correlate.Observation
			for i := 0; i < tc.failing; i++ {
				observations = append(observations, correlate.Observation{CDN: "akamai", Failing: true})
			}
			for i := 0; i < tc.healthy; i++ {
				observations = append(observations, correlate.Observation{CDN: "akamai", Failing: false})
			}

			winner, ok := correlate.Winner(observations)
			if ok != tc.wantWinner {
				t.Fatalf("Winner(%d of %d) ok = %v, want %v (winner %+v)",
					tc.failing, tc.failing+tc.healthy, ok, tc.wantWinner, winner)
			}
			if !ok {
				return
			}

			total := tc.failing + tc.healthy
			if winner.Failing != tc.failing || winner.Total != total {
				t.Fatalf("winner = %+v, want %d/%d", winner, tc.failing, total)
			}
			share := float64(tc.failing) / float64(total)
			if math.Abs(winner.Share-share) > 1e-9 {
				t.Fatalf("share = %v, want %v", winner.Share, share)
			}
			if want := share * math.Log(1+float64(tc.failing)); math.Abs(winner.Score-want) > 1e-9 {
				t.Fatalf("score = %v, want %v", winner.Score, want)
			}
		})
	}
}

func TestDuplicateObservationsAggregateIntoOneCluster(t *testing.T) {
	t.Parallel()

	// Repeated observations count per observation: three identical entries
	// form one 3-of-3 cluster, not three 1-of-1 clusters.
	observations := []correlate.Observation{
		{TargetID: "same", CDN: "akamai", Failing: true},
		{TargetID: "same", CDN: "akamai", Failing: true},
		{TargetID: "same", CDN: "akamai", Failing: true},
	}

	ranked := correlate.Rank(observations)
	if len(ranked) != 1 {
		t.Fatalf("ranked = %+v, want one candidate", ranked)
	}
	c := ranked[0]
	if c.Dimension != correlate.CDN || c.Value != "akamai" || c.Failing != 3 || c.Total != 3 {
		t.Fatalf("candidate = %+v, want cdn=akamai 3/3", c)
	}
	if math.Abs(c.Share-1.0) > 1e-9 {
		t.Fatalf("share = %v, want 1", c.Share)
	}
	if want := math.Log(4); math.Abs(c.Score-want) > 1e-9 {
		t.Fatalf("score = %v, want ln(4) = %v", c.Score, want)
	}
}

func TestNegativeASNIsSkippedAndOneIsValid(t *testing.T) {
	t.Parallel()

	// Negative ASNs are invalid input and must be skipped like zero.
	observations := []correlate.Observation{
		{ASN: -1, Failing: true},
		{ASN: -1, Failing: true},
		{ASN: -1, Failing: true},
		{ASN: -64500, Failing: true},
	}
	if got := correlate.Rank(observations); len(got) != 0 {
		t.Fatalf("negative ASNs must be skipped: %+v", got)
	}

	// ASN 1 is the smallest valid value and must be formatted.
	ranked := correlate.Rank([]correlate.Observation{{ASN: 1, Failing: true}})
	if len(ranked) != 1 || ranked[0].Value != "1" {
		t.Fatalf("ranked = %+v, want value \"1\"", ranked)
	}
}

func TestValueBreaksScoreTies(t *testing.T) {
	t.Parallel()

	// Two CDN values with identical counts produce identical scores; the
	// value must break the tie so the order is deterministic.
	observations := []correlate.Observation{
		{CDN: "zzz", Failing: true},
		{CDN: "zzz", Failing: true},
		{CDN: "zzz", Failing: true},
		{CDN: "aaa", Failing: true},
		{CDN: "aaa", Failing: true},
		{CDN: "aaa", Failing: true},
	}

	ranked := correlate.Rank(observations)
	if len(ranked) != 2 {
		t.Fatalf("ranked = %+v, want two candidates", ranked)
	}
	if ranked[0].Score != ranked[1].Score {
		t.Fatalf("expected identical scores: %v vs %v", ranked[0].Score, ranked[1].Score)
	}
	if ranked[0].Value != "aaa" || ranked[1].Value != "zzz" {
		t.Fatalf("tie order = %q then %q, want aaa then zzz", ranked[0].Value, ranked[1].Value)
	}
}

func TestNoWinnerReturnsZeroCandidate(t *testing.T) {
	t.Parallel()

	observations := []correlate.Observation{
		{CDN: "akamai", Failing: true},
		{CDN: "akamai", Failing: true},
		{CDN: "akamai", Failing: false},
	}
	got, ok := correlate.Winner(observations)
	if ok {
		t.Fatalf("unexpected winner %+v", got)
	}
	if got != (correlate.Candidate{}) {
		t.Fatalf("no winner must return the zero Candidate, got %+v", got)
	}
}
