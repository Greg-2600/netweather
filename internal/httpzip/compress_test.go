package httpzip //nolint:testpackage // white-box tests cover writer internals

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serveCompressed(t *testing.T, contentType, body string, accept string) *httptest.ResponseRecorder {
	t.Helper()

	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		_, _ = io.WriteString(w, body)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	if accept != "" {
		req.Header.Set("Accept-Encoding", accept)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCompressionLeavesSmallBodiesAlone(t *testing.T) {
	t.Parallel()

	rec := serveCompressed(t, "application/json", `{"ok":true}`, "gzip")
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("small body was compressed: %q", rec.Header().Get("Content-Encoding"))
	}
	if rec.Body.String() != `{"ok":true}` {
		t.Fatalf("body = %q", rec.Body)
	}
	if rec.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("Vary = %q", rec.Header().Get("Vary"))
	}
}

func TestCompressionGzipsLargeJSON(t *testing.T) {
	t.Parallel()

	body := `{"data":"` + strings.Repeat("x", 4096) + `"}`
	rec := serveCompressed(t, "application/json", body, "gzip")

	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q", rec.Header().Get("Content-Encoding"))
	}
	if rec.Header().Get("Content-Length") != "" {
		t.Fatal("a compressed response kept Content-Length")
	}

	reader, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("decompress: %v", err)
	}
	if string(got) != body {
		t.Fatalf("round-trip mismatch: %d vs %d bytes", len(got), len(body))
	}
}

func TestCompressionGzipsLargeStaticTypes(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("body{color:#111}\n", 512)
	for _, ct := range []string{
		"text/css; charset=utf-8",
		"text/javascript; charset=utf-8",
		"application/javascript",
		"image/svg+xml",
		"application/xml",
		"text/xml",
		"text/plain; charset=utf-8",
	} {
		rec := serveCompressed(t, ct, body, "gzip")
		if rec.Header().Get("Content-Encoding") != "gzip" {
			t.Errorf("%s was not compressed", ct)
		}
	}
}

// TestCompressionNeverTouchesHTML pins the BREACH guardrail: every rendered
// application page carries a CSRF token, and the login page also carries the
// access token, so no HTML may be compressed even when it is large.
func TestCompressionNeverTouchesHTML(t *testing.T) {
	t.Parallel()

	body := `<html><body>` + strings.Repeat("x", 4096) + `</body></html>`
	for _, ct := range []string{"text/html; charset=utf-8", "application/xhtml+xml"} {
		rec := serveCompressed(t, ct, body, "gzip")
		if rec.Header().Get("Content-Encoding") != "" {
			t.Errorf("%s was compressed", ct)
		}
		if rec.Body.String() != body {
			t.Errorf("%s body was altered", ct)
		}
	}
}

func TestCompressionHonoursAcceptEncoding(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("a", 4096)

	for _, accept := range []string{"", "identity", "br"} {
		rec := serveCompressed(t, "application/json", body, accept)
		if rec.Header().Get("Content-Encoding") != "" {
			t.Errorf("Accept-Encoding %q compressed the body", accept)
		}
		if rec.Body.Len() != len(body) {
			t.Errorf("Accept-Encoding %q changed the body length", accept)
		}
		if got := rec.Header().Get("Vary"); got != "Accept-Encoding" {
			t.Errorf("Accept-Encoding %q: Vary = %q", accept, got)
		}
	}

	rec := serveCompressed(t, "application/json", body, "br, gzip;q=0.8")
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Error("gzip was not selected from a mixed Accept-Encoding")
	}
}

func TestCompressionNeverTouchesEventStreams(t *testing.T) {
	t.Parallel()

	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = io.WriteString(w, "event: state\ndata: "+strings.Repeat("x", 4096)+"\n\n")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("SSE was compressed: %q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.HasPrefix(rec.Body.String(), "event: state") {
		t.Fatalf("SSE body was altered: %q", rec.Body.String()[:20])
	}
}

