package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/baseline"
	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/corridor"
	"github.com/Greg-2600/netweather/internal/httpzip"
	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/selfcheck"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/streamlimit"
	"github.com/Greg-2600/netweather/internal/tracebudget"
	"github.com/Greg-2600/netweather/internal/vantagegeo"
	"github.com/Greg-2600/netweather/internal/verdict"
)

// Control is the probe kill switch. The agent implements it; a nil Control means
// the control endpoints are unavailable rather than silently successful.
type Control interface {
	Pause()
	Resume()
	Paused() bool
}

// TargetControl stops probing one target at runtime. The boolean reports
// whether the target exists, so the handler can answer 404 instead of claiming
// success for a typo. It is the abuse-response path from ACCEPTABLE_USE.md §7:
// the row and its history stay, and the next config reload can bring it back.
type TargetControl interface {
	DisableTarget(ctx context.Context, id string) (bool, error)
}

// ProbeRecorder stores a batch of probes under one vantage. The remote vantage
// agent POSTs results here; the primary records them under the agent's vantage
// id so REGIONAL detection can compare paths (DESIGN.md 7.1). Nil disables
// the route.
type ProbeRecorder interface {
	Record(ctx context.Context, probes []store.Probe) error
}

// BudgetState reports the direct vantage's daily egress allowance. It is the
// same hard stop the board banners (ACCEPTABLE_USE.md §4); meta exposes it so
// an API client can distinguish "quiet" from "stopped by its own budget".
type BudgetState interface {
	Used() int64
	Allowance() int64
	Exhausted() bool
}

// ProbeReader is the read side the API needs for target history.
type ProbeReader interface {
	RecentProbes(ctx context.Context, targetID, vantageID string, limit int) ([]store.ProbeRow, error)
	TargetExists(ctx context.Context, targetID string) (bool, error)
	Series(ctx context.Context, targetID, vantageID, resolution string, from, to time.Time) ([]store.Rollup, error)
}

// StateChanges supplies a target's confirmed transition history.
type StateChanges interface {
	StateChanges(ctx context.Context, targetID, vantageID string, limit int) ([]store.StateChange, error)
}

// IncidentReader is the read side of the incident log.
type IncidentReader interface {
	Incidents(ctx context.Context, openOnly bool, limit int) ([]store.Incident, error)
	IncidentByID(ctx context.Context, id string) (store.Incident, []store.Attribution, []string, error)
}

// IncidentPager is the cursor-capable half of the incident log. It is optional
// so a test fake (or an older implementation) does not have to page, and the
// handler can still answer the first page.
type IncidentPager interface {
	IncidentsPage(ctx context.Context, openOnly bool, before time.Time, beforeID string, limit int) ([]store.Incident, error)
}

// IncidentProbeReader reads the probes pinned around an incident. It is
// optional: without it the detail response carries no samples, rather than
// implying the incident had none. The archive outlives the 72-hour raw window
// (SCHEMA.md §5), which is what makes an old incident still readable.
type IncidentProbeReader interface {
	IncidentProbes(ctx context.Context, incidentID string, limit int) ([]store.ProbeRow, error)
}

// CorroborationReader returns external feed events that overlap an incident.
type CorroborationReader interface {
	Corroboration(ctx context.Context, inc store.Incident, now time.Time, limit int) ([]store.ExternalEvent, error)
}

// TargetCorroborationReader returns external feed events for a target's
// learned country or ASN. It is a scope match, not a provider match.
type TargetCorroborationReader interface {
	ScopeCorroboration(ctx context.Context, country string, asn int, since time.Time, limit int) ([]store.ExternalEvent, error)
}

// TargetProviderReader returns events from a target's declared status page.
type TargetProviderReader interface {
	ProviderCorroboration(ctx context.Context, statusURL string, since time.Time, limit int) ([]store.ExternalEvent, error)
}

// CorridorReader returns the corridor list with each corridor's latest sample
// and open event (DESIGN.md §9), and the bounded sample series behind a
// corridor's 24-hour sparkline.
type CorridorReader interface {
	CorridorStatus(ctx context.Context, current ...map[string]string) ([]store.CorridorStatus, error)
	CorridorSeries(ctx context.Context, since time.Time, current ...map[string]string) (map[string][]store.CorridorSample, error)
}

// CorridorPlanReader supplies the resolved endpoint order and vantage behind a
// corridor, so the API can report near/far and the current series.
type CorridorPlanReader interface {
	CorridorPlans(ctx context.Context) map[string]corridor.Plan
}

// IHIReader computes the Internet Health Index (DESIGN.md §11). Nil disables
// the route and the board summary rather than rendering a zero as health.
type IHIReader interface {
	Build(ctx context.Context) ihi.Index
}

// VerdictSource computes the one global verdict (DESIGN.md §3.3). Nil omits the
// board's verdict block rather than reporting a calm OK it did not measure.
type VerdictSource interface {
	Build(ctx context.Context) verdict.Result
}

// VantageStates supplies every vantage's confirmed state for a target. It is
// how a REGIONAL disagreement is exposed rather than called global
// (DESIGN.md §7.1). Nil omits the block.
type VantageStates interface {
	TargetVantages(ctx context.Context, targetID string) ([]store.VantageState, error)
}

// FleetVantageStates is the optional fleet-wide form of VantageStates. The
// store implements it, so the targets list reads every vantage's rows in one
// query instead of one query per target. A reader without it still works
// through the per-target fallback.
type FleetVantageStates interface {
	AllTargetVantages(ctx context.Context) (map[string][]store.VantageState, error)
}

// IncidentAnnotator records the operator's ground truth for an incident. It is
// the hook that turns a stored incident into a labelled example.
type IncidentAnnotator interface {
	AnnotateIncident(ctx context.Context, id, annotation string, at time.Time) error
}

// MaintenanceWindows is the read/write side of operator-declared maintenance.
// Nil disables the routes rather than showing an empty list that a reader
// could not actually confirm (ROADMAP.md §4).
type MaintenanceWindows interface {
	CreateMaintenanceWindow(ctx context.Context, components, reason string, startsAt, endsAt time.Time) (int64, error)
	CompleteMaintenanceWindow(ctx context.Context, id int64, at time.Time) error
	MaintenanceWindows(ctx context.Context, limit int) ([]store.MaintenanceWindow, error)
}

// Subscriptions is the read/write side of opt-in incident webhook delivery. Nil
// disables the routes rather than accepting a subscriber that could never be
// notified (ROADMAP.md §4).
type Subscriptions interface {
	CreateSubscription(ctx context.Context, token, url string, at time.Time) (int64, error)
	Subscriptions(ctx context.Context, activeOnly bool, limit int) ([]store.Subscription, error)
	DisableSubscription(ctx context.Context, token string, at time.Time) error
}

// ScopeReader is the read side for scope health and coverage.
type ScopeReader interface {
	ScopeStates(ctx context.Context, vantageID, scope, value string) (map[state.State]int, int, error)
	ScopeHistory(ctx context.Context, scope, value string, at time.Time) ([]float64, error)
}

// AnomalyReader is the read side of the baseline-relative detector.
type AnomalyReader interface {
	Anomalies(ctx context.Context, limit int) ([]store.Anomaly, error)
}

// TargetReader is the single-target detail read.
type TargetReader interface {
	TargetByID(ctx context.Context, vantageID, id string) (store.TargetRow, error)
}

// ProvenanceReader reads where a target came from: the seed or config payload
// that produced it, and the SHA-256 of that payload (THREAT_MODEL.md T35).
type ProvenanceReader interface {
	TargetSources(ctx context.Context, targetID string) ([]store.TargetSource, error)
}

// CoverageReader builds the blind-spot panel.
type CoverageReader interface {
	Coverage(ctx context.Context, vantageID string, now time.Time) (store.Coverage, error)
}

// CoverageHistoryReader reads daily coverage snapshots: the trend a point-in-time
// panel cannot show.
type CoverageHistoryReader interface {
	CoverageHistory(ctx context.Context, scope, value string, days int) ([]store.CoveragePoint, error)
}

// SelfCheckReader reads the latest self-health results.
type SelfCheckReader interface {
	LatestSelfChecks(ctx context.Context) ([]store.SelfCheck, error)
}

// Exporter streams observations for the export endpoint. The callback shape is
// the whole point: an export never materialises its result set.
type Exporter interface {
	ExportProbes(ctx context.Context, from, to time.Time, fn func(store.ExportRow) error) error
}

// FeedReader is the read side of external corroboration feeds: their health and
// their most recent events.
type FeedReader interface {
	FeedStates(ctx context.Context) ([]store.FeedState, error)
	ExternalEvents(ctx context.Context, limit int) ([]store.ExternalEvent, error)
}

// CountryEvents supplies the world view's one-event-per-country feed overlay.
type CountryEvents interface {
	RecentCountryEvents(ctx context.Context, since time.Time) (map[string]store.ExternalEvent, error)
}

// CountryLevels supplies the bounded per-country level snapshot for the world
// view. The API reads the stored map, never the upstream feed.
type CountryLevels interface {
	CountryLevels(ctx context.Context) (map[string]store.CountryLevel, error)
}

// DebugScopes is the time-boxed verbose-logging registry.
type DebugScopes interface {
	Add(sc logging.Scope, ttl time.Duration) (logging.Scope, error)
	Remove(id string) bool
	List() []logging.Scope
}

// SeriesBatchReader reads one resolution for many targets in a single query.
// It backs the sector and country group daily history endpoints so their read
// is one batch query rather than one per member.
type SeriesBatchReader interface {
	SeriesForTargets(ctx context.Context, targetIDs []string, vantageID, resolution string, from, to time.Time) (map[string][]store.Rollup, error)
}

// LogRing is the read side of the in-memory log ring. The concrete
// *logging.Ring satisfies it; tests can substitute a failing reader.
type LogRing interface {
	Query(minLevel slog.Level, contains string, limit int) []logging.Record
	Snapshot() []logging.Record
	Subscribe() (<-chan logging.Record, func())
	Len() int
	Capacity() int
}

