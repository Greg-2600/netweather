package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

type historyProbes struct {
	exists     bool
	existsErr  error
	points     []store.Rollup
	seriesErr  error
	vantage    string
	resolution string
	from, to   time.Time
}

func (p *historyProbes) TargetExists(context.Context, string) (bool, error) {
	return p.exists, p.existsErr
}

func (p *historyProbes) RecentProbes(context.Context, string, string, int) ([]store.ProbeRow, error) {
	return nil, nil
}

func (p *historyProbes) Series(_ context.Context, _, vantage, resolution string, from, to time.Time) ([]store.Rollup, error) {
	p.vantage = vantage
	p.resolution = resolution
	p.from = from
	p.to = to
	return p.points, p.seriesErr
}

func targetHistory(t *testing.T, reader *historyProbes) []byte {
	t.Helper()

	h := targetReadsHandler(t, api.Deps{Probes: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/t1/history", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func TestTargetHistoryReturnsTheThirtyDayStrip(t *testing.T) {
	t.Parallel()

	day := func(daysAgo int) time.Time {
		now := time.Now().UTC()
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -daysAgo)
	}
	upDay := day(5)
	degradedDay := day(6)
	reader := &historyProbes{
		exists: true,
		points: []store.Rollup{
			{Bucket: upDay, N: 4, Up: 3, Degraded: 1},
			{Bucket: degradedDay, N: 3, Up: 1, Down: 2},
			// Unknown and blocked observations are not judged.
			{Bucket: day(7), N: 6, Unknown: 4, Blocked: 2},
		},
	}

	var days []struct {
		Date     string `json:"date"`
		Judged   int    `json:"judged"`
		Up       int    `json:"up"`
		Degraded int    `json:"degraded"`
		Down     int    `json:"down"`
		State    string `json:"state"`
	}
	if err := json.Unmarshal(targetHistory(t, reader), &days); err != nil {
		t.Fatal(err)
	}
	if len(days) != 30 {
		t.Fatalf("days = %d, want 30", len(days))
	}
	if days[0].Date >= days[len(days)-1].Date {
		t.Fatalf("days are not oldest first: %s .. %s", days[0].Date, days[len(days)-1].Date)
	}
	byDate := make(map[string]int, len(days))
	for i, day := range days {
		byDate[day.Date] = i
	}
	up := days[byDate[upDay.Format("2006-01-02")]]
	if up.State != "up" || up.Judged != 4 || up.Up != 3 || up.Degraded != 1 || up.Down != 0 {
		t.Fatalf("healthy day = %+v", up)
	}
	down := days[byDate[degradedDay.Format("2006-01-02")]]
	if down.State != "down" || down.Judged != 3 || down.Up != 1 || down.Down != 2 {
		t.Fatalf("mostly-down day = %+v", down)
	}
	empty := days[byDate[day(7).Format("2006-01-02")]]
	if empty.State != "no data" || empty.Judged != 0 {
		t.Fatalf("unjudged day = %+v", empty)
	}

	if reader.vantage != "local" {
		t.Errorf("vantage = %q, want local", reader.vantage)
	}
	if reader.resolution != "1d" {
		t.Errorf("resolution = %q, want 1d", reader.resolution)
	}
	if got := reader.to.Sub(reader.from); got != 30*24*time.Hour {
		t.Errorf("window = %s, want 30 days", got)
	}
}

func TestTargetHistoryEmptyHistoryIsThirtyNoDataRows(t *testing.T) {
	t.Parallel()

	var days []struct {
		Date   string `json:"date"`
		Judged int    `json:"judged"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(targetHistory(t, &historyProbes{exists: true}), &days); err != nil {
		t.Fatal(err)
	}
	if len(days) != 30 {
		t.Fatalf("days = %d, want 30", len(days))
	}
	for _, day := range days {
		if day.State != "no data" || day.Judged != 0 {
			t.Fatalf("day %s = %+v, want no data", day.Date, day)
		}
	}
}

func TestTargetHistoryUnknownTargetIsNotFound(t *testing.T) {
	t.Parallel()

	h := targetReadsHandler(t, api.Deps{Probes: &historyProbes{exists: false}})
	rec := do(h, http.MethodGet, "/api/v1/targets/missing/history", testToken)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body)
	}
}

func TestTargetHistoryFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		reader *historyProbes
	}{
		{name: "target lookup fails", reader: &historyProbes{exists: true, existsErr: errors.New("db down")}},
		{name: "daily read fails", reader: &historyProbes{exists: true, seriesErr: errors.New("db down")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := targetReadsHandler(t, api.Deps{Probes: tc.reader})
			rec := do(h, http.MethodGet, "/api/v1/targets/t1/history", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
			}
		})
	}
}

func TestTargetHistoryNeedsTheReaderAndGET(t *testing.T) {
	t.Parallel()

	unwired := targetReadsHandler(t, api.Deps{})
	rec := do(unwired, http.MethodGet, "/api/v1/targets/t1/history", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired status = %d, want 503", rec.Code)
	}

	h := targetReadsHandler(t, api.Deps{Probes: &historyProbes{exists: true}})
	rec = do(h, http.MethodPost, "/api/v1/targets/t1/history", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}
