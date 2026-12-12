package web_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/corridor"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/web"
)

// corridorPlans is the resolved sampling plan the page needs to filter history
// to the current endpoint pair and vantage.
type corridorPlans map[string]corridor.Plan

func (p corridorPlans) CorridorPlans(context.Context) map[string]corridor.Plan { return p }

// recordingCorridors captures the series map each page read is given. A page
// that joins history across an endpoint or vantage change would compare unlike
// paths and could fabricate a step change.
type recordingCorridors struct {
	statuses  []store.CorridorStatus
	series    map[string][]store.CorridorSample
	gotStatus map[string]string
	gotSeries map[string]string
}

func (r *recordingCorridors) CorridorStatus(_ context.Context, current ...map[string]string) ([]store.CorridorStatus, error) {
	r.gotStatus = firstSeriesMap(current)
	return r.statuses, nil
}

func (r *recordingCorridors) CorridorSeries(_ context.Context, _ time.Time, current ...map[string]string) (map[string][]store.CorridorSample, error) {
	r.gotSeries = firstSeriesMap(current)
	return r.series, nil
}

func firstSeriesMap(current []map[string]string) map[string]string {
	if len(current) == 0 {
		return nil
	}
	return current[0]
}

// TestCorridorPageShowsTheSampleVantageAndCurrentSeries pins ROADMAP 7.15 on
// the browser page: the Vantage column names the sampler that produced the
// newest sample, a plan with no sample yet still names its resolved vantage,
// and both history reads are filtered to the resolved series key rather than
// joining an old path to a new one.
func TestCorridorPageShowsTheSampleVantageAndCurrentSeries(t *testing.T) {
	started := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	torSeries := "tor:US|us-nyc.example:443,uk-lon.example:443"
	directSeries := "direct|uk-lon.example:443,sg-sin.example:443"
	pendingSeries := "tor:DE|us-sfo.example:443,us-nyc.example:443"

	tor := store.CorridorSample{
		CorridorID: "nyc-lon", TS: started, RTTMS: 120, Loss: 0, OK: true,
		Vantage: "tor:US", Series: torSeries,
	}
	direct := store.CorridorSample{
		CorridorID: "lon-sin", TS: started, RTTMS: 42, Loss: 0, OK: true,
		Vantage: "direct", Series: directSeries,
	}

	reader := &recordingCorridors{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"}, Latest: &tor},
			{Corridor: store.Corridor{ID: "lon-sin", From: "LON", To: "SIN"}, Latest: &direct},
			{Corridor: store.Corridor{ID: "sfo-nyc", From: "SFO", To: "NYC"}},
		},
		series: map[string][]store.CorridorSample{
			"nyc-lon": {{CorridorID: "nyc-lon", TS: started, RTTMS: 120, OK: true, Vantage: "tor:US", Series: torSeries}},
		},
	}
	plans := corridorPlans{
		"nyc-lon": {
			Endpoints: []string{"us-nyc.example:443", "uk-lon.example:443"},
			Vantage:   "tor:US", Series: torSeries,
		},
		"lon-sin": {
			Endpoints: []string{"uk-lon.example:443", "sg-sin.example:443"},
			Vantage:   "direct", Series: directSeries,
		},
		"sfo-nyc": {
			Endpoints: []string{"us-sfo.example:443", "us-nyc.example:443"},
			Vantage:   "tor:DE", Series: pendingSeries,
		},
	}

	m := fixture()
	h, err := web.New(web.Deps{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:        m,
		Watcher:       m,
		Corridors:     reader,
		CorridorPlans: plans,
		Vantage:       "local",
		Token:         testToken,
		Version:       "test",
		StartedAt:     time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/corridors") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	for _, want := range []string{
		"Tor exit US",
		"Vantage tor:US. Series " + torSeries + ".",
		"Direct from monitor",
		"Vantage direct. Series " + directSeries + ".",
		// A configured Tor corridor with no sample yet still names the
		// resolved vantage instead of claiming the direct path sampled it.
		"Tor exit DE",
		"Vantage tor:DE. Series " + pendingSeries + ".",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("corridor page missing %q", want)
		}
	}

	for _, id := range []string{"nyc-lon", "lon-sin", "sfo-nyc"} {
		if got := reader.gotStatus[id]; got != plans[id].Series {
			t.Errorf("CorridorStatus series for %s = %q, want %q", id, got, plans[id].Series)
		}
		if got := reader.gotSeries[id]; got != plans[id].Series {
			t.Errorf("CorridorSeries series for %s = %q, want %q", id, got, plans[id].Series)
		}
	}
}
