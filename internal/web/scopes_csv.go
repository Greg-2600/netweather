package web

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"time"

	"github.com/Greg-2600/netweather/internal/logging"
)

// diagnosticsScopesCSVHeader is the CSV column contract for the active debug
// scopes the diagnostics page renders. expires is RFC 3339 UTC, while
// selectors is the page's comma-joined key=value list.
var diagnosticsScopesCSVHeader = []string{
	"id", "selectors", "level", "expires",
}

// handleDiagnosticsScopesCSV writes the same active debug scopes the
// diagnostics page reads from ActiveScopes, in the page's order. It shares the
// diagnostics page's session gate and answers 503 when no log ring is
// configured, without writing a CSV.
func (s *server) handleDiagnosticsScopesCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Logs == nil {
		http.Error(w, diagnosticsRingNotConfiguredNote, http.StatusServiceUnavailable)
		return
	}

	scopes := s.deps.Logs.ActiveScopes()

	var buf bytes.Buffer
	if err := writeDiagnosticsScopesCSV(&buf, scopes); err != nil {
		s.deps.Logger.Error("diagnostics scopes csv failed",
			"event", "diagnostics_scopes_csv_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		http.Error(w, "log ring unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="diagnostics-scopes.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// writeDiagnosticsScopesCSV encodes the scopes with encoding/csv. UseCRLF and
// the writer's quote rules are RFC 4180: a field that contains a comma, a
// quote, or a line break is enclosed in double quotes, and an embedded quote
// is doubled. Records are separated by CRLF. No active scopes is the header
// alone. The expiry is RFC 3339 UTC and selectors reuse the page's text.
func writeDiagnosticsScopesCSV(w io.Writer, scopes []logging.Scope) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(append([]string(nil), diagnosticsScopesCSVHeader...)); err != nil {
		return err
	}
	for _, scope := range scopes {
		if err := cw.Write(diagnosticsScopesCSVRecord(scope)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func diagnosticsScopesCSVRecord(scope logging.Scope) []string {
	return []string{
		scope.ID,
		scopeSelector(scope),
		scope.Level,
		scope.ExpiresAt.UTC().Format(time.RFC3339),
	}
}
