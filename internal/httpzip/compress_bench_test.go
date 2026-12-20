package httpzip //nolint:testpackage // benchmark drives the middleware internals

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// discardResponseWriter drops the body so the benchmark measures the
// middleware rather than a recorder's copy of the compressed bytes.
type discardResponseWriter struct {
	header http.Header
}

func newDiscardResponseWriter() *discardResponseWriter {
	return &discardResponseWriter{header: make(http.Header)}
}

func (d *discardResponseWriter) Header() http.Header         { return d.header }
func (d *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardResponseWriter) WriteHeader(int)             {}
func (d *discardResponseWriter) Flush()                      {}

// BenchmarkCompressionLargeJSON measures one gzipped API response, the shape
// the board and history endpoints serve. It is the benchmark behind the writer
// pool: the default flate tables are hundreds of KiB per writer.
func BenchmarkCompressionLargeJSON(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"4KiB", 4 << 10},
		{"32KiB", 32 << 10},
		{"128KiB", 128 << 10},
	} {
		b.Run(tc.name, func(b *testing.B) {
			body := []byte(`{"data":"` + strings.Repeat("x", tc.size) + `"}`)
			h := WithCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
			}))
			req := httptest.NewRequest(http.MethodGet, "/api/v1/board", nil)
			req.Header.Set("Accept-Encoding", "gzip")

			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			b.ResetTimer()
			for range b.N {
				rec := newDiscardResponseWriter()
				h.ServeHTTP(rec, req)
			}
		})
	}
}

// BenchmarkGzipWriterAlloc isolates the raw writer allocation, so the PR can
// state the per-writer bytes independent of the HTTP middleware.
func BenchmarkGzipWriterAlloc(b *testing.B) {
	body := []byte(strings.Repeat("x", 32<<10))
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for range b.N {
		zw := gzip.NewWriter(io.Discard)
		_, _ = zw.Write(body)
		_ = zw.Close()
	}
}
