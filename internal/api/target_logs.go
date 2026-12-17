package api

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/logging"
)

// targetLogsLimit is the same 50-line cap the target page's Why? panel and its
// logs.csv export use. The endpoint and the exports share the bound so one
// cannot broaden while the other stays capped.
const targetLogsLimit = 50

// targetLogItem is one newest-first log-ring line behind the target page's
// Why? panel and its logs.csv export. The JSON field names match the CSV
// columns: time is RFC 3339 UTC and attributes is the page's sorted key=value
// text.
type targetLogItem struct {
	Time       string `json:"time"`
	Level      string `json:"level"`
	Message    string `json:"message"`
	Attributes string `json:"attributes"`
}

// serveTargetLogs returns the newest-first log-ring lines for a target host
// from the same debug-and-above, host-filtered, 50-line query as the target
// page and CSV. An unknown target is 404, and an unconfigured or failed log
// ring is 503. A known target with no matching line is an empty list.
func (s *server) serveTargetLogs(w http.ResponseWriter, r *http.Request, id string) {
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

	if s.deps.Ring == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"The log ring is not wired on this instance.")
		return
	}
	records, err := safeTargetLogRecords(s.deps.Ring, row.Host)
	if err != nil {
		s.deps.Logger.Warn("target logs failed",
			"event", "target_logs_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"The log ring is temporarily unavailable.")
		return
	}

	out := make([]targetLogItem, 0, len(records))
	for _, rec := range records {
		out = append(out, targetLogItem{
			Time:       rec.Time.UTC().Format(time.RFC3339),
			Level:      rec.LevelName,
			Message:    rec.Message,
			Attributes: targetLogAttributes(rec.Attrs),
		})
	}
	writeData(w, r, out, &Meta{Count: len(out)})
}

// targetLogRecords reads the same newest-first slice the target page's Why?
// panel renders: debug or above, lines that name the target host, capped at
// 50. The ring query returns oldest-first, so reverse it once here rather than
// in each caller.
func targetLogRecords(ring LogRing, host string) []logging.Record {
	if ring == nil {
		return nil
	}
	records := ring.Query(slog.LevelDebug, host, targetLogsLimit)
	if len(records) > targetLogsLimit {
		records = records[len(records)-targetLogsLimit:]
	}
	out := make([]logging.Record, 0, len(records))
	for i := len(records) - 1; i >= 0; i-- {
		out = append(out, records[i])
	}
	return out
}

// safeTargetLogRecords turns a panic in the log-ring reader into an error so
// the endpoint can answer 503 instead of dropping the connection.
func safeTargetLogRecords(ring LogRing, host string) (records []logging.Record, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("log ring read failed: %v", r)
		}
	}()
	return targetLogRecords(ring, host), nil
}

// targetLogAttributes renders attributes in the page's stable sorted key=value
// form, joined by one space, matching logs.csv.
func targetLogAttributes(attrs map[string]string) string {
	keys := make([]string, 0, len(attrs))
	for key := range attrs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+attrs[key])
	}
	return strings.Join(parts, " ")
}
