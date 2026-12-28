package web //nolint:testpackage // request ID middleware and context accessor are unexported

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithRequestID(t *testing.T) {
	tests := []struct {
		name      string
		requestID string
		hasHeader bool
	}{
		{name: "missing"},
		{name: "existing", requestID: "0123456789abcdef", hasHeader: true},
		{name: "invalid", requestID: "not-a-request-id", hasHeader: true},
		{name: "oversized", requestID: strings.Repeat("x", 1024), hasHeader: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var contextID string
			next := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				contextID = requestIDFrom(r)
			})

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.hasHeader {
				req.Header.Set("X-Request-ID", tt.requestID)
			}
			recorder := httptest.NewRecorder()

			withRequestID(next).ServeHTTP(recorder, req)

			responseID := recorder.Header().Get("X-Request-ID")
			if len(responseID) != 16 {
				t.Fatalf("X-Request-ID length = %d, want 16", len(responseID))
			}
			if _, err := hex.DecodeString(responseID); err != nil {
				t.Fatalf("X-Request-ID %q is not hexadecimal: %v", responseID, err)
			}
			if contextID != responseID {
				t.Fatalf("request context id = %q, response id = %q", contextID, responseID)
			}
			if tt.hasHeader && responseID == tt.requestID {
				t.Fatalf("response reused request-supplied id %q", tt.requestID)
			}
		})
	}
}
