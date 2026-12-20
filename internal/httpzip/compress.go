// Package httpzip provides a small gzip response middleware for text bodies.
//
// It is deliberately conservative about what it will compress. The browser
// surface renders a CSRF token into every application page and the login page
// also carries the access token, so HTML is never eligible: compressing a body
// that mixes attacker-influenced text with a secret is the BREACH attack. Only
// content types where netweather never places a token are allowed: JSON, plain
// text, CSS, JavaScript, and SVG/XML assets. Callers still decide where to
// mount the middleware; the API mounts it on /api/ and the browser surface
// mounts it around routes whose bodies it knows are non-secret (static files).
package httpzip

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

// compressionThreshold is the documented cut-off: bodies under 1 KiB are not
// worth the header and CPU, and a small response compressed is usually larger.
const compressionThreshold = 1024

// gzipWriterPool reuses compressors between responses. A default gzip.Writer
// allocates the flate hash tables, about 1 MiB, so paying that per response is
// the largest allocation in the HTTP path. Reset makes a used writer safe to
// hand to the next request; the pool is bounded by the number of Ps and the
// garbage collector, so a burst cannot pin an unbounded amount.
var gzipWriterPool = sync.Pool{
	New: func() any {
		return gzip.NewWriter(io.Discard)
	},
}

func getGzipWriter(w io.Writer) *gzip.Writer {
	zw := gzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(w)
	return zw
}

func putGzipWriter(zw *gzip.Writer) {
	// Drop the reference to the response before parking the writer, so a
	// pooled compressor cannot keep a handler's writer alive.
	zw.Reset(io.Discard)
	gzipWriterPool.Put(zw)
}

// compressibleType limits compression to bodies where gzip reliably helps, the
// client expects it, and netweather never embeds a secret. SSE is explicitly
// excluded: compression buffers, and a stream that buffers is not a stream.
// HTML is explicitly excluded for BREACH: every rendered application page and
// the login page carry a CSRF token (login also carries the access token).
// CSV is excluded because the export endpoint is already a streaming download.
func compressibleType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch ct {
	case "application/json",
		"text/plain",
		"text/css",
		"text/javascript",
		"application/javascript",
		"image/svg+xml",
		"application/xml",
		"text/xml":
		return true
	case "text/html", "application/xhtml+xml", "text/event-stream", "text/csv":
		return false
	}
	return strings.HasSuffix(ct, "+json")
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		encoding := strings.TrimSpace(strings.Split(part, ";")[0])
		if strings.EqualFold(encoding, "gzip") {
			return true
		}
	}
	return false
}

// WithCompression gzips eligible bodies above the threshold. It buffers until
// the threshold is crossed, so a small response keeps its exact bytes and
// length. A response that is already encoded, a partial (Range) response, a
// stream, or HTML passes through untouched.
func WithCompression(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The representation depends on Accept-Encoding even when this request
		// does not get gzip, so state that on every response the middleware
		// sees.
		w.Header().Add("Vary", "Accept-Encoding")

		// Range responses must keep their exact byte ranges; gzip would make
		// Content-Range describe the wrong bytes. Serve those as identity.
		if !acceptsGzip(r) || r.Method == http.MethodHead || r.Header.Get("Range") != "" {
			next.ServeHTTP(w, r)
			return
		}

		cw := &compressWriter{ResponseWriter: w}
		defer func() { _ = cw.Close() }()
		next.ServeHTTP(cw, r)
	})
}

type compressWriter struct {
	http.ResponseWriter
	status    int
	headerSet bool
	// wroteHeader is the real header write. It is deferred until the body
	// crosses the threshold, because Content-Encoding must be set before the
	// header reaches the wire.
	wroteHeader bool

	buf      bytes.Buffer
	gz       *gzip.Writer
	disabled bool
	closed   bool
}

func (w *compressWriter) WriteHeader(status int) {
	if w.headerSet {
		return
	}
	w.headerSet = true
	w.status = status

	// Streaming, already-encoded, and partial responses pass through
	// untouched. HTML and other secret-bearing content types are refused by
	// compressibleType.
	if ct := w.Header().Get("Content-Type"); !compressibleType(ct) {
		w.disabled = true
	}
	if w.Header().Get("Content-Encoding") != "" {
		w.disabled = true
	}
	if status == http.StatusPartialContent || w.Header().Get("Content-Range") != "" {
		w.disabled = true
	}
	switch status {
	case http.StatusNoContent, http.StatusNotModified:
		w.disabled = true
	}
	if !w.disabled {
		// The compressed length is unknown until the stream ends.
		w.Header().Del("Content-Length")
	}
	// Do not write the header yet: Write needs the chance to set
	// Content-Encoding when the body crosses the threshold.
}

// commitHeader sends the status line and headers exactly once, before the first
// body byte. Any Content-Encoding decision must already be made.
func (w *compressWriter) commitHeader() {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *compressWriter) Write(p []byte) (int, error) {
	if !w.headerSet {
		w.WriteHeader(http.StatusOK)
	}
	if w.disabled || w.gz != nil {
		return w.writeNow(p)
	}

	// Buffer only enough to make the threshold decision. Keeping the rest out
	// of the buffer bounds it at compressionThreshold even when a handler
	// writes a whole multi-megabyte body in one call.
	room := compressionThreshold - w.buf.Len()
	if len(p) < room {
		w.buf.Write(p)
		return len(p), nil
	}
	w.buf.Write(p[:room])

	w.Header().Set("Content-Encoding", "gzip")
	w.commitHeader()
	w.gz = getGzipWriter(w.ResponseWriter)
	if _, err := w.gz.Write(w.buf.Bytes()); err != nil {
		return 0, err
	}
	w.buf.Reset()
	if len(p) == room {
		return len(p), nil
	}
	n, err := w.gz.Write(p[room:])
	return room + n, err
}

func (w *compressWriter) writeNow(p []byte) (int, error) {
	if w.gz != nil {
		return w.gz.Write(p)
	}
	w.commitHeader()
	return w.ResponseWriter.Write(p)
}

// Flush makes the buffered decision before forwarding: a handler that flushes
// an SSE or streaming response must not have its bytes stuck in this buffer.
func (w *compressWriter) Flush() {
	if !w.headerSet {
		w.WriteHeader(http.StatusOK)
	}
	if w.gz == nil && !w.disabled {
		// Flushing before the threshold means this response is a stream or a
		// small body; either way, send what is buffered as identity.
		w.disabled = true
		if w.buf.Len() > 0 {
			w.commitHeader()
			_, _ = w.ResponseWriter.Write(w.buf.Bytes())
			w.buf.Reset()
		}
	}
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	w.commitHeader()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Close finishes the response. It is safe to call more than once because the
// outermost handler defers it and a handler may have flushed.
func (w *compressWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true

	if w.gz != nil {
		err := w.gz.Close()
		putGzipWriter(w.gz)
		w.gz = nil
		return err
	}
	if w.disabled || w.buf.Len() == 0 {
		// A handler that wrote only a status still needs its headers sent.
		if w.headerSet {
			w.commitHeader()
		}
		return nil
	}
	w.commitHeader()
	_, err := w.ResponseWriter.Write(w.buf.Bytes())
	return err
}

func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