func TestCompressionFlushesStreamingBodies(t *testing.T) {
	t.Parallel()

	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "retry: 1000\n\n")
		w.(http.Flusher).Flush()
	}))

	req := httptest.NewRequest(http.MethodGet, "/events", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatal("a flushed stream was compressed")
	}
	if rec.Body.String() != "retry: 1000\n\n" {
		t.Fatalf("flushed body = %q", rec.Body.String())
	}
}

func TestCompressionSkipsHeadAndEncodedResponses(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("b", 4096)

	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	req := httptest.NewRequest(http.MethodHead, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Error("HEAD response was compressed")
	}

	pre := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "br")
		_, _ = io.WriteString(w, body)
	}))
	req = httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	pre.ServeHTTP(rec, req)
	if got := rec.Header().Get("Content-Encoding"); got != "br" {
		t.Fatalf("an already-encoded response changed encoding to %q", got)
	}
}

// TestCompressionSkipsPartialResponses protects static-file range serving:
// Content-Range describes the identity bytes, so a compressed 206 would hand
// the client a range of the wrong representation.
func TestCompressionSkipsPartialResponses(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("c", 4096)

	for name, handler := range map[string]http.HandlerFunc{
		"status-206": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Range", "bytes 0-4095/8192")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, body)
		},
		"range-request": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		},
	} {
		h := WithCompression(handler)
		req := httptest.NewRequest(http.MethodGet, "/static/asset.js", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		if name == "range-request" {
			req.Header.Set("Range", "bytes=0-4095")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Errorf("%s was compressed: %q", name, got)
		}
		if rec.Body.String() != body {
			t.Errorf("%s body was altered", name)
		}
	}
}

func TestCompressibleType(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"application/json":                true,
		"application/json; charset=utf-8": true,
		"application/problem+json":        true,
		"text/plain":                      true,
		"text/css":                        true,
		"text/javascript":                 true,
		"application/javascript":          true,
		"image/svg+xml":                   true,
		"application/xml":                 true,
		"text/xml":                        true,
		"text/html":                       false,
		"text/html; charset=utf-8":        false,
		"application/xhtml+xml":           false,
		"text/event-stream":               false,
		"text/csv":                        false,
		"application/octet-stream":        false,
		"":                                false,
	}
	for contentType, want := range tests {
		if got := compressibleType(contentType); got != want {
			t.Errorf("compressibleType(%q) = %v, want %v", contentType, got, want)
		}
	}
}

// TestCompressionPooledWritersStayIndependent exercises sequential responses
// through the shared pool. A writer that was not Reset would carry the previous
// gzip stream (or its closed state) into the next response.
func TestCompressionPooledWritersStayIndependent(t *testing.T) {
	t.Parallel()

	for i := range 8 {
		body := `{"data":"` + strings.Repeat(string(rune('a'+i)), 4096) + `"}`
		rec := serveCompressed(t, "application/json", body, "gzip")
		if rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("response %d was not compressed", i)
		}
		reader, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatalf("response %d gzip reader: %v", i, err)
		}
		got, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("response %d decompress: %v", i, err)
		}
		if string(got) != body {
			t.Fatalf("response %d round-trip mismatch", i)
		}
	}
}

// TestCompressionSkipsBodylessStatuses covers the 204/304 branch: those
// responses carry no body, so the middleware must not add an encoding or
// discard the handler's Content-Length.
func TestCompressionSkipsBodylessStatuses(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusNoContent, http.StatusNotModified} {
		h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "123")
			w.WriteHeader(status)
		}))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Errorf("status %d was compressed: %q", status, got)
		}
		if rec.Code != status {
			t.Errorf("status = %d, want %d", rec.Code, status)
		}
		if got := rec.Header().Get("Content-Length"); got != "123" {
			t.Errorf("status %d: Content-Length = %q, want 123", status, got)
		}
	}
}

// TestCompressionIgnoresRepeatedWriteHeader pins that a handler calling
// WriteHeader more than once keeps the first status and still compresses.
func TestCompressionIgnoresRepeatedWriteHeader(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("d", 4096)
	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, body)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	reader, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("decompress: %v", err)
	}
	if string(got) != body {
		t.Fatal("round-trip mismatch")
	}
}

