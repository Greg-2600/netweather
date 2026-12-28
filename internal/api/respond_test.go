//nolint:testpackage // exercises the unexported respond.go helpers directly
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// respondUnmarshalable always fails to marshal, so writeJSON's encoder hits a
// failure partway through a response.
type respondUnmarshalable struct{}

func (respondUnmarshalable) MarshalJSON() ([]byte, error) {
	return nil, errors.New("boom")
}

type respondErrorReader struct{}

var errRespondRead = errors.New("read failed")

func (respondErrorReader) Read([]byte) (int, error) { return 0, errRespondRead }
func (respondErrorReader) Close() error             { return nil }

type respondTrackedBody struct {
	t     *testing.T
	Reads int
}

func (b *respondTrackedBody) Read(p []byte) (int, error) {
	b.Reads++
	b.t.Errorf("body was read while rejecting a Content-Type")
	return 0, io.EOF
}

func (b *respondTrackedBody) Close() error { return nil }

// newRespondRequest builds a request whose context carries a request ID, the
// way the withRequestID middleware does in production.
func newRespondRequest(t *testing.T, method, target, id string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(method, target, nil)
	if id != "" {
		r = r.WithContext(context.WithValue(r.Context(), requestIDKey, id))
	}
	return r
}

func TestErrorCodesAreStableStrings(t *testing.T) {
	t.Parallel()
	codes := map[string]string{
		CodeInvalidArgument:  "invalid_argument",
		CodeUnauthorized:     "unauthorized",
		CodeForbidden:        "forbidden",
		CodeNotFound:         "not_found",
		CodeMethodNotAllowed: "method_not_allowed",
		CodeConflict:         "conflict",
		CodePayloadTooLarge:  "payload_too_large",
		CodeUnprocessable:    "unprocessable",
		CodeRateLimited:      "rate_limited",
		CodeInternal:         "internal",
		CodeNotImplemented:   "not_implemented",
		CodeUnavailable:      "unavailable",
	}
	for got, want := range codes {
		if got != want {
			t.Errorf("error code = %q, want %q", got, want)
		}
	}
}

func TestMaxActionBodyIsEightKiB(t *testing.T) {
	t.Parallel()
	if maxActionBody != 8<<10 {
		t.Errorf("maxActionBody = %d, want %d", maxActionBody, 8<<10)
	}
}

func TestWriteJSONSetsStatusAndContentType(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	writeJSON(w, http.StatusCreated, map[string]int{"count": 3})

	if w.Code != http.StatusCreated {
		t.Errorf("status = %d, want %d", w.Code, http.StatusCreated)
	}
	if got := w.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json; charset=utf-8")
	}
	if body := strings.TrimSpace(w.Body.String()); body != `{"count":3}` {
		t.Errorf("body = %q, want %q", body, `{"count":3}`)
	}
}

func TestWriteJSONEncodingFailureKeepsHeadersButWritesNoBody(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	// The encoder marshals into a buffer before writing, so a marshal error
	// leaves the status and Content-Type set but the body empty. writeJSON
	// ignores the encode error; the point is that it does not panic or write a
	// partial document.
	writeJSON(w, http.StatusOK, respondUnmarshalable{})

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if got := w.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json; charset=utf-8")
	}
	if w.Body.Len() != 0 {
		t.Errorf("body = %q, want empty after an encode failure", w.Body.String())
	}
}

