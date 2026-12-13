package api //nolint:testpackage // white-box tests cover the SSE tracker's unexported handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

func newTrackerServer(logs *bytes.Buffer) *server {
	logger := slog.New(slog.NewTextHandler(logs, nil))
	return &server{events: newEventLog(16), deps: Deps{Logger: logger}}
}

func trackerEntries(s *server) []logEntry {
	s.events.mu.Lock()
	defer s.events.mu.Unlock()
	return append([]logEntry(nil), s.events.entries...)
}

func TestLogBoardDelta(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		prev        sseStates
		next        sseStates
		wantEvents  []string
		wantTargets []string
	}{
		{
			name:        "a changed target set is a full snapshot",
			prev:        sseStates{"a": {Target: "a", State: "up"}},
			next:        sseStates{"a": {Target: "a", State: "up"}, "b": {Target: "b", State: "down"}},
			wantEvents:  []string{"snapshot"},
			wantTargets: []string{"a", "b"},
		},
		{
			name:        "a removal cannot be expressed as a delta",
			prev:        sseStates{"a": {Target: "a", State: "up"}, "b": {Target: "b", State: "down"}},
			next:        sseStates{"a": {Target: "a", State: "up"}},
			wantEvents:  []string{"snapshot"},
			wantTargets: []string{"a"},
		},
		{
			name: "only the changed targets are emitted in id order",
			prev: sseStates{
				"a": {Target: "a", State: "up"},
				"b": {Target: "b", State: "up"},
				"c": {Target: "c", State: "up"},
			},
			next: sseStates{
				"a": {Target: "a", State: "down"},
				"b": {Target: "b", State: "up"},
				"c": {Target: "c", State: "down"},
			},
			wantEvents:  []string{"state", "state"},
			wantTargets: []string{"a", "c"},
		},
		{
			name:       "an unchanged board emits nothing",
			prev:       sseStates{"a": {Target: "a", State: "up"}},
			next:       sseStates{"a": {Target: "a", State: "up"}},
			wantEvents: nil,
		},
		{
			name:       "the empty board emits nothing",
			wantEvents: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := newTrackerServer(&bytes.Buffer{})
			s.logBoardDelta(tc.prev, tc.next)
			entries := trackerEntries(s)

			if got := trackerEventNames(entries); !slices.Equal(got, tc.wantEvents) {
				t.Fatalf("events = %v, want %v", got, tc.wantEvents)
			}

			var targets []string
			for _, entry := range entries {
				if entry.event == "snapshot" {
					var snap sseSnapshot
					if err := json.Unmarshal(entry.data, &snap); err != nil {
						t.Fatalf("decode snapshot: %v", err)
					}
					for _, target := range snap.Targets {
						targets = append(targets, target.Target)
					}
					continue
				}

				var delta sseState
				if err := json.Unmarshal(entry.data, &delta); err != nil {
					t.Fatalf("decode state: %v", err)
				}
				targets = append(targets, delta.Target)
			}
			if !slices.Equal(targets, tc.wantTargets) {
				t.Fatalf("targets = %v, want %v", targets, tc.wantTargets)
			}
		})
	}
}

func trackerEventNames(entries []logEntry) []string {
	if len(entries) == 0 {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.event)
	}
	return names
}

// trackerIncidents is the read half of the incident log the tracker uses. It
// records the query so the test can assert the stream only asks for open
// incidents, which is the contract the SSE event makes to a client.
type trackerIncidents struct {
	incidents []store.Incident
	err       error
	calls     int
	openOnly  bool
	limit     int
}

func (f *trackerIncidents) Incidents(_ context.Context, openOnly bool, limit int) ([]store.Incident, error) {
	f.calls++
	f.openOnly = openOnly
	f.limit = limit
	return f.incidents, f.err
}

func (f *trackerIncidents) IncidentByID(context.Context, string) (store.Incident, []store.Attribution, []string, error) {
	return store.Incident{}, nil, nil, nil
}

