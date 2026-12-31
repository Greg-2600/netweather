//nolint:testpackage // white-box tests cover middleware and helper branches directly
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/logging"
)

func TestMiddlewareValidRequestIDBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		id   string
		want bool
	}{
		{name: "empty", id: "", want: false},
		{name: "single letter", id: "a", want: true},
		{name: "allowed punctuation", id: "abc-123_XYZ", want: true},
		{name: "max length", id: strings.Repeat("a", 64), want: true},
		{name: "too long", id: strings.Repeat("a", 65), want: false},
		{name: "space", id: "bad value", want: false},
		{name: "slash", id: "bad/value", want: false},
		{name: "dot", id: "bad.value", want: false},
		{name: "unicode", id: "caf\u00e9", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := validRequestID(tc.id); got != tc.want {
				t.Fatalf("validRequestID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

func TestMiddlewareRequestIDFromHandlesWrongContextType(t *testing.T) {
	t.Parallel()

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	wrong := r.WithContext(context.WithValue(r.Context(), requestIDKey, 42))
	if got := requestIDFrom(wrong); got != "" {
		t.Fatalf("requestIDFrom(wrong type) = %q, want empty", got)
	}

	ok := r.WithContext(context.WithValue(r.Context(), requestIDKey, "req-1"))
	if got := requestIDFrom(ok); got != "req-1" {
		t.Fatalf("requestIDFrom(string) = %q, want req-1", got)
	}
}

func TestMiddlewareWithRequestIDPropagatesOrReplacesHeader(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		header string
		valid  bool
	}{
		{name: "missing", header: "", valid: false},
		{name: "valid", header: "client-42", valid: true},
		{name: "valid max length", header: strings.Repeat("b", 64), valid: true},
		{name: "too long", header: strings.Repeat("b", 65), valid: false},
		{name: "space", header: "bad value", valid: false},
		{name: "slash", header: "bad/value", valid: false},
		{name: "unicode", header: "caf\u00e9", valid: false},
		{name: "hostile markup", header: "<script>alert(1)</script>", valid: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var handlerRequestID, handlerLogID, handlerHeader string
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handlerRequestID = requestIDFrom(r)
				handlerLogID = logging.RequestIDFrom(r.Context())
				handlerHeader = r.Header.Get("X-Custom")
				w.WriteHeader(http.StatusTeapot)
				_, _ = w.Write([]byte("teapot"))
			})

			req := httptest.NewRequest(http.MethodGet, "/some/path", nil)
			if tc.header != "" {
				req.Header.Set("X-Request-Id", tc.header)
			}
			req.Header.Set("X-Custom", "kept")
			rec := httptest.NewRecorder()
			withRequestID(next).ServeHTTP(rec, req)

			id := rec.Header().Get("X-Request-Id")
			if tc.valid {
				if id != tc.header {
					t.Fatalf("X-Request-Id = %q, want caller value %q", id, tc.header)
				}
			} else if id == tc.header || !validRequestID(id) {
				t.Fatalf("X-Request-Id = %q, want a generated valid id replacing %q", id, tc.header)
			}
			if handlerRequestID != id {
				t.Fatalf("handler request id = %q, want %q", handlerRequestID, id)
			}
			if handlerLogID != id {
				t.Fatalf("handler logging id = %q, want %q", handlerLogID, id)
			}
			if handlerHeader != "kept" {
				t.Fatalf("X-Custom = %q, want kept", handlerHeader)
			}
			if rec.Code != http.StatusTeapot || rec.Body.String() != "teapot" {
				t.Fatalf("response = %d %q, want 418 teapot", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestMiddlewareWithSecurityHeadersSetsBeforeHandlerAndPreservesResponse(t *testing.T) {
	t.Parallel()

	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
		"X-Robots-Tag":           "noindex, nofollow",
	}
	seen := make(map[string]string, len(want))
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k := range want {
			seen[k] = w.Header().Get(k)
		}
		w.Header().Set("X-Custom", "kept")
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("body"))
	})

	rec := httptest.NewRecorder()
	withSecurityHeaders(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	for k, v := range want {
		if got := seen[k]; got != v {
			t.Errorf("handler saw %s = %q, want %q", k, got, v)
		}
		if got := rec.Header().Get(k); got != v {
			t.Errorf("response %s = %q, want %q", k, got, v)
		}
	}
	if got := rec.Header().Get("X-Custom"); got != "kept" {
		t.Fatalf("X-Custom = %q, want kept", got)
	}
	if rec.Code != http.StatusTeapot || rec.Body.String() != "body" {
		t.Fatalf("response = %d %q, want 418 body", rec.Code, rec.Body.String())
	}
}

func TestMiddlewareWithRecoverLeavesNormalResponseAlone(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.Header().Set("X-Custom", "kept")
		w.WriteHeader(http.StatusNoContent)
	})

	rec := httptest.NewRecorder()
	withRecover(logger, next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ok", nil))

	if !called {
		t.Fatal("handler was not called")
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("X-Custom"); got != "kept" {
		t.Fatalf("X-Custom = %q, want kept", got)
	}
}

func TestMiddlewareWithRecoverLogsPanicWithRequestID(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})

	req := httptest.NewRequest(http.MethodPost, "/panic", nil)
	req.Header.Set("X-Request-Id", "req-panic-1")
	rec := httptest.NewRecorder()
	withRequestID(withRecover(logger, next)).ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if got := rec.Header().Get("X-Request-Id"); got != "req-panic-1" {
		t.Fatalf("X-Request-Id = %q, want req-panic-1", got)
	}
	var env ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	if env.Error.Code != CodeInternal || env.Error.RequestID != "req-panic-1" ||
		env.Error.Message != "internal error; quote the request id" {
		t.Fatalf("error body = %+v", env.Error)
	}

	record := middlewareLogRecord(t, &logs)
	if record["level"] != "ERROR" || record["msg"] != "handler panic" {
		t.Fatalf("log level/msg = %v/%v, want ERROR handler panic", record["level"], record["msg"])
	}
	for key, want := range map[string]any{
		"event":      "panic",
		"component":  "http",
		"request_id": "req-panic-1",
		"method":     "POST",
		"route":      "/panic",
		"panic":      "boom",
	} {
		if got := record[key]; got != want {
			t.Errorf("log %s = %v, want %v", key, got, want)
		}
	}
	if stack, ok := record["stack"].(string); !ok || stack == "" {
		t.Errorf("log stack = %v, want a non-empty stack", record["stack"])
	}
}

var errMiddlewareWrite = errors.New("write failed")

// middlewareFailingWriter is a ResponseWriter without http.Flusher that fails
// every body write, so the statusWriter wrappers can be exercised on error and
// non-streaming paths.
type middlewareFailingWriter struct {
	header http.Header
	status int
}

func (w *middlewareFailingWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *middlewareFailingWriter) WriteHeader(status int) {
	w.status = status
}

func (w *middlewareFailingWriter) Write([]byte) (int, error) {
	return 2, errMiddlewareWrite
}

func TestMiddlewareStatusWriterTracksStatusBytesAndWriteError(t *testing.T) {
	t.Parallel()

	t.Run("implicit status and flush", func(t *testing.T) {
		t.Parallel()
		rec := httptest.NewRecorder()
		sw := &statusWriter{ResponseWriter: rec}
		n, err := sw.Write([]byte("abc"))
		if err != nil || n != 3 {
			t.Fatalf("Write = %d, %v; want 3, nil", n, err)
		}
		if sw.status != http.StatusOK || sw.bytes != 3 {
			t.Fatalf("status/bytes = %d/%d, want 200/3", sw.status, sw.bytes)
		}
		if sw.Unwrap() != rec {
			t.Fatal("Unwrap did not return the underlying writer")
		}
		sw.Flush()
		if !rec.Flushed {
			t.Fatal("Flush did not forward to the underlying flusher")
		}
	})

	t.Run("first WriteHeader wins", func(t *testing.T) {
		t.Parallel()
		rec := httptest.NewRecorder()
		sw := &statusWriter{ResponseWriter: rec}
		sw.WriteHeader(http.StatusAccepted)
		sw.WriteHeader(http.StatusInternalServerError)
		if sw.status != http.StatusAccepted || rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, recorder = %d, want 202", sw.status, rec.Code)
		}
	})

	t.Run("write error and missing flusher", func(t *testing.T) {
		t.Parallel()
		failing := &middlewareFailingWriter{}
		sw := &statusWriter{ResponseWriter: failing}
		n, err := sw.Write([]byte("payload"))
		if n != 2 || !errors.Is(err, errMiddlewareWrite) {
			t.Fatalf("Write = %d, %v; want 2, %v", n, err, errMiddlewareWrite)
		}
		if sw.status != http.StatusOK || sw.bytes != 2 {
			t.Fatalf("status/bytes = %d/%d, want 200/2", sw.status, sw.bytes)
		}
		sw.Flush() // must be a no-op when the underlying writer cannot flush
	})
}