// Deps is everything the HTTP layer needs. It is deliberately small: the API
// reads state, it does not own it.
type Deps struct {
	Logger *slog.Logger
	// Ring is the in-memory log ring. A typed nil ring is treated as unset so
	// callers passing a nil *logging.Ring do not look configured.
	Ring      LogRing
	Version   string
	Commit    string
	StartedAt time.Time
	// SchemaVersion is the applied migration number, reported by /meta so a
	// support bundle can carry it without database access.
	SchemaVersion int
	// Budget reports the direct vantage's daily egress allowance. Nil means no
	// budget is configured, and meta omits the block.
	Budget BudgetState
	// Source supplies the board. Nil means "not configured": the endpoint
	// answers 503 rather than inventing an empty board.
	Source board.Source
	// Watcher drives the SSE stream. Nil keeps /events heartbeat-only.
	Watcher board.Watcher
	// IncidentWatcher signals incident changes on the same stream. Nil disables
	// incident events without affecting state events.
	IncidentWatcher board.Watcher
	// Control is the pause/resume switch.
	Control Control
	// TargetControl stops probing one target at runtime. Nil disables the
	// action; the abuse-response path must not silently succeed.
	TargetControl TargetControl
	// ProbeRecorder stores probe batches from remote vantages. Nil disables
	// the ingest route.
	ProbeRecorder ProbeRecorder
	// Probes reads recent observations for one target. Nil disables the route.
	Probes ProbeReader
	// SeriesBatch reads daily history for many targets. Nil disables the
	// sector and country group history routes.
	SeriesBatch SeriesBatchReader
	// Changes reads a target's confirmed transitions. Nil disables the
	// target changes route.
	Changes StateChanges
	// Incidents reads the incident log. Nil disables the routes.
	Incidents IncidentReader
	// IncidentProbes reads the pinned probes around an incident. Nil means the
	// detail response carries no samples; the UI says the archive is not wired.
	IncidentProbes IncidentProbeReader
	// Corroboration reads external feed events for an incident. Nil omits the
	// section rather than pretending no earlier event existed.
	Corroboration CorroborationReader
	// TargetCorroboration reads external feed events for a target's country or
	// ASN. Nil disables the target corroboration route.
	TargetCorroboration TargetCorroborationReader
	// Provider reads events from a target's declared status page. Nil disables
	// the target provider-status route.
	Provider TargetProviderReader
	// Corridors reads the corridor status for the API and the UI. Nil disables
	// the route rather than showing an empty corridor list.
	Corridors CorridorReader
	// CorridorPlans names the near/far anchors and effective vantage. Nil keeps
	// the row to id/from/to and the sample's own fields.
	CorridorPlans CorridorPlanReader
	// IHI computes the Internet Health Index. Nil disables the route.
	IHI IHIReader
	// Verdict computes the one global verdict for the board's meta. Nil omits
	// the block rather than reporting an unmeasured OK.
	Verdict VerdictSource
	// Annotator records the operator's ground truth. Nil disables the route.
	Annotator IncidentAnnotator
	// Maintenance reads and records planned work. Nil disables the routes.
	Maintenance MaintenanceWindows
	// Subscriptions creates, lists, and revokes incident webhook subscribers.
	// Nil disables the routes.
	Subscriptions Subscriptions
	// Scopes reads scope health/coverage. Nil disables the route.
	Scopes ScopeReader
	// Anomalies reads detector output. Nil disables the route.
	Anomalies AnomalyReader
	// Targets reads one target with its current state. Nil disables the route.
	Targets TargetReader
	// Provenance reads where a target came from. Nil omits the block rather
	// than implying the target has no source.
	Provenance ProvenanceReader
	// Vantages supplies every vantage's state for a target detail. Nil omits
	// the vantages block rather than implying one path.
	Vantages VantageStates
	// Coverage builds the blind-spot panel. Nil disables the route.
	Coverage CoverageReader
	// CoverageHistory reads daily coverage snapshots. Nil disables the route.
	CoverageHistory CoverageHistoryReader
	// SelfChecks reads the latest self-health results. Nil disables the route.
	SelfChecks SelfCheckReader
	// RedactEgress hides the literal egress address in self-check values while
	// keeping the ASN and country (THREAT_MODEL.md T65). The stored value stays
	// exact so VANTAGE_CHANGED can compare it.
	RedactEgress bool
	// Exporter streams observations. Nil disables the route.
	Exporter Exporter
	// Feeds reads external corroboration. Nil disables the route.
	Feeds FeedReader
	// CountryEvents supplies the world view's feed overlay. Nil leaves rows
	// without feed evidence rather than failing the world read.
	CountryEvents CountryEvents
	// CountryLevels supplies the world view's bounded level snapshot. Nil
	// leaves rows without a level rather than failing the world read.
	CountryLevels CountryLevels
	// Debug manages time-boxed verbose logging. Nil disables the routes.
	Debug DebugScopes
	// Tracer runs on-demand traceroute. Nil disables the trace action.
	Tracer Tracer
	// TraceEnabled is the explicit opt-in from NETWEATHER_TRACE_ENABLED. Raw
	// sockets are not enough: tracing is the most visible thing this binary can
	// do, so it stays off until the operator asks (IMAGE.md 5).
	TraceEnabled bool
	// Resolver turns a target hostname into addresses for a trace.
	Resolver HostResolver
	// StreamLimit caps concurrent SSE connections. Nil uses the defaults.
	StreamLimit *streamlimit.Limiter
	// TraceBudget is the shared on-demand traceroute budget. The dashboard and
	// the API must spend from one governor, because the documented ceiling is
	// per instance rather than per surface (THREAT_MODEL.md T29). Nil creates
	// this process's own 10-per-hour governor.
	TraceBudget *tracebudget.Governor
	// TrustedProxies are the peers whose X-Forwarded-For is believed for
	// per-client stream limits and log lines. Empty means trust nobody, which
	// is the safe default (NETWORKING.md §7.3).
	TrustedProxies []netip.Prefix
	// Metrics is the Prometheus handler. Nil keeps /metrics unmounted, which is
	// the default: exposing it is an operator decision.
	Metrics http.Handler
	// Vantage is the vantage the read endpoints report on.
	Vantage string
	// Fallback serves everything that is not /healthz or /api/. It is the UI.
	// Nil means "JSON 404", which is the right default for tests.
	Fallback http.Handler
	// RunContext ends the SSE event tracker when the server stops. Nil uses
	// context.Background(), which is what a test wants.
	RunContext context.Context
}

type server struct {
	deps     Deps
	authMode string
	// traceBudget is per-instance, not per-client: the operator's egress IP is
	// what a target's abuse desk sees.
	traceBudget *tracebudget.Governor
	// idempotency replays action responses for a repeated Idempotency-Key.
	idempotency *idempotencyStore
	// streams caps concurrent SSE connections. nil means "unlimited", which
	// only a test should ask for.
	streams *streamlimit.Limiter
	// events is the fan-out and replay ring for the SSE stream.
	events *eventLog
}

// New builds the HTTP handler. It validates the exposure guardrail before it
// returns, so a misconfigured listener fails at startup rather than at the first
// unauthenticated request.
func New(cfg Config, deps Deps) (http.Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if rv := reflect.ValueOf(deps.Ring); deps.Ring != nil && rv.Kind() == reflect.Pointer && rv.IsNil() {
		deps.Ring = nil
	}
	if deps.StartedAt.IsZero() {
		deps.StartedAt = time.Now()
	}
	s := &server{
		deps:        deps,
		authMode:    cfg.AuthMode(),
		traceBudget: deps.TraceBudget,
		idempotency: newIdempotencyStore(),
		streams:     deps.StreamLimit,
		events:      newEventLog(DefaultEventLogSize),
	}
	if s.traceBudget == nil {
		s.traceBudget = tracebudget.New(traceLimit, traceWindow)
	}
	if s.streams == nil {
		s.streams = streamlimit.New(streamlimit.DefaultTotal, streamlimit.DefaultPerIP)
	}

	// The tracker owns the replay ring: it records deltas whether or not a
	// client is connected, which is what makes Last-Event-ID a real resume.
	// Its baseline is built synchronously: a client that connects before the
	// first snapshot could otherwise see a change folded into the baseline and
	// never delivered as a delta.
	if deps.Watcher != nil {
		runCtx := deps.RunContext
		if runCtx == nil {
			runCtx = context.Background()
		}
		ready := make(chan struct{})
		go s.trackEvents(runCtx, ready)
		<-ready
	}

	apiMux := http.NewServeMux()
	apiMux.HandleFunc("/api/v1/board", onlyGET(s.handleBoard))
	apiMux.HandleFunc("/api/v1/hubs", onlyGET(s.handleHubs))
	apiMux.HandleFunc("/api/v1/world", onlyGET(s.handleWorld))
	apiMux.HandleFunc("/api/v1/targets", onlyGET(s.handleTargets))
	apiMux.HandleFunc("/api/v1/control", onlyGET(s.handleControl))
	apiMux.HandleFunc("/api/v1/pause", onlyPOST(s.handlePause))
	apiMux.HandleFunc("/api/v1/resume", onlyPOST(s.handleResume))
	apiMux.HandleFunc("/api/v1/meta", onlyGET(s.handleMeta))
	apiMux.HandleFunc("/api/v1/logs", onlyGET(s.handleLogs))
	apiMux.HandleFunc("/api/v1/targets/", s.handleTargetSubtree)
	apiMux.HandleFunc("/api/v1/scopes/", onlyGET(s.handleScope))
	apiMux.HandleFunc("/api/v1/sectors/", onlyGET(s.handleGroupHistoryAPI))
	apiMux.HandleFunc("/api/v1/countries/", onlyGET(s.handleGroupHistoryAPI))
	apiMux.HandleFunc("/api/v1/vantages/", s.handleVantageSubtree)
	apiMux.HandleFunc("/api/v1/anomalies", onlyGET(s.handleAnomalies))
	apiMux.HandleFunc("/api/v1/coverage", onlyGET(s.handleCoverage))
	apiMux.HandleFunc("/api/v1/coverage/history", onlyGET(s.handleCoverageHistory))
	apiMux.HandleFunc("/api/v1/corridors", onlyGET(s.handleCorridors))
	apiMux.HandleFunc("/api/v1/corridors/", s.handleCorridorSubtree)
	apiMux.HandleFunc("/api/v1/ihi", onlyGET(s.handleIHI))
	apiMux.HandleFunc("/api/v1/selfcheck", onlyGET(s.handleSelfCheck))
	apiMux.HandleFunc("/api/v1/export", onlyGET(s.handleExport))
	apiMux.HandleFunc("/api/v1/events", onlyGET(s.handleEvents))
	apiMux.HandleFunc("/api/v1/feeds", onlyGET(s.handleFeeds))
	apiMux.HandleFunc("/api/v1/feeds/status", onlyGET(s.handleFeedStatus))
	apiMux.HandleFunc("/api/v1/debug/scopes", s.handleDebugScopes)
	apiMux.HandleFunc("/api/v1/debug/scopes/", s.handleDebugScopeByID)
	apiMux.HandleFunc("/api/v1/incidents", onlyGET(s.handleIncidents))
	apiMux.HandleFunc("/api/v1/incidents/", s.handleIncidentSubtree)
	apiMux.HandleFunc("/api/v1/maintenance", s.handleMaintenanceCollection)
	apiMux.HandleFunc("/api/v1/maintenance/", s.handleMaintenanceSubtree)
	apiMux.HandleFunc("/api/v1/subscriptions", s.handleSubscriptionCollection)
	apiMux.HandleFunc("/api/v1/subscriptions/", s.handleSubscriptionSubtree)
	apiMux.HandleFunc("/", s.handleNotFound)

	// 60 requests/minute sustained, 20 burst (docs/API.md §8).
	limiter := newBucket(1, 20, time.Now)

	root := http.NewServeMux()
	root.HandleFunc("/healthz", onlyGET(s.handleHealthz))
	root.Handle("/api/", withRateLimit(limiter, withBearerAuth(cfg.Token, httpzip.WithCompression(withIdempotency(s.idempotency, apiMux)))))
	if deps.Metrics != nil {
		// Aggregate metrics still describe the operator's fleet, so they get the
		// same credential as the API.
		root.Handle("/metrics", withBearerAuth(cfg.Token, deps.Metrics))
	}
	if deps.Fallback != nil {
		root.Handle("/", deps.Fallback)
	} else {
		root.HandleFunc("/", s.handleNotFound)
	}

	return withRequestID(
		withAccessLog(deps.Logger,
			withSecurityHeaders(
				withRecover(deps.Logger, root),
			),
		),
	), nil
}

func onlyGET(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
				fmt.Sprintf("%s is not allowed on %s", r.Method, r.URL.Path))
			return
		}
		h(w, r)
	}
}

func onlyPOST(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
				fmt.Sprintf("%s is not allowed on %s", r.Method, r.URL.Path))
			return
		}
		h(w, r)
	}
}

func (s *server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusNotFound, CodeNotFound, "no such endpoint")
}

// healthResponse is intentionally bare: orchestrators should not unwrap an
// envelope, and a health probe must never disclose target data.
type healthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	UptimeS int64  `json:"uptime_s"`
}

func (s *server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	// This is liveness only: it does not read the store and returns 200 whenever
	// the process can answer. Store-backed endpoints report store failures.
	writeJSON(w, http.StatusOK, healthResponse{
		Status:  "ok",
		Version: s.deps.Version,
		Commit:  s.deps.Commit,
		UptimeS: int64(time.Since(s.deps.StartedAt).Seconds()),
	})
}

type ringInfo struct {
	Records  int `json:"records"`
	Capacity int `json:"capacity"`
}

