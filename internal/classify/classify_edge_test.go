package classify_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/Greg-2600/netweather/internal/classify"
	"github.com/Greg-2600/netweather/internal/state"
)

func TestDecideWithZeroValueInputs(t *testing.T) {
	t.Parallel()

	got := classify.Decide(classify.Expected{}, classify.Response{})
	if got.State != state.Unknown || got.Confidence != classify.Low {
		t.Fatalf("got (%s, %s), want (unknown, low)", got.State, got.Confidence)
	}
	if got.Reason != "unclassified status 0" {
		t.Fatalf("reason = %q, want an unclassified zero status", got.Reason)
	}
}

func TestStatusClassificationBoundaries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status int
		want   state.State
		conf   classify.Confidence
	}{
		{99, state.Unknown, classify.Low},
		{100, state.Degraded, classify.Low},
		{399, state.Degraded, classify.Low},
		{400, state.ConfigError, classify.High},
		{499, state.ConfigError, classify.High},
		{500, state.Down, classify.High},
		{599, state.Down, classify.High},
		{600, state.Unknown, classify.Low},
	}

	for _, tc := range tests {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			t.Parallel()

			got := classify.Decide(classify.Expected{}, classify.Response{Status: tc.status})
			if got.State != tc.want || got.Confidence != tc.conf {
				t.Fatalf("status %d: got (%s, %s), want (%s, %s)",
					tc.status, got.State, got.Confidence, tc.want, tc.conf)
			}
		})
	}
}

func TestPartialResponseSemanticSizeBoundary(t *testing.T) {
	t.Parallel()

	expected := classify.Expected{PartialOK: true, MinBodyBytes: 3}
	for _, tc := range []struct {
		name string
		body string
		want state.State
		conf classify.Confidence
	}{
		{name: "exact minimum", body: "ok!", want: state.Up, conf: classify.High},
		{name: "one byte below minimum", body: "ok", want: state.Degraded, conf: classify.Medium},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := classify.Decide(expected, classify.Response{Status: http.StatusPartialContent, Body: []byte(tc.body)})
			if got.State != tc.want || got.Confidence != tc.conf {
				t.Fatalf("got (%s, %s), want (%s, %s) [%s]",
					got.State, got.Confidence, tc.want, tc.conf, got.Reason)
			}
		})
	}
}

func TestUnknownTransportClassPrecedesMixedHTTPSignals(t *testing.T) {
	t.Parallel()

	got := classify.Decide(
		classify.Expected{Status: []int{201}, BodyContains: "healthy"},
		classify.Response{Status: http.StatusOK, ErrorClass: "custom_transport"},
	)
	if got.State != state.Unknown || got.Confidence != classify.Low {
		t.Fatalf("got (%s, %s), want (unknown, low)", got.State, got.Confidence)
	}
	if got.Reason != "unclassified transport error: custom_transport" {
		t.Fatalf("reason = %q, want the unknown transport class", got.Reason)
	}
}
