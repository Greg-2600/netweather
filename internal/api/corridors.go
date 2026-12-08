package api

import (
	"net/http"
	"time"

	"github.com/Greg-2600/netweather/internal/corridor"
	"github.com/Greg-2600/netweather/internal/store"
)

// corridorItem is one corridor's current state. The API reports the latest
// sample and the open event, not a time series: a corridor's history is a page,
// and a scrollable API is how a monitoring endpoint becomes a database dump.
type corridorItem struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	// Vantage is the effective sampler: "direct" or "tor:CC".
	Vantage string `json:"vantage"`
	// Near and Far are endpoints[0] and endpoints[1] in config order.
	Near string `json:"near"`
	Far  string `json:"far"`
	// NearMS and FarMS are the two endpoint medians behind the path estimate.
	NearMS float64 `json:"near_ms"`
	FarMS  float64 `json:"far_ms"`
	// Latest is absent until the first sample lands.
	Latest *corridorSampleItem `json:"latest,omitempty"`
	// OpenEvent is present only while a step change is open.
	OpenEvent *corridorEventItem `json:"open_event,omitempty"`
}

type corridorSampleItem struct {
	TS    string  `json:"ts"`
	RTTMS float64 `json:"rtt_ms,omitempty"`
	Loss  float64 `json:"loss"`
	OK    bool    `json:"ok"`
	// Series is the like-with-like key that this sample belongs to.
	Series string `json:"series,omitempty"`
}

type corridorEventItem struct {
	Kind      string `json:"kind"`
	StartedAt string `json:"started_at"`
	Detail    string `json:"detail,omitempty"`
	// Trace is the one walk captured when the event opened. It is absent when
	// raw sockets were unavailable or the walk failed; the step change is
	// still the fact.
	Trace string `json:"trace,omitempty"`
}

// corridorSeriesMap reduces resolved plans to the current series per corridor.
func corridorSeriesMap(plans map[string]corridor.Plan) map[string]string {
	out := make(map[string]string, len(plans))
	for id, plan := range plans {
		out[id] = plan.Series
	}
	return out
}

// handleCorridors lists the configured corridors with their newest observation
// and any open step change (DESIGN.md §9). It is evidence about a path, never a
// target state. The newest sample is restricted to the corridor's current
// series, so an endpoint or vantage change does not report old evidence.
func (s *server) handleCorridors(w http.ResponseWriter, r *http.Request) {
	if s.deps.Corridors == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "corridors are not configured")
		return
	}

	var plans map[string]corridor.Plan
	if s.deps.CorridorPlans != nil {
		plans = s.deps.CorridorPlans.CorridorPlans(r.Context())
	}

	var statuses []store.CorridorStatus
	var err error
	if plans != nil {
		statuses, err = s.deps.Corridors.CorridorStatus(r.Context(), corridorSeriesMap(plans))
	} else {
		statuses, err = s.deps.Corridors.CorridorStatus(r.Context())
	}
	if err != nil {
		s.deps.Logger.Error("corridor list failed",
			"event", "corridor_list_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "corridors unavailable")
		return
	}

	out := make([]corridorItem, 0, len(statuses))
	for _, status := range statuses {
		plan := plans[status.Corridor.ID]
		vantage := plan.Vantage
		if vantage == "" {
			vantage = "direct"
		}
		item := corridorItem{
			ID: status.Corridor.ID, From: status.Corridor.From, To: status.Corridor.To,
			Vantage: vantage,
		}
		if len(plan.Endpoints) == 2 {
			item.Near, item.Far = plan.Endpoints[0], plan.Endpoints[1]
		}
		if status.Latest != nil {
			if status.Latest.Vantage != "" {
				item.Vantage = status.Latest.Vantage
			}
			item.NearMS = status.Latest.NearMS
			item.FarMS = status.Latest.FarMS
			item.Latest = &corridorSampleItem{
				TS:     status.Latest.TS.UTC().Format(time.RFC3339),
				RTTMS:  status.Latest.RTTMS,
				Loss:   status.Latest.Loss,
				OK:     status.Latest.OK,
				Series: status.Latest.Series,
			}
		}
		if status.Open != nil {
			item.OpenEvent = &corridorEventItem{
				Kind:      status.Open.Kind,
				StartedAt: status.Open.StartedAt.UTC().Format(time.RFC3339),
				Detail:    status.Open.Detail,
				Trace:     status.Open.Trace,
			}
		}
		out = append(out, item)
	}

	writeData(w, r, out, &Meta{Count: len(out)})
}