type metaResponse struct {
	Version       string      `json:"version"`
	Commit        string      `json:"commit"`
	API           string      `json:"api"`
	StartedAt     string      `json:"started_at"`
	UptimeS       int64       `json:"uptime_s"`
	Auth          string      `json:"auth"`
	SchemaVersion int         `json:"schema_version,omitempty"`
	Egress        *egressInfo `json:"egress,omitempty"`
	Capabilities  []string    `json:"capabilities"`
	Ring          ringInfo    `json:"ring"`
}

// egressInfo is the direct vantage's daily byte budget. It is omitted when no
// budget is configured; a spent budget is otherwise invisible to a client that
// only polls meta, and "quiet" would be indistinguishable from "stopped".
type egressInfo struct {
	UsedBytes  int64 `json:"used_bytes"`
	LimitBytes int64 `json:"limit_bytes"`
	Exhausted  bool  `json:"exhausted"`
}

// capabilitiesFor is the runtime truth: a client should feature-detect here
// rather than assume an endpoint from docs/API.md exists. A surface is listed
// only when its reader is wired, so a target drawer or CLI can tell a disabled
// action from a failed one. Trace is listed only when the operator opted in,
// because the endpoint answers 503 without that opt-in.
func (s *server) capabilitiesFor() []string {
	d := s.deps
	caps := make([]string, 0, 24)

	add := func(enabled bool, name string) {
		if enabled {
			caps = append(caps, name)
		}
	}

	// health, meta, and the UI are always present.
	add(true, "health")
	add(true, "meta")
	add(d.Ring != nil, "logs")
	add(d.Source != nil, "board")
	add(d.Targets != nil, "targets")
	add(d.Control != nil, "control")
	add(d.Probes != nil, "probes")
	add(d.Probes != nil, "series")
	add(d.Probes != nil, "target_history")
	add(d.Incidents != nil, "incidents")
	add(d.Annotator != nil, "annotations")
	add(d.Maintenance != nil, "maintenance_windows")
	add(d.Subscriptions != nil, "subscriptions")
	add(d.Scopes != nil, "scopes")
	add(d.Anomalies != nil, "anomalies")
	add(d.Coverage != nil, "coverage")
	add(d.SelfChecks != nil, "selfcheck")
	add(d.Exporter != nil, "export")
	add(d.Source != nil, "events")
	add(d.Feeds != nil, "feeds")
	add(d.Debug != nil, "debug")
	add(d.CoverageHistory != nil, "coverage_history")
	add(d.TraceEnabled && d.Tracer != nil && d.Resolver != nil, "trace")
	add(d.Corridors != nil, "corridors")
	add(d.IHI != nil, "ihi")
	add(d.TargetControl != nil, "target_control")
	return caps
}

func (s *server) handleMeta(w http.ResponseWriter, r *http.Request) {
	info := ringInfo{}
	if s.deps.Ring != nil {
		info = ringInfo{Records: s.deps.Ring.Len(), Capacity: s.deps.Ring.Capacity()}
	}

	var egress *egressInfo
	if s.deps.Budget != nil {
		egress = &egressInfo{
			UsedBytes:  s.deps.Budget.Used(),
			LimitBytes: s.deps.Budget.Allowance(),
			Exhausted:  s.deps.Budget.Exhausted(),
		}
	}

	auth := s.authMode

	writeData(w, r, metaResponse{
		Version:       s.deps.Version,
		Commit:        s.deps.Commit,
		API:           "v1",
		StartedAt:     s.deps.StartedAt.UTC().Format(time.RFC3339Nano),
		UptimeS:       int64(time.Since(s.deps.StartedAt).Seconds()),
		Auth:          auth,
		SchemaVersion: s.deps.SchemaVersion,
		Egress:        egress,
		Capabilities:  s.capabilitiesFor(),
		Ring:          info,
	}, nil)
}

type targetItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Class   string `json:"class,omitempty"`
	Sector  string `json:"sector,omitempty"`
	Country string `json:"country,omitempty"`
	State   string `json:"state"`
	Since   string `json:"since,omitempty"`
	// Measurability is the rolling calibration from DESIGN.md §3.2, and it is
	// what tells a client that a BLOCKED state is structural rather than
	// momentary.
	Measurability string `json:"measurability,omitempty"`
	// Certificate observations from the last TLS probe. Absent for non-TLS
	// targets, never guessed.
	CertIssuer   string `json:"cert_issuer,omitempty"`
	CertNotAfter string `json:"cert_not_after,omitempty"`
	// CertChainLen and CertIntermediateSPKI are the learned chain shape. They
	// are informational: a change is reported, never a verdict.
	CertChainLen         int    `json:"cert_chain_len,omitempty"`
	CertIntermediateSPKI string `json:"cert_intermediate_spki,omitempty"`
	// CertLeafFingerprint is the learned leaf fingerprint: informational.
	CertLeafFingerprint string `json:"cert_leaf_fingerprint,omitempty"`
	// DNS divergence is the newest advisory verdict; it never changes state.
	DNSVerdict    string `json:"dns_verdict,omitempty"`
	DNSConfidence string `json:"dns_confidence,omitempty"`
	DNSDetail     string `json:"dns_detail,omitempty"`
	DNSAt         string `json:"dns_at,omitempty"`
	// IXNames is PeeringDB exchange membership: enrichment only.
	IXNames string `json:"ix_names,omitempty"`
	// StatusURL is the operator's declared status page for this target. It is
	// config data, not an observation.
	StatusURL string `json:"status_url,omitempty"`
	// Vantages is every vantage's confirmed state for this target, primary
	// first. A disagreement is how a client sees REGIONAL rather than a
	// service outage (DESIGN.md §7.1).
	Vantages []vantageItem `json:"vantages,omitempty"`
	// Sources is the provenance of this row: the seed or config that produced
	// it and the SHA-256 of that payload (THREAT_MODEL.md T35). It is what
	// makes a poisoned list traceable rather than merely recorded.
	Sources []targetSourceItem `json:"sources,omitempty"`
}

// targetSourceItem is one provenance row for a target.
type targetSourceItem struct {
	Source    string `json:"source"`
	FetchedAt string `json:"fetched_at,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// vantageItem is one vantage's confirmed state for a target.
type vantageItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind,omitempty"`
	Role      string `json:"role,omitempty"`
	Country   string `json:"country,omitempty"`
	Continent string `json:"continent,omitempty"`
	State     string `json:"state"`
	Since     string `json:"since,omitempty"`
	LastProbe string `json:"last_probe,omitempty"`
	// Measurability is this vantage's rolling calibration. A missing row reads
	// as "ok", and the reason is omitted when the vantage is measurable.
	Measurability       string `json:"measurability"`
	MeasurabilityReason string `json:"measurability_reason,omitempty"`
}

func vantageItemFromState(st store.VantageState) vantageItem {
	measurability := st.Measurability
	if measurability == "" {
		measurability = "ok"
	}
	v := vantageItem{
		ID: st.ID, Kind: st.Kind, Role: st.Role, State: st.State,
		Country: vantagegeo.Country(st.ID), Continent: vantagegeo.FromVantage(st.ID),
		Measurability:       measurability,
		MeasurabilityReason: st.MeasurabilityReason,
	}
	if !st.Since.IsZero() {
		v.Since = st.Since.UTC().Format(time.RFC3339)
	}
	if !st.LastProbe.IsZero() {
		v.LastProbe = st.LastProbe.UTC().Format(time.RFC3339)
	}
	return v
}

// allTargetVantages reads the fleet-wide vantage rows when the configured
// reader supports them. The bool reports whether the bulk path was attempted:
// false means the narrow per-target fallback is still needed.
func (s *server) allTargetVantages(ctx context.Context) (map[string][]store.VantageState, bool) {
	fleet, ok := s.deps.Vantages.(FleetVantageStates)
	if !ok {
		return nil, false
	}
	all, err := fleet.AllTargetVantages(ctx)
	if err != nil {
		// One failed read is a missing comparison block, the same contract as
		// a failed per-target read. Log once instead of once per target.
		s.deps.Logger.Warn("fleet vantages failed",
			"event", "target_vantages_failed", "component", "http", "error", err)
		return nil, true
	}
	return all, true
}

// handleTargets is the filtered list. Unknown class/sector/country values are
// data and simply match nothing; an unknown state is a client error.
func (s *server) handleTargets(w http.ResponseWriter, r *http.Request) {
	if s.deps.Source == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "targets are not configured")
		return
	}

	if !rejectRepeatedQuery(w, r, "state", "class", "sector", "country") {
		return
	}
	q := r.URL.Query()
	stateFilter := strings.ToLower(strings.TrimSpace(q.Get("state")))
	if stateFilter != "" && !validState(stateFilter) {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
			"state must be one of the eight target states")
		return
	}
	classFilter := strings.TrimSpace(q.Get("class"))
	sectorFilter := strings.TrimSpace(q.Get("sector"))
	countryFilter := strings.TrimSpace(q.Get("country"))

	targets, err := s.deps.Source.Snapshot(r.Context())
	if err != nil {
		s.deps.Logger.Error("target list failed", "event", "target_list_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "targets unavailable")
		return
	}

	// One fleet-wide read when the reader supports it; otherwise fall back to
	// one query per target for readers that only implement the narrow shape.
	allVantages, fleetVantages := s.allTargetVantages(r.Context())

	out := make([]targetItem, 0, len(targets))
	for _, t := range targets {
		if classFilter != "" && !strings.EqualFold(t.Class, classFilter) {
			continue
		}
		if sectorFilter != "" && !strings.EqualFold(t.Sector, sectorFilter) {
			continue
		}
		if countryFilter != "" && !strings.EqualFold(t.Country, countryFilter) {
			continue
		}
		if stateFilter != "" && string(t.State) != stateFilter {
			continue
		}

		item := targetItem{
			ID: t.ID, Name: t.Name, Host: t.Host, Class: t.Class,
			Sector: t.Sector, Country: t.Country, State: string(t.State),
			Measurability: t.Measurability,
			CertIssuer:    t.CertIssuer, CertNotAfter: certNotAfterJSON(t.CertNotAfter),
			CertChainLen: t.CertChainLen, CertIntermediateSPKI: t.CertIntermediateSPKI,
			CertLeafFingerprint: t.CertLeafFingerprint,
			DNSVerdict:          t.DNSVerdict, DNSConfidence: t.DNSConfidence,
			DNSDetail: t.DNSDetail, DNSAt: certNotAfterJSON(t.DNSAt),
			IXNames:   t.IXNames,
			StatusURL: t.StatusURL,
		}
		if !t.Since.IsZero() {
			item.Since = t.Since.UTC().Format(time.RFC3339)
		}
		if fleetVantages {
			for _, st := range allVantages[t.ID] {
				item.Vantages = append(item.Vantages, vantageItemFromState(st))
			}
		} else if s.deps.Vantages != nil {
			states, err := s.deps.Vantages.TargetVantages(r.Context(), t.ID)
			if err != nil {
				s.deps.Logger.Warn("target vantages failed",
					"event", "target_vantages_failed", "component", "http",
					"target", t.Host, "error", err)
			}
			for _, st := range states {
				item.Vantages = append(item.Vantages, vantageItemFromState(st))
			}
		}
		out = append(out, item)
	}

	writeData(w, r, out, &Meta{Count: len(out)})
}

func validState(s string) bool {
	switch state.State(s) {
	case state.Up, state.UpReachability, state.Degraded, state.Down,
		state.Blocked, state.Unknown, state.ConfigError, state.Unmeasurable:
		return true
	default:
		return false
	}
}

type boardItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Sector  string `json:"sector,omitempty"`
	Country string `json:"country,omitempty"`
	State   string `json:"state"`
	Since   string `json:"since,omitempty"`
	// Measurability is the rolling calibration from DESIGN.md §3.2. A target
	// marked unmeasurable keeps its state but is excluded from health, and a
	// client needs the flag to distinguish "blocked right now" from
	// "permanently bot-walled".
	Measurability string `json:"measurability,omitempty"`
}

