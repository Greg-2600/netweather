//nolint:testpackage // white-box tests reach the unexported middleware chain and context keys directly
package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/logging"
)

// newMiddlewareLogBuffer returns a DEBUG-level JSON log buffer and logger for
// asserting on middleware log output deterministically.
func newMiddlewareLogBuffer() (*bytes.Buffer, *slog.Logger) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &logs, logger
}

// securityHeaderNames lists the headers withSecurityHeaders owns, in the order
// they matter for assertions.
var securityHeaderNames = []string{
	"X-Content-Type-Options",
	"X-Frame-Options",
	"Referrer-Policy",
	"Cache-Control",
	"X-Robots-Tag",
}

// productionChain wires the middleware in the exact order api.go uses:
// withRequestID outermost, then the access log, security headers, and the
// recover wrapper closest to the router.
func productionChain(logger *slog.Logger, next http.Handler) http.Handler {
	return withRequestID(
		withAccessLog(logger,
			withSecurityHeaders(
				withRecover(logger, next),
			),
		),
	)
}

func TestMiddlewareChainProductionOrderNormalRequest(t *testing.T) {
	t.Parallel()

	logs, logger := newMiddlewareLogBuffer()
	var handlerID, handlerLogID string
	handlerSaw := map[string]string{}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerID = requestIDFrom(r)
		handlerLogID = logging.RequestIDFrom(r.Context())
		for _, name := range securityHeaderNames {
			handlerSaw[name] = w.Header().Get(name)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":"ok"}`))
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/anomalies", nil)
	req.Header.Set("X-Request-Id", "req-order-1")
	productionChain(logger, handler).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != `{"data":"ok"}` {
		t.Fatalf("response = %d %q, want 200 {\"data\":\"ok\"}", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Request-Id"); got != "req-order-1" {
		t.Fatalf("X-Request-Id = %q, want req-order-1", got)
	}
	for name, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
		"X-Robots-Tag":           "noindex, nofollow",
	} {
		if got := handlerSaw[name]; got != want {
			t.Errorf("handler saw %s = %q, want %q", name, got, want)
		}
		if got := rec.Header().Get(name); got != want {
			t.Errorf("response %s = %q, want %q", name, got, want)
		}
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want the handler's value", got)
	}
	if handlerID != "req-order-1" || handlerLogID != "req-order-1" {
		t.Fatalf("handler ids = %q/%q, want req-order-1 in both contexts", handlerID, handlerLogID)
	}

	// The access log runs outside recovery, so a normal request is DEBUG with
	// the request id the outermost middleware attached.
	record := middlewareLogRecord(t, logs)
	if record["level"] != "DEBUG" || record["msg"] != "http request" {
		t.Fatalf("log level/msg = %v/%v, want DEBUG http request", record["level"], record["msg"])
	}
	for key, want := range map[string]any{
		"request_id": "req-order-1",
		"method":     "GET",
		"route":      "/api/v1/anomalies",
		"status":     float64(http.StatusOK),
	} {
		if got := record[key]; got != want {
			t.Errorf("log %s = %v, want %v", key, got, want)
		}
	}
}

func TestMiddlewareChainPanicYieldsFiveHundredWithIdsAndWarnLog(t *testing.T) {
	t.Parallel()

	logs, logger := newMiddlewareLogBuffer()
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Headers are set before the panic but never sent: withRecover sits
		// inside withSecurityHeaders, so the 500 it writes must still carry
		// the security headers.
		w.Header().Set("X-Custom", "kept")
		panic("chain boom")
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
	req.Header.Set("X-Request-Id", "req-order-2")
	productionChain(logger, handler).ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if got := rec.Header().Get("X-Request-Id"); got != "req-order-2" {
		t.Fatalf("X-Request-Id = %q, want req-order-2", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff on the recovered 500", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want JSON on the recovered 500", got)
	}
	var env ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	if env.Error.Code != CodeInternal || env.Error.RequestID != "req-order-2" {
		t.Fatalf("error body = %+v, want internal with req-order-2", env.Error)
	}

	// Two log lines: the panic record (outer withRequestID made the id visible
	// to withRecover) and the access log, which runs outside recovery and so
	// sees the final 500 and logs WARN.
	var panicRecord, accessRecord map[string]any
	dec := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for {
		var record map[string]any
		if err := dec.Decode(&record); err != nil {
			break
		}
		switch record["msg"] {
		case "handler panic":
			panicRecord = record
		case "http request":
			accessRecord = record
		}
	}
	if panicRecord == nil {
		t.Fatalf("no panic log line in %q", logs.String())
	}
	if panicRecord["request_id"] != "req-order-2" || panicRecord["level"] != "ERROR" {
		t.Errorf("panic log request_id/level = %v/%v, want req-order-2/ERROR",
			panicRecord["request_id"], panicRecord["level"])
	}
	if accessRecord == nil {
		t.Fatalf("no access log line in %q", logs.String())
	}
	if accessRecord["level"] != "WARN" || accessRecord["status"] != float64(http.StatusInternalServerError) {
		t.Errorf("access log level/status = %v/%v, want WARN/500",
			accessRecord["level"], accessRecord["status"])
	}
	if accessRecord["request_id"] != "req-order-2" {
		t.Errorf("access log request_id = %v, want req-order-2", accessRecord["request_id"])
	}
}

func TestMiddlewareChainPanicAfterPartialWriteKeepsFirstStatus(t *testing.T) {
	t.Parallel()

	logs, logger := newMiddlewareLogBuffer()
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Once the response has started, the recovered error can only append to
		// the body; the first status wins and the access log stays DEBUG.
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("partial"))
		panic("late boom")
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
	req.Header.Set("X-Request-Id", "req-order-3")
	productionChain(logger, handler).ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want the first status 202", rec.Code)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "partial") {
		t.Fatalf("body = %q, want it to start with the already-written bytes", body)
	}
	if !strings.Contains(body, `"code":"internal"`) || !strings.Contains(body, "req-order-3") {
		t.Fatalf("body = %q, want the appended error envelope with req-order-3", body)
	}

	// The panic still logs, but the access log wraps everything and must
	// report the status that actually went out.
	var accessRecord map[string]any
	dec := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for {
		var record map[string]any
		if err := dec.Decode(&record); err != nil {
			break
		}
		if record["msg"] == "http request" {
			accessRecord = record
		}
	}
	if accessRecord == nil {
		t.Fatalf("no access log line in %q", logs.String())
	}
	if accessRecord["level"] != "DEBUG" || accessRecord["status"] != float64(http.StatusAccepted) {
		t.Errorf("access log level/status = %v/%v, want DEBUG/202", accessRecord["level"], accessRecord["status"])
	}
}

