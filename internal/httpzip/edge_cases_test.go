package httpzip //nolint:testpackage // white-box tests cover writer and helper internals

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCompressibleTypeNormalizesAndRejectsMalformedValues covers the
// normalization and malformed-input branches of the content-type gate that
// TestCompressibleType does not reach: mixed case, surrounding whitespace,
// stray semicolons, and near-miss values that must stay identity.
func TestCompressibleTypeNormalizesAndRejectsMalformedValues(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"APPLICATION/JSON":                  true,
		"  text/plain  ":                    true,
		"Application/LD+JSON":               true,
		"application/json;":                 true,
		"application/json;;":                true,
		"text/plain charset=utf-8":          false,
		"application/json extra":            false,
		"text/":                             false,
		"+":                                 false,
		";":                                 false,
		",,,":                               false,
		"application/json; charset=":        true,
		"application/vnd.acme.v2+JSON":      true,
		"text/html; charset=UTF-8; x=1":     false,
		"application/octet-stream; charset": false,
	}
	for contentType, want := range tests {
		if got := compressibleType(contentType); got != want {
			t.Errorf("compressibleType(%q) = %v, want %v", contentType, got, want)
		}
	}
}

// TestAcceptsGzipEdgeCases pins the Accept-Encoding parser around case,
// whitespace, empty entries, and near-miss tokens that must not select gzip.
func TestAcceptsGzipEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		header string
		want   bool
	}{
		{"GZIP", true},
		{" GZIP ", true},
		{"GZip", true},
		{"deflate, gzip", true},
		{"gzip;q=0.9", true},
		{",,gzip,,", true},
		{"", false},
		{"identity", false},
		{"gzipx", false},
		{"x-gzip", false},
		{"*", false},
		{"br, deflate", false},
	}
	for _, tc := range tests {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
		if tc.header != "" {
			req.Header.Set("Accept-Encoding", tc.header)
		}
		if got := acceptsGzip(req); got != tc.want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

// TestCompressionEmptyWriteKeepsIdentity covers a handler that calls Write
// with an empty slice: the status still commits as 200 identity and the empty
// body must not become a gzip stream.
func TestCompressionEmptyWriteKeepsIdentity(t *testing.T) {
	t.Parallel()

	rec := serveCompressed(t, "application/json", "", "gzip")
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("an empty body was compressed: %q", got)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("body = %q, want empty", rec.Body.String())
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

// TestCompressionPassesMalformedGzipPayloadsThrough checks that the
// compression middleware treats application/gzip bytes as opaque, even when
// the gzip header, trailer, or checksum is malformed.
func TestCompressionPassesMalformedGzipPayloadsThrough(t *testing.T) {
	t.Parallel()

	plain := bytes.Repeat([]byte("x"), 2*compressionThreshold)
	var valid bytes.Buffer
	zw, err := gzip.NewWriterLevel(&valid, gzip.NoCompression)
	if err != nil {
		t.Fatalf("create gzip writer: %v", err)
	}
	if _, err := zw.Write(plain); err != nil {
		t.Fatalf("write gzip payload: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close gzip payload: %v", err)
	}
	if valid.Len() <= compressionThreshold {
		t.Fatalf("test gzip payload is %d bytes, want more than %d", valid.Len(), compressionThreshold)
	}

	truncated := bytes.Clone(valid.Bytes())
	truncated = truncated[:len(truncated)-1]
	corruptChecksum := bytes.Clone(valid.Bytes())
	corruptChecksum[len(corruptChecksum)-8] ^= 0xff

	for _, tc := range []struct {
		name    string
		payload []byte
	}{
		{name: "truncated header", payload: []byte{0x1f, 0x8b, 0x08}},
		{name: "truncated trailer", payload: truncated},
		{name: "corrupt checksum", payload: corruptChecksum},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := serveCompressed(t, "application/gzip", string(tc.payload), "gzip")
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("malformed gzip payload was compressed: %q", got)
			}
			if !bytes.Equal(rec.Body.Bytes(), tc.payload) {
				t.Fatalf("malformed gzip payload changed: got %d bytes, want %d", rec.Body.Len(), len(tc.payload))
			}
		})
	}
}

// TestCompressionHandlerThatWritesNothing covers a compressible response
// whose handler writes no body at all: the middleware must not invent an
// encoding or a body for it.
func TestCompressionHandlerThatWritesNothing(t *testing.T) {
	t.Parallel()

	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("a bodyless handler was compressed: %q", got)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("body = %q, want empty", rec.Body.String())
	}
}

// TestCompressionJustBelowThresholdStaysIdentity is the boundary one byte
// under compressionThreshold: the whole body must keep its exact bytes.
func TestCompressionJustBelowThresholdStaysIdentity(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("k", compressionThreshold-1)
	rec := serveCompressed(t, "application/json", body, "gzip")

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("a %d-byte body was compressed: %q", len(body), got)
	}
	if rec.Body.String() != body {
		t.Fatalf("a %d-byte body was altered", len(body))
	}
}

// TestCompressionSplitWritesCrossingThreshold exercises writes that land
// exactly on or just past the threshold in separate calls, including the
// len(p) == room path where the second write fills the buffer exactly.
func TestCompressionSplitWritesCrossingThreshold(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		first  int
		second int
	}{
		{"second write fills buffer exactly", 1023, 1},
		{"second write overflows buffer", 1023, 2},
		{"first write tiny, second fills buffer", 1, 1023},
		{"two equal writes reach threshold", 512, 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, strings.Repeat("a", tc.first))
				_, _ = io.WriteString(w, strings.Repeat("b", tc.second))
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
			if want := strings.Repeat("a", tc.first) + strings.Repeat("b", tc.second); string(got) != want {
				t.Fatal("round-trip mismatch across split writes")
			}
		})
	}
}