// handleBoard is the machine-readable grid: one entry per enabled target, in the
// source's order. It never filters by state; a client that wants only failures
// can filter a list it already has.
func (s *server) handleBoard(w http.ResponseWriter, r *http.Request) {
	if s.deps.Source == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "board source is not configured")
		return
	}

	targets, err := s.deps.Source.Snapshot(r.Context())
	if err != nil {
		s.deps.Logger.Error("board snapshot failed",
			"event", "board_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "board unavailable")
		return
	}

	out := make([]boardItem, 0, len(targets))
	for _, t := range targets {
		item := boardItem{
			ID:            t.ID,
			Name:          t.Name,
			Host:          t.Host,
			Sector:        t.Sector,
			Country:       t.Country,
			State:         string(t.State),
			Measurability: t.Measurability,
		}
		if !t.Since.IsZero() {
			item.Since = t.Since.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}

	meta := &Meta{Count: len(out)}
	if s.deps.Verdict != nil {
		res := s.deps.Verdict.Build(r.Context())
		meta.Verdict = &VerdictItem{Value: string(res.Verdict), Detail: res.Detail}
	}
	writeData(w, r, out, meta)
}

type probeItem struct {
	TS         string `json:"ts"`
	State      string `json:"state"`
	Stage      string `json:"stage"`
	ErrorClass string `json:"error_class,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
	LatencyMS  int    `json:"latency_ms,omitempty"`
	Confidence string `json:"confidence"`
	Detail     string `json:"detail,omitempty"`
}

// handleTargetProbes serves /api/v1/targets/{id}/probes: the newest observations
// for one target, newest first. It is the drawer's data.
// handleTargetSubtree dispatches the target subtree. Its reads are GET-only,
// but the trace action is POST, so one method gate cannot cover both.
func (s *server) handleTargetSubtree(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/trace") {
		s.handleTrace(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/disable") {
		s.handleTargetDisable(w, r)
		return
	}
	onlyGET(s.handleTargetProbes)(w, r)
}

// handleTargetDisable stops probing one target. It is the abuse-response path
// from ACCEPTABLE_USE.md §7: the row and its history stay, the live scheduler
// drops it on the next tick, and a later config reload can bring it back.
func (s *server) handleTargetDisable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
			r.Method+" is not allowed on "+r.URL.Path)
		return
	}
	if s.deps.TargetControl == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"runtime target control is not configured")
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/targets/")
	id := strings.TrimSuffix(rest, "/disable")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	found, err := s.deps.TargetControl.DisableTarget(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target disable failed",
			"event", "target_disable_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "target could not be disabled")
		return
	}
	if !found {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	writeData(w, r, map[string]string{"target": id, "state": "disabled"}, nil)
}

// handleVantageSubtree routes /api/v1/vantages/{id}/... . The only action
// today is the report ingest endpoint used by remote vantage agents.
func (s *server) handleVantageSubtree(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/vantages/")
	id, suffix, ok := strings.Cut(rest, "/")
	if id == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such vantage")
		return
	}
	if !ok || suffix == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such endpoint")
		return
	}
	switch suffix {
	case "reports":
		s.handleVantageReport(w, r, id)
	default:
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such endpoint")
	}
}

// handleVantageReport accepts a batch of probe results from a remote vantage
// agent and records them under that vantage's id. It is the federation-lite
// ingest path: the agent runs the same instruments and classifier as the
// primary, and the primary's REGIONAL logic compares the two paths. The
// vantage must already be registered (EnsureVantage at startup or via config);
// an unknown vantage is rejected rather than silently created, so a typo in
// an agent token cannot mint a new vantage.
//
// The body must be one JSON object with Content-Type application/json
// (parameters such as charset are allowed). Unknown fields and trailing data
// are rejected before any probe is recorded. A configured signing secret is
// checked against the raw body bytes before that parse.
func (s *server) handleVantageReport(w http.ResponseWriter, r *http.Request, vantage string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
			r.Method+" is not allowed on "+r.URL.Path)
		return
	}
	if s.deps.ProbeRecorder == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"probe recording is not configured")
		return
	}

	if !requireJSONContentType(w, r) {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "request body is too large")
			return
		}
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "the request body could not be read")
		return
	}
	// Signed batches: when a shared secret is configured, the agent must sign
	// the raw body with HMAC-SHA256 and send it as X-Netweather-Signature.
	// This runs before JSON validation so a bad signature is rejected even
	// when the bytes are not a single object, and the MAC covers those bytes.
	if secret := os.Getenv("NETWEATHER_VANTAGE_SIGNING_SECRET"); secret != "" {
		sig := r.Header.Get("X-Netweather-Signature")
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(bodyBytes)
		expected := hex.EncodeToString(mac.Sum(nil))
		if !hmac.Equal([]byte(sig), []byte(expected)) {
			writeError(w, r, http.StatusUnauthorized, CodeUnauthorized, "invalid or missing batch signature")
			return
		}
	}
	// mTLS: when a client CA is configured and the connection is TLS, require a
	// verified client certificate.
	if caPath := os.Getenv("NETWEATHER_VANTAGE_CLIENT_CA"); caPath != "" && r.TLS != nil {
		if len(r.TLS.PeerCertificates) == 0 {
			writeError(w, r, http.StatusUnauthorized, CodeUnauthorized, "client certificate required")
			return
		}
		// Verification of the chain against the CA is performed by the TLS
		// handshake when the server is configured with ClientAuth; this check
		// only ensures a cert was presented.
	}
	var batch struct {
		Probes []store.Probe `json:"probes"`
	}
	dec := json.NewDecoder(bytes.NewReader(bodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&batch); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
			"the request body is not a valid probe batch")
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
			"the request body is not a valid probe batch")
		return
	}
	if len(batch.Probes) == 0 {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
			"the batch carries no probes")
		return
	}
	for i := range batch.Probes {
		if batch.Probes[i].VantageID == "" {
			batch.Probes[i].VantageID = vantage
		}
		if batch.Probes[i].VantageID != vantage {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
				"a probe names a different vantage than the path")
			return
		}
		if batch.Probes[i].TargetID == "" {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
				"a probe is missing its target id")
			return
		}
	}

	if err := s.deps.ProbeRecorder.Record(r.Context(), batch.Probes); err != nil {
		s.deps.Logger.Error("vantage report failed",
			"event", "vantage_report_failed", "component", "http",
			"vantage", vantage, "request_id", requestIDFrom(r), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable,
			"the probe batch could not be recorded")
		return
	}

	writeData(w, r, map[string]any{
		"vantage":  vantage,
		"recorded": len(batch.Probes),
	}, nil)
}

func (s *server) handleTargetProbes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/targets/")
	id, suffix, ok := strings.Cut(rest, "/")
	if id == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	if !ok {
		s.serveTarget(w, r, id)
		return
	}

	switch suffix {
	case "probes":
		if s.deps.Probes == nil {
			writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "probe history is not configured")
			return
		}
		s.serveProbes(w, r, id)
	case "series":
		if s.deps.Probes == nil {
			writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "probe history is not configured")
			return
		}
		s.serveSeries(w, r, id)
	case "history":
		s.serveTargetHistory(w, r, id)
	case "hourly":
		s.serveTargetHourly(w, r, id)
	case "changes":
		s.serveTargetChanges(w, r, id)
	case "maintenance":
		s.serveTargetMaintenance(w, r, id)
	case "corroboration":
		s.serveTargetCorroboration(w, r, id)
	case "provider":
		s.serveTargetProvider(w, r, id)
	case "logs":
		s.serveTargetLogs(w, r, id)
	case "sources":
		s.serveTargetSources(w, r, id)
	case "vantages":
		s.serveTargetVantages(w, r, id)
	default:
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such endpoint")
	}
}

func (s *server) serveTarget(w http.ResponseWriter, r *http.Request, id string) {
	if s.deps.Targets == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "target detail is not configured")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}

	row, err := s.deps.Targets.TargetByID(r.Context(), vantage, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}
	if err != nil {
		s.deps.Logger.Error("target detail failed", "event", "target_detail_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "target unavailable")
		return
	}

	item := targetItem{
		ID: row.ID, Name: row.Name, Host: row.Host, Class: row.Class,
		Sector: row.Sector, Country: row.Country, State: string(row.State),
		Measurability: row.Measurability,
		CertIssuer:    row.CertIssuer, CertNotAfter: certNotAfterJSON(row.CertNotAfter),
		CertChainLen: row.CertChainLen, CertIntermediateSPKI: row.CertIntermediateSPKI,
		CertLeafFingerprint: row.CertLeafFingerprint,
		DNSVerdict:          row.DNSVerdict, DNSConfidence: row.DNSConfidence,
		DNSDetail: row.DNSDetail, DNSAt: certNotAfterJSON(row.DNSAt),
		IXNames:   row.IXNames,
		StatusURL: row.StatusURL,
	}
	if !row.Since.IsZero() {
		item.Since = row.Since.UTC().Format(time.RFC3339)
	}

	// Every vantage's answer, so a client can see REGIONAL rather than calling
	// it global (DESIGN.md §7.1). A failed read is a missing block, not a
	// missing target.
	if s.deps.Vantages != nil {
		states, err := s.deps.Vantages.TargetVantages(r.Context(), row.ID)
		if err != nil {
			s.deps.Logger.Warn("vantage comparison failed",
				"event", "vantage_comparison_failed", "component", "http",
				"target", row.Host, "error", err)
		}
		for _, st := range states {
			item.Vantages = append(item.Vantages, vantageItemFromState(st))
		}
	}

	// Where the row came from (THREAT_MODEL.md T35). A failed read is a missing
	// block with a log line, not a missing target.
	if s.deps.Provenance != nil {
		sources, err := s.deps.Provenance.TargetSources(r.Context(), row.ID)
		if err != nil {
			s.deps.Logger.Warn("target provenance failed",
				"event", "target_provenance_failed", "component", "http",
				"target", row.Host, "error", err)
		}
		for _, src := range sources {
			item.Sources = append(item.Sources, targetSourceItem{
				Source:    src.Source,
				FetchedAt: certNotAfterJSON(src.FetchedAt),
				SHA256:    src.SHA256,
			})
		}
	}

	writeData(w, r, item, nil)
}

// certNotAfterJSON formats a certificate expiry for the API, leaving it absent
// when the last probe was not TLS.
func certNotAfterJSON(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (s *server) serveProbes(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	if !rejectRepeatedQuery(w, r, "limit") {
		return
	}
	limit, err := parseLimit(r.URL.Query().Get("limit"), 20, 200)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}

	exists, err := s.deps.Probes.TargetExists(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed", "event", "target_lookup_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "probe history unavailable")
		return
	}
	if !exists {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}

	rows, err := s.deps.Probes.RecentProbes(r.Context(), id, vantage, limit)
	if err != nil {
		s.deps.Logger.Error("probe history failed", "event", "probe_history_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "probe history unavailable")
		return
	}

	out := make([]probeItem, 0, len(rows))
	for _, p := range rows {
		out = append(out, probeItem{
			TS:         p.TS.UTC().Format(time.RFC3339),
			State:      string(p.State),
			Stage:      p.Stage,
			ErrorClass: p.ErrorClass,
			HTTPStatus: p.HTTPStatus,
			LatencyMS:  p.LatencyMS,
			Confidence: p.Confidence,
			Detail:     p.Detail,
		})
	}

	writeData(w, r, out, &Meta{Count: len(out), Limit: limit})
}

type incidentItem struct {
	ID          string `json:"id"`
	OpenedAt    string `json:"opened_at"`
	ClosedAt    string `json:"closed_at,omitempty"`
	Verdict     string `json:"verdict"`
	Scope       string `json:"scope"`
	ScopeValue  string `json:"scope_value,omitempty"`
	Headline    string `json:"headline"`
	Confidence  string `json:"confidence"`
	Annotation  string `json:"annotation,omitempty"`
	AnnotatedAt string `json:"annotated_at,omitempty"`
}

type attributionItem struct {
	Rank    int     `json:"rank"`
	Kind    string  `json:"kind"`
	Value   string  `json:"value"`
	Failing int     `json:"failing"`
	Total   int     `json:"total"`
	Share   float64 `json:"share"`
	Score   float64 `json:"score"`
}

type incidentDetail struct {
	Incident      incidentItem        `json:"incident"`
	Attribution   []attributionItem   `json:"attribution"`
	Targets       []string            `json:"targets"`
	Corroboration []corroborationItem `json:"corroboration"`
	// Probes are the observations pinned around the event, oldest first. They
	// come from probe_archive and therefore survive the raw 72-hour prune
	// (SCHEMA.md §5).
	Probes []incidentProbeItem `json:"probes"`
}

// incidentProbeItem is one archived observation. It is the same shape the
// target history endpoint uses, without the target id: the incident already
// names its targets.
type incidentProbeItem struct {
	TS         string `json:"ts"`
	State      string `json:"state"`
	Stage      string `json:"stage"`
	ErrorClass string `json:"error_class,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
	LatencyMS  int    `json:"latency_ms,omitempty"`
	Confidence string `json:"confidence"`
	Detail     string `json:"detail,omitempty"`
}

// corroborationItem is one external event that overlaps the incident. It is
// evidence: it never changes the verdict, it tells the reader what else was
// happening.
type corroborationItem struct {
	Feed       string  `json:"feed"`
	ExternalID string  `json:"external_id"`
	Kind       string  `json:"kind"`
	Severity   float64 `json:"severity,omitempty"`
	Country    string  `json:"country,omitempty"`
	ASN        int     `json:"asn,omitempty"`
	StartedAt  string  `json:"started_at"`
	EndedAt    string  `json:"ended_at,omitempty"`
}

func toIncidentItem(inc store.Incident) incidentItem {
	item := incidentItem{
		ID:         inc.ID,
		OpenedAt:   inc.OpenedAt.UTC().Format(time.RFC3339),
		Verdict:    inc.Verdict,
		Scope:      inc.Scope,
		ScopeValue: inc.ScopeValue,
		Headline:   inc.Headline,
		Confidence: inc.Confidence,
		Annotation: inc.Annotation,
	}
	if !inc.ClosedAt.IsZero() {
		item.ClosedAt = inc.ClosedAt.UTC().Format(time.RFC3339)
	}
	if !inc.AnnotatedAt.IsZero() {
		item.AnnotatedAt = inc.AnnotatedAt.UTC().Format(time.RFC3339)
	}
	return item
}

// handleIncidents lists incidents newest first, optionally only open ones.
// incidentCursor is the opaque payload behind next_cursor: the last key a page
// returned. Encoding (opened_at, id) rather than an offset is what keeps a
// later page stable when new incidents open in between.
type incidentCursor struct {
	TS int64  `json:"ts"`
	ID string `json:"id"`
}

func encodeIncidentCursor(openedAt time.Time, id string) string {
	payload, err := json.Marshal(incidentCursor{TS: openedAt.UnixMilli(), ID: id})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeIncidentCursor(raw string) (time.Time, string, error) {
	payload, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return time.Time{}, "", errors.New("cursor is not a valid page cursor")
	}
	var c incidentCursor
	if err := json.Unmarshal(payload, &c); err != nil || c.TS <= 0 || c.ID == "" {
		return time.Time{}, "", errors.New("cursor is not a valid page cursor")
	}
	return time.UnixMilli(c.TS).UTC(), c.ID, nil
}

func (s *server) handleIncidents(w http.ResponseWriter, r *http.Request) {
	if s.deps.Incidents == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents are not configured")
		return
	}

	if !rejectRepeatedQuery(w, r, "limit", "open", "cursor") {
		return
	}
	q := r.URL.Query()
	limit, err := parseLimit(q.Get("limit"), 50, 200)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}
	var openOnly bool
	if rawOpen := q.Get("open"); rawOpen != "" {
		if rawOpen != "true" && rawOpen != "false" {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "open must be true or false")
			return
		}
		openOnly = rawOpen == "true"
	}

	var before time.Time
	var beforeID string
	if raw := strings.TrimSpace(q.Get("cursor")); raw != "" {
		before, beforeID, err = decodeIncidentCursor(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
			return
		}
	}

	meta := &Meta{Limit: limit}
	var rows []store.Incident

	if pager, ok := s.deps.Incidents.(IncidentPager); ok {
		// One extra row tells us whether a next page exists without a separate
		// count query.
		page, err := pager.IncidentsPage(r.Context(), openOnly, before, beforeID, limit+1)
		if err != nil {
			s.deps.Logger.Error("incident list failed", "event", "incident_list_failed", "component", "http", "error", err)
			writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents unavailable")
			return
		}
		if len(page) > limit {
			last := page[limit-1]
			meta.NextCursor = encodeIncidentCursor(last.OpenedAt, last.ID)
			page = page[:limit]
		}
		rows = page
	} else {
		if !before.IsZero() {
			// A cursor was supplied but this reader cannot page. Saying so is
			// better than silently returning the first page again.
			writeError(w, r, http.StatusNotImplemented, CodeNotImplemented,
				"this incident reader does not support cursor pagination")
			return
		}
		list, err := s.deps.Incidents.Incidents(r.Context(), openOnly, limit)
		if err != nil {
			s.deps.Logger.Error("incident list failed", "event", "incident_list_failed", "component", "http", "error", err)
			writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents unavailable")
			return
		}
		rows = list
	}

	out := make([]incidentItem, 0, len(rows))
	for _, inc := range rows {
		out = append(out, toIncidentItem(inc))
	}
	meta.Count = len(out)
	writeData(w, r, out, meta)
}

