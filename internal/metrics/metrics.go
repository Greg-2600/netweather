// Package metrics exposes aggregate Prometheus text. It deliberately has no
// per-target labels: labels multiplied across the fleet are a cardinality
// incident, and the point of the endpoint is fleet-level health, not a second
// board.
package metrics

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"sync"

	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

// Source is the aggregate data the endpoint needs.
type Source interface {
	StateCounts(ctx context.Context, vantageID string) (map[state.State]int, error)
	OpenIncidentCount(ctx context.Context) (int, error)
	// FleetStats supplies the DESIGN.md §6.4 view: class counts, scheduled
	// rate, blocked share, and coverage. It carries no per-target data.
	FleetStats(ctx context.Context, vantageID string) (store.FleetStats, error)
	// FeedStates supplies the existing feed-health rows so a silent feed can
	// be alerted on. It carries only the feed name, never an event payload.
	FeedStates(ctx context.Context) ([]store.FeedState, error)
}

var stateOrder = []state.State{
	state.Up, state.UpReachability, state.Degraded, state.Down,
	state.Blocked, state.Unknown, state.ConfigError, state.Unmeasurable,
}

// maxPooledScratch bounds what a scrape may leave in the pool. The usual
// exposition is a few kilobytes; an unusually large class set can allocate a
// bigger buffer, but it is not worth pinning between scrapes.
const maxPooledScratch = 64 << 10

// scrapeScratch is the reusable render buffer. classes holds map keys while
// rendering, so it is cleared before the scratch goes back to the pool.
type scrapeScratch struct {
	body    []byte
	classes []string
}

var scrapePool = sync.Pool{
	New: func() any {
		return &scrapeScratch{
			body:    make([]byte, 0, 2048),
			classes: make([]string, 0, 16),
		}
	},
}

