package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// targetCorroborationLimit is the same 10-event cap the target page and its
// corroboration.csv export use. The endpoint and the page share the bound so
// one cannot broaden while the other stays capped.
const targetCorroborationLimit = 10

// targetCorroborationWindow is the 24-hour lookback shared by the target page,
// its corroboration.csv export, and this endpoint.
const targetCorroborationWindow = 24 * time.Hour

// targetCorroborationItem is one external feed event matched to a target's
// learned country or ASN. The JSON field names match the CSV columns: severity
// is the stored numeric value, started_at is RFC 3339 UTC, and ended_at is
// present only when the event has ended.
type targetCorroborationItem struct {
	Feed      string  `json:"feed"`
	Evidence  string  `json:"evidence"`
	Kind      string  `json:"kind"`
	Place     string  `json:"place"`
	Severity  float64 `json:"severity"`
	StartedAt string  `json:"started_at"`
	EndedAt   string  `json:"ended_at,omitempty"`
}

// serveTargetCorroboration returns the up-to-10 feed events behind a target's
// Feed corroboration table from the same ScopeCorroboration read, 24-hour
// lookback, and 10-event cap as the page and CSV, in reader order. An unknown
// target is 404, and a missing or failed target or corroboration reader is
// 503. A target with no learned country or ASN, or no matching event, is an
// empty list, not an error.
func (s *server) serveTargetCorroboration(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if s.deps.TargetCorroboration == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Feed corroboration is not configured on this instance.")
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
	// With no learned country or ASN the target page shows no events, so the
	// endpoint returns an empty list instead of querying an empty scope.
	if row.Country != "" || row.ASN != 0 {
		events, err = s.deps.TargetCorroboration.ScopeCorroboration(
			r.Context(), row.Country, row.ASN,
			time.Now().UTC().Add(-targetCorroborationWindow), targetCorroborationLimit)
		if err != nil {
			s.deps.Logger.Warn("target corroboration failed",
				"event", "target_corroboration_failed", "component", "http",
				"target_id", id, "request_id", requestIDFrom(r), "error", err)
			writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
				"Feed corroboration is temporarily unavailable.")
			return
		}
	}
	if len(events) > targetCorroborationLimit {
		events = events[:targetCorroborationLimit]
	}

	out := make([]targetCorroborationItem, 0, len(events))
	for _, e := range events {
		item := targetCorroborationItem{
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

// corroborationEvidenceLabel is the page's and CSV's evidence label for a
// feed: provider-reported for statuspage, IP-routing corroboration for RIS,
// and external corroboration otherwise.
func corroborationEvidenceLabel(feed string) string {
	switch strings.ToLower(strings.TrimSpace(feed)) {
	case "statuspage":
		return "provider-reported"
	case "ris", "ris-live", "ris-live-ws":
		return "IP-routing corroboration"
	default:
		return "external corroboration"
	}
}

// corroborationPlace is the country or ASN an event names, or a dash when it
// names neither. It never guesses a place from another field.
func corroborationPlace(country string, asn int) string {
	switch {
	case country != "":
		return country
	case asn > 0:
		return fmt.Sprintf("AS%d", asn)
	default:
		return "-"
	}
}
