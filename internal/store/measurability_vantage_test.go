package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func recordMeasurability(t *testing.T, s *store.Store, targetID, vantageID string, at time.Time, st state.State, n int) {
	t.Helper()

	probes := make([]store.Probe, 0, n)
	for i := 0; i < n; i++ {
		probes = append(probes, store.Probe{
			TargetID: targetID, VantageID: vantageID, TS: at,
			State: st, Stage: "http", Confidence: "high",
			Detail: "challenge: wall",
		})
	}
	if err := s.Record(context.Background(), probes); err != nil {
		t.Fatal(err)
	}
}

func wantMeasurability(t *testing.T, s *store.Store, targetID string) map[string]store.VantageMeasurability {
	t.Helper()

	rows, err := s.VantageMeasurability(context.Background(), targetID)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]store.VantageMeasurability, len(rows))
	for _, row := range rows {
		out[row.VantageID] = row
	}
	return out
}

func targetAliasMeasurability(t *testing.T, s *store.Store, vantageID, targetID string) string {
	t.Helper()

	rows, err := s.TargetsWithState(context.Background(), vantageID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == targetID {
			return row.Measurability
		}
	}
	t.Fatalf("target %s not found", targetID)
	return ""
}

func TestRefreshMeasurabilityMarksLocalTargetStateAndAlias(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "wall", Host: "wall.example", Port: 443, Probe: "http",
		Name: "Wall", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	recordMeasurability(t, s, "wall", "local", now, state.Blocked, 9)
	recordMeasurability(t, s, "wall", "local", now, state.Up, 1)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Up, 10)

	change, err := s.RefreshMeasurability(ctx, "local", now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 1 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want one marked", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["local"].Measurability != "unmeasurable" {
		t.Fatalf("local measurability = %q, want unmeasurable", got["local"].Measurability)
	}
	if got["tor-us"].Measurability != "ok" {
		t.Errorf("tor-us measurability = %q, want ok", got["tor-us"].Measurability)
	}
	if !strings.Contains(got["local"].Reason, "blocked share 0.90 from local over 7d") {
		t.Errorf("local reason = %q", got["local"].Reason)
	}
	if !got["local"].At.Equal(now) {
		t.Errorf("local measurability_at = %v, want %v", got["local"].At, now)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "unmeasurable" {
		t.Errorf("target alias = %q, want unmeasurable", alias)
	}
}

func TestRefreshMeasurabilityNonPrimaryDoesNotChangeAlias(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "wall", Host: "wall.example", Port: 443, Probe: "http",
		Name: "Wall", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	recordMeasurability(t, s, "wall", "local", now, state.Up, 10)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Blocked, 10)

	change, err := s.RefreshMeasurability(ctx, "tor-us", now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 1 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want one marked", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["tor-us"].Measurability != "unmeasurable" {
		t.Fatalf("tor-us measurability = %q, want unmeasurable", got["tor-us"].Measurability)
	}
	if got["local"].Measurability != "ok" {
		t.Errorf("local measurability = %q, want ok", got["local"].Measurability)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "ok" {
		t.Errorf("target alias = %q, want ok", alias)
	}
}