func TestMiddlewareWithAccessLogSkipsHealthz(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	})

	rec := httptest.NewRecorder()
	withAccessLog(logger, next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if !called {
		t.Fatal("healthz handler was not called")
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if logs.Len() != 0 {
		t.Fatalf("healthz wrote log output %q, want none", logs.String())
	}
}

func TestMiddlewareWithAccessLogRecordsLevelsAndFields(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		status    int
		body      string
		wantLevel string
	}{
		{name: "implicit 200", body: "hello", wantLevel: "DEBUG"},
		{name: "server error", status: http.StatusServiceUnavailable, body: "down", wantLevel: "WARN"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/meta?token=secret", nil)
			req = req.WithContext(context.WithValue(req.Context(), requestIDKey, "req-log-1"))
			rec := httptest.NewRecorder()
			withAccessLog(logger, next).ServeHTTP(rec, req)

			wantStatus := tc.status
			if wantStatus == 0 {
				wantStatus = http.StatusOK
			}
			if rec.Code != wantStatus || rec.Body.String() != tc.body {
				t.Fatalf("response = %d %q, want %d %q", rec.Code, rec.Body.String(), wantStatus, tc.body)
			}

			record := middlewareLogRecord(t, &logs)
			if record["level"] != tc.wantLevel || record["msg"] != "http request" {
				t.Fatalf("log level/msg = %v/%v, want %s http request",
					record["level"], record["msg"], tc.wantLevel)
			}
			for key, want := range map[string]any{
				"event":      "http_request",
				"component":  "http",
				"request_id": "req-log-1",
				"method":     "GET",
				"route":      "/api/v1/meta",
				"status":     float64(wantStatus),
				"bytes":      float64(len(tc.body)),
			} {
				if got := record[key]; got != want {
					t.Errorf("log %s = %v, want %v", key, got, want)
				}
			}
			if duration, ok := record["duration_ms"].(float64); !ok || duration < 0 {
				t.Errorf("log duration_ms = %v, want a non-negative number", record["duration_ms"])
			}
			if strings.Contains(logs.String(), "secret") {
				t.Fatalf("log leaked the query string: %s", logs.String())
			}
		})
	}
}

