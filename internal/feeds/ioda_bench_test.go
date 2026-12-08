package feeds //nolint:testpackage // the benchmark and allocation guard drive the unexported parser

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// iodaBenchPayload builds a realistic event envelope: 500 rows with the stable
// fields plus an unknown note, which is what the parser must keep in the capped
// payload. The size is close to a busy five-minute IODA poll.
func iodaBenchPayload(events int) []byte {
	type entity struct {
		Type string `json:"type"`
		Code string `json:"code"`
		Name string `json:"name"`
	}
	type event struct {
		ID         int64   `json:"id"`
		Start      int64   `json:"start"`
		Score      float64 `json:"score"`
		Entity     entity  `json:"entity"`
		Datasource string  `json:"datasource"`
		Note       string  `json:"note"`
	}
	rows := make([]event, events)
	for i := range rows {
		rows[i] = event{
			ID:         int64(1000 + i),
			Start:      int64(1794900000 + i),
			Score:      0.5,
			Entity:     entity{Type: "country", Code: "IR", Name: "Iran"},
			Datasource: "bgp",
			Note:       strings.Repeat("x", 500),
		}
	}
	body, err := json.Marshal(map[string]any{"data": rows})
	if err != nil {
		panic(err)
	}
	return body
}

var iodaBenchNow = time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

// BenchmarkIODAParse measures the whole envelope decode and event mapping. The
// parser used to materialise each event as map[string]any and then re-encode
// the map for the stored payload; keeping the original bytes removes both the
// interface tree and the second encode.
func BenchmarkIODAParse(b *testing.B) {
	body := iodaBenchPayload(500)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		events, err := parseIODA(body, iodaBenchNow)
		if err != nil {
			b.Fatal(err)
		}
		if len(events) != 500 {
			b.Fatalf("events = %d, want 500", len(events))
		}
	}
}

// TestIODAParseAllocationBudget guards the map-and-re-encode regression. The
// raw-byte parser stays under 40 allocations per event even with the race
// detector's instrumentation; the old path needed about 45 per event before
// race overhead, mostly for the per-event interface tree and payload encode.
func TestIODAParseAllocationBudget(t *testing.T) {
	body := iodaBenchPayload(500)
	allocs := testing.AllocsPerRun(10, func() {
		events, err := parseIODA(body, iodaBenchNow)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 500 {
			t.Fatalf("events = %d, want 500", len(events))
		}
	})
	if allocs > 40*500 {
		t.Fatalf("parse allocated %.0f times for 500 events, want at most %d", allocs, 40*500)
	}
}

// TestIODAParseKeepsTheRawEventAsPayload documents the representation: the
// stored payload is the upstream event bytes, so unknown fields survive without
// a decode and re-encode. The stable fields are still extracted for the board.
func TestIODAParseKeepsTheRawEventAsPayload(t *testing.T) {
	raw := []byte(`{"id":1001,"start":1794900000,"score":0.87,` +
		`"entity":{"type":"country","code":"IR","name":"Iran"},` +
		`"unknown":{"nested":true}}`)
	event, ok := parseIODAEvent(raw, iodaBenchNow)
	if !ok {
		t.Fatal("a well-formed event was rejected")
	}
	if event.ExternalID != "1001" || event.Country != "IR" || event.Severity != 0.87 {
		t.Fatalf("event fields = %+v", event)
	}
	if event.Payload != string(raw) {
		t.Fatalf("payload = %q, want the original event bytes", event.Payload)
	}
	if !strings.Contains(event.Payload, `"unknown":{"nested":true}`) {
		t.Fatalf("payload lost the unknown field: %s", event.Payload)
	}
	if got := strconv.FormatInt(event.StartedAt.Unix(), 10); got != "1794900000" {
		t.Fatalf("start = %s", got)
	}
}