func TestMiddlewareChainPassesEveryMethodThrough(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		method string
	}{
		{name: "GET", method: http.MethodGet},
		{name: "HEAD", method: http.MethodHead},
		{name: "POST", method: http.MethodPost},
		{name: "PUT", method: http.MethodPut},
		{name: "PATCH", method: http.MethodPatch},
		{name: "DELETE", method: http.MethodDelete},
		{name: "OPTIONS", method: http.MethodOptions},
		{name: "custom token", method: "PROPFIND"},
		{name: "lowercase", method: "get"},
		{name: "empty", method: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			logs, logger := newMiddlewareLogBuffer()
			gotMethod := "<not called>"
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				w.WriteHeader(http.StatusNoContent)
			})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
			req.Method = tc.method
			rec := httptest.NewRecorder()
			productionChain(logger, handler).ServeHTTP(rec, req)

			if gotMethod != tc.method {
				t.Fatalf("handler saw method %q, want %q", gotMethod, tc.method)
			}
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want 204", rec.Code)
			}
			record := middlewareLogRecord(t, logs)
			if record["method"] != tc.method {
				t.Errorf("access log method = %v, want %q", record["method"], tc.method)
			}
			if record["status"] != float64(http.StatusNoContent) {
				t.Errorf("access log status = %v, want 204", record["status"])
			}
		})
	}
}

func TestMiddlewareChainContentTypeEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("handler content type survives the chain", func(t *testing.T) {
		t.Parallel()

		_, logger := newMiddlewareLogBuffer()
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("plain"))
		})

		rec := httptest.NewRecorder()
		productionChain(logger, handler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))

		if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want the handler's value untouched", got)
		}
	})

	t.Run("no content type is invented for an empty response", func(t *testing.T) {
		t.Parallel()

		_, logger := newMiddlewareLogBuffer()
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})

		rec := httptest.NewRecorder()
		productionChain(logger, handler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))

		if got := rec.Header().Get("Content-Type"); got != "" {
			t.Fatalf("Content-Type = %q, want empty when the handler wrote no body", got)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("body = %q, want empty", rec.Body.String())
		}
	})

	t.Run("recovered 500 is JSON even when the handler set nothing", func(t *testing.T) {
		t.Parallel()

		_, logger := newMiddlewareLogBuffer()
		handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("bare boom")
		})

		rec := httptest.NewRecorder()
		productionChain(logger, handler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))

		if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want JSON on the recovered 500", got)
		}
		var env ErrorEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
		}
		if env.Error.Code != CodeInternal {
			t.Fatalf("error code = %q, want %q", env.Error.Code, CodeInternal)
		}
	})
}

func TestMiddlewareWithRequestIDUsesFirstDuplicateHeader(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		first  string
		second string
		want   string // "" means "a generated id"
	}{
		{name: "invalid first wins and is replaced", first: "bad value", second: "valid-1", want: ""},
		{name: "valid first wins", first: "valid-1", second: "bad value", want: "valid-1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
			req.Header.Add("X-Request-Id", tc.first)
			req.Header.Add("X-Request-Id", tc.second)
			rec := httptest.NewRecorder()
			withRequestID(handler).ServeHTTP(rec, req)

			got := rec.Header().Get("X-Request-Id")
			if tc.want == "" {
				if got == tc.first || got == tc.second || !validRequestID(got) {
					t.Fatalf("X-Request-Id = %q, want a generated valid id", got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("X-Request-Id = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMiddlewareHandlerMayOverrideSecurityHeaders(t *testing.T) {
	t.Parallel()

	_, logger := newMiddlewareLogBuffer()
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// withSecurityHeaders sets before the handler, so a deliberate override
		// is the last write and wins.
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Cache-Control", "max-age=60")
		w.WriteHeader(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	productionChain(logger, handler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))

	if got := rec.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %q, want the handler override SAMEORIGIN", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "max-age=60" {
		t.Fatalf("Cache-Control = %q, want the handler override max-age=60", got)
	}
	// Headers the handler left alone keep the middleware defaults.
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
}

func TestMiddlewareAccessLogLevelBoundaryAt500(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		status    int
		wantLevel string
	}{
		{name: "404 stays debug", status: http.StatusNotFound, wantLevel: "DEBUG"},
		{name: "499 stays debug", status: 499, wantLevel: "DEBUG"},
		{name: "500 is warn", status: http.StatusInternalServerError, wantLevel: "WARN"},
		{name: "599 is warn", status: 599, wantLevel: "WARN"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			logs, logger := newMiddlewareLogBuffer()
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			})

			rec := httptest.NewRecorder()
			withAccessLog(logger, handler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))

			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			record := middlewareLogRecord(t, logs)
			if record["level"] != tc.wantLevel || record["status"] != float64(tc.status) {
				t.Errorf("access log level/status = %v/%v, want %s/%d",
					record["level"], record["status"], tc.wantLevel, tc.status)
			}
		})
	}
}
