package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Greg-2600/netweather/internal/store"
)

// TestShippedFleetAppliesOverAStoreFromBeforeTheTripcomRename pins the
// 1.0.30 startup crash. Before that release the shipped id svc-rbc named
// www.trip.com. The fleet now gives svc-rbc to www.rbc.com and puts Trip.com
// under svc-tripcom. The store holds a unique key on host, port, probe and
// query, and targets are upserted in file order, so svc-tripcom landed on the
// old svc-rbc row's host before that row was moved off it and every start of
// an existing database failed with a UNIQUE constraint error.
func TestShippedFleetAppliesOverAStoreFromBeforeTheTripcomRename(t *testing.T) {
	t.Setenv("NETWEATHER_CONFIG", "")
	t.Setenv("NETWEATHER_SEED", "")

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if err := st.UpsertTarget(ctx, store.Target{
		ID: "svc-rbc", Host: "www.trip.com", Port: 443, Probe: "http",
		Name: "Trip.com", Class: "service", Sector: "airline", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := loadTargets(ctx, st); err != nil {
		t.Fatalf("loadTargets over a pre-rename database: %v", err)
	}
	for id, host := range map[string]string{"svc-rbc": "www.rbc.com", "svc-tripcom": "www.trip.com"} {
		row, err := st.TargetByID(ctx, "local", id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if row.Host != host {
			t.Errorf("%s host = %q, want %q", id, row.Host, host)
		}
	}
}