// TestCompressionCompressesAtExactThreshold exercises the boundary where the
// first write is exactly compressionThreshold bytes: the buffered portion is
// the whole write and nothing is left to forward.
func TestCompressionCompressesAtExactThreshold(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("e", compressionThreshold)
	rec := serveCompressed(t, "application/json", body, "gzip")

	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	reader, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("decompress: %v", err)
	}
	if string(got) != body {
		t.Fatal("round-trip mismatch")
	}
}

// TestCompressionKeepsCompressingAfterThreshold checks a second write after
// the compressor is already active; it must go straight to the gzip stream.
func TestCompressionKeepsCompressingAfterThreshold(t *testing.T) {
	t.Parallel()

	first := strings.Repeat("f", 2048)
	second := strings.Repeat("g", 512)
	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, first)
		_, _ = io.WriteString(w, second)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	reader, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("decompress: %v", err)
	}
	if string(got) != first+second {
		t.Fatal("round-trip mismatch across two writes")
	}
}

// TestCompressionFlushBeforeWriteSendsIdentity covers a handler that flushes
// before writing any body. The status is committed as identity and later
// bytes pass through untouched.
func TestCompressionFlushBeforeWriteSendsIdentity(t *testing.T) {
	t.Parallel()

	body := `{"ok":true}`
	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, body)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("a flushed response was compressed: %q", got)
	}
	if rec.Body.String() != body {
		t.Fatalf("body = %q, want %q", rec.Body.String(), body)
	}
}

// TestCompressionFlushBelowThresholdSendsBufferedIdentity covers flushing a
// compressible response below the threshold: the buffered bytes become an
// identity response instead of being held until Close.
func TestCompressionFlushBelowThresholdSendsBufferedIdentity(t *testing.T) {
	t.Parallel()

	body := `{"ok":true}`
	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
		w.(http.Flusher).Flush()
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("a below-threshold flush was compressed: %q", got)
	}
	if rec.Body.String() != body {
		t.Fatalf("body = %q, want %q", rec.Body.String(), body)
	}
}

// TestCompressionFlushAfterThresholdKeepsGzip covers flushing a response that
// has already started compressing; the pending compressed bytes must reach the
// client before the stream is closed.
func TestCompressionFlushAfterThresholdKeepsGzip(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("h", 4096)
	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
		w.(http.Flusher).Flush()
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	reader, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("decompress: %v", err)
	}
	if string(got) != body {
		t.Fatal("round-trip mismatch after flush")
	}
}

func TestCompressWriterCloseIsIdempotent(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	cw := &compressWriter{ResponseWriter: rec}
	if err := cw.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := cw.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestCompressWriterUnwrapReturnsNext(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	cw := &compressWriter{ResponseWriter: rec}
	if got := cw.Unwrap(); got != rec {
		t.Fatalf("Unwrap() = %v, want the wrapped writer", got)
	}
}

func TestCompressWriterCommitHeaderDefaultsToOK(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	cw := &compressWriter{ResponseWriter: rec}
	cw.commitHeader()
	cw.commitHeader()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestCompressionOverARealServerKeepsJSONReadable(t *testing.T) {
	t.Parallel()

	body := `{"data":"` + strings.Repeat("x", 4096) + `"}`
	srv := httptest.NewServer(WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})))
	defer srv.Close()

	// An explicit Accept-Encoding means the caller decompresses; the wire must
	// carry both the header and the bytes. Before the header was deferred, this
	// response had gzip bytes with no Content-Encoding and every client saw
	// binary garbage.
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if got := resp.Header.Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding on the wire = %q, want gzip", got)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("body is not gzip: %v", err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != body {
		t.Fatalf("decompressed body = %d bytes, want %d", len(plain), len(body))
	}

	// A default client asks for gzip and transparently decompresses. A JSON
	// decoder on that client is the check that a real API consumer would make.
	resp2, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp2.Body.Close() }()
	var decoded map[string]string
	if err := json.NewDecoder(resp2.Body).Decode(&decoded); err != nil {
		t.Fatalf("a compressed API response was not readable: %v", err)
	}
	if decoded["data"] != strings.Repeat("x", 4096) {
		t.Fatal("the decoded payload is not the one that was written")
	}
}
