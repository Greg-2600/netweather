package feeds //nolint:testpackage // the benchmarks drive the unexported parsers

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

var providerBenchNow = time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

// statuspageBenchPayload builds a summary.json close to a real busy page: many
// incidents, each carrying a long incident_updates history. The adapter only
// keeps six fields and intentionally drops that history, so decoding it into an
// interface tree is pure waste.
func statuspageBenchPayload(incidents, updates int) []byte {
	updatesBody := strings.Repeat("investigating the elevated error rate. ", 8)
	rows := make([]map[string]any, incidents)
	for i := range rows {
		history := make([]map[string]any, updates)
		for j := range history {
			history[j] = map[string]any{
				"id":         "update-" + strconv.Itoa(j),
				"status":     "investigating",
				"body":       updatesBody,
				"created_at": "2026-11-17T09:00:00Z",
				"updated_at": "2026-11-17T09:05:00Z",
				"affected_components": []map[string]any{
					{"code": "payments", "name": "Payments API", "new_status": "partial_outage"},
					{"code": "api", "name": "Public API", "new_status": "degraded_performance"},
				},
			}
		}
		rows[i] = map[string]any{
			"id":               "inc-" + strconv.Itoa(i),
			"name":             "Elevated error rates on the payments API",
			"status":           "investigating",
			"impact":           "major",
			"created_at":       "2026-11-17T10:00:00Z",
			"updated_at":       "2026-11-17T10:30:00Z",
			"shortlink":        "https://stspg.io/example",
			"incident_updates": history,
			"components":       []map[string]any{{"id": "payments", "name": "Payments API"}},
		}
	}
	body, err := json.Marshal(map[string]any{
		"page":      map[string]any{"name": "Example Provider"},
		"incidents": rows,
	})
	if err != nil {
		panic(err)
	}
	return body
}

// gcpBenchPayload builds incidents.json with the long update history and
// location lists that the adapter does not store.
func gcpBenchPayload(incidents, updates int) []byte {
	updateText := strings.Repeat("We are investigating reports of elevated latency. ", 8)
	rows := make([]map[string]any, incidents)
	for i := range rows {
		history := make([]map[string]any, updates)
		for j := range history {
			history[j] = map[string]any{
				"id":        "update-" + strconv.Itoa(j),
				"text":      updateText,
				"begin":     "2026-11-17T09:00:00-08:00",
				"end":       "2026-11-17T09:30:00-08:00",
				"status":    "SERVICE_DEGRADATION",
				"when":      "2026-11-17T09:05:00-08:00",
				"locations": []map[string]any{{"title": "us-east1", "id": "us-east1"}},
			}
		}
		rows[i] = map[string]any{
			"id":            "gcp-" + strconv.Itoa(i),
			"service_name":  "Google Cloud Pub/Sub",
			"external_desc": "Some messages are delayed",
			"begin":         "2026-11-17T10:00:00-08:00",
			"end":           "2026-11-17T11:00:00-08:00",
			"modified":      "2026-11-17T10:30:00-08:00",
			"status_impact": "SERVICE_DEGRADATION",
			"currently_affected_locations": []map[string]any{
				{"title": "us-east1", "id": "us-east1"},
				{"title": "us-central1", "id": "us-central1"},
			},
			"most_recent_update": map[string]any{"text": updateText, "when": "2026-11-17T09:05:00-08:00"},
			"incident_updates":   history,
		}
	}
	body, err := json.Marshal(rows)
	if err != nil {
		panic(err)
	}
	return body
}

func BenchmarkStatuspageParse(b *testing.B) {
	body := statuspageBenchPayload(40, 25)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		events, err := parseStatuspageSummary(body, "status.example.com", providerBenchNow)
		if err != nil {
			b.Fatal(err)
		}
		if len(events) != 40 {
			b.Fatalf("events = %d, want 40", len(events))
		}
	}
}

func BenchmarkGCPStatusParse(b *testing.B) {
	body := gcpBenchPayload(30, 20)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		events, err := parseGCPStatus(body, providerBenchNow)
		if err != nil {
			b.Fatal(err)
		}
		if len(events) != 30 {
			b.Fatalf("events = %d, want 30", len(events))
		}
	}
}

// TestProviderParseAllocationBudgets guards the typed decoders. Decoding the
// summary/incidents envelope into map[string]any materialised every dropped
// incident update and cost roughly 1,100 allocations per Statuspage event and
// 780 per GCP event. The typed paths stay one order of magnitude below that,
// with generous headroom for the race detector's instrumentation.
func TestProviderParseAllocationBudgets(t *testing.T) {
	statuspageBody := statuspageBenchPayload(10, 10)
	allocs := testing.AllocsPerRun(10, func() {
		events, err := parseStatuspageSummary(statuspageBody, "status.example.com", providerBenchNow)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 10 {
			t.Fatalf("events = %d, want 10", len(events))
		}
	})
	if allocs > 40*10 {
		t.Fatalf("statuspage parse allocated %.0f times for 10 events, want at most %d", allocs, 40*10)
	}

	gcpBody := gcpBenchPayload(10, 10)
	allocs = testing.AllocsPerRun(10, func() {
		events, err := parseGCPStatus(gcpBody, providerBenchNow)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 10 {
			t.Fatalf("events = %d, want 10", len(events))
		}
	})
	if allocs > 40*10 {
		t.Fatalf("gcp parse allocated %.0f times for 10 events, want at most %d", allocs, 40*10)
	}
}