// handleIncidentByID returns one incident with its ranked attribution and the
// targets it covers.
// handleIncidentSubtree routes the incident detail read and the annotation
// action. They differ in method, so one gate cannot cover both.
func (s *server) handleIncidentSubtree(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/annotation") {
		s.handleIncidentAnnotation(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/timeline") {
		onlyGET(s.handleIncidentTimeline)(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/attribution") {
		onlyGET(s.handleIncidentAttribution)(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/probes") {
		onlyGET(s.handleIncidentProbes)(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/corroboration") {
		onlyGET(s.handleIncidentCorroboration)(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/targets") {
		onlyGET(s.handleIncidentTargets)(w, r)
		return
	}
	onlyGET(s.handleIncidentByID)(w, r)
}

type annotationRequest struct {
	Annotation string `json:"annotation"`
}

// handleIncidentAnnotation records the operator's ground truth. It is the hook
// that turns a stored incident into a labelled example for the backtest corpus.
func (s *server) handleIncidentAnnotation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
			r.Method+" is not allowed on "+r.URL.Path)
		return
	}
	if s.deps.Annotator == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "annotation is not configured")
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/v1/incidents/")
	id = strings.TrimSuffix(id, "/annotation")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}

	var req annotationRequest
	if err := decodeJSONBody(w, r, maxActionBody, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "request body is too large")
			return
		}
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "invalid JSON body: "+err.Error())
		return
	}

	text := strings.TrimSpace(req.Annotation)
	if text == "" {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "annotation must not be empty")
		return
	}
	if len(text) > 500 {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "annotation must be 500 characters or fewer")
		return
	}

	now := time.Now().UTC()
	if err := s.deps.Annotator.AnnotateIncident(r.Context(), id, text, now); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
			return
		}
		s.deps.Logger.Error("annotation failed",
			"event", "annotation_failed", "component", "http", "incident_id", id, "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "annotation unavailable")
		return
	}

	s.deps.Logger.Info("incident annotated",
		"event", "incident_annotated", "component", "http",
		"request_id", requestIDFrom(r), "incident_id", id)

	writeData(w, r, map[string]string{
		"id": id, "annotation": text,
		"annotated_at": now.Format(time.RFC3339),
	}, nil)
}

func (s *server) handleIncidentByID(w http.ResponseWriter, r *http.Request) {
	if s.deps.Incidents == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incidents are not configured")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/v1/incidents/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}

	inc, attrs, targets, err := s.deps.Incidents.IncidentByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such incident")
		return
	}
	if err != nil {
		s.deps.Logger.Error("incident load failed", "event", "incident_load_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident unavailable")
		return
	}

	detail := incidentDetail{
		Incident:      toIncidentItem(inc),
		Attribution:   make([]attributionItem, 0, len(attrs)),
		Targets:       targets,
		Corroboration: make([]corroborationItem, 0),
		Probes:        make([]incidentProbeItem, 0),
	}
	for _, a := range attrs {
		detail.Attribution = append(detail.Attribution, attributionItem{
			Rank: a.Rank, Kind: a.Kind, Value: a.Value,
			Failing: a.Failing, Total: a.Total, Share: a.Share, Score: a.Score,
		})
	}

	if s.deps.Corroboration != nil {
		events, err := s.deps.Corroboration.Corroboration(r.Context(), inc, time.Now().UTC(), 20)
		if err != nil {
			// Corroboration is a bonus panel; a failed query must not hide the
			// incident itself.
			s.deps.Logger.Warn("corroboration failed",
				"event", "corroboration_failed", "component", "http",
				"incident_id", inc.ID, "error", err)
		}
		for _, e := range events {
			item := corroborationItem{
				Feed: e.Feed, ExternalID: e.ExternalID, Kind: e.Kind,
				Severity: e.Severity, Country: e.Country, ASN: e.ASN,
				StartedAt: e.StartedAt.UTC().Format(time.RFC3339),
			}
			if !e.EndedAt.IsZero() {
				item.EndedAt = e.EndedAt.UTC().Format(time.RFC3339)
			}
			detail.Corroboration = append(detail.Corroboration, item)
		}
	}

	if s.deps.IncidentProbes != nil {
		rows, err := s.deps.IncidentProbes.IncidentProbes(r.Context(), inc.ID, 20)
		if err != nil {
			// The archive is a panel, not the incident: a failed read states
			// itself in the log and leaves the samples out.
			s.deps.Logger.Warn("incident probes failed",
				"event", "incident_probes_failed", "component", "http",
				"incident_id", inc.ID, "error", err)
		}
		for _, row := range rows {
			detail.Probes = append(detail.Probes, incidentProbeItem{
				TS:         row.TS.UTC().Format(time.RFC3339),
				State:      string(row.State),
				Stage:      row.Stage,
				ErrorClass: row.ErrorClass,
				HTTPStatus: row.HTTPStatus,
				LatencyMS:  row.LatencyMS,
				Confidence: row.Confidence,
				Detail:     row.Detail,
			})
		}
	}

	writeData(w, r, detail, nil)
}

type seriesItem struct {
	Bucket   string `json:"bucket"`
	N        int    `json:"n"`
	Up       int    `json:"up"`
	Degraded int    `json:"degraded"`
	Down     int    `json:"down"`
	Blocked  int    `json:"blocked"`
	Unknown  int    `json:"unknown"`
}

// serveSeries returns rollup buckets for one target at 5m, 1h, or 1d resolution.
func (s *server) serveSeries(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	if !rejectRepeatedQuery(w, r, "resolution", "from", "to") {
		return
	}
	q := r.URL.Query()
	resolution := q.Get("resolution")
	if resolution == "" {
		resolution = "5m"
	}
	switch resolution {
	case "5m", "1h", "1d":
	default:
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
			"resolution must be 5m, 1h, or 1d")
		return
	}

	now := time.Now().UTC()
	from := now.Add(-24 * time.Hour)
	to := now
	if v := q.Get("from"); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "from must be RFC 3339")
			return
		}
		from = parsed
	}
	if v := q.Get("to"); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "to must be RFC 3339")
			return
		}
		to = parsed
	}
	if !from.Before(to) {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "from must be before to")
		return
	}

	exists, err := s.deps.Probes.TargetExists(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed", "event", "target_lookup_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "series unavailable")
		return
	}
	if !exists {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such target")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}

	rows, err := s.deps.Probes.Series(r.Context(), id, vantage, resolution, from, to)
	if err != nil {
		s.deps.Logger.Error("series failed", "event", "series_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "series unavailable")
		return
	}

	out := make([]seriesItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, seriesItem{
			Bucket:   row.Bucket.UTC().Format(time.RFC3339),
			N:        row.N,
			Up:       row.Up,
			Degraded: row.Degraded,
			Down:     row.Down,
			Blocked:  row.Blocked,
			Unknown:  row.Unknown,
		})
	}

	writeData(w, r, out, &Meta{Count: len(out)})
}

