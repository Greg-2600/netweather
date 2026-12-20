package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordedGroupHistoryCall struct {
	ids        []string
	vantage    string
	resolution string
	from, to   time.Time
}

type recordedGroupBatch struct {
	series map[string][]store.Rollup
	err    error
	calls  []recordedGroupHistoryCall
}

func (f *recordedGroupBatch) SeriesForTargets(_ context.Context, ids []string, vantage, resolution string, from, to time.Time) (map[string][]store.Rollup, error) {
	f.calls = append(f.calls, recordedGroupHistoryCall{
		ids: append([]string(nil), ids...), vantage: vantage,
		resolution: resolution, from: from, to: to,
	})
	if f.err != nil {
		return nil, f.err
	}
	return f.series, nil
}

func groupHistoryFixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "1", Name: "Bank A", Sector: "financial/banking", Country: "US", State: board.StateUp},
		board.Target{ID: "2", Name: "Bank B", Sector: "financial/banking", Country: "us", State: board.StateDown},
		board.Target{ID: "3", Name: "Quiet bank", Sector: "financial/banking", Country: "US", State: board.StateDown, Measurability: "unmeasurable"},
		board.Target{ID: "4", Name: "Unmeasurable state", Sector: "financial/banking", Country: "US", State: board.StateUnmeasurable},
		board.Target{ID: "5", Name: "Airline", Sector: "airline", Country: "DE", State: board.StateUp},
		board.Target{ID: "6", Name: "No sector", Country: "", State: board.StateUp},
	)
}

func groupHistoryHandler(t *testing.T, source board.Source, batch api.SeriesBatchReader) http.Handler {
	t.Helper()
	return targetReadsHandler(t, api.Deps{Source: source, SeriesBatch: batch})
}

