package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// targetMaintenanceLimit is the same 50-row cap the target page and its
// maintenance.csv export use. The endpoint and the page share the bound so one
// cannot broaden while the other stays capped.
const targetMaintenanceLimit = 50

// serveTargetMaintenance returns the matching active declared windows behind a
// target's Planned maintenance section from the same bounded read as the page
// and maintenance.csv, in reader order. An unknown target is 404, and a missing
// or failed target or maintenance reader is 503. A known target with no match
// is an empty list, not an error.
func (s *server) serveTargetMaintenance(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if s.deps.Maintenance == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Maintenance windows are not configured on this instance.")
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

	now := time.Now().UTC()
	windows, err := s.deps.Maintenance.MaintenanceWindows(r.Context(), targetMaintenanceLimit)
	if err != nil {
		s.deps.Logger.Warn("target maintenance read failed",
			"event", "target_maintenance_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"Maintenance windows are temporarily unavailable.")
		return
	}

	out := make([]maintenanceItem, 0, len(windows))
	for _, window := range windows {
		if !maintenanceActive(window, now) || !maintenanceMatchesTarget(window.Components, row) {
			continue
		}
		out = append(out, maintenanceItem{
			ID:         window.ID,
			Components: window.Components,
			Reason:     window.Reason,
			StartsAt:   window.StartsAt.UTC().Format(time.RFC3339),
			EndsAt:     window.EndsAt.UTC().Format(time.RFC3339),
			State:      "active",
		})
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}

// maintenanceActive reports a window that covers now and has not been marked
// complete. The end instant is exclusive, matching the target page and
// maintenance.csv.
func maintenanceActive(w store.MaintenanceWindow, now time.Time) bool {
	if !w.CompletedAt.IsZero() {
		return false
	}
	now = now.UTC()
	return !now.Before(w.StartsAt.UTC()) && now.Before(w.EndsAt.UTC())
}

// maintenanceMatchesTarget applies the target page's component-token rule:
// comma-separated whole tokens, case-insensitive, bare or key=value, against
// the target's id, host, sector, class, or CDN. A substring is not a match and
// an empty token matches nothing.
func maintenanceMatchesTarget(components string, t store.TargetRow) bool {
	fields := map[string]string{
		"id":     t.ID,
		"host":   t.Host,
		"sector": t.Sector,
		"class":  t.Class,
		"cdn":    t.CDN,
	}
	for _, raw := range strings.Split(components, ",") {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		if key, value, ok := strings.Cut(token, "="); ok {
			key = strings.ToLower(strings.TrimSpace(key))
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			if got, known := fields[key]; known && strings.EqualFold(got, value) {
				return true
			}
			continue
		}
		for _, got := range fields {
			if got != "" && strings.EqualFold(got, token) {
				return true
			}
		}
	}
	return false
}