type baselineView struct {
	N      int     `json:"n"`
	Median float64 `json:"median"`
	MAD    float64 `json:"mad"`
	Sigma  float64 `json:"sigma"`
	Usable bool    `json:"usable"`
}

type scopeResponse struct {
	Scope      string         `json:"scope"`
	Value      string         `json:"value,omitempty"`
	Status     string         `json:"status"`
	Mode       string         `json:"mode"`
	Health     *float64       `json:"health"`
	Coverage   float64        `json:"coverage"`
	Measurable int            `json:"measurable"`
	Judgeable  int            `json:"judgeable"`
	States     map[string]int `json:"states"`
	Baseline   *baselineView  `json:"baseline,omitempty"`
}

// handleScope reports health and coverage for global, sector, country, or ASN.
//
// It applies the coverage floors from DESIGN.md §7.2 in one place: a scope with
// too little visibility is UNKNOWN, not healthy.
func (s *server) handleScope(w http.ResponseWriter, r *http.Request) {
	if s.deps.Scopes == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "scopes are not configured")
		return
	}

	scope := strings.TrimPrefix(r.URL.Path, "/api/v1/scopes/")
	if scope == "" || strings.Contains(scope, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such scope")
		return
	}
	switch scope {
	case "global", "sector", "country", "asn":
	default:
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
			"scope must be global, sector, country, or asn")
		return
	}

	if !rejectRepeatedQuery(w, r, "value") {
		return
	}
	value := strings.TrimSpace(r.URL.Query().Get("value"))
	if scope != "global" && value == "" {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "value is required for this scope")
		return
	}
	if scope == "asn" {
		if n, err := strconv.Atoi(value); err != nil || n <= 0 {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "value must be a positive ASN")
			return
		}
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}

	counts, judgeable, err := s.deps.Scopes.ScopeStates(r.Context(), vantage, scope, value)
	if err != nil {
		s.deps.Logger.Error("scope read failed", "event", "scope_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "scope unavailable")
		return
	}

	measurable := counts[state.Up] + counts[state.UpReachability] + counts[state.Degraded] + counts[state.Down]
	healthy := counts[state.Up] + counts[state.UpReachability] + counts[state.Degraded]

	coverage := 0.0
	if judgeable > 0 {
		coverage = float64(measurable) / float64(judgeable)
	}

	status := "ok"
	var health *float64
	if judgeable == 0 || coverage < 0.5 || measurable < 8 {
		status = "unknown"
	} else {
		h := float64(healthy) / float64(measurable)
		health = &h
		if coverage < 0.8 || measurable < 20 {
			status = "low_coverage"
		}
	}

	states := make(map[string]int, 8)
	for _, st := range []state.State{
		state.Up, state.UpReachability, state.Degraded, state.Down,
		state.Blocked, state.Unknown, state.ConfigError, state.Unmeasurable,
	} {
		states[string(st)] = counts[st]
	}

	now := time.Now().UTC()
	samples, err := s.deps.Scopes.ScopeHistory(r.Context(), scope, value, now)
	if err != nil {
		s.deps.Logger.Error("scope history failed", "event", "scope_history_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "scope unavailable")
		return
	}
	stats := baseline.Compute(samples)
	mode := "learning"
	if stats.Usable() {
		mode = "normal"
	}

	writeData(w, r, scopeResponse{
		Scope:      scope,
		Value:      value,
		Status:     status,
		Mode:       mode,
		Health:     health,
		Coverage:   coverage,
		Measurable: measurable,
		Judgeable:  judgeable,
		States:     states,
		Baseline: &baselineView{
			N: stats.N, Median: stats.Median, MAD: stats.MAD,
			Sigma: stats.Sigma(), Usable: stats.Usable(),
		},
	}, nil)
}

type anomalyItem struct {
	ID         int64   `json:"id"`
	TS         string  `json:"ts"`
	Scope      string  `json:"scope"`
	ScopeValue string  `json:"scope_value,omitempty"`
	Kind       string  `json:"kind"`
	Observed   float64 `json:"observed"`
	Baseline   float64 `json:"baseline"`
	MAD        float64 `json:"mad"`
	Sigma      float64 `json:"sigma"`
	Buckets    int     `json:"buckets"`
	IncidentID string  `json:"incident_id,omitempty"`
}

// handleAnomalies lists detector output, newest first. An anomaly is an
// observation against a baseline, not a verdict: an incident may follow from it.
func (s *server) handleAnomalies(w http.ResponseWriter, r *http.Request) {
	if s.deps.Anomalies == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "anomalies are not configured")
		return
	}

	if !rejectRepeatedQuery(w, r, "limit") {
		return
	}
	limit, err := parseLimit(r.URL.Query().Get("limit"), 50, 200)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}

	rows, err := s.deps.Anomalies.Anomalies(r.Context(), limit)
	if err != nil {
		s.deps.Logger.Error("anomaly list failed", "event", "anomaly_list_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "anomalies unavailable")
		return
	}

	out := make([]anomalyItem, 0, len(rows))
	for _, a := range rows {
		out = append(out, anomalyItem{
			ID:         a.ID,
			TS:         a.TS.UTC().Format(time.RFC3339),
			Scope:      a.Scope,
			ScopeValue: a.ScopeValue,
			Kind:       a.Kind,
			Observed:   a.Observed,
			Baseline:   a.Baseline,
			MAD:        a.MAD,
			Sigma:      a.Sigma,
			Buckets:    a.Buckets,
			IncidentID: a.IncidentID,
		})
	}

	writeData(w, r, out, &Meta{Count: len(out), Limit: limit})
}

type coverageBucketItem struct {
	Kind         string  `json:"kind,omitempty"`
	Value        string  `json:"value"`
	Total        int     `json:"total"`
	Measurable   int     `json:"measurable"`
	Unmeasurable int     `json:"unmeasurable"`
	Coverage     float64 `json:"coverage"`
}

type staleTargetItem struct {
	ID         string `json:"id"`
	Host       string `json:"host"`
	State      string `json:"state"`
	LastProbe  string `json:"last_probe,omitempty"`
	IntervalS  int    `json:"interval_s"`
	AgeSeconds int64  `json:"age_seconds,omitempty"`
}

type coverageResponse struct {
	Total         int                       `json:"total"`
	Measurable    int                       `json:"measurable"`
	Coverage      float64                   `json:"coverage"`
	Concentration coverageConcentrationItem `json:"concentration"`
	Classes       []coverageBucketItem      `json:"classes"`
	Sectors       []coverageBucketItem      `json:"sectors"`
	BlindSpots    []coverageBucketItem      `json:"blind_spots"`
	Stale         []staleTargetItem         `json:"stale"`
}

// coverageConcentrationItem is the network spread from DESIGN.md §10.6. The
// shares are over enabled targets, so they agree with the overview line.
type coverageConcentrationItem struct {
	ASNCount     int     `json:"asn_count"`
	CountryCount int     `json:"country_count"`
	TopASN       int     `json:"top_asn,omitempty"`
	TopASNName   string  `json:"top_asn_name,omitempty"`
	TopASNShare  float64 `json:"top_asn_share"`
	Top10Share   float64 `json:"top10_share"`
	SingleAnchor int     `json:"single_anchor_countries"`
	ThinSectors  int     `json:"thin_sectors"`
}

func toCoverageBuckets(buckets []store.CoverageBucket) []coverageBucketItem {
	out := make([]coverageBucketItem, 0, len(buckets))
	for _, b := range buckets {
		share := 0.0
		if b.Total > 0 {
			share = float64(b.Measurable) / float64(b.Total)
		}
		out = append(out, coverageBucketItem{
			Kind:  b.Kind,
			Value: b.Value, Total: b.Total, Measurable: b.Measurable,
			Unmeasurable: b.Unmeasurable, Coverage: share,
		})
	}
	return out
}

// handleCoverage answers "where are we blind?". It reports measurement, not
// health: a down target is still measured, and the panel exists to catch the
// targets that are not.
func (s *server) handleCoverage(w http.ResponseWriter, r *http.Request) {
	if s.deps.Coverage == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "coverage is not configured")
		return
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}

	now := time.Now().UTC()
	cov, err := s.deps.Coverage.Coverage(r.Context(), vantage, now)
	if err != nil {
		s.deps.Logger.Error("coverage read failed", "event", "coverage_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "coverage unavailable")
		return
	}

	out := coverageResponse{
		Total:      cov.Totals.Total,
		Measurable: cov.Totals.Measurable,
		Concentration: coverageConcentrationItem{
			ASNCount:     cov.Concentration.ASNCount,
			CountryCount: cov.Concentration.CountryCount,
			TopASN:       cov.Concentration.TopASN,
			TopASNName:   cov.Concentration.TopASNName,
			TopASNShare:  cov.Concentration.TopASNShare,
			Top10Share:   cov.Concentration.Top10Share,
			SingleAnchor: cov.Concentration.SingleAnchor,
			ThinSectors:  cov.Concentration.ThinSectors,
		},
		Classes:    toCoverageBuckets(cov.Classes),
		Sectors:    toCoverageBuckets(cov.Sectors),
		BlindSpots: toCoverageBuckets(cov.BlindSpots),
		Stale:      make([]staleTargetItem, 0, len(cov.Stale)),
	}
	if cov.Totals.Total > 0 {
		out.Coverage = float64(cov.Totals.Measurable) / float64(cov.Totals.Total)
	}
	for _, st := range cov.Stale {
		item := staleTargetItem{
			ID: st.ID, Host: st.Host, State: st.State, IntervalS: st.IntervalS,
		}
		if !st.LastProbe.IsZero() {
			item.LastProbe = st.LastProbe.UTC().Format(time.RFC3339)
			item.AgeSeconds = int64(now.Sub(st.LastProbe).Seconds())
		}
		out.Stale = append(out.Stale, item)
	}

	writeData(w, r, out, nil)
}

type selfCheckItem struct {
	Check  string `json:"check"`
	OK     bool   `json:"ok"`
	Value  string `json:"value,omitempty"`
	Detail string `json:"detail,omitempty"`
	TS     string `json:"ts"`
}

// handleSelfCheck reports the newest result per self-health check. It is the
// "can the monitor see at all?" page, and it is separate from target health on
// purpose: a broken monitor must not look like a broken internet.
func (s *server) handleSelfCheck(w http.ResponseWriter, r *http.Request) {
	if s.deps.SelfChecks == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "self-check is not configured")
		return
	}

	rows, err := s.deps.SelfChecks.LatestSelfChecks(r.Context())
	if err != nil {
		s.deps.Logger.Error("self-check read failed", "event", "selfcheck_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "self-check unavailable")
		return
	}

	out := make([]selfCheckItem, 0, len(rows))
	for _, c := range rows {
		value := c.Value
		if s.deps.RedactEgress && c.Check == "egress-ip" {
			// Keep the ASN and country: the point of the display is still
			// "which network am I on", not the literal address.
			value = selfcheck.RedactEgressValue(value)
		}
		out = append(out, selfCheckItem{
			Check: c.Check, OK: c.OK, Value: value, Detail: c.Detail,
			TS: c.TS.UTC().Format(time.RFC3339),
		})
	}

	writeData(w, r, out, &Meta{Count: len(out)})
}