func TestGroupHistorySectorSumsJudgedMembers(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
	batch := &recordedGroupBatch{series: map[string][]store.Rollup{
		"1": {{Bucket: day, N: 4, Up: 4}},
		"2": {{Bucket: day, N: 2, Down: 2}},
		// Unmeasurable targets are excluded from the group read, so this
		// rollup must never leak into the group's day.
		"3": {{Bucket: day, N: 100, Up: 100}},
		"4": {{Bucket: day, N: 100, Up: 100}},
	}}
	h := groupHistoryHandler(t, groupHistoryFixture(), batch)

	rec := do(h, http.MethodGet, "/api/v1/sectors/financial/banking/history", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Meta.Count != 30 {
		t.Fatalf("meta.count = %d, want 30", env.Meta.Count)
	}
	var days []struct {
		Date     string `json:"date"`
		Judged   int    `json:"judged"`
		Up       int    `json:"up"`
		Degraded int    `json:"degraded"`
		Down     int    `json:"down"`
		State    string `json:"state"`
	}
	if err := json.Unmarshal(env.Data, &days); err != nil {
		t.Fatal(err)
	}
	if len(days) != 30 {
		t.Fatalf("days = %d, want 30", len(days))
	}
	if days[0].Date >= days[len(days)-1].Date {
		t.Fatalf("days are not oldest first: %s .. %s", days[0].Date, days[len(days)-1].Date)
	}
	var got *struct {
		Date     string `json:"date"`
		Judged   int    `json:"judged"`
		Up       int    `json:"up"`
		Degraded int    `json:"degraded"`
		Down     int    `json:"down"`
		State    string `json:"state"`
	}
	for i := range days {
		if days[i].Date == day.Format("2006-01-02") {
			got = &days[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("response has no row for %s", day.Format("2006-01-02"))
	}
	if got.Judged != 6 || got.Up != 4 || got.Down != 2 || got.Degraded != 0 || got.State != "degraded" {
		t.Fatalf("summed day = %+v, want judged 6 up 4 down 2 degraded", got)
	}

	if len(batch.calls) != 1 {
		t.Fatalf("batch reads = %d, want one group read", len(batch.calls))
	}
	call := batch.calls[0]
	ids := append([]string(nil), call.ids...)
	sort.Strings(ids)
	if strings.Join(ids, ",") != "1,2" || call.vantage != "local" || call.resolution != "1d" {
		t.Fatalf("group read = %+v, want members 1,2 at local/1d", call)
	}
	if got := call.to.Sub(call.from); got != 30*24*time.Hour {
		t.Fatalf("window = %s, want 30 days", got)
	}
}

func TestGroupHistoryCountryIsCaseInsensitive(t *testing.T) {
	t.Parallel()

	day := time.Now().UTC().AddDate(0, 0, -1)
	batch := &recordedGroupBatch{series: map[string][]store.Rollup{
		"1": {{Bucket: day, N: 3, Up: 3}},
		"2": {{Bucket: day, N: 1, Degraded: 1}},
	}}
	h := groupHistoryHandler(t, groupHistoryFixture(), batch)
	rec := do(h, http.MethodGet, "/api/v1/countries/us/history", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var days []struct {
		Date   string `json:"date"`
		Judged int    `json:"judged"`
		Up     int    `json:"up"`
		Down   int    `json:"down"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(env.Data, &days); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range days {
		if d.Date == day.Format("2006-01-02") {
			found = true
			if d.Judged != 4 || d.Up != 3 || d.Down != 0 || d.State != "up" {
				t.Fatalf("country day = %+v, want judged 4 up 3", d)
			}
			break
		}
	}
	if !found {
		t.Fatalf("response has no row for %s", day.Format("2006-01-02"))
	}
	if len(batch.calls) != 1 {
		t.Fatalf("batch reads = %d, want one", len(batch.calls))
	}
	ids := append([]string(nil), batch.calls[0].ids...)
	sort.Strings(ids)
	if strings.Join(ids, ",") != "1,2" {
		t.Fatalf("country read ids = %v, want the two judged US targets", ids)
	}
}

func TestGroupHistoryKnownGroupWithNoRollupsIsThirtyNoDataDays(t *testing.T) {
	t.Parallel()

	batch := &recordedGroupBatch{}
	h := groupHistoryHandler(t, groupHistoryFixture(), batch)
	rec := do(h, http.MethodGet, "/api/v1/sectors/airline/history", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var days []struct {
		Date   string `json:"date"`
		Judged int    `json:"judged"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(env.Data, &days); err != nil {
		t.Fatal(err)
	}
	if len(days) != 30 {
		t.Fatalf("days = %d, want 30", len(days))
	}
	for _, d := range days {
		if d.Judged != 0 || d.State != "no data" {
			t.Fatalf("day %s = %+v, want no data", d.Date, d)
		}
	}
}

func TestGroupHistoryUnknownOrSyntheticGroupIsNotFound(t *testing.T) {
	t.Parallel()

	batch := &recordedGroupBatch{}
	h := groupHistoryHandler(t, groupHistoryFixture(), batch)
	for _, path := range []string{
		"/api/v1/sectors/missing/history",
		"/api/v1/countries/zz/history",
		"/api/v1/sectors/other/history",
		"/api/v1/sectors/history",
		"/api/v1/countries/none/history",
		"/api/v1/sectors/financial/banking/other",
	} {
		rec := do(h, http.MethodGet, path, testToken)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404; body=%s", path, rec.Code, rec.Body)
		}
	}
	if len(batch.calls) != 0 {
		t.Fatalf("batch reads = %d, want no read for unknown or synthetic groups", len(batch.calls))
	}
}

func TestGroupHistoryFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	t.Run("no source", func(t *testing.T) {
		t.Parallel()
		h := groupHistoryHandler(t, nil, &recordedGroupBatch{})
		rec := do(h, http.MethodGet, "/api/v1/sectors/financial/banking/history", testToken)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
		}
	})

	t.Run("snapshot fails", func(t *testing.T) {
		t.Parallel()
		h := groupHistoryHandler(t, failingSource{}, &recordedGroupBatch{})
		rec := do(h, http.MethodGet, "/api/v1/sectors/financial/banking/history", testToken)
		if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "boom") {
			t.Fatalf("status = %d, body=%s; want 503 without internal error", rec.Code, rec.Body)
		}
	})

	t.Run("batch reader missing", func(t *testing.T) {
		t.Parallel()
		h := groupHistoryHandler(t, groupHistoryFixture(), nil)
		rec := do(h, http.MethodGet, "/api/v1/sectors/financial/banking/history", testToken)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
		}
	})

	t.Run("daily read fails", func(t *testing.T) {
		t.Parallel()
		h := groupHistoryHandler(t, groupHistoryFixture(), &recordedGroupBatch{err: errors.New("db down")})
		rec := do(h, http.MethodGet, "/api/v1/sectors/financial/banking/history", testToken)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
		}
	})
}

func TestGroupHistoryNeedsBearerAndGETOrHEAD(t *testing.T) {
	t.Parallel()

	h := groupHistoryHandler(t, groupHistoryFixture(), &recordedGroupBatch{})
	rec := do(h, http.MethodGet, "/api/v1/sectors/financial/banking/history", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d, want 401", rec.Code)
	}
	rec = do(h, http.MethodPost, "/api/v1/sectors/financial/banking/history", testToken)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q, want 405 GET, HEAD", rec.Code, rec.Header().Get("Allow"))
	}
	rec = do(h, http.MethodHead, "/api/v1/countries/US/history", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD = %d, want 200", rec.Code)
	}
}
