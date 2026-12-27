package api_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/ihi"
)

// ihiEnvelope is the /api/v1/ihi success shape as a client sees it. It is
// redeclared here so the tests pin the wire contract, not the Go struct.
type ihiEnvelope struct {
	Data struct {
		Score float64 `json:"score"`
		Parts []struct {
			Name   string  `json:"name"`
			Score  float64 `json:"score"`
			Weight float64 `json:"weight"`
			At     string  `json:"at"`
		} `json:"parts"`
		Dropped []struct {
			Name   string `json:"name"`
			Reason string `json:"reason"`
		} `json:"dropped"`
	} `json:"data"`
	Meta struct {
		RequestID string `json:"request_id"`
	} `json:"meta"`
}

func newIHIHandler(t *testing.T, src api.IHIReader) http.Handler {
	t.Helper()

	h, err := api.New(
		api.Config{Listen: "127.0.0.1:2600", Token: testToken},
		api.Deps{
			Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
			IHI:       src,
			Version:   "test",
			StartedAt: time.Now(),
		},
	)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	return h
}

func doIHI(t *testing.T, h http.Handler, target string, requestID string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	if requestID != "" {
		req.Header.Set("X-Request-Id", requestID)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// A normal summary passes every component through untouched: the handler is a
// formatter, not a calculator. It renders timestamps in UTC RFC 3339 whatever
// zone the evidence arrived in, keeps the source order, and never invents a
// part or a drop.
func TestIHIEndpointFormatsSummaryWithoutRecomputing(t *testing.T) {
	t.Parallel()

	// A part whose evidence is in a +02:00 zone must still render in UTC.
	plus2 := time.FixedZone("UTC+2", 2*60*60)
	at := time.Date(2026, 12, 1, 9, 30, 0, 0, plus2)
	src := &fakeIHI{index: ihi.Index{
		Score: 61.25,
		Parts: []ihi.Part{
			{Name: "Own health", Score: 70, Weight: 0.6, At: at},
			{Name: "External outage severity", Score: 40, Weight: 0.4, At: at},
		},
		Dropped: []ihi.Dropped{
			{Name: "BGP stability", Reason: "stale"},
			{Name: "Peering quality", Reason: ""},
		},
	}}

	rec := doIHI(t, newIHIHandler(t, src), "/api/v1/ihi", "ihi-normal-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	var env ihiEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.Score != 61.25 {
		t.Fatalf("score = %v, want the index score unchanged", env.Data.Score)
	}
	if len(env.Data.Parts) != 2 {
		t.Fatalf("parts = %+v, want 2 in source order", env.Data.Parts)
	}
	if env.Data.Parts[0].Name != "Own health" || env.Data.Parts[1].Name != "External outage severity" {
		t.Fatalf("parts reordered: %+v", env.Data.Parts)
	}
	if env.Data.Parts[0].Score != 70 || env.Data.Parts[0].Weight != 0.6 {
		t.Fatalf("first part not passed through: %+v", env.Data.Parts[0])
	}
	// 09:30 at UTC+2 is 07:30 UTC.
	if env.Data.Parts[0].At != "2026-12-01T07:30:00Z" {
		t.Fatalf("at = %q, want UTC RFC 3339", env.Data.Parts[0].At)
	}
	if len(env.Data.Dropped) != 2 ||
		env.Data.Dropped[0].Name != "BGP stability" || env.Data.Dropped[0].Reason != "stale" ||
		env.Data.Dropped[1].Name != "Peering quality" || env.Data.Dropped[1].Reason != "" {
		t.Fatalf("dropped = %+v", env.Data.Dropped)
	}
	if env.Meta.RequestID != "ihi-normal-1" {
		t.Fatalf("meta.request_id = %q, want the caller's id", env.Meta.RequestID)
	}
}

// An index with nothing in it is still a stated answer: score 0 with empty
// arrays, never null and never an error. A missing panel is data.
func TestIHIEndpointEmptyIndexRendersEmptyArrays(t *testing.T) {
	t.Parallel()

	src := &fakeIHI{index: ihi.Index{}} // zero score, nil Parts, nil Dropped
	rec := doIHI(t, newIHIHandler(t, src), "/api/v1/ihi", "ihi-empty-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"parts":[]`) {
		t.Fatalf("empty parts rendered as non-array: %s", body)
	}
	if !strings.Contains(body, `"dropped":[]`) {
		t.Fatalf("empty dropped rendered as non-array: %s", body)
	}
	var env ihiEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.Score != 0 || len(env.Data.Parts) != 0 || len(env.Data.Dropped) != 0 {
		t.Fatalf("empty index = %+v", env.Data)
	}
}

// The endpoint takes no query parameters. Nonsense parameters must not turn a
// summary into an error or change it: the response is byte-identical to the
// bare request once the request id is pinned.
func TestIHIEndpointIgnoresQueryParameters(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	src := &fakeIHI{index: ihi.Index{
		Score: 80,
		Parts: []ihi.Part{{Name: "Own health", Score: 80, Weight: 1, At: at}},
	}}
	h := newIHIHandler(t, src)

	bare := doIHI(t, h, "/api/v1/ihi", "ihi-query-1")
	if bare.Code != http.StatusOK {
		t.Fatalf("bare status = %d, body = %s", bare.Code, bare.Body)
	}
	for _, target := range []string{
		"/api/v1/ihi?limit=not-a-number",
		"/api/v1/ihi?offset=-5&window=nope",
		"/api/v1/ihi?unknown=1&since=",
		"/api/v1/ihi?score=0&parts=[]",
		"/api/v1/ihi?%zz=broken-escape",
	} {
		rec := doIHI(t, h, target, "ihi-query-1")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body = %s", target, rec.Code, rec.Body)
		}
		if rec.Body.String() != bare.Body.String() {
			t.Fatalf("%s changed the summary:\n got %s\nwant %s", target, rec.Body, bare.Body)
		}
	}
}

// Boundary values travel through the handler unaltered: the index's 0 and 100
// endpoints, a part at exactly zero, and a zero timestamp all render without
// the handler clamping, rejecting, or reformatting them.
func TestIHIEndpointBoundaryValues(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		index     ihi.Index
		wantScore float64
		wantAt    string
	}{
		{
			name:      "score zero",
			index:     ihi.Index{Score: 0},
			wantScore: 0,
		},
		{
			name:      "score hundred",
			index:     ihi.Index{Score: 100},
			wantScore: 100,
		},
		{
			name: "score and part at both ends",
			index: ihi.Index{
				Score: 100,
				Parts: []ihi.Part{
					{Name: "max", Score: 100, Weight: 0.5, At: time.Time{}},
					{Name: "min", Score: 0, Weight: 0.5, At: time.Time{}},
				},
			},
			wantScore: 100,
			wantAt:    "0001-01-01T00:00:00Z",
		},
		{
			name: "fractional boundary weights",
			index: ihi.Index{
				Score: 50,
				Parts: []ihi.Part{
					{Name: "half", Score: 100, Weight: 0.5, At: time.Unix(0, 0).UTC()},
				},
			},
			wantScore: 50,
			wantAt:    "1970-01-01T00:00:00Z",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := doIHI(t, newIHIHandler(t, &fakeIHI{index: tc.index}), "/api/v1/ihi", "ihi-boundary")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
			}
			var env ihiEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if env.Data.Score != tc.wantScore {
				t.Fatalf("score = %v, want %v", env.Data.Score, tc.wantScore)
			}
			for _, p := range env.Data.Parts {
				if p.At != tc.wantAt {
					t.Fatalf("part %q at = %q, want %q", p.Name, p.At, tc.wantAt)
				}
			}
		})
	}
}

