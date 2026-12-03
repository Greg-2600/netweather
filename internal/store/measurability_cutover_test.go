package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func cutoverFixture(t *testing.T, specs []struct {
	id        string
	local     state.State
	tor       state.State
	alias     string
	torWall   bool
	localWall bool
},
) (*store.Store, string) {
	t.Helper()

	s, path := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	var probes []store.Probe
	for _, spec := range specs {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: spec.id, Host: spec.id + ".example", Port: 443, Probe: "http",
			Name: spec.id, Class: "reference", Tier: 0, IntervalS: 30,
		}); err != nil {
			t.Fatal(err)
		}
		probes = append(probes,
			store.Probe{
				TargetID: spec.id, VantageID: "local", TS: now,
				State: spec.local, Stage: "http", Confidence: "high",
			},
			store.Probe{
				TargetID: spec.id, VantageID: "tor-us", TS: now,
				State: spec.tor, Stage: "http", Confidence: "high",
			},
		)
		if spec.localWall {
			setMeasurability(t, path, spec.id, "unmeasurable")
		}
		if spec.torWall {
			setVantageMeasurability(t, path, "tor-us", spec.id, "unmeasurable")
		}
		if spec.alias != "" {
			setAliasMeasurability(t, path, spec.id, spec.alias)
		}
	}
	if err := s.Record(ctx, probes); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func byID(t *testing.T, rows []store.TargetRow, id string) store.TargetRow {
	t.Helper()
	for _, row := range rows {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("target %s not found", id)
	return store.TargetRow{}
}

func TestMeasurabilityCutoverTorOnlyWall(t *testing.T) {
	t.Parallel()

	s, _ := cutoverFixture(t, []struct {
		id        string
		local     state.State
		tor       state.State
		alias     string
		torWall   bool
		localWall bool
	}{
		{id: "baseline", local: state.Up, tor: state.Up},
		{id: "tor-wall", local: state.Up, tor: state.Unmeasurable, torWall: true},
	})
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	local, err := s.TargetsWithState(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(t, local, "tor-wall"); got.Measurability != "ok" || got.State != state.Up {
		t.Fatalf("local board = %+v, want the Tor-only wall measurable and up", got)
	}

	tor, err := s.TargetsWithState(ctx, "tor-us")
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(t, tor, "tor-wall"); got.Measurability != "unmeasurable" {
		t.Fatalf("tor board measurability = %q, want unmeasurable", got.Measurability)
	}

	detailLocal, err := s.TargetByID(ctx, "local", "tor-wall")
	if err != nil {
		t.Fatal(err)
	}
	if detailLocal.Measurability != "ok" {
		t.Fatalf("local detail = %q, want ok", detailLocal.Measurability)
	}
	detailTor, err := s.TargetByID(ctx, "tor-us", "tor-wall")
	if err != nil {
		t.Fatal(err)
	}
	if detailTor.Measurability != "unmeasurable" {
		t.Fatalf("tor detail = %q, want unmeasurable", detailTor.Measurability)
	}

	localHealth, err := s.FleetHealth(ctx, "local", now)
	if err != nil {
		t.Fatal(err)
	}
	if localHealth.Total != 2 || localHealth.Unmeasurable != 0 || localHealth.Judged != 2 ||
		localHealth.Coverage != 1 {
		t.Fatalf("local fleet = %+v, want the Tor-only wall included", localHealth)
	}
	torHealth, err := s.FleetHealth(ctx, "tor-us", now)
	if err != nil {
		t.Fatal(err)
	}
	if torHealth.Total != 2 || torHealth.Unmeasurable != 1 || torHealth.Judged != 1 {
		t.Fatalf("tor fleet = %+v, want the Tor-only wall excluded", torHealth)
	}

	localCoverage, err := s.Coverage(ctx, "local", now)
	if err != nil {
		t.Fatal(err)
	}
	if localCoverage.Totals != (store.CoverageTotals{Total: 2, Measurable: 2}) {
		t.Fatalf("local coverage = %+v, want two measurable targets", localCoverage.Totals)
	}
	torCoverage, err := s.Coverage(ctx, "tor-us", now)
	if err != nil {
		t.Fatal(err)
	}
	if torCoverage.Totals != (store.CoverageTotals{Total: 2, Measurable: 1, Unmeasurable: 1}) {
		t.Fatalf("tor coverage = %+v, want one unmeasurable target", torCoverage.Totals)
	}

	localCounts, localJudgeable, err := s.ScopeStates(ctx, "local", "global", "")
	if err != nil {
		t.Fatal(err)
	}
	if localJudgeable != 2 || localCounts[state.Up] != 2 {
		t.Fatalf("local scope = %v judgeable=%d, want both targets", localCounts, localJudgeable)
	}
	torCounts, torJudgeable, err := s.ScopeStates(ctx, "tor-us", "global", "")
	if err != nil {
		t.Fatal(err)
	}
	if torJudgeable != 1 || torCounts[state.Up] != 1 {
		t.Fatalf("tor scope = %v judgeable=%d, want only the baseline", torCounts, torJudgeable)
	}

	localRefs, err := s.ReferenceStates(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if localRefs[state.Up] != 2 {
		t.Fatalf("local references = %v, want both targets", localRefs)
	}
	torRefs, err := s.ReferenceStates(ctx, "tor-us")
	if err != nil {
		t.Fatal(err)
	}
	if torRefs[state.Up] != 1 {
		t.Fatalf("tor references = %v, want only the baseline", torRefs)
	}

	if err := s.SnapshotCoverage(ctx, "local", now); err != nil {
		t.Fatal(err)
	}
	localPoint := coveragePoint(t, s)
	if localPoint.Total != 2 || localPoint.Measurable != 2 || localPoint.Unmeasurable != 0 {
		t.Fatalf("local snapshot = %+v, want the Tor-only wall counted", localPoint)
	}
	if err := s.SnapshotCoverage(ctx, "tor-us", now); err != nil {
		t.Fatal(err)
	}
	torPoint := coveragePoint(t, s)
	if torPoint.Total != 2 || torPoint.Measurable != 1 || torPoint.Unmeasurable != 1 {
		t.Fatalf("tor snapshot = %+v, want the Tor-only wall unmeasurable", torPoint)
	}

	localStats, err := s.FleetStats(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if localStats.Unmeasurable != 0 {
		t.Fatalf("local fleet stats = %+v, want no unmeasurable target", localStats)
	}
	torStats, err := s.FleetStats(ctx, "tor-us")
	if err != nil {
		t.Fatal(err)
	}
	if torStats.Unmeasurable != 1 {
		t.Fatalf("tor fleet stats = %+v, want one unmeasurable target", torStats)
	}
}

func TestMeasurabilityCutoverLocalOnlyWall(t *testing.T) {
	t.Parallel()

	s, _ := cutoverFixture(t, []struct {
		id        string
		local     state.State
		tor       state.State
		alias     string
		torWall   bool
		localWall bool
	}{
		{id: "baseline", local: state.Up, tor: state.Up},
		{id: "local-wall", local: state.Unmeasurable, tor: state.Up, localWall: true},
	})
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	local, err := s.TargetsWithState(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(t, local, "local-wall"); got.Measurability != "unmeasurable" {
		t.Fatalf("local board = %q, want unmeasurable", got.Measurability)
	}
	tor, err := s.TargetsWithState(ctx, "tor-us")
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(t, tor, "local-wall"); got.Measurability != "ok" {
		t.Fatalf("tor board = %q, want the local wall not to leak", got.Measurability)
	}

	localHealth, err := s.FleetHealth(ctx, "local", now)
	if err != nil {
		t.Fatal(err)
	}
	if localHealth.Total != 2 || localHealth.Unmeasurable != 1 || localHealth.Judged != 1 {
		t.Fatalf("local fleet = %+v, want the local wall excluded", localHealth)
	}
	torHealth, err := s.FleetHealth(ctx, "tor-us", now)
	if err != nil {
		t.Fatal(err)
	}
	if torHealth.Total != 2 || torHealth.Unmeasurable != 0 || torHealth.Judged != 2 {
		t.Fatalf("tor fleet = %+v, want the local wall not to leak", torHealth)
	}

	localCoverage, err := s.Coverage(ctx, "local", now)
	if err != nil {
		t.Fatal(err)
	}
	if localCoverage.Totals != (store.CoverageTotals{Total: 2, Measurable: 1, Unmeasurable: 1}) {
		t.Fatalf("local coverage = %+v, want one unmeasurable target", localCoverage.Totals)
	}
	torCoverage, err := s.Coverage(ctx, "tor-us", now)
	if err != nil {
		t.Fatal(err)
	}
	if torCoverage.Totals != (store.CoverageTotals{Total: 2, Measurable: 2}) {
		t.Fatalf("tor coverage = %+v, want the local wall not to leak", torCoverage.Totals)
	}

	localCounts, localJudgeable, err := s.ScopeStates(ctx, "local", "global", "")
	if err != nil {
		t.Fatal(err)
	}
	if localJudgeable != 1 || localCounts[state.Up] != 1 {
		t.Fatalf("local scope = %v judgeable=%d, want only the baseline", localCounts, localJudgeable)
	}
	torCounts, torJudgeable, err := s.ScopeStates(ctx, "tor-us", "global", "")
	if err != nil {
		t.Fatal(err)
	}
	if torJudgeable != 2 || torCounts[state.Up] != 2 {
		t.Fatalf("tor scope = %v judgeable=%d, want the local wall not to leak", torCounts, torJudgeable)
	}

	localRefs, err := s.ReferenceStates(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if localRefs[state.Up] != 1 {
		t.Fatalf("local references = %v, want only the baseline", localRefs)
	}
	torRefs, err := s.ReferenceStates(ctx, "tor-us")
	if err != nil {
		t.Fatal(err)
	}
	if torRefs[state.Up] != 2 {
		t.Fatalf("tor references = %v, want the local wall not to leak", torRefs)
	}

	localStats, err := s.FleetStats(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if localStats.Unmeasurable != 1 {
		t.Fatalf("local fleet stats = %+v, want the local wall counted", localStats)
	}
	torStats, err := s.FleetStats(ctx, "tor-us")
	if err != nil {
		t.Fatal(err)
	}
	if torStats.Unmeasurable != 0 {
		t.Fatalf("tor fleet stats = %+v, want the local wall not to leak", torStats)
	}
}

func TestMeasurabilityCutoverMissingVantageRowFallsBackToOK(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "legacy", Host: "legacy.example", Port: 443, Probe: "http",
		Name: "Legacy", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	// The primary alias and the local row say unmeasurable, but this vantage
	// has never probed the target, so there is no Tor row to read.
	setMeasurability(t, path, "legacy", "unmeasurable")
	setAliasMeasurability(t, path, "legacy", "unmeasurable")

	local, err := s.TargetsWithState(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(t, local, "legacy"); got.Measurability != "unmeasurable" {
		t.Fatalf("local measurability = %q, want the local row", got.Measurability)
	}
	tor, err := s.TargetsWithState(ctx, "tor-us")
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(t, tor, "legacy"); got.Measurability != "ok" {
		t.Fatalf("tor measurability = %q, want a missing row to default to ok", got.Measurability)
	}
}

func coveragePoint(t *testing.T, s *store.Store) store.CoveragePoint {
	t.Helper()
	points, err := s.CoverageHistory(context.Background(), "global", "", 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 1 {
		t.Fatalf("coverage history = %+v, want one point", points)
	}
	return points[0]
}
