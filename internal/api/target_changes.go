package api

import (
	"net/http"
	"strings"
	"time"
)

// targetStateChangesLimit is the same 20-row cap the target page and its
// changes.csv export use. The endpoint and the exports share the constant so
// one cannot broaden while the other stays bounded.
const targetStateChangesLimit = 20

// targetStateChangeItem is one confirmed transition behind the target page's
// State changes table and its changes.csv export. The JSON field names match
// the CSV columns; changed_at is RFC 3339 UTC and from/to are the page's state
// labels.
type targetStateChangeItem struct {
	ChangedAt string `json:"changed_at"`
	From      string `json:"from"`
	To        string `json:"to"`
	Reason    string `json:"reason"`
}

// serveTargetChanges returns the newest-first confirmed transitions behind a
// target's State changes table from the same bounded StateChanges read as the
// page and CSV. An unknown target is 404, and a missing or failed reader is
// 503. A known target with no transitions is an empty list, not an error.
func (s *server) serveTargetChanges(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if s.deps.Changes == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"State history is not configured on this instance.")
		return
	}
	if s.deps.Probes == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"State history is temporarily unavailable.")
		return
	}

	exists, err := s.deps.Probes.TargetExists(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"State history is temporarily unavailable.")
		return
	}
	if !exists {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	changes, err := s.deps.Changes.StateChanges(r.Context(), id, vantage, targetStateChangesLimit)
	if err != nil {
		s.deps.Logger.Warn("target state changes failed",
			"event", "target_state_changes_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"State history is temporarily unavailable.")
		return
	}
	if len(changes) > targetStateChangesLimit {
		changes = changes[:targetStateChangesLimit]
	}

	out := make([]targetStateChangeItem, 0, len(changes))
	for _, change := range changes {
		out = append(out, targetStateChangeItem{
			ChangedAt: change.TS.UTC().Format(time.RFC3339),
			From:      change.From.Text(),
			To:        change.To.Text(),
			Reason:    change.Reason,
		})
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}