// Only GET and HEAD are allowed. Anything else is a stated 405 with an Allow
// header, and the index is never computed for a rejected method.
func TestIHIEndpointRejectsNonGetMethods(t *testing.T) {
	t.Parallel()

	h := newIHIHandler(t, &fakeIHI{index: ihi.Index{Score: 1}})
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := do(h, method, "/api/v1/ihi", testToken)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s status = %d, want 405", method, rec.Code)
		}
		if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
			t.Fatalf("%s Allow = %q", method, got)
		}
		assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
	}

	// HEAD is allowed and answers like GET.
	if rec := do(h, http.MethodHead, "/api/v1/ihi", testToken); rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}

// Auth still guards the endpoint, and an unconfigured index is a stated 503
// with the unavailable code, not a zero score.
func TestIHIEndpointAuthAndUnconfiguredStates(t *testing.T) {
	t.Parallel()

	h := newIHIHandler(t, &fakeIHI{index: ihi.Index{Score: 55}})
	for _, token := range []string{"", "wrong-token"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ihi", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("token %q: status = %d, want 401", token, rec.Code)
		}
		assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)
	}

	unconfigured := newIHIHandler(t, nil)
	rec := do(unconfigured, http.MethodGet, "/api/v1/ihi", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured status = %d, want 503", rec.Code)
	}
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "the health index is not configured") {
		t.Fatalf("unconfigured body = %s", rec.Body)
	}
}