// Handler returns the /metrics handler for one vantage.
func Handler(src Source, vantage string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counts, err := src.StateCounts(r.Context(), vantage)
		if err != nil {
			http.Error(w, "metrics unavailable", http.StatusServiceUnavailable)
			return
		}
		open, err := src.OpenIncidentCount(r.Context())
		if err != nil {
			http.Error(w, "metrics unavailable", http.StatusServiceUnavailable)
			return
		}
		fleet, err := src.FleetStats(r.Context(), vantage)
		if err != nil {
			http.Error(w, "metrics unavailable", http.StatusServiceUnavailable)
			return
		}
		feeds, err := src.FeedStates(r.Context())
		if err != nil {
			http.Error(w, "metrics unavailable", http.StatusServiceUnavailable)
			return
		}

		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

		// Render the exposition into one pooled buffer and write it once. A
		// scrape is dozens of short lines; one ResponseWriter write keeps the
		// body a single piece and avoids a formatting pass per line. Reusing
		// the buffer keeps a periodic scrape out of the allocation path.
		sc := scrapePool.Get().(*scrapeScratch)
		out := sc.body[:0]
		classes := sc.classes[:0]

		out = append(out, "# HELP netweather_targets Number of targets by state.\n"...)
		out = append(out, "# TYPE netweather_targets gauge\n"...)
		for _, s := range stateOrder {
			out = append(out, "netweather_targets{state="...)
			out = strconv.AppendQuote(out, string(s))
			out = append(out, "} "...)
			out = strconv.AppendInt(out, int64(counts[s]), 10)
			out = append(out, '\n')
		}

		out = append(out, "# HELP netweather_incidents_open Unclosed incidents.\n"...)
		out = append(out, "# TYPE netweather_incidents_open gauge\n"...)
		out = append(out, "netweather_incidents_open "...)
		out = strconv.AppendInt(out, int64(open), 10)
		out = append(out, '\n')

		// DESIGN.md §6.4: enough to judge an interval choice without per-target
		// labels. Classes are sorted so two scrapes diff cleanly.
		out = append(out, "# HELP netweather_targets_class Enabled targets by class.\n"...)
		out = append(out, "# TYPE netweather_targets_class gauge\n"...)
		for class := range fleet.ByClass {
			classes = append(classes, class)
		}
		sort.Strings(classes)
		for _, class := range classes {
			out = append(out, "netweather_targets_class{class="...)
			out = strconv.AppendQuote(out, class)
			out = append(out, "} "...)
			out = strconv.AppendInt(out, int64(fleet.ByClass[class]), 10)
			out = append(out, '\n')
		}

		out = append(out, "# HELP netweather_probe_rate_per_second Scheduled probes per second (sum of 1/interval).\n"...)
		out = append(out, "# TYPE netweather_probe_rate_per_second gauge\n"...)
		out = append(out, "netweather_probe_rate_per_second "...)
		out = strconv.AppendFloat(out, fleet.EffectivePerSecond, 'g', -1, 64)
		out = append(out, '\n')

		blockedShare := 0.0
		if fleet.Total > 0 {
			blockedShare = float64(fleet.Blocked) / float64(fleet.Total)
		}
		out = append(out, "# HELP netweather_blocked_share Share of enabled targets currently BLOCKED.\n"...)
		out = append(out, "# TYPE netweather_blocked_share gauge\n"...)
		out = append(out, "netweather_blocked_share "...)
		out = strconv.AppendFloat(out, blockedShare, 'g', -1, 64)
		out = append(out, '\n')

		out = append(out, "# HELP netweather_unmeasurable_targets Enabled targets currently UNMEASURABLE.\n"...)
		out = append(out, "# TYPE netweather_unmeasurable_targets gauge\n"...)
		out = append(out, "netweather_unmeasurable_targets "...)
		out = strconv.AppendInt(out, int64(fleet.Unmeasurable), 10)
		out = append(out, '\n')

		out = append(out, "# HELP netweather_asn_coverage Distinct learned origin ASNs.\n"...)
		out = append(out, "# TYPE netweather_asn_coverage gauge\n"...)
		out = append(out, "netweather_asn_coverage "...)
		out = strconv.AppendInt(out, int64(fleet.ASNCount), 10)
		out = append(out, '\n')

		out = append(out, "# HELP netweather_countries Distinct learned countries.\n"...)
		out = append(out, "# TYPE netweather_countries gauge\n"...)
		out = append(out, "netweather_countries "...)
		out = strconv.AppendInt(out, int64(fleet.CountryCount), 10)
		out = append(out, '\n')

		out = append(out, "# HELP netweather_top_asn_share Share of enabled targets in the most common ASN.\n"...)
		out = append(out, "# TYPE netweather_top_asn_share gauge\n"...)
		out = append(out, "netweather_top_asn_share "...)
		out = strconv.AppendFloat(out, fleet.TopASNShare, 'g', -1, 64)
		out = append(out, '\n')
		if fleet.TopASN > 0 {
			out = append(out, "# HELP netweather_top_asn The most common origin ASN.\n"...)
			out = append(out, "# TYPE netweather_top_asn gauge\n"...)
			out = append(out, `netweather_top_asn{asn="`...)
			out = strconv.AppendInt(out, int64(fleet.TopASN), 10)
			out = append(out, `",name=`...)
			out = strconv.AppendQuote(out, fleet.TopASNName)
			out = append(out, "} "...)
			out = strconv.AppendFloat(out, fleet.TopASNShare, 'g', -1, 64)
			out = append(out, '\n')
		}

		// Feed freshness comes from the same rows the /feeds page reads. A
		// feed that has never succeeded reports 0, not a fabricated time;
		// the failure counter says whether it is silent or erroring.
		sort.Slice(feeds, func(i, j int) bool { return feeds[i].Feed < feeds[j].Feed })
		out = append(out, "# HELP netweather_feed_last_success_timestamp_seconds Unix time of the feed's last successful poll, or 0 if it has never succeeded.\n"...)
		out = append(out, "# TYPE netweather_feed_last_success_timestamp_seconds gauge\n"...)
		for _, feed := range feeds {
			out = append(out, `netweather_feed_last_success_timestamp_seconds{feed=`...)
			out = strconv.AppendQuote(out, feed.Feed)
			out = append(out, "} "...)
			var lastOK int64
			if !feed.LastOKAt.IsZero() {
				lastOK = feed.LastOKAt.Unix()
			}
			out = strconv.AppendInt(out, lastOK, 10)
			out = append(out, '\n')
		}

		out = append(out, "# HELP netweather_feed_consecutive_failures Consecutive failed polls for the feed.\n"...)
		out = append(out, "# TYPE netweather_feed_consecutive_failures gauge\n"...)
		for _, feed := range feeds {
			out = append(out, `netweather_feed_consecutive_failures{feed=`...)
			out = strconv.AppendQuote(out, feed.Feed)
			out = append(out, "} "...)
			out = strconv.AppendInt(out, int64(feed.ConsecutiveFailures), 10)
			out = append(out, '\n')
		}

		_, _ = w.Write(out)

		if cap(out) <= maxPooledScratch {
			clear(classes)
			sc.body = out
			sc.classes = classes
			scrapePool.Put(sc)
		}
	})
}