func TestLogIncidents(t *testing.T) {
	t.Parallel()

	opened := time.Date(2026, 12, 12, 9, 30, 0, 0, time.FixedZone("CET", 3600))
	cases := []struct {
		name      string
		reader    IncidentReader
		want      []incidentEvent
		wantLog   string
		wantCalls int
	}{
		{
			name: "no reader is a quiet no-op",
		},
		{
			name:      "a read failure is logged and emits nothing",
			reader:    &trackerIncidents{err: errors.New("disk gone")},
			wantLog:   "incident stream read failed",
			wantCalls: 1,
		},
		{
			name:      "an empty open list emits nothing",
			reader:    &trackerIncidents{},
			wantCalls: 1,
		},
		{
			name: "every open incident is one event",
			reader: &trackerIncidents{incidents: []store.Incident{
				{
					ID:         "inc-1",
					Verdict:    "INCIDENT",
					Scope:      "country",
					ScopeValue: "US",
					Headline:   "3 of 10 targets failing on country=US",
					Confidence: "high",
					OpenedAt:   opened,
				},
				{
					ID:         "inc-2",
					Verdict:    "INCIDENT",
					Scope:      "sector",
					ScopeValue: "banking",
					Headline:   "2 of 8 targets failing on sector=banking",
					Confidence: "medium",
					OpenedAt:   opened.Add(time.Minute),
				},
			}},
			want: []incidentEvent{
				{
					ID:         "inc-1",
					Verdict:    "INCIDENT",
					Scope:      "country",
					ScopeValue: "US",
					Headline:   "3 of 10 targets failing on country=US",
					Confidence: "high",
					OpenedAt:   opened.UTC().Format(time.RFC3339),
				},
				{
					ID:         "inc-2",
					Verdict:    "INCIDENT",
					Scope:      "sector",
					ScopeValue: "banking",
					Headline:   "2 of 8 targets failing on sector=banking",
					Confidence: "medium",
					OpenedAt:   opened.Add(time.Minute).UTC().Format(time.RFC3339),
				},
			},
			wantCalls: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			s := newTrackerServer(&logs)
			s.deps.Incidents = tc.reader
			s.logIncidents(context.Background())

			entries := trackerEntries(s)
			if got := trackerEventNames(entries); len(got) != len(tc.want) {
				t.Fatalf("events = %v, want %d", got, len(tc.want))
			}

			got := make([]incidentEvent, 0, len(entries))
			for _, entry := range entries {
				if entry.event != "incident" {
					t.Fatalf("event = %q, want incident", entry.event)
				}
				var event incidentEvent
				if err := json.Unmarshal(entry.data, &event); err != nil {
					t.Fatalf("decode incident: %v", err)
				}
				got = append(got, event)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("events = %+v, want %+v", got, tc.want)
			}

			if tc.wantLog != "" && !strings.Contains(logs.String(), tc.wantLog) {
				t.Fatalf("logs = %q, want %q", logs.String(), tc.wantLog)
			}
			reader, _ := tc.reader.(*trackerIncidents)
			if reader != nil && reader.calls != tc.wantCalls {
				t.Fatalf("Incidents calls = %d, want %d", reader.calls, tc.wantCalls)
			}
		})
	}
}

func TestLogIncidentsAsksOnlyForOpenIncidents(t *testing.T) {
	t.Parallel()

	reader := &trackerIncidents{}
	s := newTrackerServer(&bytes.Buffer{})
	s.deps.Incidents = reader
	s.logIncidents(context.Background())

	if reader.calls != 1 || !reader.openOnly || reader.limit != 50 {
		t.Fatalf("query = calls %d, openOnly %v, limit %d; want calls 1, openOnly true, limit 50",
			reader.calls, reader.openOnly, reader.limit)
	}
}

func TestAppendJSONDropsUnmarshalableValues(t *testing.T) {
	t.Parallel()

	s := newTrackerServer(&bytes.Buffer{})

	s.appendJSON("bad", math.Inf(1))
	if entries := trackerEntries(s); len(entries) != 0 {
		t.Fatalf("an unmarshalable value emitted %v", entries)
	}

	s.appendJSON("ok", map[string]string{"state": "up"})
	entries := trackerEntries(s)
	if len(entries) != 1 || entries[0].event != "ok" {
		t.Fatalf("events = %+v, want one ok event", entries)
	}
	if got := string(entries[0].data); got != `{"state":"up"}` {
		t.Fatalf("data = %s, want the marshalled value", got)
	}
}
