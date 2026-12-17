package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordedTargetLogsCall struct {
	minLevel slog.Level
	contains string
	limit    int
}

type recordingTargetLogs struct {
	records     []logging.Record
	panicOnRead bool
	calls       []recordedTargetLogsCall
}

func (f *recordingTargetLogs) Query(minLevel slog.Level, contains string, limit int) []logging.Record {
	f.calls = append(f.calls, recordedTargetLogsCall{
		minLevel: minLevel, contains: contains, limit: limit,
	})
	if f.panicOnRead {
		panic("ring boom")
	}
	return f.records
}

func (f *recordingTargetLogs) Snapshot() []logging.Record { return f.records }
func (f *recordingTargetLogs) Subscribe() (<-chan logging.Record, func()) {
	return nil, func() {}
}
func (f *recordingTargetLogs) Len() int      { return len(f.records) }
func (f *recordingTargetLogs) Capacity() int { return len(f.records) }

func TestTargetLogsReturnsNewestFirstLinesInPageShape(t *testing.T) {
	t.Parallel()

	cet := time.FixedZone("CET", 2*60*60)
	reader := &recordingTargetLogs{records: []logging.Record{
		{
			Time:  time.Date(2026, 12, 15, 12, 0, 0, 0, cet),
			Level: slog.LevelInfo, LevelName: "INFO", Message: "older line",
			Attrs: map[string]string{"z": "last", "a": `first, "x"`},
		},
		{
			Time:  time.Date(2026, 12, 15, 10, 1, 0, 0, time.UTC),
			Level: slog.LevelWarn, LevelName: "WARN", Message: "newest line",
			Attrs: map[string]string{"target": "www.chase.com", "error": "timeout"},
		},
		{
			Time:  time.Date(2026, 12, 15, 10, 2, 0, 0, time.UTC),
			Level: slog.LevelDebug, LevelName: "DEBUG", Message: "no attrs",
		},
	}}
	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "www.chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Ring: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/logs", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	if len(reader.calls) != 1 {
		t.Fatalf("ring reads = %d, want one bounded read", len(reader.calls))
	}
	if got := reader.calls[0]; got != (recordedTargetLogsCall{minLevel: slog.LevelDebug, contains: "www.chase.com", limit: 50}) {
		t.Fatalf("ring read = %+v, want debug and above for the target host with limit 50", got)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Time       string `json:"time"`
		Level      string `json:"level"`
		Message    string `json:"message"`
		Attributes string `json:"attributes"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || env.Meta.Count != 3 {
		t.Fatalf("items = %+v, meta.count = %d; want 3", items, env.Meta.Count)
	}
	want := []struct {
		time, level, message, attributes string
	}{
		{"2026-12-15T10:02:00Z", "DEBUG", "no attrs", ""},
		{"2026-12-15T10:01:00Z", "WARN", "newest line", `error=timeout target=www.chase.com`},
		{"2026-12-15T10:00:00Z", "INFO", "older line", `a=first, "x" z=last`},
	}
	for i, w := range want {
		got := items[i]
		if got.Time != w.time || got.Level != w.level || got.Message != w.message || got.Attributes != w.attributes {
			t.Errorf("item %d = %+v, want %+v", i, got, w)
		}
	}
}

func TestTargetLogsEmptyAndCapAtFifty(t *testing.T) {
	t.Parallel()

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		reader := &recordingTargetLogs{}
		h := targetReadsHandler(t, api.Deps{Targets: targets, Ring: reader})
		rec := do(h, http.MethodGet, "/api/v1/targets/2/logs", testToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
		}
		var env dataEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if string(env.Data) != "[]" || env.Meta.Count != 0 {
			t.Fatalf("data = %s, meta.count = %d; want [] and 0", env.Data, env.Meta.Count)
		}
	})

	t.Run("cap", func(t *testing.T) {
		t.Parallel()
		base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		records := make([]logging.Record, 55)
		for i := range records {
			records[i] = logging.Record{
				Time:      base.Add(time.Duration(i) * time.Minute),
				Level:     slog.LevelInfo,
				LevelName: "INFO",
				Message:   "line-" + string(rune('0'+i/10)) + string(rune('0'+i%10)),
			}
		}
		reader := &recordingTargetLogs{records: records}
		h := targetReadsHandler(t, api.Deps{Targets: targets, Ring: reader})
		rec := do(h, http.MethodGet, "/api/v1/targets/2/logs", testToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
		}
		var env dataEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		var items []struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(env.Data, &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != 50 || env.Meta.Count != 50 {
			t.Fatalf("items = %d, meta.count = %d; want 50", len(items), env.Meta.Count)
		}
		if items[0].Message != "line-54" || items[49].Message != "line-05" {
			t.Fatalf("cap kept wrong rows: first=%q last=%q", items[0].Message, items[49].Message)
		}
	})
}

func TestTargetLogsUnknownTargetIsNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingTargetLogs{}
	h := targetReadsHandler(t, api.Deps{
		Targets: &fakeTargets{rows: map[string]store.TargetRow{}},
		Ring:    reader,
	})
	for _, path := range []string{
		"/api/v1/targets/missing/logs",
		"/api/v1/targets/a/b/logs",
		"/api/v1/targets/2/logs/extra",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404; body=%s", path, rec.Code, rec.Body)
		}
	}
	if len(reader.calls) != 0 {
		t.Fatalf("ring calls = %d, want none for an unknown target", len(reader.calls))
	}
}

func TestTargetLogsFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	validTargets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}

	noTargets := targetReadsHandler(t, api.Deps{Ring: &recordingTargetLogs{}})
	rec := do(noTargets, http.MethodGet, "/api/v1/targets/2/logs", testToken)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Targets are not configured") {
		t.Fatalf("unwired target lookup = %d %s, want 503 targets-not-configured", rec.Code, rec.Body)
	}

	unwired := targetReadsHandler(t, api.Deps{Targets: validTargets})
	rec = do(unwired, http.MethodGet, "/api/v1/targets/2/logs", testToken)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "log ring is not wired") {
		t.Fatalf("unwired log ring = %d %s, want 503 ring-not-wired", rec.Code, rec.Body)
	}

	tests := []struct {
		name   string
		target *fakeTargets
		reader *recordingTargetLogs
	}{
		{
			name:   "target lookup fails",
			target: &fakeTargets{err: errors.New("db down")},
			reader: &recordingTargetLogs{},
		},
		{
			name:   "log ring read panics",
			target: validTargets,
			reader: &recordingTargetLogs{panicOnRead: true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := targetReadsHandler(t, api.Deps{Targets: tc.target, Ring: tc.reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/2/logs", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "ring boom") || strings.Contains(rec.Body.String(), "db down") {
				t.Fatalf("response leaked the internal failure: %s", rec.Body)
			}
		})
	}
}

func TestTargetLogsReadsTheRealRing(t *testing.T) {
	t.Parallel()

	ring := logging.NewRing(20, 0)
	add := func(level slog.Level, msg string, attrs ...slog.Attr) {
		rec := slog.NewRecord(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC), level, msg, 0)
		rec.AddAttrs(attrs...)
		if err := ring.Handle(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
	}
	add(slog.LevelInfo, "matched info", slog.String("target", "chase.com"))
	add(slog.LevelWarn, "other host", slog.String("target", "united.com"))
	add(slog.LevelDebug, "matched debug", slog.String("target", "www.chase.com"))

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Ring: ring})
	rec := do(h, http.MethodGet, "/api/v1/targets/2/logs", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Message != "matched debug" || items[1].Message != "matched info" {
		t.Fatalf("items = %+v, want newest-first debug and info lines for the target host", items)
	}
}

func TestTargetLogsMethodAndAuth(t *testing.T) {
	t.Parallel()

	targets := &fakeTargets{rows: map[string]store.TargetRow{
		"2": {Target: store.Target{ID: "2", Host: "chase.com"}},
	}}
	h := targetReadsHandler(t, api.Deps{Targets: targets, Ring: &recordingTargetLogs{}})
	rec := do(h, http.MethodPost, "/api/v1/targets/2/logs", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/2/logs", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
}