func TestRefreshMeasurabilityLiftedWallOnlyClearsThatVantage(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "wall", Host: "wall.example", Port: 443, Probe: "http",
		Name: "Wall", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	recordMeasurability(t, s, "wall", "local", now, state.Blocked, 10)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Blocked, 10)
	if _, err := s.RefreshMeasurability(ctx, "local", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RefreshMeasurability(ctx, "tor-us", now); err != nil {
		t.Fatal(err)
	}

	// The wall lifts at the Tor vantage only.
	recordMeasurability(t, s, "wall", "tor-us", now, state.Up, 10)
	change, err := s.RefreshMeasurability(ctx, "tor-us", now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Cleared != 1 || change.Marked != 0 {
		t.Fatalf("change = %+v, want one cleared", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["tor-us"].Measurability != "ok" {
		t.Errorf("tor-us measurability = %q, want ok", got["tor-us"].Measurability)
	}
	if got["local"].Measurability != "unmeasurable" {
		t.Errorf("local measurability = %q, want unmeasurable", got["local"].Measurability)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "unmeasurable" {
		t.Errorf("target alias = %q, want unmeasurable", alias)
	}
}

func recordMeasurabilityClass(t *testing.T, s *store.Store, targetID, vantageID string, at time.Time, st state.State, class, stage string, n int) {
	t.Helper()

	probes := make([]store.Probe, 0, n)
	for i := 0; i < n; i++ {
		detail := "challenge: wall"
		if class != "" {
			detail = class + ": timeout"
		}
		probes = append(probes, store.Probe{
			TargetID: targetID, VantageID: vantageID, TS: at,
			State: st, Stage: stage, ErrorClass: class, Confidence: "high",
			Detail: detail,
		})
	}
	if err := s.Record(context.Background(), probes); err != nil {
		t.Fatal(err)
	}
}

func measurabilityFixture(t *testing.T) *store.Store {
	t.Helper()

	s, _ := openTest(t)
	ctx := context.Background()
	if err := s.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "wall", Host: "wall.example", Port: 443, Probe: "http",
		Name: "Wall", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRefreshMeasurabilityCorroborationTorWallLeavesLocalUp(t *testing.T) {
	t.Parallel()

	s := measurabilityFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	recordMeasurability(t, s, "wall", "local", now, state.UpReachability, 10)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Blocked, 9)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Up, 1)

	change, err := s.RefreshAllMeasurability(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 1 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want one marked", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["tor-us"].Measurability != "unmeasurable" {
		t.Fatalf("tor-us measurability = %q, want unmeasurable", got["tor-us"].Measurability)
	}
	if got["local"].Measurability != "ok" {
		t.Errorf("local measurability = %q, want ok", got["local"].Measurability)
	}
	if !strings.Contains(got["tor-us"].Reason, "blocked share 0.90 from tor-us over 7d while local is up") {
		t.Errorf("tor-us reason = %q", got["tor-us"].Reason)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "ok" {
		t.Errorf("target alias = %q, want ok", alias)
	}
}

func TestRefreshMeasurabilityCorroborationTorTimeoutLeavesLocalUp(t *testing.T) {
	t.Parallel()

	s := measurabilityFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	recordMeasurability(t, s, "wall", "local", now, state.Up, 10)
	recordMeasurabilityClass(t, s, "wall", "tor-us", now, state.Down, "http_timeout", "http", 10)

	change, err := s.RefreshAllMeasurability(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 1 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want one marked", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["tor-us"].Measurability != "unmeasurable" {
		t.Fatalf("tor-us measurability = %q, want unmeasurable", got["tor-us"].Measurability)
	}
	if got["local"].Measurability != "ok" {
		t.Errorf("local measurability = %q, want ok", got["local"].Measurability)
	}
	if !strings.Contains(got["tor-us"].Reason, "timeout share 1.00 from tor-us while local is up") {
		t.Errorf("tor-us reason = %q", got["tor-us"].Reason)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "ok" {
		t.Errorf("target alias = %q, want ok", alias)
	}
}

func TestRefreshMeasurabilityPrimaryTimeoutBelowMinSamplesStaysMeasurable(t *testing.T) {
	t.Parallel()

	s := measurabilityFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	recordMeasurabilityClass(t, s, "wall", "local", now, state.Down, "http_timeout", "http", 9)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Up, 10)

	change, err := s.RefreshAllMeasurability(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 0 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want none", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["local"].Measurability != "ok" {
		t.Errorf("local measurability = %q, want ok", got["local"].Measurability)
	}
	if got["tor-us"].Measurability != "ok" {
		t.Errorf("tor-us measurability = %q, want ok", got["tor-us"].Measurability)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "ok" {
		t.Errorf("target alias = %q, want ok", alias)
	}
}

func TestRefreshMeasurabilityPrimaryTimeoutOutsideWindowStaysMeasurable(t *testing.T) {
	t.Parallel()

	s := measurabilityFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	old := now.Add(-8 * 24 * time.Hour)

	recordMeasurabilityClass(t, s, "wall", "local", old, state.Down, "http_timeout", "http", 10)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Up, 10)

	change, err := s.RefreshAllMeasurability(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 0 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want none", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["local"].Measurability != "ok" {
		t.Errorf("local measurability = %q, want ok", got["local"].Measurability)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "ok" {
		t.Errorf("target alias = %q, want ok", alias)
	}
}

func TestRefreshMeasurabilityPrimaryStallMarksLocalAndAlias(t *testing.T) {
	t.Parallel()

	s := measurabilityFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	recordMeasurabilityClass(t, s, "wall", "local", now, state.Down, "http_timeout", "http", 10)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Up, 10)

	change, err := s.RefreshAllMeasurability(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 1 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want one marked", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["local"].Measurability != "unmeasurable" {
		t.Fatalf("local measurability = %q, want unmeasurable", got["local"].Measurability)
	}
	if got["tor-us"].Measurability != "ok" {
		t.Errorf("tor-us measurability = %q, want ok", got["tor-us"].Measurability)
	}
	if !strings.Contains(got["local"].Reason, "timeout share 1.00 from local while tor-us is up") {
		t.Errorf("local reason = %q", got["local"].Reason)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "unmeasurable" {
		t.Errorf("target alias = %q, want unmeasurable", alias)
	}
}

func TestRefreshMeasurabilityPrimaryConnectTimeoutStaysMeasurable(t *testing.T) {
	t.Parallel()

	s := measurabilityFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	recordMeasurabilityClass(t, s, "wall", "local", now, state.Down, "tcp_timeout", "tcp", 20)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Up, 10)

	change, err := s.RefreshAllMeasurability(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 0 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want none", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["local"].Measurability != "ok" {
		t.Errorf("local measurability = %q, want ok", got["local"].Measurability)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "ok" {
		t.Errorf("target alias = %q, want ok", alias)
	}
}

func TestRefreshMeasurabilityLiftedTimeoutOnlyClearsThatVantage(t *testing.T) {
	t.Parallel()

	s := measurabilityFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	recordMeasurability(t, s, "wall", "local", now, state.Up, 10)
	recordMeasurabilityClass(t, s, "wall", "tor-us", now, state.Down, "http_timeout", "http", 10)
	if _, err := s.RefreshAllMeasurability(ctx, now); err != nil {
		t.Fatal(err)
	}

	// The timeout share falls as the path recovers at the Tor vantage only.
	recordMeasurability(t, s, "wall", "tor-us", now, state.Up, 10)
	change, err := s.RefreshAllMeasurability(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Cleared != 1 || change.Marked != 0 {
		t.Fatalf("change = %+v, want one cleared", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["tor-us"].Measurability != "ok" {
		t.Errorf("tor-us measurability = %q, want ok", got["tor-us"].Measurability)
	}
	if got["local"].Measurability != "ok" {
		t.Errorf("local measurability = %q, want ok", got["local"].Measurability)
	}
	if alias := targetAliasMeasurability(t, s, "local", "wall"); alias != "ok" {
		t.Errorf("target alias = %q, want ok", alias)
	}
}

func TestRefreshAllMeasurabilityVisitsEveryEnabledVantage(t *testing.T) {
	t.Parallel()

	s := measurabilityFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	recordMeasurability(t, s, "wall", "local", now, state.Blocked, 10)
	recordMeasurability(t, s, "wall", "tor-us", now, state.Blocked, 10)

	change, err := s.RefreshAllMeasurability(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if change.Marked != 2 || change.Cleared != 0 {
		t.Fatalf("change = %+v, want both vantages marked", change)
	}

	got := wantMeasurability(t, s, "wall")
	if got["local"].Measurability != "unmeasurable" {
		t.Errorf("local measurability = %q, want unmeasurable", got["local"].Measurability)
	}
	if got["tor-us"].Measurability != "unmeasurable" {
		t.Errorf("tor-us measurability = %q, want unmeasurable", got["tor-us"].Measurability)
	}
}
