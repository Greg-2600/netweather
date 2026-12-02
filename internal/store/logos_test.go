package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

func TestTargetLogoCachesSuccessAndFailure(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	seed(t, s)
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	if _, ok, err := s.TargetLogo(ctx, "t1"); err != nil || ok {
		t.Fatalf("empty cache = ok %v, err %v", ok, err)
	}

	success := store.TargetLogo{
		TargetID:    "t1",
		Status:      "ok",
		ContentType: "image/png",
		Bytes:       []byte{0x89, 'P', 'N', 'G'},
		FetchedAt:   now,
		NextFetchAt: now.Add(30 * 24 * time.Hour),
	}
	if err := s.SaveTargetLogo(ctx, success); err != nil {
		t.Fatal(err)
	}

	got, ok, err := s.TargetLogo(ctx, "t1")
	if err != nil || !ok {
		t.Fatalf("read = ok %v, err %v", ok, err)
	}
	if got.Status != "ok" || got.ContentType != "image/png" ||
		string(got.Bytes) != string(success.Bytes) {
		t.Fatalf("stored logo = %+v", got)
	}
	ct, data, ok, err := s.CachedLogo(ctx, "t1")
	if err != nil || !ok || ct != "image/png" || string(data) != string(success.Bytes) {
		t.Fatalf("cached logo = %q %q %v %v", ct, data, ok, err)
	}

	failure := store.TargetLogo{
		TargetID:    "t1",
		Status:      "bad_type",
		FetchedAt:   now.Add(time.Hour),
		NextFetchAt: now.Add(7 * 24 * time.Hour),
	}
	if err := s.SaveTargetLogo(ctx, failure); err != nil {
		t.Fatal(err)
	}
	got, ok, err = s.TargetLogo(ctx, "t1")
	if err != nil || !ok {
		t.Fatalf("failure read = ok %v, err %v", ok, err)
	}
	if got.Status != "bad_type" || got.ContentType != "" || len(got.Bytes) != 0 {
		t.Fatalf("failure row kept image data: %+v", got)
	}
	if _, _, ok, err := s.CachedLogo(ctx, "t1"); err != nil || ok {
		t.Fatalf("negative cache served as an image: ok %v, err %v", ok, err)
	}
}

func TestTargetsNeedingLogoSelectsOnlyDueHTTPTargets(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	targets := []store.Target{
		{ID: "http-due", Host: "due.example", Port: 443, Probe: "http", Name: "Due", Class: "service", Tier: 2, IntervalS: 300},
		{ID: "http-fresh", Host: "fresh.example", Port: 443, Probe: "http", Name: "Fresh", Class: "service", Tier: 2, IntervalS: 300},
		{ID: "http-country", Host: "uk", Port: 443, Probe: "http", Name: "Anchor", Class: "country", Tier: 1, IntervalS: 300},
		{ID: "http-network", Host: "net.example", Port: 443, Probe: "http", Name: "Network", Class: "network", Tier: 1, IntervalS: 300},
		{ID: "tls", Host: "tls.example", Port: 443, Probe: "tls", Name: "TLS", Class: "service", Tier: 2, IntervalS: 300},
	}
	for _, target := range targets {
		if err := s.UpsertTarget(ctx, target); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveTargetLogo(ctx, store.TargetLogo{
		TargetID:    "http-fresh",
		Status:      "ok",
		ContentType: "image/png",
		Bytes:       []byte{0x89, 'P', 'N', 'G'},
		FetchedAt:   now,
		NextFetchAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(ctx, store.Target{ID: "http-disabled", Host: "off.example", Port: 443, Probe: "http", Name: "Off", Class: "service", Tier: 2, IntervalS: 300}); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableTarget(ctx, "http-disabled"); err != nil {
		t.Fatal(err)
	}

	due, err := s.TargetsNeedingLogo(ctx, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != "http-due" {
		t.Fatalf("due = %+v, want only http-due", due)
	}

	// A fresh success row is not asked again before its next_fetch_at.
	due, err = s.TargetsNeedingLogo(ctx, now.Add(30*time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != "http-due" {
		t.Fatalf("fresh cache was fetched early: %+v", due)
	}

	// Once the refresh time passes it becomes due again.
	due, err = s.TargetsNeedingLogo(ctx, now.Add(2*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, target := range due {
		if target.ID == "http-fresh" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expired cache is not due: %+v", due)
	}
}
