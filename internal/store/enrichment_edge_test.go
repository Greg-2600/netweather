package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// setTargetUpdatedAt writes a target's updated_at directly so queue ordering
// and cutoff boundaries are deterministic without sleeping for real time.
func setTargetUpdatedAt(t *testing.T, path, id string, ms int64) {
	t.Helper()

	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()

	if _, err := raw.ExecContext(context.Background(),
		`UPDATE target SET updated_at = ? WHERE id = ?`, ms, id); err != nil {
		t.Fatalf("set updated_at for %s: %v", id, err)
	}
}

// rawEnrichmentColumns reads the learned columns exactly as stored, so a test
// can tell SQL NULL ("not learned") apart from an empty string ("empty is a
// fact"), which the COALESCE-ing board queries deliberately blur.
func rawEnrichmentColumns(t *testing.T, path, id string) (asn sql.NullInt64, prefix, cdn, asCountry, asName, ixNames sql.NullString) {
	t.Helper()

	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()

	err = raw.QueryRowContext(context.Background(), `
		SELECT asn, prefix, cdn, as_country, as_name, ix_names
		FROM target WHERE id = ?`, id).
		Scan(&asn, &prefix, &cdn, &asCountry, &asName, &ixNames)
	if err != nil {
		t.Fatalf("read enrichment columns for %s: %v", id, err)
	}
	return asn, prefix, cdn, asCountry, asName, ixNames
}

