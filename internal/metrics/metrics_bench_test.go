package metrics_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Greg-2600/netweather/internal/metrics"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

type benchWriter struct {
	header http.Header
	n      int
}

func (w *benchWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *benchWriter) Write(p []byte) (int, error) {
	w.n += len(p)
	return len(p), nil
}

func (w *benchWriter) WriteHeader(int) {}

type benchSource struct {
	counts map[state.State]int
	fleet  store.FleetStats
}

func (b benchSource) StateCounts(context.Context, string) (map[state.State]int, error) {
	return b.counts, nil
}

func (b benchSource) OpenIncidentCount(context.Context) (int, error) { return 3, nil }

func (b benchSource) FleetStats(context.Context, string) (store.FleetStats, error) {
	return b.fleet, nil
}

func (b benchSource) FeedStates(context.Context) ([]store.FeedState, error) {
	return nil, nil
}

// BenchmarkHandler measures one complete Prometheus scrape. The source is
// fixed so the numbers reflect only the exposition rendering.
func BenchmarkHandler(b *testing.B) {
	src := benchSource{
		counts: map[state.State]int{
			state.Up: 84, state.UpReachability: 6, state.Degraded: 4,
			state.Down: 9, state.Blocked: 11, state.Unknown: 2,
			state.ConfigError: 1, state.Unmeasurable: 7,
		},
		fleet: store.FleetStats{
			ByClass: map[string]int{
				"cdn": 12, "cloud": 18, "country": 9, "dns": 8,
				"registry": 6, "service": 21, "transit": 10, "unclassified": 3,
			},
			Total: 124, EffectivePerSecond: 0.41, Blocked: 11,
			Unmeasurable: 7, ASNCount: 58, CountryCount: 23,
			TopASN: 13335, TopASNName: "Cloudflare, Inc.", TopASNCount: 14,
			TopASNShare: 0.113,
		},
	}
	h := metrics.Handler(src, "local")
	req, err := http.NewRequest(http.MethodGet, "/metrics", nil)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	w := &benchWriter{}
	for i := 0; i < b.N; i++ {
		h.ServeHTTP(w, req)
	}
	b.ReportMetric(float64(w.n)/float64(b.N), "body-bytes/op")
}
