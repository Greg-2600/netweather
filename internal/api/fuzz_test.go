//nolint:testpackage // fuzzes the unexported request-body decoder
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

type fuzzJSONNested struct {
	Value string `json:"value"`
}

type fuzzJSONBody struct {
	Target  string          `json:"target"`
	Reason  string          `json:"reason"`
	Enabled bool            `json:"enabled"`
	Count   int             `json:"count"`
	Tags    []string        `json:"tags"`
	Nested  *fuzzJSONNested `json:"nested"`
}

// FuzzDecodeJSONBody checks the shared request-body decoder: arbitrary bytes
// either fail cleanly or produce one known-field JSON object, the size cap is
// enforced, and an accepted body survives a re-encode/decode round trip.
func FuzzDecodeJSONBody(f *testing.F) {
	f.Add([]byte(`{"target":"chase","reason":"maintenance","enabled":true,"count":3,"tags":["a"],"nested":{"value":"v"}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"target":"chase"}`))
	f.Add([]byte(`{"target":"a","target":"b"}`))
	f.Add([]byte(`{"unknown":1}`))
	f.Add([]byte(`{"target":"a"} {"target":"b"}`))
	f.Add([]byte(`{"target":`))
	f.Add([]byte(`[]`))
	f.Add([]byte(" \n\t "))
	f.Add(bytes.Repeat([]byte("x"), 1024))

	f.Fuzz(func(t *testing.T, raw []byte) {
		const limit = 512

		var dst fuzzJSONBody
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/test", bytes.NewReader(raw))
		err := decodeJSONBody(rec, req, limit, &dst)
		if err != nil {
			if errors.Is(err, errBodyTooLarge) && len(raw) <= limit {
				t.Fatalf("body of %d bytes was reported too large for limit %d", len(raw), limit)
			}
			if len(raw) > limit && !errors.Is(err, errBodyTooLarge) {
				t.Fatalf("body of %d bytes returned %v, want errBodyTooLarge", len(raw), err)
			}
			return
		}
		if len(raw) > limit {
			t.Fatalf("accepted a %d-byte body above the %d-byte limit", len(raw), limit)
		}

		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatalf("decoder accepted invalid JSON: %v (input %q)", err, raw)
		}

		encoded, err := json.Marshal(dst)
		if err != nil {
			t.Fatalf("re-encode decoded body: %v", err)
		}
		var again fuzzJSONBody
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/test", bytes.NewReader(encoded))
		if err := decodeJSONBody(rec, req, limit, &again); err != nil {
			t.Fatalf("round trip of %s failed: %v", encoded, err)
		}
		if !reflect.DeepEqual(dst, again) {
			t.Fatalf("round trip changed the body:\nfirst:  %+v\nsecond: %+v", dst, again)
		}
	})
}