// TestEnrichmentEmptyStoreAndMissingRowsIsQuiet covers the empty-input and
// missing-row edges: an empty database yields empty queues rather than errors,
// and writing enrichment for an id that does not exist is a no-op that never
// creates a row.
func TestEnrichmentEmptyStoreAndMissingRowsIsQuiet(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()

	needs, err := s.TargetsNeedingEnrichment(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) != 0 {
		t.Fatalf("empty store queue = %+v, want empty", needs)
	}

	due, err := s.TargetsNeedingRefresh(ctx, time.Now(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("empty store refresh = %+v, want empty", due)
	}

	// Both writers address the row by id; with no matching row the UPDATE
	// affects nothing and must not fail or invent a target.
	if err := s.UpdateEnrichment(ctx, "missing", store.Enrichment{
		ASN: 64500, Prefix: "203.0.113.0/24", CDN: "akamai",
		ASCountry: "US", ASName: "EXAMPLE-AS, US",
		IXNames: []string{"AMS-IX"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchEnrichment(ctx, "missing"); err != nil {
		t.Fatal(err)
	}

	ids, err := s.TargetIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Fatalf("missing-row writes created targets: %+v", ids)
	}
}

// TestEnrichmentQueueFiltersClassAndEnabled pins the queue's filters: only
// enabled service and reference targets are queued, IP-literal-style anchors
// (country, network classes) are excluded, learned targets leave the queue,
// and the order is newest-first.
func TestEnrichmentQueueFiltersClassAndEnabled(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()

	specs := []struct {
		id    string
		class string
		ms    int64
	}{
		{"svc", "service", 4000},
		{"ref", "reference", 3000},
		{"ctry", "country", 2000},
		{"netw", "network", 1000},
	}
	for _, spec := range specs {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: spec.id, Host: spec.id + ".example", Port: 443, Probe: "http",
			Name: spec.id, Class: spec.class, Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatal(err)
		}
		setTargetUpdatedAt(t, path, spec.id, spec.ms)
	}

	needs, err := s.TargetsNeedingEnrichment(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) != 2 || needs[0].ID != "svc" || needs[1].ID != "ref" {
		t.Fatalf("queue = %+v, want only svc then ref (newest first)", needs)
	}
	if needs[0].Host != "svc.example" {
		t.Fatalf("queue host = %q", needs[0].Host)
	}

	// Learning the ASN removes the target from the queue; the country and
	// network anchors were never in it.
	if err := s.UpdateEnrichment(ctx, "svc", store.Enrichment{ASN: 64500}); err != nil {
		t.Fatal(err)
	}
	needs, err = s.TargetsNeedingEnrichment(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) != 1 || needs[0].ID != "ref" {
		t.Fatalf("queue after learning = %+v, want only ref", needs)
	}

	// A disabled target is not probed, so it is not worth enriching.
	if err := s.DisableTarget(ctx, "ref"); err != nil {
		t.Fatal(err)
	}
	needs, err = s.TargetsNeedingEnrichment(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) != 0 {
		t.Fatalf("queue after disable = %+v, want empty", needs)
	}

	// A negative limit is an invalid input that falls back to the default
	// batch size instead of failing or returning nothing.
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "ref", Host: "ref.example", Port: 443, Probe: "http",
		Name: "ref", Class: "reference", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	needs, err = s.TargetsNeedingEnrichment(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) != 1 || needs[0].ID != "ref" {
		t.Fatalf("negative-limit queue = %+v, want ref", needs)
	}
}

// TestEnrichmentZeroValuesAreUnlearnedNotFacts covers the invalid-value edge:
// a zero Enrichment must store SQL NULLs ("not learned"), never empty strings
// or a zero ASN as facts, and the target must stay in the enrichment queue.
func TestEnrichmentZeroValuesAreUnlearnedNotFacts(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()

	if err := s.UpsertTarget(ctx, store.Target{
		ID: "t1", Host: "t1.example", Port: 443, Probe: "http",
		Name: "t1", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	// Write first so the NULLs are overwrites, not just insert defaults.
	if err := s.UpdateEnrichment(ctx, "t1", store.Enrichment{
		ASN: 64500, Prefix: "203.0.113.0/24", CDN: "akamai",
		ASCountry: "US", ASName: "EXAMPLE-AS, US",
		IXNames: []string{"AMS-IX"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateEnrichment(ctx, "t1", store.Enrichment{}); err != nil {
		t.Fatal(err)
	}

	asn, prefix, cdn, asCountry, asName, ixNames := rawEnrichmentColumns(t, path, "t1")
	if asn.Valid || prefix.Valid || cdn.Valid || asCountry.Valid || asName.Valid || ixNames.Valid {
		t.Fatalf("zero enrichment stored facts: asn=%v prefix=%v cdn=%v country=%v name=%v ix=%v",
			asn, prefix, cdn, asCountry, asName, ixNames)
	}

	// A zero ASN means "not learned", so the target is queued again.
	needs, err := s.TargetsNeedingEnrichment(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) != 1 || needs[0].ID != "t1" {
		t.Fatalf("queue after zeroing = %+v, want t1 requeued", needs)
	}

	// An empty (but non-nil) IXNames list is also "not learned": the join of
	// nothing is the empty string, which NULLIF turns back into NULL.
	if err := s.UpdateEnrichment(ctx, "t1", store.Enrichment{
		ASN: 15169, IXNames: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	asn, _, _, _, _, ixNames = rawEnrichmentColumns(t, path, "t1")
	if !asn.Valid || asn.Int64 != 15169 {
		t.Fatalf("asn = %v, want 15169", asn)
	}
	if ixNames.Valid {
		t.Fatalf("empty ix_names stored as %q, want NULL", ixNames.String)
	}
}

// TestEnrichmentUpdateOverwritesPreviousLearnedValues pins the upsert
// semantics of UpdateEnrichment: a second write replaces every column, and a
// field left empty in the new value blanks the previously learned one. That
// blanking is exactly why TouchEnrichment exists for rechecks.
func TestEnrichmentUpdateOverwritesPreviousLearnedValues(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()

	if err := s.UpsertTarget(ctx, store.Target{
		ID: "t1", Host: "t1.example", Port: 443, Probe: "http",
		Name: "t1", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}

	if err := s.UpdateEnrichment(ctx, "t1", store.Enrichment{
		ASN: 64500, Prefix: "203.0.113.0/24", CDN: "akamai",
		ASCountry: "US", ASName: "EXAMPLE-AS, US",
		IXNames: []string{"AMS-IX", "DE-CIX Frankfurt"},
	}); err != nil {
		t.Fatal(err)
	}
	// A re-learn with different facts: every column is replaced, and the
	// fields the new value leaves empty go back to NULL.
	if err := s.UpdateEnrichment(ctx, "t1", store.Enrichment{
		ASN:     15169,
		Prefix:  "8.8.8.0/24",
		ASName:  "GOOGLE, US",
		IXNames: nil,
	}); err != nil {
		t.Fatal(err)
	}

	asn, prefix, cdn, asCountry, asName, ixNames := rawEnrichmentColumns(t, path, "t1")
	if !asn.Valid || asn.Int64 != 15169 {
		t.Fatalf("asn = %v, want 15169 (overwrite)", asn)
	}
	if !prefix.Valid || prefix.String != "8.8.8.0/24" {
		t.Fatalf("prefix = %v, want 8.8.8.0/24 (overwrite)", prefix)
	}
	if cdn.Valid {
		t.Fatalf("cdn = %q, want NULL (blanked by the new value)", cdn.String)
	}
	if asCountry.Valid {
		t.Fatalf("as_country = %q, want NULL (blanked by the new value)", asCountry.String)
	}
	if !asName.Valid || asName.String != "GOOGLE, US" {
		t.Fatalf("as_name = %v, want GOOGLE, US", asName)
	}
	if ixNames.Valid {
		t.Fatalf("ix_names = %q, want NULL (blanked by the new value)", ixNames.String)
	}
}

// TestEnrichmentConfigUpsertPreservesLearnedValues covers the config-side
// upsert: UpsertTarget owns the endpoint columns but never the learned
// enrichment columns, so a config edit cannot erase an enrichment pass, and
// enrichment fields on the Target struct are not part of the config contract.
func TestEnrichmentConfigUpsertPreservesLearnedValues(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()

	if err := s.UpsertTarget(ctx, store.Target{
		ID: "t1", Host: "old.example", Port: 443, Probe: "http",
		Name: "t1", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateEnrichment(ctx, "t1", store.Enrichment{
		ASN: 64500, Prefix: "203.0.113.0/24", CDN: "akamai",
		ASCountry: "US", ASName: "EXAMPLE-AS, US",
		IXNames: []string{"AMS-IX"},
	}); err != nil {
		t.Fatal(err)
	}

	// A config edit: same id, new endpoint columns. The learned columns
	// (SCHEMA.md §4.1) must survive untouched.
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "t1", Host: "new.example", Port: 8443, Probe: "tls",
		Name: "t1 renamed", Class: "service", Tier: 1, IntervalS: 120,
	}); err != nil {
		t.Fatal(err)
	}

	asn, prefix, cdn, asCountry, asName, ixNames := rawEnrichmentColumns(t, path, "t1")
	if !asn.Valid || asn.Int64 != 64500 || !prefix.Valid || prefix.String != "203.0.113.0/24" ||
		!cdn.Valid || cdn.String != "akamai" || !asCountry.Valid || asCountry.String != "US" ||
		!asName.Valid || asName.String != "EXAMPLE-AS, US" ||
		!ixNames.Valid || ixNames.String != "AMS-IX" {
		t.Fatalf("config edit erased enrichment: asn=%v prefix=%v cdn=%v country=%v name=%v ix=%v",
			asn, prefix, cdn, asCountry, asName, ixNames)
	}

	row, err := s.TargetByID(ctx, "local", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Host != "new.example" || row.Port != 8443 || row.Probe != "tls" || row.Name != "t1 renamed" {
		t.Fatalf("config edit did not apply endpoint columns: %+v", row.Target)
	}

	// Enrichment fields on the Target struct are ignored by the config
	// contract: a fresh target starts unlearned even if they are set.
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "t2", Host: "t2.example", Port: 443, Probe: "http",
		Name: "t2", Class: "service", Tier: 2, IntervalS: 300,
		ASN: 999, Prefix: "198.51.100.0/24", CDN: "ignored",
	}); err != nil {
		t.Fatal(err)
	}
	asn2, prefix2, cdn2, _, _, _ := rawEnrichmentColumns(t, path, "t2")
	if asn2.Valid || prefix2.Valid || cdn2.Valid {
		t.Fatalf("config wrote enrichment facts: asn=%v prefix=%v cdn=%v", asn2, prefix2, cdn2)
	}
}

// TestEnrichmentRefreshQueueBoundariesAndOrder pins the refresh queue's
// contract: only learned, enabled targets are due; the cutoff is strict; the
// backlog is served oldest-first with id as the tie-break; the limit applies;
// and TouchEnrichment moves the target past the cutoff without changing its
// learned values.
func TestEnrichmentRefreshQueueBoundariesAndOrder(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	ctx := context.Background()

	specs := []struct {
		id      string
		learned bool
		disable bool
		ms      int64
	}{
		{"old", true, false, 1000},
		{"a-tie", true, false, 2000},
		{"b-tie", true, false, 2000},
		{"unlearned", false, false, 500},
		{"disabled", true, true, 500},
	}
	for _, spec := range specs {
		if err := s.UpsertTarget(ctx, store.Target{
			ID: spec.id, Host: spec.id + ".example", Port: 443, Probe: "http",
			Name: spec.id, Class: "service", Tier: 2, IntervalS: 300,
		}); err != nil {
			t.Fatal(err)
		}
		if spec.learned {
			if err := s.UpdateEnrichment(ctx, spec.id, store.Enrichment{
				ASN: 64500, Prefix: "203.0.113.0/24",
			}); err != nil {
				t.Fatal(err)
			}
		}
		if spec.disable {
			if err := s.DisableTarget(ctx, spec.id); err != nil {
				t.Fatal(err)
			}
		}
		// Restore the deterministic timestamp: learning and disabling both
		// bump updated_at to wall-clock time.
		setTargetUpdatedAt(t, path, spec.id, spec.ms)
	}

	// Oldest-first with id tie-break; unlearned and disabled targets excluded.
	due, err := s.TargetsNeedingRefresh(ctx, time.UnixMilli(3000), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 3 || due[0].ID != "old" || due[1].ID != "a-tie" || due[2].ID != "b-tie" {
		t.Fatalf("due = %+v, want old, a-tie, b-tie oldest-first", due)
	}
	if due[0].ASN != 64500 || due[0].Prefix != "203.0.113.0/24" || due[0].Host != "old.example" {
		t.Fatalf("refresh row = %+v, want the learned facts attached", due[0])
	}

	// The cutoff is strict: a target whose updated_at equals the cutoff is
	// not yet due.
	due, err = s.TargetsNeedingRefresh(ctx, time.UnixMilli(2000), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != "old" {
		t.Fatalf("due at equal cutoff = %+v, want only old", due)
	}

	// The limit is honoured, oldest-first.
	due, err = s.TargetsNeedingRefresh(ctx, time.UnixMilli(3000), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 2 || due[0].ID != "old" || due[1].ID != "a-tie" {
		t.Fatalf("limited due = %+v, want old, a-tie", due)
	}

	// A negative limit is an invalid input that falls back to the default
	// batch size.
	due, err = s.TargetsNeedingRefresh(ctx, time.UnixMilli(3000), -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 3 {
		t.Fatalf("negative-limit due = %+v, want all 3", due)
	}

	// Touching moves updated_at to now without changing the learned values,
	// so the target is no longer due at a cutoff at or before the touch.
	if err := s.TouchEnrichment(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	asn, prefix, _, _, _, _ := rawEnrichmentColumns(t, path, "old")
	if !asn.Valid || asn.Int64 != 64500 || !prefix.Valid || prefix.String != "203.0.113.0/24" {
		t.Fatalf("touch changed learned values: asn=%v prefix=%v", asn, prefix)
	}
	touched, err := targetUpdatedAt(t, path, "old")
	if err != nil {
		t.Fatal(err)
	}
	if touched <= 2000 {
		t.Fatalf("touch did not advance updated_at: %d", touched)
	}
	due, err = s.TargetsNeedingRefresh(ctx, time.UnixMilli(touched), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range due {
		if row.ID == "old" {
			t.Fatal("touched target still due at a cutoff equal to its updated_at")
		}
	}
}

// targetUpdatedAt reads one target's updated_at exactly as stored.
func targetUpdatedAt(t *testing.T, path, id string) (int64, error) {
	t.Helper()

	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		return 0, err
	}
	defer func() { _ = raw.Close() }()

	var ms int64
	err = raw.QueryRowContext(context.Background(),
		`SELECT updated_at FROM target WHERE id = ?`, id).Scan(&ms)
	return ms, err
}
