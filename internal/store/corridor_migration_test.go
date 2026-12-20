package store //nolint:testpackage // reads the embedded migration directly

import (
	"strings"
	"testing"
)

// TestCorridorVantageSeriesMigrationIsAdditive proves migration 0032 adds the
// four corridor_sample columns without rewriting rows or changing indexes.
func TestCorridorVantageSeriesMigrationIsAdditive(t *testing.T) {
	t.Parallel()

	body, err := migrationsFS.ReadFile("migrations/0032_corridor_vantage_series.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(body)
	for _, want := range []string{
		"ALTER TABLE corridor_sample ADD COLUMN vantage TEXT NOT NULL DEFAULT 'direct'",
		"ALTER TABLE corridor_sample ADD COLUMN series TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE corridor_sample ADD COLUMN near_ms REAL",
		"ALTER TABLE corridor_sample ADD COLUMN far_ms REAL",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration is missing %q", want)
		}
	}
	for _, forbidden := range []string{"UPDATE ", "CREATE INDEX", "DROP ", "DELETE "} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("migration is not additive: contains %q", forbidden)
		}
	}
}