// TestCompressionBinaryBodyRoundTrips covers a body with invalid UTF-8 bytes:
// the middleware treats bodies as opaque bytes, so the gzip stream must
// reproduce them exactly.
func TestCompressionBinaryBodyRoundTrips(t *testing.T) {
	t.Parallel()

	body := make([]byte, 2*compressionThreshold)
	for i := range body {
		body[i] = byte(i*13 + i/17)
	}
	rec := serveCompressed(t, "text/plain", string(body), "gzip")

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
	if !bytes.Equal(got, body) {
		t.Fatalf("round-trip mismatch: %d vs %d bytes", len(got), len(body))
	}
}

// TestCompressionSkipsContentRangeOnOKStatus covers the Content-Range guard
// on a 200 response: a handler that advertises a range without a 206 status
// still must not be compressed.
func TestCompressionSkipsContentRangeOnOKStatus(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("r", 2*compressionThreshold)
	h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Range", "bytes 0-2047/4096")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("a Content-Range response was compressed: %q", got)
	}
	if rec.Body.String() != body {
		t.Fatal("a Content-Range response body was altered")
	}
}

// TestCompressionWithoutContentTypeStaysIdentity covers a large body whose
// handler never sets Content-Type: the empty type is not compressible, so
// the response passes through untouched.
func TestCompressionWithoutContentTypeStaysIdentity(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("j", compressionThreshold+1)
	rec := serveCompressed(t, "", body, "gzip")

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("a body without Content-Type was compressed: %q", got)
	}
	if rec.Body.String() != body {
		t.Fatal("a body without Content-Type was altered")
	}
}

// failingResponseWriter always fails Write, so the middleware's error paths
// can be observed without a real transport.
type failingResponseWriter struct {
	header http.Header
	err    error
}

func (f *failingResponseWriter) Header() http.Header       { return f.header }
func (f *failingResponseWriter) Write([]byte) (int, error) { return 0, f.err }
func (f *failingResponseWriter) WriteHeader(int)           {}

// TestCompressWriterPropagatesWriteErrors checks that a failing underlying
// writer surfaces its error instead of being swallowed, on both the identity
// (disabled) and the gzip path.
func TestCompressWriterPropagatesWriteErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("write failed")
	big := strings.Repeat("x", 2*compressionThreshold)

	t.Run("disabled path", func(t *testing.T) {
		t.Parallel()

		cw := &compressWriter{ResponseWriter: &failingResponseWriter{header: http.Header{}, err: sentinel}}
		cw.Header().Set("Content-Type", "text/html")
		cw.WriteHeader(http.StatusOK)
		if _, err := cw.Write([]byte(big)); !errors.Is(err, sentinel) {
			t.Fatalf("Write error = %v, want %v", err, sentinel)
		}
	})

	t.Run("gzip path", func(t *testing.T) {
		t.Parallel()

		cw := &compressWriter{ResponseWriter: &failingResponseWriter{header: http.Header{}, err: sentinel}}
		cw.Header().Set("Content-Type", "application/json")
		cw.WriteHeader(http.StatusOK)
		// The gzip writer may buffer, so the error can surface from either
		// Write or the closing flush; one of them must report it.
		_, writeErr := cw.Write([]byte(big))
		closeErr := cw.Close()
		if !errors.Is(writeErr, sentinel) && !errors.Is(closeErr, sentinel) {
			t.Fatalf("Write/Close errors = %v/%v, want %v", writeErr, closeErr, sentinel)
		}
	})
}

// TestGzipWriterPoolResetsBetweenUses checks that a parked writer handed out
// again starts a fresh stream: a missed Reset would splice the second
// response into the first writer's closed stream.
func TestGzipWriterPoolResetsBetweenUses(t *testing.T) {
	t.Parallel()

	var first bytes.Buffer
	zw := getGzipWriter(&first)
	if _, err := zw.Write([]byte("first stream")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	putGzipWriter(zw)

	var second bytes.Buffer
	zw2 := getGzipWriter(&second)
	if _, err := zw2.Write([]byte("second stream")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := zw2.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	putGzipWriter(zw2)

	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"first", first.Bytes(), "first stream"},
		{"second", second.Bytes(), "second stream"},
	} {
		zr, err := gzip.NewReader(bytes.NewReader(tc.data))
		if err != nil {
			t.Fatalf("%s: gzip reader: %v", tc.name, err)
		}
		got, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("%s: decompress: %v", tc.name, err)
		}
		if string(got) != tc.want {
			t.Fatalf("%s stream = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestCompressWriterCloseAfterCompressionIsIdempotent extends the double-Close
// check to a writer that actually produced a gzip stream: the deferred Close
// in the middleware must not double-close or corrupt the stream.
func TestCompressWriterCloseAfterCompressionIsIdempotent(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	cw := &compressWriter{ResponseWriter: rec}
	cw.Header().Set("Content-Type", "application/json")
	cw.WriteHeader(http.StatusOK)
	body := strings.Repeat("x", compressionThreshold+16)
	if _, err := cw.Write([]byte(body)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := cw.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := cw.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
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
		t.Fatal("round-trip mismatch after double Close")
	}
}
