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
	"github.com/Greg-2600/netweather/internal/store"
)

type recordedTargetCorroborationCall struct {
	country string
	asn     int
	since   time.Time
	limit   int
}

type recordingTargetCorroboration struct {
	events []store.ExternalEvent
	err    error
	calls  []recordedTargetCorroborationCall
}

func (f *recordingTargetCorroboration) ScopeCorroboration(_ context.Context, country string, asn int, since time.Time, limit int) ([]store.ExternalEvent, error) {
	f.calls = append(f.calls, recordedTargetCorroborationCall{
		country: country, asn: asn, since: since, limit: limit,
	})
	if f.err != nil {
		return nil, f.err
	}
	return f.events, nil
}

func TestTargetCorroborationReturnsMatchingEventsInReaderOrder(t *testing.T) {
	t.Parallel()

	reader := &recordingTargetCorroboration{events: []store.ExternalEvent{
		{
			Feed: "unknown, \"feed\"", Kind: "note", Severity: 0.25,
			StartedAt: time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC),
		},
		{
			Feed: "statuspage", Kind: "outage", Severity: 1, Country: `US, "x"`,
			StartedAt: time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC),
			EndedAt:   time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		},
		{
			Feed: "ris-live", Kind: "bgp_withdrawal, \"seen\"\nnext", Severity: 0.9, ASN: 7018,
			StartedAt: time.Date(2026, 12, 15, 12, 30, 0, 0, time.FixedZone("CET", 2*60*60)),
		},
	}}
	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "united.com", Country: "US", ASN: 62041}},
	}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, TargetCorroboration: reader})

	before := time.Now().UTC()
	rec := do(h, http.MethodGet, "/api/v1/targets/2/corroboration", testToken)
	after := time.Now().UTC()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	if len(reader.calls) != 1 {
		t.Fatalf("corroboration reads = %d, want one bounded read", len(reader.calls))
	}
	call := reader.calls[0]
	if call.country != "US" || call.asn != 62041 || call.limit != 10 {
		t.Fatalf("corroboration call = %+v, want target scope with the page cap", call)
	}
	wantSince := before.Add(-24 * time.Hour)
	if call.since.Before(wantSince.Add(-time.Second)) || call.since.After(after.Add(-24*time.Hour).Add(time.Second)) {
		t.Fatalf("corroboration since = %s, want about %s", call.since, wantSince)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Feed      string  `json:"feed"`
		Evidence  string  `json:"evidence"`
		Kind      string  `json:"kind"`
		Place     string  `json:"place"`
		Severity  float64 `json:"severity"`
		StartedAt string  `json:"started_at"`
		EndedAt   string  `json:"ended_at"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || env.Meta.Count != 3 {
		t.Fatalf("items = %+v, meta.count = %d; want 3", items, env.Meta.Count)
	}
	want := []struct {
		feed, evidence, kind, place string
		severity                    float64
		started, ended              string
	}{
		{`unknown, "feed"`, "external corroboration", "note", "-", 0.25, "2026-12-15T11:30:00Z", ""},
		{"statuspage", "provider-reported", "outage", `US, "x"`, 1, "2026-12-15T11:00:00Z", "2026-12-15T12:00:00Z"},
		{"ris-live", "IP-routing corroboration", "bgp_withdrawal, \"seen\"\nnext", "AS7018", 0.9, "2026-12-15T10:30:00Z", ""},
	}
	for i, w := range want {
		got := items[i]
		if got.Feed != w.feed || got.Evidence != w.evidence || got.Kind != w.kind ||
			got.Place != w.place || got.Severity != w.severity ||
			got.StartedAt != w.started || got.EndedAt != w.ended {
			t.Errorf("item %d = %+v, want %+v", i, got, w)
		}
	}
	if got := string(env.Data); !strings.Contains(got, `"ended_at"`) || strings.Count(got, `"ended_at"`) != 1 {
		t.Fatalf("ended_at should appear only on the ended event: %s", got)
	}
}

func TestTargetCorroborationEmptyAndNoLearnedScopeAreEmptyLists(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		target store.TargetRow
		reader *recordingTargetCorroboration
	}{
		{
			name:   "no events",
			target: store.TargetRow{Target: store.Target{ID: "2", Host: "united.com", Country: "US"}},
			reader: &recordingTargetCorroboration{},
		},
		{
			name:   "no learned scope",
			target: store.TargetRow{Target: store.Target{ID: "2", Host: "united.com"}},
			reader: &recordingTargetCorroboration{events: []store.ExternalEvent{{Feed: "ioda"}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			targets := &fakeTargets{rows: map[string]store.TargetRow{"2": tc.target}}
			h := targetReadsHandler(t, api.Deps{Targets: targets, TargetCorroboration: tc.reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/2/corroboration", testToken)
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
			if tc.name == "no learned scope" && len(tc.reader.calls) != 0 {
				t.Fatalf("reader calls = %d, want no query for an empty scope", len(tc.reader.calls))
			}
		})
	}
}

func TestTargetCorroborationCapsAtThePageLimit(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC)
	events := make([]store.ExternalEvent, 25)
	for i := range events {
		events[i] = store.ExternalEvent{
			Feed: "ioda", Kind: "outage", Severity: 0.5,
			Country: "US", StartedAt: base.Add(time.Duration(i) * time.Minute),
		}
	}
	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "united.com", Country: "US"}},
	}}
	reader := &recordingTargetCorroboration{events: events}
	h := targetReadsHandler(t, api.Deps{Targets: targets, TargetCorroboration: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/corroboration", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 10 || env.Meta.Count != 10 {
		t.Fatalf("events = %d, meta.count = %d; want 10", len(items), env.Meta.Count)
	}
}

func TestTargetCorroborationUnknownTargetIsNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingTargetCorroboration{}
	h := targetReadsHandler(t, api.Deps{
		Targets:             &fakeTargets{rows: map[string]store.TargetRow{}},
		TargetCorroboration: reader,
	})
	rec := do(h, http.MethodGet, "/api/v1/targets/missing/corroboration", testToken)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/a/b/corroboration", testToken)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("extra path segment status = %d, want 404", rec.Code)
	}
	if len(reader.calls) != 0 {
		t.Fatalf("reader calls = %d, want none for an unknown target", len(reader.calls))
	}
}

func TestTargetCorroborationFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	validTargets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "united.com", Country: "US"}},
	}}

	unwired := targetReadsHandler(t, api.Deps{Targets: validTargets})
	rec := do(unwired, http.MethodGet, "/api/v1/targets/2/corroboration", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired corroboration status = %d, want 503", rec.Code)
	}

	noTargets := targetReadsHandler(t, api.Deps{TargetCorroboration: &recordingTargetCorroboration{}})
	rec = do(noTargets, http.MethodGet, "/api/v1/targets/2/corroboration", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired target lookup status = %d, want 503", rec.Code)
	}

	tests := []struct {
		name    string
		targets *fakeTargets
		reader  *recordingTargetCorroboration
	}{
		{
			name:    "target lookup fails",
			targets: &fakeTargets{err: errors.New("db down")},
			reader:  &recordingTargetCorroboration{},
		},
		{
			name:    "corroboration read fails",
			targets: validTargets,
			reader:  &recordingTargetCorroboration{err: errors.New("db down")},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := targetReadsHandler(t, api.Deps{Targets: tc.targets, TargetCorroboration: tc.reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/2/corroboration", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
			}
		})
	}
}

func TestTargetCorroborationMethodAndAuth(t *testing.T) {
	t.Parallel()

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "united.com", Country: "US"}},
	}}
	h := targetReadsHandler(t, api.Deps{
		Targets:             targets,
		TargetCorroboration: &recordingTargetCorroboration{},
	})
	rec := do(h, http.MethodPost, "/api/v1/targets/2/corroboration", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/2/corroboration", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
}
