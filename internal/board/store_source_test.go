package board_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestStoreSourceReadsTheBoard(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if err := st.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertTarget(ctx, store.Target{
		ID: "t1", Host: "chase.com", Port: 443, Probe: "http",
		Name: "Chase", Class: "service", Sector: "financial/banking", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertTarget(ctx, store.Target{
		ID: "t2", Host: "united.com", Port: 443, Probe: "http",
		Name: "United", Class: "service", Sector: "airline", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	if err := st.Record(ctx, []store.Probe{{
		TargetID: "t1", VantageID: "local", TS: now,
		State: state.Up, Stage: "http", Confidence: "high",
	}}); err != nil {
		t.Fatal(err)
	}

	src := &board.StoreSource{Store: st, Vantage: "local", Changes: board.NewBroadcast()}
	targets, err := src.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 {
		t.Fatalf("targets = %d, want 2", len(targets))
	}

	byID := map[string]board.Target{}
	for _, tg := range targets {
		byID[tg.ID] = tg
	}
	if byID["t1"].State != state.Up {
		t.Errorf("t1 state = %s", byID["t1"].State)
	}
	if byID["t1"].Sector != "financial/banking" {
		t.Errorf("sector = %q", byID["t1"].Sector)
	}
	// Never-probed targets are visible and UNKNOWN, not missing: a missing tile
	// is indistinguishable from a deleted target.
	if byID["t2"].State != state.Unknown {
		t.Errorf("t2 state = %s, want unknown", byID["t2"].State)
	}

	one, ok, err := src.LookupTarget(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || one.State != state.Up || one.Sector != "financial/banking" {
		t.Fatalf("LookupTarget(t1) = (%+v, %v), want the probed target", one, ok)
	}
	// A point lookup must carry the same last-up instant the board snapshot
	// does, because detail and incident pages no longer read the whole fleet.
	if one.LastUp.IsZero() || !one.LastUp.Equal(byID["t1"].LastUp) {
		t.Fatalf("LookupTarget last up = %v, snapshot = %v", one.LastUp, byID["t1"].LastUp)
	}
	if _, ok, err := src.LookupTarget(ctx, "nope"); err != nil || ok {
		t.Fatalf("LookupTarget(nope) = (_, %v, %v), want (false, nil)", ok, err)
	}
}

func TestStoreSourceReadsMeasurabilityFromItsVantage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "board-measurability.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if err := st.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureVantage(ctx, "tor-us", "socks5", "corroboration"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertTarget(ctx, store.Target{
		ID: "wall", Host: "wall.example", Port: 443, Probe: "http",
		Name: "Wall", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	if err := st.Record(ctx, []store.Probe{
		{TargetID: "wall", VantageID: "local", TS: now, State: state.Up, Stage: "http", Confidence: "high"},
		{TargetID: "wall", VantageID: "tor-us", TS: now, State: state.Unmeasurable, Stage: "http", Confidence: "high"},
	}); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.ExecContext(ctx, `
		UPDATE target_state SET measurability = 'unmeasurable'
		WHERE target_id = 'wall' AND vantage_id = 'tor-us'`); err != nil {
		t.Fatal(err)
	}

	local, err := (&board.StoreSource{Store: st, Vantage: "local"}).Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(local) != 1 || local[0].Measurability != "ok" {
		t.Fatalf("local board = %+v, want the Tor-only wall measurable", local)
	}
	tor, err := (&board.StoreSource{Store: st, Vantage: "tor-us"}).Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tor) != 1 || tor[0].Measurability != "unmeasurable" {
		t.Fatalf("tor board = %+v, want the Tor wall unmeasurable", tor)
	}
}

func TestStoreSourceStateSnapshot(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "board-state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if err := st.EnsureVantage(ctx, "local", "direct", "primary"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertTarget(ctx, store.Target{
		ID: "t1", Host: "chase.com", Port: 443, Probe: "http",
		Name: "Chase", Class: "service", Sector: "financial/banking", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertTarget(ctx, store.Target{
		ID: "t2", Host: "united.com", Port: 443, Probe: "http",
		Name: "United", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	if err := st.Record(ctx, []store.Probe{{
		TargetID: "t1", VantageID: "local", TS: now,
		State: state.Up, Stage: "http", Confidence: "high",
	}}); err != nil {
		t.Fatal(err)
	}

	rows, err := (&board.StoreSource{Store: st, Vantage: "local"}).StateSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]board.StateTarget, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	if len(byID) != 2 {
		t.Fatalf("state rows = %d, want 2", len(byID))
	}
	if got := byID["t1"]; got.State != state.Up || !got.Probed || got.LastUp.IsZero() || got.Since.IsZero() {
		t.Errorf("t1 = %+v, want the probed up state", got)
	}
	// A target that has never been probed stays visible as UNKNOWN, so the live
	// stream still announces it when its first observation lands.
	if got := byID["t2"]; got.State != state.Unknown || got.Probed {
		t.Errorf("t2 = %+v, want unknown and unprobed", got)
	}
}

func TestStateTargetQuarantined(t *testing.T) {
	t.Parallel()

	if !(board.StateTarget{State: state.Down, Probed: true}).Quarantined() {
		t.Error("a probed DOWN target with no up observation should be quarantined")
	}
	if (board.StateTarget{State: state.Down, Probed: true, LastUp: time.Now()}).Quarantined() {
		t.Error("a target observed up should not be quarantined")
	}
	if (board.StateTarget{State: state.Down}).Quarantined() {
		t.Error("an unprobed target should not be quarantined")
	}
	if (board.StateTarget{State: state.Up, Probed: true}).Quarantined() {
		t.Error("an UP target should not be quarantined")
	}
}

func TestStoreSourceClosedReturnsError(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "closed.db"))
	if err != nil {
		t.Fatal(err)
	}
	src := &board.StoreSource{Store: st, Vantage: "local"}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := src.Snapshot(ctx); err == nil {
		t.Fatal("a closed store should surface an error, not an empty board")
	}
	if _, _, err := src.LookupTarget(ctx, "t1"); err == nil {
		t.Fatal("a closed store should surface an error, not a missing target")
	}
	if _, err := src.StateSnapshot(ctx); err == nil {
		t.Fatal("a closed store should surface an error, not an empty state list")
	}
}

func TestStoreSourceWithoutBroadcastStillSubscribes(t *testing.T) {
	t.Parallel()

	src := &board.StoreSource{}
	ch, cancel := src.Subscribe()
	if ch == nil {
		t.Fatal("Subscribe returned a nil channel")
	}
	cancel()
	if _, ok := <-ch; ok {
		t.Fatal("channel should be closed by cancel")
	}
}

func TestStoreSourceSubscribeDelegatesToBroadcast(t *testing.T) {
	t.Parallel()

	b := board.NewBroadcast()
	src := &board.StoreSource{Changes: b}

	ch, cancel := src.Subscribe()
	if ch == nil {
		t.Fatal("Subscribe returned a nil channel")
	}

	b.Notify()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("StoreSource did not forward the broadcast notification")
	}

	cancel()
	if _, ok := <-ch; ok {
		t.Fatal("channel should be closed after cancel")
	}
	b.Notify() // must not panic on a closed subscriber
	cancel()   // idempotent
}

func TestBroadcastCoalescesAndCancels(t *testing.T) {
	t.Parallel()

	b := board.NewBroadcast()
	ch, cancel := b.Subscribe()

	b.Notify()
	b.Notify() // coalesced into the same pending signal

	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("no notification")
	}

	cancel()
	if _, ok := <-ch; ok {
		t.Fatal("channel should be closed after cancel")
	}
	b.Notify() // must not panic on a closed subscriber
	cancel()   // idempotent
}