func TestWriteDataNilMetaGetsRequestID(t *testing.T) {
	t.Parallel()
	r := newRespondRequest(t, http.MethodGet, "/v1/status", "req-1")
	w := httptest.NewRecorder()

	writeData(w, r, map[string]bool{"ok": true}, nil)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	var env struct {
		Data map[string]bool `json:"data"`
		Meta struct {
			RequestID string `json:"request_id"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decoding body: %v", err)
	}
	if !env.Data["ok"] {
		t.Errorf("data = %v, want {\"ok\": true}", env.Data)
	}
	if env.Meta.RequestID != "req-1" {
		t.Errorf("meta.request_id = %q, want %q", env.Meta.RequestID, "req-1")
	}
}

func TestWriteDataKeepsProvidedMetaAndOmitsEmptyFields(t *testing.T) {
	t.Parallel()
	r := newRespondRequest(t, http.MethodGet, "/v1/targets", "req-2")
	meta := &Meta{RequestID: "keep-me", Count: 2, Limit: 50, NextCursor: "c-2"}
	w := httptest.NewRecorder()

	writeData(w, r, []string{"a", "b"}, meta)

	var env struct {
		Data []string `json:"data"`
		Meta struct {
			RequestID  string       `json:"request_id"`
			Count      int          `json:"count"`
			Limit      int          `json:"limit"`
			NextCursor string       `json:"next_cursor"`
			Verdict    *VerdictItem `json:"verdict"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decoding body: %v", err)
	}
	if env.Meta.RequestID != "keep-me" {
		t.Errorf("meta.request_id = %q, want the caller's id to be kept", env.Meta.RequestID)
	}
	if env.Meta.Count != 2 || env.Meta.Limit != 50 || env.Meta.NextCursor != "c-2" {
		t.Errorf("meta = %+v, want count=2 limit=50 next_cursor=c-2", env.Meta)
	}
	if env.Meta.Verdict != nil {
		t.Errorf("meta.verdict = %+v, want omitted", env.Meta.Verdict)
	}
	// A supplied RequestID must not be overwritten from the context.
	if strings.Contains(w.Body.String(), "req-2") {
		t.Errorf("body leaked the context request id: %s", w.Body.String())
	}
}

func TestWriteDataOmitsRequestIDWhenContextHasNone(t *testing.T) {
	t.Parallel()
	r := newRespondRequest(t, http.MethodGet, "/v1/status", "")
	w := httptest.NewRecorder()

	writeData(w, r, Envelope{}, nil)

	if strings.Contains(w.Body.String(), "request_id") {
		t.Errorf("body = %s, want request_id omitted", w.Body.String())
	}
	// meta is always present because writeData substitutes an empty Meta.
	if !strings.Contains(w.Body.String(), `"meta":{}`) {
		t.Errorf("body = %s, want an empty meta object", w.Body.String())
	}
}

func TestWriteErrorShapeAndStatus(t *testing.T) {
	t.Parallel()
	r := newRespondRequest(t, http.MethodGet, "/v1/targets/missing", "req-3")
	w := httptest.NewRecorder()

	writeError(w, r, http.StatusNotFound, CodeNotFound, "target not found")

	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", w.Code, http.StatusNotFound)
	}
	if got := w.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json; charset=utf-8")
	}
	var env ErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decoding body: %v", err)
	}
	if env.Error.Code != CodeNotFound {
		t.Errorf("error.code = %q, want %q", env.Error.Code, CodeNotFound)
	}
	if env.Error.Message != "target not found" {
		t.Errorf("error.message = %q, want %q", env.Error.Message, "target not found")
	}
	if env.Error.RequestID != "req-3" {
		t.Errorf("error.request_id = %q, want %q", env.Error.RequestID, "req-3")
	}
}

func TestWriteErrorOmitsRequestIDWhenContextHasNone(t *testing.T) {
	t.Parallel()
	r := newRespondRequest(t, http.MethodGet, "/v1/status", "")
	w := httptest.NewRecorder()

	writeError(w, r, http.StatusInternalServerError, CodeInternal, "internal failure")

	if strings.Contains(w.Body.String(), "request_id") {
		t.Errorf("body = %s, want request_id omitted", w.Body.String())
	}
}

func TestRequireJSONContentTypeAccepts(t *testing.T) {
	t.Parallel()
	for _, header := range []string{"application/json", "application/json; charset=utf-8"} {
		r := httptest.NewRequest(http.MethodPost, "/v1/targets", nil)
		r.Header.Set("Content-Type", header)
		w := httptest.NewRecorder()
		if !requireJSONContentType(w, r) {
			t.Errorf("requireJSONContentType(%q) = false, want true", header)
		}
		if w.Code != http.StatusOK {
			t.Errorf("requireJSONContentType(%q) wrote status %d, want no response", header, w.Code)
		}
	}
}

func TestRequireJSONContentTypeRejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		header string
		set    bool
	}{
		{name: "missing", set: false},
		{name: "plain text", header: "text/plain", set: true},
		{name: "json prefix lookalike", header: "application/jsonp", set: true},
		{name: "malformed parameter", header: "application/json; charset", set: true},
		{name: "duplicate parameter", header: "application/json; charset=utf-8; charset=ascii", set: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRespondRequest(t, http.MethodPost, "/v1/targets", "req-4")
			if tc.set {
				r.Header.Set("Content-Type", tc.header)
			}
			w := httptest.NewRecorder()

			if requireJSONContentType(w, r) {
				t.Fatal("requireJSONContentType = true, want false")
			}
			if w.Code != http.StatusUnsupportedMediaType {
				t.Errorf("status = %d, want %d", w.Code, http.StatusUnsupportedMediaType)
			}
			var env ErrorEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("decoding body: %v", err)
			}
			if env.Error.Code != CodeInvalidArgument {
				t.Errorf("error.code = %q, want %q", env.Error.Code, CodeInvalidArgument)
			}
			if env.Error.Message != "Content-Type must be application/json" {
				t.Errorf("error.message = %q, want the fixed guidance line", env.Error.Message)
			}
			if env.Error.RequestID != "req-4" {
				t.Errorf("error.request_id = %q, want %q", env.Error.RequestID, "req-4")
			}
		})
	}
}