type coveragePointItem struct {
	Bucket       string  `json:"bucket"`
	Scope        string  `json:"scope"`
	ScopeValue   string  `json:"scope_value,omitempty"`
	Total        int     `json:"total"`
	Measurable   int     `json:"measurable"`
	Blocked      int     `json:"blocked"`
	Unmeasurable int     `json:"unmeasurable"`
	Coverage     float64 `json:"coverage"`
}

// handleCoverageHistory returns daily snapshots for one scope. A point-in-time
// panel cannot show "coverage has been decaying for three weeks"; this can.
func (s *server) handleCoverageHistory(w http.ResponseWriter, r *http.Request) {
	if s.deps.CoverageHistory == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "coverage history is not configured")
		return
	}

	if !rejectRepeatedQuery(w, r, "scope", "value", "days") {
		return
	}
	q := r.URL.Query()
	scope := strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "global"
	}
	switch scope {
	case "global", "sector", "country", "asn":
	default:
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
			"scope must be global, sector, country, or asn")
		return
	}

	value := strings.TrimSpace(q.Get("value"))
	if scope != "global" && value == "" {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "value is required for this scope")
		return
	}
	if scope == "asn" {
		if n, err := strconv.Atoi(value); err != nil || n <= 0 {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "value must be a positive ASN")
			return
		}
	}

	days, err := strconv.Atoi(q.Get("days"))
	if q.Get("days") == "" {
		days = 30
	} else if err != nil || days < 1 || days > 365 {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "days must be 1-365")
		return
	}

	points, err := s.deps.CoverageHistory.CoverageHistory(r.Context(), scope, value, days)
	if err != nil {
		s.deps.Logger.Error("coverage history failed", "event", "coverage_history_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "coverage history unavailable")
		return
	}

	out := make([]coveragePointItem, 0, len(points))
	for _, p := range points {
		item := coveragePointItem{
			Bucket:     p.Bucket.UTC().Format("2006-01-02"),
			Scope:      p.Scope,
			ScopeValue: p.ScopeValue,
			Total:      p.Total, Measurable: p.Measurable,
			Blocked: p.Blocked, Unmeasurable: p.Unmeasurable,
		}
		if p.Total > 0 {
			item.Coverage = float64(p.Measurable) / float64(p.Total)
		}
		out = append(out, item)
	}

	writeData(w, r, out, &Meta{Count: len(out), Limit: days})
}

type controlState struct {
	Paused bool `json:"paused"`
}

// exportHeader is the CSV column contract. It is stable on purpose: an operator
// piping this into a spreadsheet should not have to rename columns on upgrade.
var exportHeader = []string{
	"target_id", "host", "vantage", "ts", "state", "stage",
	"error_class", "http_status", "latency_ms", "confidence", "detail",
}

// exportStatusTrailer is the machine-detectable completion signal for a
// streaming export (docs/API.md §6.16). It is sent as an HTTP trailer because
// the status line and headers are already committed before the first row.
const (
	exportStatusTrailer    = "X-Netweather-Export-Status"
	exportStatusComplete   = "complete"
	exportStatusIncomplete = "incomplete"
)

// handleExport streams observations for a time range as CSV or JSONL. Nothing
// is buffered: the store calls back one row at a time.
func (s *server) handleExport(w http.ResponseWriter, r *http.Request) {
	if s.deps.Exporter == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "export is not configured")
		return
	}

	if !rejectRepeatedQuery(w, r, "format", "from", "to") {
		return
	}
	q := r.URL.Query()
	format := q.Get("format")
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "jsonl" {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "format must be csv or jsonl")
		return
	}

	now := time.Now().UTC()
	from := now.Add(-24 * time.Hour)
	to := now

	parseTime := func(name string, dst *time.Time) bool {
		raw := q.Get(name)
		if raw == "" {
			return true
		}
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, name+" must be RFC 3339")
			return false
		}
		*dst = parsed
		return true
	}
	if !parseTime("from", &from) || !parseTime("to", &to) {
		return
	}
	if !from.Before(to) {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "from must be before to")
		return
	}
	// A month is the largest window that still streams politely; the CLI has no
	// such cap because the operator can wait, and a client cannot.
	if to.Sub(from) > 31*24*time.Hour {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "window must be 31 days or less")
		return
	}

	switch format {
	case "csv":
		s.streamExportCSV(w, r, from, to)
	case "jsonl":
		s.streamExportJSONL(w, r, from, to)
	}
}

func (s *server) streamExportCSV(w http.ResponseWriter, r *http.Request, from, to time.Time) {
	startExport(w, "text/csv; charset=utf-8", `attachment; filename="netweather-probes.csv"`)
	if err := r.Context().Err(); err != nil {
		s.finishExport(w, r, err)
		return
	}

	cw := csv.NewWriter(w)
	err := cw.Write(exportHeader)
	if err == nil {
		cw.Flush()
		err = cw.Error()
	}
	if err == nil {
		err = s.deps.Exporter.ExportProbes(r.Context(), from, to, func(row store.ExportRow) error {
			if err := r.Context().Err(); err != nil {
				return err
			}
			if err := cw.Write(exportRow(row)); err != nil {
				return err
			}
			// Flush per row so a long export is visible as it runs.
			cw.Flush()
			return cw.Error()
		})
		cw.Flush()
		if err == nil {
			err = cw.Error()
		}
	}
	if err == nil {
		err = r.Context().Err()
	}
	s.finishExport(w, r, err)
}

func (s *server) streamExportJSONL(w http.ResponseWriter, r *http.Request, from, to time.Time) {
	startExport(w, "application/x-ndjson; charset=utf-8", `attachment; filename="netweather-probes.jsonl"`)
	if err := r.Context().Err(); err != nil {
		s.finishExport(w, r, err)
		return
	}

	enc := json.NewEncoder(w)
	err := s.deps.Exporter.ExportProbes(r.Context(), from, to, func(row store.ExportRow) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		return enc.Encode(exportObject(row))
	})
	if err == nil {
		err = r.Context().Err()
	}
	s.finishExport(w, r, err)
}

// startExport declares the status trailer and commits the response headers.
// Flushing here makes the trailer reliable even when the exporter fails before
// the first row and a middleware would otherwise delay WriteHeader.
func startExport(w http.ResponseWriter, contentType, disposition string) {
	h := w.Header()
	h.Set("Trailer", exportStatusTrailer)
	h.Set("Content-Type", contentType)
	h.Set("Content-Disposition", disposition)
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).Flush()
}

func (s *server) finishExport(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		w.Header().Set(exportStatusTrailer, exportStatusComplete)
		return
	}
	w.Header().Set(exportStatusTrailer, exportStatusIncomplete)
	s.deps.Logger.Warn("export failed mid-stream",
		"event", "export_failed",
		"component", "http",
		"request_id", requestIDFrom(r),
		"error", err,
	)
}

func exportRow(row store.ExportRow) []string {
	return []string{
		row.TargetID, row.Host, row.VantageID, row.TS.UTC().Format(time.RFC3339),
		string(row.State), row.Stage, row.ErrorClass,
		strconv.Itoa(row.HTTPStatus), strconv.Itoa(row.LatencyMS),
		row.Confidence, row.Detail,
	}
}

func exportObject(row store.ExportRow) map[string]any {
	return map[string]any{
		"target_id":   row.TargetID,
		"host":        row.Host,
		"vantage":     row.VantageID,
		"ts":          row.TS.UTC().Format(time.RFC3339),
		"state":       string(row.State),
		"stage":       row.Stage,
		"error_class": row.ErrorClass,
		"http_status": row.HTTPStatus,
		"latency_ms":  row.LatencyMS,
		"confidence":  row.Confidence,
		"detail":      row.Detail,
	}
}