func middlewareLogRecord(t *testing.T, logs *bytes.Buffer) map[string]any {
	t.Helper()
	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &record); err != nil {
		t.Fatalf("decode log output %q: %v", logs.String(), err)
	}
	return record
}

func TestMiddlewareWithBearerAuthWithoutConfiguredTokenPassesThrough(t *testing.T) {
	t.Parallel()

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("Authorization = %q, want empty", got)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	rec := httptest.NewRecorder()
	withBearerAuth("", next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if !called {
		t.Fatal("handler was not called when no token is configured")
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
}

func TestMiddlewareWithBearerAuthRejectsMissingAndMalformedHeaders(t *testing.T) {
	t.Parallel()

	const token = "correct-token"
	cases := []struct {
		name   string
		header string
		detail string
	}{
		{name: "missing", header: "", detail: "missing bearer token"},
		{name: "no separator", header: "Bearer", detail: "missing bearer token"},
		{name: "scheme only", header: "Bearer ", detail: "missing bearer token"},
		{name: "whitespace token", header: "Bearer    ", detail: "missing bearer token"},
		{name: "wrong scheme", header: "Basic dXNlcjpwYXNz", detail: "missing bearer token"},
		{name: "tab separator", header: "Bearer\tabc", detail: "missing bearer token"},
		{name: "wrong token", header: "Bearer wrong-token", detail: "invalid bearer token"},
		{name: "token is case sensitive", header: "Bearer CORRECT-TOKEN", detail: "invalid bearer token"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			called := false
			next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				called = true
			})
			h := withRequestID(withBearerAuth(token, next))

			req := httptest.NewRequest(http.MethodPost, "/api/v1/action", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			req.Header.Set("X-Request-Id", "req-auth-1")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if called {
				t.Fatal("handler ran despite rejected bearer auth")
			}
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="netweather"` {
				t.Fatalf("WWW-Authenticate = %q", got)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
				t.Fatalf("Content-Type = %q", got)
			}
			var env ErrorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
			}
			if env.Error.Code != CodeUnauthorized || env.Error.Message != tc.detail ||
				env.Error.RequestID != "req-auth-1" {
				t.Fatalf("error body = %+v", env.Error)
			}
			if strings.Contains(rec.Body.String(), token) {
				t.Fatalf("error body leaked the configured token: %s", rec.Body.String())
			}
		})
	}
}

func TestMiddlewareWithBearerAuthAcceptsTokenAndForwardsHeaders(t *testing.T) {
	t.Parallel()

	const token = "s3cr3t-token"
	headers := []string{
		"Bearer " + token,
		"bearer " + token,
		"BEARER   " + token + "  ",
	}

	for _, header := range headers {
		t.Run(header, func(t *testing.T) {
			t.Parallel()

			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				if got := r.Header.Get("Authorization"); got != header {
					t.Errorf("handler Authorization = %q, want %q", got, header)
				}
				if got := r.Header.Get("X-Custom"); got != "kept" {
					t.Errorf("handler X-Custom = %q, want kept", got)
				}
				w.Header().Set("X-Upstream", "seen")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte("ok"))
			})

			req := httptest.NewRequest(http.MethodPost, "/api/v1/action", nil)
			req.Header.Set("Authorization", header)
			req.Header.Set("X-Custom", "kept")
			rec := httptest.NewRecorder()
			withBearerAuth(token, next).ServeHTTP(rec, req)

			if !called {
				t.Fatal("handler was not called with a valid token")
			}
			if rec.Code != http.StatusCreated || rec.Body.String() != "ok" {
				t.Fatalf("response = %d %q, want 201 ok", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("X-Upstream"); got != "seen" {
				t.Fatalf("X-Upstream = %q, want seen", got)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "" {
				t.Fatalf("WWW-Authenticate = %q on success, want empty", got)
			}
		})
	}
}

func TestMiddlewareBearerTokenParsing(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		header string
		want   string
		ok     bool
	}{
		{name: "empty", header: "", want: "", ok: false},
		{name: "short", header: "Bearer", want: "", ok: false},
		{name: "other scheme", header: "Basic abc", want: "", ok: false},
		{name: "empty token", header: "Bearer ", want: "", ok: false},
		{name: "whitespace token", header: "Bearer    ", want: "", ok: false},
		{name: "tab separator", header: "Bearer\tabc", want: "", ok: false},
		{name: "exact", header: "Bearer abc", want: "abc", ok: true},
		{name: "lowercase scheme", header: "bearer abc", want: "abc", ok: true},
		{name: "uppercase scheme with padding", header: "BEARER  abc ", want: "abc", ok: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			got, ok := bearerToken(req)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("bearerToken(%q) = %q, %v; want %q, %v",
					tc.header, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestMiddlewareClientIPFallbacksAndTrustedProxies(t *testing.T) {
	t.Parallel()

	trustedV4 := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	trustedV6 := []netip.Prefix{netip.MustParsePrefix("2001:db8:1::/48")}
	cases := []struct {
		name    string
		remote  string
		xff     string
		trusted []netip.Prefix
		want    string
	}{
		{
			name:   "peer without trusted proxies ignores forwarded header",
			remote: "203.0.113.9:4321",
			xff:    "198.51.100.1",
			want:   "203.0.113.9",
		},
		{
			name:   "remote without port",
			remote: "198.51.100.7",
			want:   "198.51.100.7",
		},
		{
			name:   "empty remote becomes unknown",
			remote: "",
			want:   "unknown",
		},
		{
			name:    "trusted proxy uses rightmost untrusted entry",
			remote:  "10.1.2.3:4321",
			xff:     "203.0.113.5, 198.51.100.20, 10.0.0.8",
			trusted: trustedV4,
			want:    "198.51.100.20",
		},
		{
			name:    "trusted proxy skips empty entries",
			remote:  "10.1.2.3:4321",
			xff:     "198.51.100.20, , 10.0.0.8",
			trusted: trustedV4,
			want:    "198.51.100.20",
		},
		{
			name:    "trusted proxy falls back on malformed chain",
			remote:  "10.1.2.3:4321",
			xff:     "198.51.100.20, not-an-ip",
			trusted: trustedV4,
			want:    "10.1.2.3",
		},
		{
			name:    "trusted proxy falls back when all entries trusted",
			remote:  "10.1.2.3:4321",
			xff:     "10.0.0.8",
			trusted: trustedV4,
			want:    "10.1.2.3",
		},
		{
			name:    "untrusted peer ignores forwarded header",
			remote:  "203.0.113.9:4321",
			xff:     "198.51.100.1",
			trusted: trustedV4,
			want:    "203.0.113.9",
		},
		{
			name:    "trusted ipv6 proxy returns forwarded client",
			remote:  "[2001:db8:1::5]:443",
			xff:     "2001:db8:2::9",
			trusted: trustedV6,
			want:    "2001:db8:2::9",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &server{deps: Deps{TrustedProxies: tc.trusted}}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remote
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := s.clientIP(req); got != tc.want {
				t.Fatalf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}