func TestRequireJSONContentTypeLeavesBodyUnread(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/targets", nil)
	r.Header.Set("Content-Type", "text/plain")
	body := &respondTrackedBody{t: t}
	r.Body = io.NopCloser(body)

	w := httptest.NewRecorder()
	if requireJSONContentType(w, r) {
		t.Fatal("requireJSONContentType = true, want false")
	}
	if body.Reads != 0 {
		t.Errorf("body was read %d times, want 0", body.Reads)
	}
}

type respondAction struct {
	Target string `json:"target"`
	Count  int    `json:"count"`
}

func TestDecodeJSONBodyDecodesSingleObject(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/targets/disable",
		strings.NewReader(`{"target": "t-1", "count": 2}`))
	w := httptest.NewRecorder()
	var dst respondAction

	if err := decodeJSONBody(w, r, maxActionBody, &dst); err != nil {
		t.Fatalf("decodeJSONBody: %v", err)
	}
	if dst.Target != "t-1" || dst.Count != 2 {
		t.Errorf("dst = %+v, want {t-1 2}", dst)
	}
}

func TestDecodeJSONBodyTrailingWhitespaceIsValid(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/targets/disable",
		strings.NewReader("{\"target\": \"t-1\"}  \n\t"))
	w := httptest.NewRecorder()
	var dst respondAction

	if err := decodeJSONBody(w, r, maxActionBody, &dst); err != nil {
		t.Fatalf("decodeJSONBody with trailing whitespace: %v", err)
	}
}

func TestDecodeJSONBodyEnforcesLimitBeforeValueEnds(t *testing.T) {
	t.Parallel()
	// The cap must apply to the whole body, not just the first JSON value: a
	// valid object followed by filler past the limit is still too large.
	body := `{"target": "t-1"}` + strings.Repeat(" ", 64)
	r := httptest.NewRequest(http.MethodPost, "/v1/targets/disable", strings.NewReader(body))
	w := httptest.NewRecorder()
	var dst respondAction

	err := decodeJSONBody(w, r, 32, &dst)
	if !errors.Is(err, errBodyTooLarge) {
		t.Fatalf("decodeJSONBody = %v, want errBodyTooLarge", err)
	}
}

func TestDecodeJSONBodyRejectsUnknownFields(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/targets/disable",
		strings.NewReader(`{"target": "t-1", "surprise": true}`))
	w := httptest.NewRecorder()
	var dst respondAction

	err := decodeJSONBody(w, r, maxActionBody, &dst)
	if err == nil {
		t.Fatal("decodeJSONBody = nil, want an unknown-field error")
	}
	if want := `json: unknown field "surprise"`; err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
}

func TestDecodeJSONBodyRejectsMultipleObjects(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/targets/disable",
		strings.NewReader(`{"target": "t-1"} {"target": "t-2"}`))
	w := httptest.NewRecorder()
	var dst respondAction

	err := decodeJSONBody(w, r, maxActionBody, &dst)
	if err == nil || err.Error() != "body must contain a single JSON object" {
		t.Errorf("error = %v, want the single-object message", err)
	}
}

func TestDecodeJSONBodyRejectsTrailingGarbage(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/targets/disable",
		strings.NewReader(`{"target": "t-1"} not json`))
	w := httptest.NewRecorder()
	var dst respondAction

	err := decodeJSONBody(w, r, maxActionBody, &dst)
	if err == nil || err.Error() != "body must contain a single JSON object" {
		t.Errorf("error = %v, want the single-object message", err)
	}
}

func TestDecodeJSONBodyRejectsMalformedJSON(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/targets/disable",
		strings.NewReader(`{"target": `))
	w := httptest.NewRecorder()
	var dst respondAction

	if err := decodeJSONBody(w, r, maxActionBody, &dst); err == nil {
		t.Fatal("decodeJSONBody = nil, want a syntax error")
	}
}

func TestDecodeJSONBodyPropagatesReadErrors(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/targets/disable", nil)
	r.Body = respondErrorReader{}
	w := httptest.NewRecorder()
	var dst respondAction

	err := decodeJSONBody(w, r, maxActionBody, &dst)
	if !errors.Is(err, errRespondRead) {
		t.Fatalf("decodeJSONBody = %v, want the underlying read error", err)
	}
	if errors.Is(err, errBodyTooLarge) {
		t.Error("a plain read error was misreported as errBodyTooLarge")
	}
}
