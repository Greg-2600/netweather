package web

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// maintenanceCSVHeader is the CSV column contract for the declared windows.
// completed_at is empty while the window is still planned or active, and state
// is derived from the same timestamps the incidents page and board use.
var maintenanceCSVHeader = []string{
	"id", "components", "reason", "starts_at", "ends_at", "completed_at", "state",
}

// handleMaintenanceCSV exports the same bounded selection the calendar feed
// publishes as a plain table: upcoming and active windows, plus those completed
// in the last 30 days, newest start first, at most 100 rows. It reads through
// the same query and session gate as GET /maintenance.ics, so the two cannot
// disagree about which windows are current.
func (s *server) handleMaintenanceCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	now := s.now().UTC()
	rows, err := s.maintenanceFeedWindows(r.Context(), now)
	if err != nil {
		if errors.Is(err, errMaintenanceNotConfigured) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		s.deps.Logger.Error("maintenance csv failed",
			"event", "maintenance_csv_failed", "component", "http", "error", err)
		http.Error(w, "maintenance windows unavailable", http.StatusServiceUnavailable)
		return
	}

	var buf bytes.Buffer
	if err := writeMaintenanceCSV(&buf, rows, now); err != nil {
		s.deps.Logger.Error("maintenance csv failed",
			"event", "maintenance_csv_failed", "component", "http", "error", err)
		http.Error(w, "maintenance windows unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="maintenance.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeMaintenanceCSV encodes the selection with encoding/csv. UseCRLF and the
// writer's quote rules are RFC 4180: a field that contains a comma, a quote, or
// a line break is enclosed in double quotes, and an embedded quote is doubled.
// An empty selection is the header alone.
func writeMaintenanceCSV(w io.Writer, rows []store.MaintenanceWindow, now time.Time) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), maintenanceCSVHeader...)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := cw.Write(maintenanceCSVRecord(row, now)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func maintenanceCSVRecord(w store.MaintenanceWindow, now time.Time) []string {
	completed := ""
	if !w.CompletedAt.IsZero() {
		completed = w.CompletedAt.UTC().Format(time.RFC3339)
	}
	return []string{
		strconv.FormatInt(w.ID, 10),
		w.Components,
		w.Reason,
		w.StartsAt.UTC().Format(time.RFC3339),
		w.EndsAt.UTC().Format(time.RFC3339),
		completed,
		maintenanceCSVState(w, now),
	}
}

// maintenanceCSVState names the window's current phase. Completion wins over
// the clock because an operator's explicit mark is the ground truth. An
// uncompleted window is active while now is in [starts_at, ends_at), matching
// maintenanceActive and the board, and planned before it starts.
func maintenanceCSVState(w store.MaintenanceWindow, now time.Time) string {
	if !w.CompletedAt.IsZero() {
		return "completed"
	}
	if maintenanceActive(w, now) {
		return "active"
	}
	return "planned"
}
