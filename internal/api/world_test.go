package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

type worldEvents struct {
	events map[string]store.ExternalEvent
	err    error
	since  time.Time
	calls  int
}

func (f *worldEvents) RecentCountryEvents(_ context.Context, since time.Time) (map[string]store.ExternalEvent, error) {
	f.calls++
	f.since = since
	if f.err != nil {
		return nil, f.err
	}
	return f.events, nil
}

type worldLevels struct {
	levels map[string]store.CountryLevel
	err    error
	calls  int
}

func (f *worldLevels) CountryLevels(context.Context) (map[string]store.CountryLevel, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.levels, nil
}

func worldFixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "us-up", Country: " us ", State: board.StateUp},
		board.Target{ID: "us-down", Country: "US", State: board.StateDown},
		board.Target{ID: "us-degraded", Country: "US", State: board.StateDegraded},
		board.Target{ID: "de-blocked", Country: "DE", State: board.StateBlocked},
		board.Target{ID: "de-unknown", Country: "DE", State: board.StateUnknown},
		board.Target{ID: "fr-unknown", Country: "FR", State: board.StateUnknown},
		board.Target{ID: "fr-upreach", Country: "FR", State: board.StateUpReachability},
		board.Target{ID: "jp-config", Country: "JP", State: board.StateConfigError},
		board.Target{ID: "jp-unmeas", Country: "JP", State: board.StateUnmeasurable},
		board.Target{ID: "au-up", Country: "AU", State: board.StateUp},
		board.Target{ID: "no-country", Country: "", State: board.StateDown},
	)
}

func worldHandler(t *testing.T, source board.Source, events api.CountryEvents, levels api.CountryLevels) http.Handler {
	t.Helper()
	return targetReadsHandler(t, api.Deps{
		Source:        source,
		CountryEvents: events,
		CountryLevels: levels,
	})
}

type worldRow struct {
	Code           string  `json:"code"`
	Targets        int     `json:"targets"`
	Worst          string  `json:"worst"`
	Down           int     `json:"down"`
	Degraded       int     `json:"degraded"`
	Blocked        int     `json:"blocked"`
	Unknown        int     `json:"unknown"`
	ConfigError    int     `json:"config_error"`
	Unmeasurable   int     `json:"unmeasurable"`
	UpReachability int     `json:"up_reachability"`
	Up             int     `json:"up"`
	Feed           *string `json:"feed"`
	FeedSeverity   *string `json:"feed_severity"`
	Level          *string `json:"level"`
	LevelSource    *string `json:"level_source"`
	LevelRaw       *string `json:"level_raw"`
}

