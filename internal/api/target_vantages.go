package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/vantagegeo"
)

// targetVantageItem is one vantage's confirmed state behind the target page's
// Vantages table and its vantages.csv export. The JSON field names match the
// CSV columns: country is derived from the vantage id, measurability reads as
// ok when the store row has no calibration, and since is RFC 3339 UTC. Optional
// fields are omitted when absent, matching the target detail's vantage block.
type targetVantageItem struct {
	Vantage             string `json:"vantage"`
	Kind                string `json:"kind,omitempty"`
	Role                string `json:"role,omitempty"`
	Country             string `json:"country,omitempty"`
	State               string `json:"state"`
	Measurability       string `json:"measurability"`
	MeasurabilityReason string `json:"measurability_reason,omitempty"`
	Since               string `json:"since,omitempty"`
}

// serveTargetVantages returns the vantage rows behind a target's Vantages table
// from the same TargetVantages read and reader order as the target page and its
// vantages.csv export. An unknown target is 404, and a missing or failed target
// or vantage reader is 503. A known target with no vantage row is an empty
// list, not an error.
func (s *server) serveTargetVantages(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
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

	if s.deps.Vantages == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Vantage comparison is not configured on this instance.")
		return
	}
	rows, err := s.deps.Vantages.TargetVantages(r.Context(), row.ID)
	if err != nil {
		s.deps.Logger.Warn("target vantages failed",
			"event", "target_vantages_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Vantage comparison is temporarily unavailable.")
		return
	}

	out := make([]targetVantageItem, 0, len(rows))
	for _, st := range rows {
		measurability := st.Measurability
		if measurability == "" {
			measurability = "ok"
		}
		item := targetVantageItem{
			Vantage:             st.ID,
			Kind:                st.Kind,
			Role:                st.Role,
			Country:             vantagegeo.Country(st.ID),
			State:               st.State,
			Measurability:       measurability,
			MeasurabilityReason: st.MeasurabilityReason,
		}
		if !st.Since.IsZero() {
			item.Since = st.Since.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
