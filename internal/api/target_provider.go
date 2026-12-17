package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// targetProviderLimit is the same 10-event cap the target page and its
// provider.csv export use. The endpoint and the page share the bound so one
// cannot broaden while the other stays capped.
const targetProviderLimit = 10

// targetProviderWindow is the 24-hour lookback shared by the target page, its
// provider.csv export, and this endpoint.
const targetProviderWindow = 24 * time.Hour

// targetProviderItem is one event from a target's declared status page. The
// JSON field names match the CSV columns: severity is the stored numeric
// value, started_at is RFC 3339 UTC, and ended_at is present only when the
// event has ended.
type targetProviderItem struct {
	Feed      string  `json:"feed"`
	Evidence  string  `json:"evidence"`
	Kind      string  `json:"kind"`
	Place     string  `json:"place"`
	Severity  float64 `json:"severity"`
	StartedAt string  `json:"started_at"`
	EndedAt   string  `json:"ended_at,omitempty"`
}

// serveTargetProvider returns the up-to-10 events behind a target's Provider
// status table from the same ProviderCorroboration read, 24-hour lookback,
// and 10-event cap as the page and CSV, in reader order. An unknown target is
// 404, and a missing or failed target or provider reader is 503. A target
// with no declared status page, or no matching event, is an empty list, not
// an error.
func (s *server) serveTargetProvider(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if s.deps.Provider == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Provider status is not configured on this instance.")
		return
	}
	if s.deps.Targets == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Targets are not configured on this instance.")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	row, err := s.deps.Targets.TargetByID(r.Context(), vantage, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Targets are temporarily unavailable.")
		return
	}

	var events []store.ExternalEvent
	// A target with no declared status page has no provider claim, so the
	// endpoint returns an empty list instead of querying an empty URL.
	if row.StatusURL != "" {
		events, err = s.deps.Provider.ProviderCorroboration(
			r.Context(), row.StatusURL,
			time.Now().UTC().Add(-targetProviderWindow), targetProviderLimit)
		if err != nil {
			s.deps.Logger.Warn("target provider failed",
				"event", "target_provider_failed", "component", "http",
				"target_id", id, "request_id", requestIDFrom(r), "error", err)
			writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
				"Provider status is temporarily unavailable.")
			return
		}
	}
	if len(events) > targetProviderLimit {
		events = events[:targetProviderLimit]
	}

	out := make([]targetProviderItem, 0, len(events))
	for _, e := range events {
		item := targetProviderItem{
			Feed:      e.Feed,
			Evidence:  corroborationEvidenceLabel(e.Feed),
			Kind:      e.Kind,
			Place:     corroborationPlace(e.Country, e.ASN),
			Severity:  e.Severity,
			StartedAt: e.StartedAt.UTC().Format(time.RFC3339),
		}
		if !e.EndedAt.IsZero() {
			item.EndedAt = e.EndedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
