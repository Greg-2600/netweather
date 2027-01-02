package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestTargetHourlyReturnsTheBoundedBuckets(t *testing.T) {
	t.Parallel()

	cet := time.FixedZone("CET", 2*60*60)
	reader := &historyProbes{
		exists: true,
		points: []store.Rollup{
			{
				Bucket: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
				N:      12, Up: 3, Degraded: 1, Down: 8, Ewma50MS: 900, Ewma95MS: 1500,
			},
			{
				Bucket: time.Date(2026, 12, 16, 13, 0, 0, 0, cet),
				N:      5, Up: 4, Blocked: 1, Ewma50MS: 42,
			},
			{
				Bucket: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
				N:      2, Unknown: 2,
			},
		},
	}

	h := targetReadsHandler(t, api.Deps{Probes: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/t1/hourly", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Time         string `json:"time"`
		Observations int    `json:"observations"`
		Up           int    `json:"up"`
		Degraded     int    `json:"degraded"`
		Down         int    `json:"down"`
		Blocked      int    `json:"blocked"`
		Unknown      int    `json:"unknown"`
		Healthy      int    `json:"healthy"`
		Ewma50MS     int    `json:"ewma_50_ms"`
		Ewma95MS     int    `json:"ewma_95_ms"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || env.Meta.Count != 3 {
		t.Fatalf("buckets = %+v, meta.count = %d", items, env.Meta.Count)
	}
	want := []struct {
		time                  string
		n, up, deg, down, blk int
		unknown, healthy      int
		ewma50, ewma95        int
	}{
		{"2026-12-16T10:00:00Z", 12, 3, 1, 8, 0, 0, 4, 900, 1500},
		{"2026-12-16T11:00:00Z", 5, 4, 0, 0, 1, 0, 4, 42, 0},
		{"2026-12-16T12:00:00Z", 2, 0, 0, 0, 0, 2, 0, 0, 0},
	}
	for i, w := range want {
		got := items[i]
		if got.Time != w.time || got.Observations != w.n || got.Up != w.up ||
			got.Degraded != w.deg || got.Down != w.down || got.Blocked != w.blk ||
			got.Unknown != w.unknown || got.Healthy != w.healthy ||
			got.Ewma50MS != w.ewma50 || got.Ewma95MS != w.ewma95 {
			t.Errorf("bucket %d = %+v, want %+v", i, got, w)
		}
	}

	if reader.vantage != "local" {
		t.Errorf("vantage = %q, want local", reader.vantage)
	}
	if reader.resolution != "1h" {
		t.Errorf("resolution = %q, want 1h", reader.resolution)
	}
	if got := reader.to.Sub(reader.from); got != 24*time.Hour {
		t.Errorf("window = %s, want 24 hours", got)
	}

	var shape []map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &shape); err != nil {
		t.Fatal(err)
	}
	wantFields := []string{
		"time", "observations", "up", "degraded", "down", "blocked", "unknown",
		"healthy", "ewma_50_ms", "ewma_95_ms",
	}
	if len(shape) == 0 || len(shape[0]) != len(wantFields) {
		t.Fatalf("first hourly item fields = %v, want exactly %v", shape, wantFields)
	}
	for _, field := range wantFields {
		if _, ok := shape[0][field]; !ok {
			t.Errorf("first hourly item is missing JSON field %q", field)
		}
	}
}

func TestTargetHourlyBucketBoundariesAcrossMidnightAndDST(t *testing.T) {
	t.Parallel()

	edt := time.FixedZone("EDT", -4*60*60)
	est := time.FixedZone("EST", -5*60*60)
	tests := []struct {
		name   string
		points []store.Rollup
		want   []string
	}{
		{
			name: "UTC midnight",
			points: []store.Rollup{
				{Bucket: time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)},
				{Bucket: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
			},
			want: []string{"2026-12-31T23:00:00Z", "2027-01-01T00:00:00Z"},
		},
		{
			name: "repeated local hour at DST fall-back",
			points: []store.Rollup{
				{Bucket: time.Date(2026, 11, 1, 1, 0, 0, 0, edt)},
				{Bucket: time.Date(2026, 11, 1, 1, 0, 0, 0, est)},
			},
			want: []string{"2026-11-01T05:00:00Z", "2026-11-01T06:00:00Z"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reader := &historyProbes{exists: true, points: tc.points}
			h := targetReadsHandler(t, api.Deps{Probes: reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/t1/hourly", testToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
			var env dataEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			var got []struct {
				Time string `json:"time"`
			}
			if err := json.Unmarshal(env.Data, &got); err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("bucket count = %d, want %d; data=%s", len(got), len(tc.want), env.Data)
			}
			for i, want := range tc.want {
				if got[i].Time != want {
					t.Errorf("bucket %d time = %q, want %q", i, got[i].Time, want)
				}
			}
		})
	}
}

func TestTargetHourlyInvalidQueryParametersAreIgnored(t *testing.T) {
	t.Parallel()

	reader := &historyProbes{
		exists: true,
		points: []store.Rollup{{Bucket: time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC), N: 1, Up: 1}},
	}
	h := targetReadsHandler(t, api.Deps{Probes: reader})
	rec := do(h, http.MethodGet,
		"/api/v1/targets/t1/hourly?from=not-a-time&to=also-not-a-time&resolution=quarterly&limit=-1&limit=not-a-number",
		testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Meta.Count != 1 || reader.resolution != "1h" {
		t.Fatalf("query changed hourly result: meta.count=%d resolution=%q", env.Meta.Count, reader.resolution)
	}
}

func TestTargetHourlyEmptyIsAnEmptyList(t *testing.T) {
	t.Parallel()

	h := targetReadsHandler(t, api.Deps{Probes: &historyProbes{exists: true}})
	rec := do(h, http.MethodGet, "/api/v1/targets/t1/hourly", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if string(env.Data) != "[]" || env.Meta.Count != 0 {
		t.Fatalf("empty data = %s, meta.count = %d; want [] and 0", env.Data, env.Meta.Count)
	}
}

func TestTargetHourlyUnknownTargetIsNotFound(t *testing.T) {
	t.Parallel()

	h := targetReadsHandler(t, api.Deps{Probes: &historyProbes{exists: false}})
	rec := do(h, http.MethodGet, "/api/v1/targets/missing/hourly", testToken)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/a/b/hourly", testToken)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("extra path segment status = %d, want 404", rec.Code)
	}
}

func TestTargetHourlyFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	unwired := targetReadsHandler(t, api.Deps{})
	rec := do(unwired, http.MethodGet, "/api/v1/targets/t1/hourly", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired status = %d, want 503", rec.Code)
	}

	tests := []struct {
		name   string
		reader *historyProbes
	}{
		{name: "target lookup fails", reader: &historyProbes{exists: true, existsErr: errors.New("db down")}},
		{name: "hourly read fails", reader: &historyProbes{exists: true, seriesErr: errors.New("db down")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := targetReadsHandler(t, api.Deps{Probes: tc.reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/t1/hourly", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
			}
		})
	}
}

func TestTargetHourlyMethodAndAuth(t *testing.T) {
	t.Parallel()

	h := targetReadsHandler(t, api.Deps{Probes: &historyProbes{exists: true}})
	rec := do(h, http.MethodPost, "/api/v1/targets/t1/hourly", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/t1/hourly", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
}