func TestWorldReturnsWorstFirstCountriesWithEvidence(t *testing.T) {
	t.Parallel()

	events := &worldEvents{events: map[string]store.ExternalEvent{
		"US": {Feed: "ioda", Kind: "outage", Severity: 0.87, Country: "US"},
		"DE": {Feed: `ris-live, "bgp"`, Kind: "withdrawal", Severity: 1, Country: "DE"},
	}}
	levels := &worldLevels{levels: map[string]store.CountryLevel{
		"US": {Country: "US", Level: 0.92, Score: 56448000, Source: "ioda-summary"},
		"DE": {Country: "DE", Level: 0.5, Score: 1234, Source: `source, "quoted"`},
	}}
	h := worldHandler(t, worldFixture(), events, levels)

	before := time.Now().UTC().Add(-24 * time.Hour)
	rec := do(h, http.MethodGet, "/api/v1/world", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if events.calls != 1 || levels.calls != 1 {
		t.Fatalf("evidence reads = %d events, %d levels; want one each", events.calls, levels.calls)
	}
	if events.since.Before(before.Add(-time.Minute)) || events.since.After(before.Add(time.Minute)) {
		t.Fatalf("overlay since = %s, want about 24h ago", events.since)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Meta.Count != 5 {
		t.Fatalf("meta.count = %d, want 5 learned countries", env.Meta.Count)
	}
	var rows []worldRow
	if err := json.Unmarshal(env.Data, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want 5", len(rows))
	}
	// Worst state first, then code: Down, Blocked, Unknown, Config error, Up.
	// The target with no learned country is not folded into any row.
	wantOrder := []string{"US", "DE", "FR", "JP", "AU"}
	for i, want := range wantOrder {
		if rows[i].Code != want {
			t.Fatalf("row %d code = %q, want %q; order = %+v", i, rows[i].Code, want, rows)
		}
	}

	us := rows[0]
	if us.Targets != 3 || us.Worst != "Down" ||
		us.Down != 1 || us.Degraded != 1 || us.Blocked != 0 || us.Unknown != 0 ||
		us.ConfigError != 0 || us.Unmeasurable != 0 || us.UpReachability != 0 || us.Up != 1 {
		t.Fatalf("US row = %+v", us)
	}
	if us.Feed == nil || *us.Feed != "ioda outage" ||
		us.FeedSeverity == nil || *us.FeedSeverity != "0.87" ||
		us.Level == nil || *us.Level != "0.92" ||
		us.LevelSource == nil || *us.LevelSource != "ioda-summary" ||
		us.LevelRaw == nil || *us.LevelRaw != "56.4M" {
		t.Fatalf("US evidence = %+v", us)
	}
	de := rows[1]
	if de.Targets != 2 || de.Worst != "Blocked" || de.Blocked != 1 || de.Unknown != 1 {
		t.Fatalf("DE row = %+v", de)
	}
	if de.Feed == nil || *de.Feed != `ris-live, "bgp" withdrawal` ||
		de.FeedSeverity == nil || *de.FeedSeverity != "1.00" ||
		de.Level == nil || *de.Level != "0.50" ||
		de.LevelSource == nil || *de.LevelSource != `source, "quoted"` ||
		de.LevelRaw == nil || *de.LevelRaw != "1.2K" {
		t.Fatalf("DE evidence = %+v", de)
	}
	fr := rows[2]
	if fr.Targets != 2 || fr.Worst != "Unknown" || fr.Unknown != 1 || fr.UpReachability != 1 {
		t.Fatalf("FR row = %+v", fr)
	}
	if fr.Feed != nil || fr.FeedSeverity != nil || fr.Level != nil || fr.LevelSource != nil || fr.LevelRaw != nil {
		t.Fatalf("FR borrowed evidence: %+v", fr)
	}
	jp := rows[3]
	if jp.Targets != 2 || jp.Worst != "Config error" || jp.ConfigError != 1 || jp.Unmeasurable != 1 {
		t.Fatalf("JP row = %+v", jp)
	}
	if rows[4].Targets != 1 || rows[4].Worst != "Up" || rows[4].Up != 1 {
		t.Fatalf("AU row = %+v", rows[4])
	}
}

func TestWorldEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	source := board.NewMemory(
		board.Target{ID: "1", Name: "NoGeo", Host: "nogeo.example", State: board.StateUp},
	)
	h := worldHandler(t, source, &worldEvents{}, &worldLevels{})
	rec := do(h, http.MethodGet, "/api/v1/world", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if string(env.Data) != "[]" || env.Meta.Count != 0 {
		t.Fatalf("data = %s, meta.count = %d; want [] and 0", env.Data, env.Meta.Count)
	}
}

func TestWorldEvidenceFailuresLeaveRowsReadable(t *testing.T) {
	t.Parallel()

	h := worldHandler(t, worldFixture(),
		&worldEvents{err: errors.New("events db down")},
		&worldLevels{err: errors.New("levels db down")})
	rec := do(h, http.MethodGet, "/api/v1/world", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "db down") {
		t.Fatalf("response leaked internal failure: %s", rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var rows []worldRow
	if err := json.Unmarshal(env.Data, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 || rows[0].Code != "US" || rows[0].Feed != nil || rows[0].Level != nil {
		t.Fatalf("rows = %+v, want country rows without optional evidence", rows)
	}
}

func TestWorldSourceFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	unwired := targetReadsHandler(t, api.Deps{})
	rec := do(unwired, http.MethodGet, "/api/v1/world", testToken)
	if rec.Code != http.StatusServiceUnavailable ||
		!strings.Contains(rec.Body.String(), "World is not configured") {
		t.Fatalf("unwired source = %d %s, want 503 not configured", rec.Code, rec.Body)
	}

	secret := "store: SELECT failed on /secret/netweather.db"
	failing := targetReadsHandler(t, api.Deps{Source: worldFailingSource{err: errors.New(secret)}})
	rec = do(failing, http.MethodGet, "/api/v1/world", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("snapshot failure status = %d, want 503", rec.Code)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("snapshot failure leaked internal error: %s", rec.Body)
	}
}

type worldFailingSource struct{ err error }

func (f worldFailingSource) Snapshot(context.Context) ([]board.Target, error) {
	return nil, f.err
}

func TestWorldMethodAndAuth(t *testing.T) {
	t.Parallel()

	h := worldHandler(t, worldFixture(), &worldEvents{}, &worldLevels{})
	rec := do(h, http.MethodPost, "/api/v1/world", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/world", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	rec = do(h, http.MethodHead, "/api/v1/world", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}