// sseState is one delta in the API stream. It mirrors the UI's shape on purpose:
// there is one contract, not two by accident.
type sseState struct {
	Target  string `json:"target"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Text    string `json:"state_text"`
	Glyph   string `json:"glyph"`
	Class   string `json:"class"`
	Since   string `json:"since,omitempty"`
	Vantage string `json:"vantage"`
}

type sseSnapshot struct {
	Targets []sseState `json:"targets"`
}

// handleEvents is the bearer-authenticated SSE stream. It sends one snapshot on
// a new connection, then changes, plus a heartbeat comment so proxies keep the
// connection. A usable Last-Event-ID resumes from the bounded event ring; when
// the id is missing, expired, or from another epoch, the client gets a fresh
// snapshot instead (docs/API.md §6.17).
func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	// A stream with no board to report is not a stream; say so instead of
	// holding a connection open that will only ever heartbeat.
	if s.deps.Source == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "board source is not configured")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "streaming unsupported")
		return
	}

	release, ok := s.streams.Acquire(s.clientIP(r))
	if !ok {
		w.Header().Set("Retry-After", "60")
		writeError(w, r, http.StatusTooManyRequests, CodeRateLimited,
			"too many concurrent event streams")
		return
	}
	defer release()

	// Normal requests have a 30s write timeout; this one outlives it.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	// Log lines are a separate best-effort stream from the state deltas: a
	// slow reader drops lines rather than the state (LOGGING.md §9).
	var logCh <-chan logging.Record
	if s.deps.Ring != nil {
		ch, stop := s.deps.Ring.Subscribe()
		logCh = ch
		defer stop()
	}

	// Decide the resume before writing headers. A client with a usable
	// Last-Event-ID gets only what it missed; anything else gets a snapshot.
	var (
		backlog []logEntry
		entryCh <-chan logEntry
		cancel  func()
		resumed bool
	)

	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if missed, ch, ok, cancelFn := s.events.resume(raw); ok {
			backlog, entryCh, cancel, resumed = missed, ch, cancelFn, true
		}
	}

	if !resumed {
		// Attach before the snapshot is read, so a change during the read is
		// forwarded afterwards instead of falling into a gap.
		seq := s.events.current()
		missed, ch, cancelFn := s.events.attach(seq)
		backlog, entryCh, cancel = missed, ch, cancelFn
	}
	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if _, err := io.WriteString(w, "retry: 3000\n\n"); err != nil {
		return
	}

	if !resumed {
		snapshot, err := s.streamSnapshot(r.Context())
		if err != nil {
			_ = writeSSE(w, "", "error", map[string]string{"message": "board unavailable"})
			flusher.Flush()
			return
		}
		if !writeSSE(w, s.events.id(s.events.current()), "snapshot", sseSnapshot{Targets: snapshot.list()}) {
			return
		}
	}

	for _, entry := range backlog {
		if !writeLogEntry(w, s.events.id(entry.seq), entry) {
			return
		}
	}
	flusher.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case entry, ok := <-entryCh:
			// A closed channel means this subscriber could not keep up; the
			// client reconnects and resumes from the ring.
			if !ok {
				return
			}
			if !writeLogEntry(w, s.events.id(entry.seq), entry) {
				return
			}
			flusher.Flush()
		case rec, ok := <-logCh:
			if !ok {
				logCh = nil
				continue
			}
			// WARN and above by default: a stream of INFO lines would make the
			// state stream unreadable, and the ring already holds them.
			if rec.Level < slog.LevelWarn {
				continue
			}
			if !writeSSE(w, "", "log", toSSELogRecord(rec)) {
				return
			}
			flusher.Flush()
		}
	}
}

// writeSSE writes one event. An empty id omits the line, which is what the
// error event wants: it is not replayable state.
func writeSSE(w io.Writer, id, event string, v any) bool {
	data, err := json.Marshal(v)
	if err != nil {
		return true
	}
	var line string
	if id != "" {
		line = fmt.Sprintf("id: %s\nevent: %s\ndata: %s\n\n", id, event, data)
	} else {
		line = fmt.Sprintf("event: %s\ndata: %s\n\n", event, data)
	}
	_, err = io.WriteString(w, line)
	return err == nil
}

func writeLogEntry(w io.Writer, id string, entry logEntry) bool {
	_, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", id, entry.event, entry.data)
	return err == nil
}

// sseLogRecord is the wire shape for one log line on the event stream. It is
// deliberately the same fields the logs endpoint returns, so a client does not
// learn two vocabularies (LOGGING.md §9).
type sseLogRecord struct {
	TS      string            `json:"ts"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

func toSSELogRecord(rec logging.Record) sseLogRecord {
	return sseLogRecord{
		TS:      rec.Time.UTC().Format(time.RFC3339Nano),
		Level:   rec.LevelName,
		Message: rec.Message,
		Attrs:   rec.Attrs,
	}
}

// incidentEvent is the wire shape for an incident on the stream.
type incidentEvent struct {
	ID         string `json:"id"`
	Verdict    string `json:"verdict"`
	Scope      string `json:"scope"`
	ScopeValue string `json:"scope_value,omitempty"`
	Headline   string `json:"headline"`
	Confidence string `json:"confidence"`
	OpenedAt   string `json:"opened_at"`
}

// sseStates is the board keyed by host, because that is the stable identity a
// script has without reading target ids first.
type sseStates map[string]sseState

func (m sseStates) ids() []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (m sseStates) list() []sseState {
	out := make([]sseState, 0, len(m))
	for _, id := range m.ids() {
		out = append(out, m[id])
	}
	return out
}

func (s *server) streamSnapshot(ctx context.Context) (sseStates, error) {
	// A live delta only carries identity and confirmed state. A Source that
	// offers the narrow read is preferred so the always-on event tracker does
	// not run the board's certificate, logo, DNS and detail joins once per
	// agent batch. Sources without it keep working through the full snapshot.
	if src, ok := s.deps.Source.(board.StateSource); ok {
		rows, err := src.StateSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		out := make(sseStates, len(rows))
		for _, t := range rows {
			out[t.Host] = s.sseState(t.Host, t.Name, t.State, t.Since)
		}
		return out, nil
	}

	targets, err := s.deps.Source.Snapshot(ctx)
	if err != nil {
		return nil, err
	}

	out := make(sseStates, len(targets))
	for _, t := range targets {
		out[t.Host] = s.sseState(t.Host, t.Name, t.State, t.Since)
	}
	return out, nil
}

// sseState builds the wire shape shared by the narrow and full snapshot paths.
func (s *server) sseState(host, name string, st state.State, since time.Time) sseState {
	item := sseState{
		Target: host, Name: name, State: string(st),
		Text: st.Text(), Glyph: st.Glyph(), Class: st.CSSClass(),
		Vantage: s.vantage(),
	}
	if !since.IsZero() {
		item.Since = since.UTC().Format(time.RFC3339)
	}
	return item
}

func (s *server) vantage() string {
	if s.deps.Vantage == "" {
		return "local"
	}
	return s.deps.Vantage
}

type feedStateItem struct {
	Feed                string `json:"feed"`
	LastOKAt            string `json:"last_ok_at,omitempty"`
	LastErr             string `json:"last_err,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	NextPollAt          string `json:"next_poll_at,omitempty"`
	Stale               bool   `json:"stale"`
}

type externalEventItem struct {
	Feed       string  `json:"feed"`
	ExternalID string  `json:"external_id"`
	Kind       string  `json:"kind"`
	Severity   float64 `json:"severity,omitempty"`
	Country    string  `json:"country,omitempty"`
	ASN        int     `json:"asn,omitempty"`
	StartedAt  string  `json:"started_at"`
	EndedAt    string  `json:"ended_at,omitempty"`
	ObservedAt string  `json:"observed_at"`
}

type feedsResponse struct {
	Feeds  []feedStateItem     `json:"feeds"`
	Events []externalEventItem `json:"events"`
}

// handleFeeds reports feed health and recent external events. Staleness is
// computed here, not stored: a feed is stale when its last success is older than
// three default poll intervals, and a stale feed's events are evidence with an
// expiry date, which the client can see.
func (s *server) handleFeeds(w http.ResponseWriter, r *http.Request) {
	if s.deps.Feeds == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "feeds are not configured")
		return
	}

	if !rejectRepeatedQuery(w, r, "limit") {
		return
	}
	limit, err := parseLimit(r.URL.Query().Get("limit"), 50, 200)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}

	states, err := s.deps.Feeds.FeedStates(r.Context())
	if err != nil {
		s.deps.Logger.Error("feed states failed", "event", "feed_states_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "feeds unavailable")
		return
	}
	events, err := s.deps.Feeds.ExternalEvents(r.Context(), limit)
	if err != nil {
		s.deps.Logger.Error("external events failed", "event", "feed_events_failed", "component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "feeds unavailable")
		return
	}

	now := time.Now().UTC()
	staleAfter := 30 * time.Minute

	out := feedsResponse{
		Feeds:  make([]feedStateItem, 0, len(states)),
		Events: make([]externalEventItem, 0, len(events)),
	}
	for _, st := range states {
		item := feedStateItem{
			Feed: st.Feed, LastErr: st.LastErr,
			ConsecutiveFailures: st.ConsecutiveFailures,
		}
		if !st.LastOKAt.IsZero() {
			item.LastOKAt = st.LastOKAt.UTC().Format(time.RFC3339)
			item.Stale = now.Sub(st.LastOKAt) > staleAfter
		} else {
			item.Stale = true
		}
		if !st.NextPollAt.IsZero() {
			item.NextPollAt = st.NextPollAt.UTC().Format(time.RFC3339)
		}
		out.Feeds = append(out.Feeds, item)
	}
	for _, e := range events {
		item := externalEventItem{
			Feed: e.Feed, ExternalID: e.ExternalID, Kind: e.Kind,
			Severity: e.Severity, Country: e.Country, ASN: e.ASN,
			StartedAt:  e.StartedAt.UTC().Format(time.RFC3339),
			ObservedAt: e.ObservedAt.UTC().Format(time.RFC3339),
		}
		if !e.EndedAt.IsZero() {
			item.EndedAt = e.EndedAt.UTC().Format(time.RFC3339)
		}
		out.Events = append(out.Events, item)
	}

	writeData(w, r, out, &Meta{Count: len(out.Events), Limit: limit})
}

type debugScopeRequest struct {
	Target     string `json:"target"`
	Vantage    string `json:"vantage"`
	Component  string `json:"component"`
	ErrorClass string `json:"error_class"`
	Level      string `json:"level"`
	TTL        string `json:"ttl"`
}

// handleDebugScopes lists and creates time-boxed verbose sessions. There is no
// "trace everything" body: a scope needs at least one selector.
func (s *server) handleDebugScopes(w http.ResponseWriter, r *http.Request) {
	if s.deps.Debug == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "debug scopes are not configured")
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		list := s.deps.Debug.List()
		writeData(w, r, list, &Meta{Count: len(list)})

	case http.MethodPost:
		if !requireJSONContentType(w, r) {
			return
		}

		var req debugScopeRequest
		if err := decodeJSONBody(w, r, maxActionBody, &req); err != nil {
			if errors.Is(err, errBodyTooLarge) {
				writeError(w, r, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "request body is too large")
				return
			}
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "invalid JSON body: "+err.Error())
			return
		}
		if req.Level == "" {
			req.Level = "debug"
		}

		ttl, err := time.ParseDuration(req.TTL)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "ttl must be a duration such as 10m")
			return
		}

		scope, err := s.deps.Debug.Add(logging.Scope{
			Target: req.Target, Vantage: req.Vantage,
			Component: req.Component, ErrorClass: req.ErrorClass,
			Level: req.Level,
		}, ttl)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
			return
		}

		s.deps.Logger.Info("debug scope enabled",
			"event", "debug_scope_enabled",
			"component", "http",
			"request_id", requestIDFrom(r),
			"scope_id", scope.ID,
			"target", scope.Target,
			"component_scope", scope.Component,
			"error_class", scope.ErrorClass,
			"level", scope.Level,
			"expires_at", scope.ExpiresAt.Format(time.RFC3339),
		)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": scope,
			"meta": map[string]string{"request_id": requestIDFrom(r)},
		})

	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
			r.Method+" is not allowed on "+r.URL.Path)
	}
}

// handleDebugScopeByID ends one session early.
func (s *server) handleDebugScopeByID(w http.ResponseWriter, r *http.Request) {
	if s.deps.Debug == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "debug scopes are not configured")
		return
	}
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", "DELETE")
		writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
			r.Method+" is not allowed on "+r.URL.Path)
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/v1/debug/scopes/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such scope")
		return
	}
	if !s.deps.Debug.Remove(id) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such scope")
		return
	}

	s.deps.Logger.Info("debug scope disabled",
		"event", "debug_scope_disabled", "component", "http",
		"request_id", requestIDFrom(r), "scope_id", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleControl(w http.ResponseWriter, r *http.Request) {
	if s.deps.Control == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "control is not configured")
		return
	}
	writeData(w, r, controlState{Paused: s.deps.Control.Paused()}, nil)
}

func (s *server) handlePause(w http.ResponseWriter, r *http.Request)  { s.setPaused(w, r, true) }
func (s *server) handleResume(w http.ResponseWriter, r *http.Request) { s.setPaused(w, r, false) }

func (s *server) setPaused(w http.ResponseWriter, r *http.Request, paused bool) {
	if s.deps.Control == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "control is not configured")
		return
	}

	if paused {
		s.deps.Control.Pause()
	} else {
		s.deps.Control.Resume()
	}

	// The kill switch is an auditable action: who asked, and for what.
	s.deps.Logger.Info("probe control",
		"event", "probe_control",
		"component", "http",
		"request_id", requestIDFrom(r),
		"paused", paused,
	)

	writeData(w, r, controlState{Paused: paused}, nil)
}

type logRecord struct {
	TS      string            `json:"ts"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

func (s *server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if !rejectRepeatedQuery(w, r, "level", "since", "limit", "target") {
		return
	}
	q := r.URL.Query()

	minLevel, err := parseLevel(q.Get("level"))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}
	since, err := parseSince(q.Get("since"))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}
	limit, err := parseLimit(q.Get("limit"), 100, 500)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}
	target := strings.ToLower(strings.TrimSpace(q.Get("target")))

	var recs []logging.Record
	if s.deps.Ring != nil {
		recs = s.deps.Ring.Snapshot()
	}

	out := make([]logRecord, 0, min(len(recs), limit))
	for _, rec := range recs {
		if rec.Level < minLevel {
			continue
		}
		if !since.IsZero() && !rec.Time.After(since) {
			continue
		}
		if target != "" && !strings.Contains(strings.ToLower(rec.Attrs["target"]), target) {
			continue
		}
		out = append(out, logRecord{
			TS:      rec.Time.UTC().Format(time.RFC3339Nano),
			Level:   rec.LevelName,
			Message: rec.Message,
			Attrs:   rec.Attrs,
		})
	}

	if len(out) > limit {
		out = out[len(out)-limit:]
	}

	writeData(w, r, out, &Meta{Count: len(out), Limit: limit})
}

// rejectRepeatedQuery writes a 400 and returns false when any recognized
// query parameter appears more than once. url.Values.Get would otherwise pick
// the first value, making limits, filters, and windows ambiguous. Unknown
// parameters stay ignored for forward compatibility.
func rejectRepeatedQuery(w http.ResponseWriter, r *http.Request, names ...string) bool {
	q := r.URL.Query()
	for _, name := range names {
		if len(q[name]) > 1 {
			writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
				"query parameter "+name+" must not be repeated")
			return false
		}
	}
	return true
}

func parseLevel(s string) (slog.Level, error) {
	if strings.TrimSpace(s) == "" {
		return logging.LevelTrace, nil
	}
	lv, err := logging.ParseLevel(s)
	if err != nil {
		return 0, fmt.Errorf("level: %w", err)
	}
	return lv, nil
}

func parseSince(s string) (time.Time, error) {
	if strings.TrimSpace(s) == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("since must be RFC 3339, e.g. 2026-11-16T03:14:15Z")
	}
	return t, nil
}

func parseLimit(s string, def, max int) (int, error) {
	if strings.TrimSpace(s) == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > max {
		return 0, fmt.Errorf("limit must be between 1 and %d", max)
	}
	return n, nil
}
