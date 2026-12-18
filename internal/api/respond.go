package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
)

// Stable error codes. Clients branch on these, never on the message.
const (
	CodeInvalidArgument  = "invalid_argument"
	CodeUnauthorized     = "unauthorized"
	CodeForbidden        = "forbidden"
	CodeNotFound         = "not_found"
	CodeMethodNotAllowed = "method_not_allowed"
	CodeConflict         = "conflict"
	CodePayloadTooLarge  = "payload_too_large"
	CodeUnprocessable    = "unprocessable"
	CodeRateLimited      = "rate_limited"
	CodeInternal         = "internal"
	CodeNotImplemented   = "not_implemented"
	CodeUnavailable      = "unavailable"
)

// Meta is the envelope's non-payload section.
type Meta struct {
	RequestID  string `json:"request_id,omitempty"`
	Count      int    `json:"count,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
	// Verdict is the board's one global verdict (DESIGN.md §3.3). It is set
	// only on the board response; every other endpoint omits it.
	Verdict *VerdictItem `json:"verdict,omitempty"`
}

// VerdictItem is the wire shape of the global verdict. Value is one of the
// eight labels; Detail is the sentence the top bar shows beside it.
type VerdictItem struct {
	Value  string `json:"value"`
	Detail string `json:"detail"`
}

// Envelope is the success shape: {"data": ..., "meta": ...}.
type Envelope struct {
	Data any   `json:"data"`
	Meta *Meta `json:"meta,omitempty"`
}

// ErrorBody is the machine-readable failure shape.
type ErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

// ErrorEnvelope wraps ErrorBody so failures are distinguishable from data.
type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeData emits a success envelope. meta may be nil.
func writeData(w http.ResponseWriter, r *http.Request, data any, meta *Meta) {
	if meta == nil {
		meta = &Meta{}
	}
	if meta.RequestID == "" {
		meta.RequestID = requestIDFrom(r)
	}
	writeJSON(w, http.StatusOK, Envelope{Data: data, Meta: meta})
}

// writeError emits a failure envelope. Detail must be safe to show a caller; it
// is not a place for internal state or wrapped database errors.
func writeError(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	writeJSON(w, status, ErrorEnvelope{Error: ErrorBody{
		Code:      code,
		Message:   detail,
		RequestID: requestIDFrom(r),
	}})
}

// maxActionBody caps a JSON action body (docs/API.md §8). It is deliberately
// small: an action carries a selector and a value, not bulk data.
const maxActionBody = 8 << 10

// errBodyTooLarge is returned when a request body exceeds the handler's cap.
// Handlers map it to payload_too_large rather than a generic parse error.
var errBodyTooLarge = errors.New("request body too large")

// requireJSONContentType accepts only the media type application/json.
// Parameters such as charset are allowed. A missing header, a value
// mime.ParseMediaType cannot parse, or any other type (including a prefix
// such as application/jsonp) is 415 invalid_argument, and the body is left
// unread. false means that response is already written.
func requireJSONContentType(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, r, http.StatusUnsupportedMediaType, CodeInvalidArgument,
			"Content-Type must be application/json")
		return false
	}
	return true
}

// decodeJSONBody reads at most limit bytes, then decodes exactly one JSON
// object with unknown fields rejected. Reading first (rather than decoding a
// stream) makes the cap apply even when the JSON value ends before the limit
// and the rest of the body is whitespace or garbage.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, limit int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return errBodyTooLarge
		}
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("body must contain a single JSON object")
	}
	return nil
}
