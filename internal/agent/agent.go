// Package agent ties an instrument to the classifier and the store. It is the
// first end-to-end path: probe -> classify -> record.
//
// The loop is a deterministic step whose admission and recording stay ordered,
// while instrument calls may run in a bounded worker pool. Scheduler rules stay
// testable with an injected clock and no sleeping.
package agent

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Greg-2600/netweather/internal/classify"
	"github.com/Greg-2600/netweather/internal/dnsdiv"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/schedule"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

// Target is one configured probe.
type Target struct {
	ID         string
	Name       string
	Host       string
	URL        string
	Address    string // host:port for tls/tcp/dns
	Query      string // qname for dns
	Instrument string // http, tls, tcp, dns
	// Resolvers is the optional set of DNS servers to ask. Empty or a single
	// entry means "just Address"; two or more enable the divergence check
	// (CLASSIFIER.md §3.2).
	Resolvers []string
	// Nameservers is the optional ordered fallback list for a dns target. It
	// is host:port on 53. The agent asks them only after Address fails at the
	// transport, so a delegation with one unreachable server still reports the
	// answer its peers serve.
	Nameservers []string
	Vantage     string
	// SkipVantages is the config's per-target omission list. The agent only
	// carries it; the scheduler decides which work list it affects.
	SkipVantages []string
	Tier         schedule.Tier
	Interval     time.Duration
	Expect       classify.Expected
	// MaxRedirects is this target's redirect budget; zero uses the
	// instrument's default (CLASSIFIER.md §7).
	MaxRedirects int
	ICMPAnchor   bool
	Family       int
}

// Runner executes one target with the right instrument. agent.Instruments is the
// production implementation; tests inject a fake.
type Runner interface {
	Run(ctx context.Context, t Target) probe.Result
}

// Instruments dispatches by target type. A nil instrument is a configuration
// error, not a silent success.
type Instruments struct {
	HTTP *probe.HTTP
	TLS  *probe.TLS
	TCP  *probe.TCP
	DNS  *probe.DNS
	DoH  *probe.DoH
	DoT  *probe.DoT
	QUIC *probe.QUIC
	NTP  *probe.NTP
	ICMP *probe.ICMP
}

// Run executes the instrument named by the target.
func (i Instruments) Run(ctx context.Context, t Target) probe.Result {
	switch t.Instrument {
	case "tls":
		if i.TLS == nil {
			return probe.Result{Err: fmt.Errorf("agent: tls instrument not configured")}
		}
		r := i.TLS.Do(ctx, t.Address)
		return probe.Result{
			Latency: r.Latency, ErrorClass: r.ErrorClass, Err: r.Err,
			CertIssuer: r.Issuer, CertNotAfter: r.NotAfter,
			CertChainLength: r.ChainLength, CertIntermediateSPKI: r.IntermediateSPKI,
			CertLeafFingerprint: r.LeafFingerprint,
		}
	case "tcp", "tcpping":
		if i.TCP == nil {
			return probe.Result{Err: fmt.Errorf("agent: tcp instrument not configured")}
		}
		r := i.TCP.Do(ctx, t.Address)
		return probe.Result{Latency: r.Latency, ErrorClass: r.ErrorClass, Err: r.Err}
	case "dns":
		if i.DNS == nil {
			return probe.Result{Err: fmt.Errorf("agent: dns instrument not configured")}
		}
		query := func(ctx context.Context, server string) probe.DNSResult {
			if t.Family == 6 {
				return i.DNS.Do6(ctx, server, t.Query)
			}
			return i.DNS.Do(ctx, server, t.Query)
		}
		r, server := dnsWithFallback(ctx, t.Address, t.Nameservers, query)
		return probe.Result{
			Latency: r.Latency, ErrorClass: r.ErrorClass, Err: r.Err,
			Addresses: r.Addresses, CNAMEs: r.CNAMEs,
			Authoritative: r.Authoritative, Server: server,
		}
	case "doh":
		if i.DoH == nil {
			return probe.Result{Err: fmt.Errorf("agent: doh instrument not configured")}
		}
		var r probe.Result
		if t.Family == 6 {
			dr := i.DoH.Do6(ctx, t.URL, t.Query)
			r = probe.Result{Latency: dr.Latency, ErrorClass: dr.ErrorClass, Err: dr.Err, Addresses: dr.Addresses}
		} else {
			dr := i.DoH.Do(ctx, t.URL, t.Query)
			r = probe.Result{Latency: dr.Latency, ErrorClass: dr.ErrorClass, Err: dr.Err, Addresses: dr.Addresses}
		}
		return r
	case "dot":
		if i.DoT == nil {
			return probe.Result{Err: fmt.Errorf("agent: dot instrument not configured")}
		}
		var dr probe.DNSResult
		if t.Family == 6 {
			dr = i.DoT.Do6(ctx, t.Address, t.Query)
		} else {
			dr = i.DoT.Do(ctx, t.Address, t.Query)
		}
		return probe.Result{
			Latency: dr.Latency, ErrorClass: dr.ErrorClass, Err: dr.Err,
			Addresses: dr.Addresses,
		}
	case "quic":
		if i.QUIC == nil {
			return probe.Result{Err: fmt.Errorf("agent: quic instrument not configured")}
		}
		r := i.QUIC.Do(ctx, t.Address)
		return probe.Result{Latency: r.Latency, ErrorClass: r.ErrorClass, Err: r.Err, Status: r.Status}
	case "ntp":
		if i.NTP == nil {
			return probe.Result{Err: fmt.Errorf("agent: ntp instrument not configured")}
		}
		r := i.NTP.Do(ctx, t.Address)
		return probe.Result{Latency: r.RTT, Offset: r.Offset, ErrorClass: r.ErrorClass, Err: r.Err}
	case "icmp":
		if i.ICMP == nil {
			return probe.Result{Err: fmt.Errorf("agent: icmp instrument not configured")}
		}
		r := i.ICMP.Do(ctx, t.Address)
		return probe.Result{Latency: r.RTT, Loss: r.Lost, ErrorClass: r.ErrorClass, Err: r.Err}
	default:
		if i.HTTP == nil {
			return probe.Result{Err: fmt.Errorf("agent: http instrument not configured")}
		}
		// A target with no content assertion only needs status and headers, so
		// ask for a small ranged body. The contract admits the 206 that earns
		// (DESIGN.md §5.2); a target with a body or header assertion keeps the
		// full body it needs.
		if !t.Expect.HasSemantic() && t.Expect.AllowsPartial() {
			ctx = probe.WithHeadersOnly(ctx)
		}
		// A per-target budget is scoped to this exchange, so concurrent
		// probes cannot observe each other's limit.
		return i.HTTP.Do(probe.WithRedirectLimit(ctx, t.MaxRedirects), t.URL)
	}
}

// dnsWithFallback asks the primary nameserver and, only when it fails at the
// transport, asks the fallbacks in order. A definitive answer (NXDOMAIN,
// NODATA, SERVFAIL, REFUSED) means the server was reachable, so it is not
// retried against a peer. The returned server is the one that answered and is
// empty when every attempt failed.
func dnsWithFallback(ctx context.Context, primary string, fallbacks []string, query func(context.Context, string) probe.DNSResult) (probe.DNSResult, string) {
	r := query(ctx, primary)
	if !r.Failed() {
		return r, primary
	}
	if !dnsTransportFailure(r) {
		return r, ""
	}
	for _, server := range fallbacks {
		if server == "" || server == primary {
			continue
		}
		fr := query(ctx, server)
		if !fr.Failed() {
			return fr, server
		}
	}
	return r, ""
}

// dnsTransportFailure reports whether a DNS failure came from the path rather
// than from an answer the nameserver chose to give.
func dnsTransportFailure(r probe.DNSResult) bool {
	return r.ErrorClass == "dns_timeout" || r.ErrorClass == "dns_error"
}

// robotsFallback retries an HTTP probe that hit a bot wall at GET /robots.txt,
// the documented reachability recipe (DESIGN.md §5.3). It replaces the result
// only when the same origin serves the robots path with 200 or 404; the result
// is marked reachability-only so a challenge can never become a clean UP. Any
// other answer keeps the original BLOCKED result, and a target already probing
// /robots.txt is not retried against itself.
func (a *Agent) robotsFallback(ctx context.Context, t Target, primary probe.Result) probe.Result {
	if t.Instrument != "" && t.Instrument != "http" {
		return primary
	}
	decision := decisionFor(t, primary, false, false, false)
	if decision.State != state.Blocked || !botWallReason(decision.Reason) {
		return primary
	}
	fallbackURL, ok := robotsURL(t.URL)
	if !ok || fallbackURL == t.URL {
		return primary
	}

	fallback := t
	fallback.URL = fallbackURL
	res := a.Runner.Run(ctx, fallback)
	if res.Err != nil || res.ErrorClass != "" {
		return primary
	}
	if res.Status != http.StatusOK && res.Status != http.StatusNotFound {
		return primary
	}
	res.ReachabilityReason = fmt.Sprintf("robots.txt fallback: origin answered %d (reachability only)", res.Status)
	return res
}

// botWallReason reports whether a BLOCKED decision came from a bot wall rather
// than an auth, rate, or legal block. Only a wall has the reachability recipe.
func botWallReason(reason string) bool {
	return strings.HasPrefix(reason, "challenge:") ||
		reason == "cloudfront error page (edge refused this client)"
}

// robotsURL swaps an HTTP target's path for /robots.txt while preserving the
// scheme, host, and port. It reports false for an empty or relative URL and for
// one already pointing at the robots path.
func robotsURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", false
	}
	if u.Path == "/robots.txt" && u.RawQuery == "" && u.Fragment == "" {
		return "", false
	}
	u.Path = "/robots.txt"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), true
}

// Sink persists a batch. store.Store satisfies it.
type Sink interface {
	Record(ctx context.Context, probes []store.Probe) error
}

// Pins learns certificate issuers and chain shapes. store.Store satisfies it.
// Nil disables pinning, which is the right default for a vantage that has no
// business pinning someone else's names.
type Pins interface {
	ObserveCert(ctx context.Context, obs store.CertObservation, at time.Time) (changed bool, advisory string, err error)
	// ObserveLeaf records the leaf fingerprint and reports whether it moved.
	// A leaf change is informational: leaves rotate on a schedule.
	ObserveLeaf(ctx context.Context, targetID, fingerprint string, at time.Time) (changed bool, err error)
}

// Divergence is the per-resolver DNS baseline store. store.Store satisfies it.
// Nil disables the divergence check, which is the right default for a vantage
// that does not configure more than one resolver.
type Divergence interface {
	RecordDNSAnswer(ctx context.Context, targetID string, ans dnsdiv.Answer) error
	DNSBaselines(ctx context.Context, targetID string, since time.Time) (map[string]dnsdiv.Baseline, error)
	RecordDNSDivergence(ctx context.Context, targetID string, v dnsdiv.Verdict, at time.Time) error
}

// Agent runs due targets and records the results.
type Agent struct {
	Runner  Runner
	Sink    Sink
	Limiter *schedule.Limiter
	Now     func() time.Time
	Rand    func() float64
	Logger  *slog.Logger
	// Flushed, when set, is called after every successful incremental record
	// with the number of probes written. probeLoop uses it to refresh the board
	// while a long step is still running. Nil is a no-op.
	Flushed func(n int)
	// Pins learns certificate issuers and flags a change once. Nil disables it.
	Pins Pins
	// Pace is the minimum gap between two probes in one Step. It is zero for
	// the direct vantage and non-zero for Tor, where bursty traffic is both
	// abusive and a fingerprint.
	Pace    time.Duration
	Workers int
	// RateCeiling is the global requests-per-second ceiling (DESIGN.md §6.2).
	// Zero disables pacing. RateStart and RateRamp describe the cold-start
	// ramp, and RateSince is when that ramp began, so a restart resumes at the
	// current rate instead of repeating it (DESIGN.md §6.5).
	RateCeiling float64
	RateStart   float64
	RateRamp    time.Duration
	RateSince   time.Time
	// Sleep replaces the real wait during rate pacing. Nil uses a timer; tests
	// inject a recorder so pacing is asserted without sleeping.
	Sleep func(time.Duration)
	// DNSBlocked reports whether this vantage's egress port 53 is known to be
	// blocked. Nil means unknown, and an unknown path is treated as working:
	// a missing health signal must not suppress real DOWN states.
	DNSBlocked func() bool
	// MTUBlocked reports whether this vantage's egress MTU is below the floor
	// where a large handshake can be black-holed. Nil means unknown, treated as
	// working for the same reason as DNSBlocked.
	MTUBlocked func() bool
	// MonitorPathBlocked reports whether the monitor's own path is failing for
	// more than one reason: hostname resolution has failed its self check, or
	// the reference guard sees the direct references failing while a Tor
	// vantage is alive. Nil means unknown, treated as working.
	MonitorPathBlocked func() bool
	// Suspend reports whether a self-imposed limit (a daily volume budget, for
	// example) has stopped this agent. It is not the operator's pause: the
	// kill switch is Pause/Resume, and this is the vantage's own allowance.
	Suspend func() bool
	// EgressPace reports how long to wait before the next probe so a daily
	// byte budget spreads across the UTC day instead of running out early.
	// Nil disables it; Suspend remains the hard stop at the limit.
	EgressPace func() time.Duration
	// DNSQuery asks one resolver for one name. It is the seam the divergence
	// path uses to probe every configured resolver; nil disables divergence.
	DNSQuery func(ctx context.Context, server, name string) probe.DNSResult
	// Divergence reads and writes the per-resolver DNS baselines. Nil disables
	// divergence.
	Divergence Divergence
	// LookupASN resolves an address's origin ASN for a new answer. Nil leaves a
	// new address weak, which never carries a verdict on its own.
	LookupASN func(ctx context.Context, addr netip.Addr) (int, error)
	// DNSQueryNS asks one resolver for a name's NS set: the parent's
	// delegation. Nil leaves the delegation signal unlearned; the address and
	// RCODE signals still apply.
	DNSQueryNS func(ctx context.Context, server, name string) ([]string, error)

	mu      sync.RWMutex
	targets []Target
	next    map[string]time.Time
	// nextDue is the earliest scheduled time across the fleet, or zero when
	// there is nothing to wait for. It lets the once-a-second tick skip the
	// whole-fleet scan when no target can be due.
	nextDue time.Time
	primed  bool
	// lastProbe is the start time of the most recent probe, for the global rate
	// ceiling. It is zero before the first probe of the process.
	lastProbe time.Time
	// Adaptive politeness state (DESIGN.md §6.3): consecutive blocked results
	// per target, and when a target first went down, so the recovery watch can
	// end after five minutes.
	blockedStreak map[string]int
	downSince     map[string]time.Time
	paused        atomic.Bool
	// flushEvery and flushAge override the incremental record thresholds in
	// tests. Zero uses defaultFlushEvery and defaultFlushAge.
	flushEvery int
	flushAge   time.Duration
}

// New builds an agent. Now and Rand default to the real clock and math/rand;
// tests override them before the first Step.
func New(targets []Target, runner Runner, sink Sink) *Agent {
	return &Agent{
		targets: targets,
		Runner:  runner,
		Sink:    sink,
		Limiter: schedule.NewLimiter(),
		Now:     time.Now,
		Rand:    rand.Float64,
		next:    make(map[string]time.Time, len(targets)),
		// Adaptive politeness state; both are keyed by target and cleared when
		// the condition ends.
		blockedStreak: make(map[string]int),
		downSince:     make(map[string]time.Time),
	}
}

// SetTargets replaces the target set at runtime. Existing schedules are kept;
// removed targets lose their next-run entry, and new targets are spread across
// their first interval rather than fired immediately.
func (a *Agent) SetTargets(targets []Target) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.targets = targets

	live := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		live[t.ID] = struct{}{}
	}
	for id := range a.next {
		if _, ok := live[id]; !ok {
			delete(a.next, id)
		}
	}

	if !a.primed {
		return
	}
	now := a.now()
	for _, t := range targets {
		if _, ok := a.next[t.ID]; ok {
			continue
		}
		a.next[t.ID] = now.Add(schedule.FirstRun(t.Interval, a.Rand))
	}
	a.refreshNextDueLocked()
}

// refreshNextDueLocked recomputes the earliest scheduled run from the current
// target set. It is called only on the rare scheduling changes (prime, reload,
// removal), so the once-a-second tick can stay O(1) in the steady state.
func (a *Agent) refreshNextDueLocked() {
	var earliest time.Time
	for _, t := range a.targets {
		at := a.next[t.ID]
		if at.IsZero() {
			// No schedule yet: Step must look at the fleet rather than skip it.
			a.nextDue = time.Time{}
			return
		}
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	a.nextDue = earliest
}

// RemoveTarget stops probing one target without touching the others. The row
// and its history stay: this is the abuse-response path (ACCEPTABLE_USE.md §7),
// not a delete, and a later config reload can bring it back.
func (a *Agent) RemoveTarget(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	kept := make([]Target, 0, len(a.targets))
	removed := false
	for _, t := range a.targets {
		if t.ID == id {
			removed = true
			continue
		}
		kept = append(kept, t)
	}
	if !removed {
		return false
	}
	a.targets = kept
	delete(a.next, id)
	delete(a.blockedStreak, id)
	delete(a.downSince, id)
	a.refreshNextDueLocked()
	return true
}

// TargetCount reports the current target set size.
func (a *Agent) TargetCount() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.targets)
}

// TargetIDs reports the current ids, for diagnostics and reload diffs.
func (a *Agent) TargetIDs() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]string, 0, len(a.targets))
	for _, t := range a.targets {
		out = append(out, t.ID)
	}
	return out
}

// A Step can hold hundreds of due targets and run for minutes. Writing once at
// the end leaves target_state.last_probe_at and the board minutes behind the
// probes that are actually running, which reads as STALE. Write in small
// batches instead: whichever comes first, this many probes or this much time.
const (
	defaultFlushEvery = 25
	defaultFlushAge   = 5 * time.Second
	flushTimeout      = 5 * time.Second
)

func (a *Agent) flushThreshold() int {
	if a.flushEvery > 0 {
		return a.flushEvery
	}
	return defaultFlushEvery
}

func (a *Agent) flushAfter() time.Duration {
	if a.flushAge > 0 {
		return a.flushAge
	}
	return defaultFlushAge
}

// Step probes every target that is due now and records its results incrementally.
// It returns how many targets ran. A paused agent does nothing and schedules
// nothing.
func (a *Agent) Step(ctx context.Context) (int, error) {
	if a.paused.Load() {
		return 0, nil
	}
	if a.Suspend != nil && a.Suspend() {
		return 0, nil
	}

	now := a.now()

	type dueTarget struct {
		target Target
		at     time.Time
	}
	a.mu.Lock()
	if !a.primed {
		a.primeLocked(now)
		a.primed = true
	}
	// The tick runs once a second, but the fleet runs on intervals measured in
	// minutes. When no target can be due yet, return after one comparison
	// instead of walking (and locking) the whole target set.
	if !a.nextDue.IsZero() && now.Before(a.nextDue) {
		a.mu.Unlock()
		return 0, nil
	}
	// Grow only with the work that is actually due. probeLoop calls Step every
	// second even when no target is due; preallocating the whole fleet made
	// each idle tick allocate and zero a slice as large as the target list.
	var pending []dueTarget
	var earliest time.Time
	for _, t := range a.targets {
		at := a.next[t.ID]
		if at.IsZero() {
			if earliest.IsZero() || now.Before(earliest) {
				earliest = now
			}
		} else if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
		if !at.IsZero() && now.Before(at) {
			continue
		}
		pending = append(pending, dueTarget{target: t, at: at})
	}
	a.nextDue = earliest
	a.mu.Unlock()

	// Reference targets come first, then the existing fairness rule (oldest due
	// target first, ties by ID). A reference target is the "is it me?" set and
	// must keep its 30s cadence even when a large lower-tier batch is due.
	sort.Slice(pending, func(i, j int) bool {
		refI := pending[i].target.Tier == schedule.TierReference
		refJ := pending[j].target.Tier == schedule.TierReference
		if refI != refJ {
			return refI
		}
		if pending[i].at.Equal(pending[j].at) {
			return pending[i].target.ID < pending[j].target.ID
		}
		return pending[i].at.Before(pending[j].at)
	})

	batch := make([]store.Probe, 0, len(pending))
	ran := 0
	lastFlush := now

	// flush writes the pending probes and resets the batch. A successful flush
	// is what advances last_probe_at, so notify the caller before the next probe.
	flush := func(fctx context.Context) error {
		if len(batch) == 0 {
			return nil
		}
		if err := a.Sink.Record(fctx, batch); err != nil {
			return fmt.Errorf("agent: record: %w", err)
		}
		n := len(batch)
		batch = batch[:0]
		lastFlush = a.now()
		if a.Flushed != nil {
			a.Flushed(n)
		}
		return nil
	}
	// A cancelled step must still save the probes it already measured. The
	// detached context keeps the write alive after the caller has gone away.
	flushDetached := func() error {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
		defer cancel()
		return flush(fctx)
	}
	flushCurrent := func() error {
		if ctx.Err() != nil {
			return flushDetached()
		}
		return flush(ctx)
	}

	early := false
	type stepJob struct {
		index   int
		target  Target
		release func()
	}
	type stepResult struct {
		index  int
		target Target
		result probe.Result
		t0     time.Time
	}
	process := func(r stepResult) error {
		t := r.target
		res := r.result
		t0 := r.t0

		if a.Pins != nil && t.Instrument == "tls" && res.CertIssuer != "" {
			changed, advisory, err := a.Pins.ObserveCert(ctx, store.CertObservation{
				TargetID: t.ID, Issuer: res.CertIssuer,
				ChainLength: res.CertChainLength, IntermediateSPKI: res.CertIntermediateSPKI,
			}, t0)
			switch {
			case err != nil:
				a.logger().Debug("certificate pin check failed",
					"event", "cert_pin_failed", "component", "agent",
					"target", t.Host, "error", err)
			case changed:
				// A new issuer is accepted and flagged once, never TAMPER on
				// arrival: CDN-fronted sites rotate CAs legitimately.
				res.ErrorClass = "tls_issuer_unexpected"
				res.Err = fmt.Errorf("agent: issuer changed for %s", t.Host)
			case advisory != "":
				// A chain-shape change is informational by design: an
				// intermediate rotation is normal, and the chain is not a
				// verdict (CLASSIFIER.md §3.5).
				a.logger().Info("certificate chain changed",
					"event", "cert_chain_changed", "component", "agent",
					"target", t.Host, "detail", advisory)
			}
		}

		if a.Pins != nil && t.Instrument == "tls" && res.CertLeafFingerprint != "" {
			leafChanged, err := a.Pins.ObserveLeaf(ctx, t.ID, res.CertLeafFingerprint, t0)
			switch {
			case err != nil:
				a.logger().Debug("leaf fingerprint check failed",
					"event", "cert_leaf_failed", "component", "agent",
					"target", t.Host, "error", err)
			case leafChanged:
				// Leaf rotation is expected, so this is informational only
				// (CLASSIFIER.md §3.5 step 4).
				a.logger().Info("leaf certificate changed",
					"event", "cert_leaf_changed", "component", "agent",
					"target", t.Host)
			}
		}

		if t.Instrument == "dns" && len(t.Resolvers) > 1 && a.DNSQuery != nil && a.Divergence != nil {
			res = a.divergeDNS(ctx, t, res, t0)
		}

		p := a.toProbe(t, res, t0)
		a.logProbe(t, p)
		batch = append(batch, p)

		next, reason := a.nextScheduled(t, p.State, res, t0)
		a.mu.Lock()
		a.next[t.ID] = next
		a.mu.Unlock()
		if reason != "" {
			a.logger().Info("probe interval adjusted",
				"event", "interval_adjusted", "component", "agent",
				"target", t.Host, "state", string(p.State),
				"reason", reason, "next_in", next.Sub(t0).String())
		}
		ran++

		if len(batch) >= a.flushThreshold() || a.now().Sub(lastFlush) >= a.flushAfter() {
			if err := flushCurrent(); err != nil {
				return err
			}
		}
		return nil
	}

	workers := a.Workers
	if workers < 1 {
		workers = 1
	}
	if workers > len(pending) {
		workers = len(pending)
	}
	var jobs chan stepJob
	var out chan stepResult
	var wg sync.WaitGroup
	workersStopped := false
	if workers > 1 {
		jobs = make(chan stepJob)
		out = make(chan stepResult, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for job := range jobs {
					probeCtx := logging.WithLogger(ctx, a.logger().With(
						"target", job.target.Host, "vantage", job.target.Vantage))
					res := a.Runner.Run(probeCtx, job.target)
					res = a.robotsFallback(probeCtx, job.target, res)
					job.release()
					out <- stepResult{index: job.index, target: job.target, result: res}
				}
			}()
		}
	}
	buffered := make(map[int]stepResult)
	started := make(map[int]time.Time)
	nextResult := 0
	dispatched := 0
	processReady := func() error {
		for {
			ready, ok := buffered[nextResult]
			if !ok {
				return nil
			}
			delete(buffered, nextResult)
			nextResult++
			if err := process(ready); err != nil {
				return err
			}
		}
	}
	drain := func(wait bool) error {
		for nextResult < dispatched {
			var r stepResult
			if wait {
				r = <-out
			} else {
				select {
				case r = <-out:
				default:
					return nil
				}
			}
			r.t0 = started[r.index]
			delete(started, r.index)
			buffered[r.index] = r
			if err := processReady(); err != nil {
				return err
			}
		}
		return nil
	}
	discard := func() {
		for nextResult < dispatched {
			if _, ok := buffered[nextResult]; ok {
				delete(buffered, nextResult)
				nextResult++
				continue
			}
			<-out
			nextResult++
		}
	}
	abort := func() {
		if jobs != nil && !workersStopped {
			close(jobs)
			workersStopped = true
		}
		discard()
		wg.Wait()
	}
	finish := func() error {
		if jobs != nil && !workersStopped {
			close(jobs)
			workersStopped = true
		}
		if err := drain(true); err != nil {
			abort()
			return err
		}
		wg.Wait()
		return nil
	}

	for _, due := range pending {
		t := due.target
		release, ok := a.Limiter.TryAcquire(t.Host)
		if !ok {
			// Another probe for the same registrable domain is in flight.
			continue
		}

		// The hard budget stop can arrive mid-step when this batch is large
		// enough to spend the last of the day's allowance. Stop here rather
		// than let the rest of the pending batch slip past the limit.
		if a.Suspend != nil && a.Suspend() {
			release()
			early = true
			break
		}

		// Daily budget pacing: when the next probe would run ahead of the
		// even-spend line, end this step and let the next tick re-check.
		// Sleeping here would hold the whole due batch and make a reference
		// target wait behind hundreds of others.
		if a.EgressPace != nil && a.EgressPace() > 0 {
			release()
			early = true
			break
		}

		// Global rate ceiling: wait out the remainder of the gap before this
		// probe starts. Read the clock here rather than using the step-start
		// value, so a slow probe is accounted for instead of over-waiting.
		if wait := a.paceGap(a.now()); wait > 0 {
			if err := sleepCtx(ctx, wait, a.Sleep); err != nil {
				release()
				if err := finish(); err != nil {
					return ran, err
				}
				if ferr := flushDetached(); ferr != nil {
					return ran, ferr
				}
				return ran, err
			}
		}

		if workers > 1 {
			// Hand the job to a worker that is ready to start it now. The jobs
			// channel is unbuffered, so a probe never waits in a queue and then
			// starts in a burst alongside others once workers free up, which
			// would break the start spacing the global ceiling promises.
			// Results are collected while waiting so workers blocked on a full
			// out channel cannot deadlock the handoff.
			job := stepJob{index: dispatched, target: t, release: release}
			for sent := false; !sent; {
				select {
				case jobs <- job:
					sent = true
				default:
					select {
					case jobs <- job:
						sent = true
					case r := <-out:
						r.t0 = started[r.index]
						delete(started, r.index)
						buffered[r.index] = r
						if err := processReady(); err != nil {
							release()
							abort()
							return ran, err
						}
					}
				}
			}
			// Stamp the probe once a worker has taken it, which is its real
			// start; the next probe's gap is measured from here.
			t0 := a.now()
			started[dispatched] = t0
			a.markProbe(t0)
			dispatched++
			if err := drain(false); err != nil {
				abort()
				return ran, err
			}
		} else {
			// Stamp this probe with its own real start time. The step-start time can
			// be minutes old by the time a large batch reaches this target.
			t0 := a.now()
			a.markProbe(t0)

			// The instruments read a context logger for their TRACE stage lines
			// (LOGGING.md §4). Attaching it here is what gives those lines the
			// target and vantage a debug scope selects on.
			probeCtx := logging.WithLogger(ctx, a.logger().With(
				"target", t.Host, "vantage", t.Vantage))
			res := a.Runner.Run(probeCtx, t)
			res = a.robotsFallback(probeCtx, t, res)
			release()
			if err := process(stepResult{target: t, result: res, t0: t0}); err != nil {
				return ran, err
			}
		}

		if a.Pace > 0 {
			select {
			case <-ctx.Done():
				if err := finish(); err != nil {
					return ran, err
				}
				if ferr := flushDetached(); ferr != nil {
					return ran, ferr
				}
				return ran, ctx.Err()
			case <-time.After(a.Pace):
			}
		}
	}

	if err := finish(); err != nil {
		return ran, err
	}
	// Always write the remainder. An early break still saves what was measured.
	if early {
		if err := flushDetached(); err != nil {
			return ran, err
		}
		return ran, nil
	}
	if err := flushCurrent(); err != nil {
		return ran, err
	}
	return ran, nil
}

// paceGap reports how long to wait before the next probe may start. The
// ceiling ramps from RateStart to RateCeiling over RateRamp measured from
// RateSince, which is the database's first target, so a restart resumes at the
// current rate rather than repeating the ramp (DESIGN.md §6.5).
func (a *Agent) paceGap(now time.Time) time.Duration {
	if a.RateCeiling <= 0 {
		return 0
	}
	rate := schedule.RampRate(now.Sub(a.RateSince), a.RateRamp, a.RateStart, a.RateCeiling)
	if rate <= 0 {
		return 0
	}
	gap := time.Duration(float64(time.Second) / rate)

	a.mu.RLock()
	last := a.lastProbe
	a.mu.RUnlock()

	if last.IsZero() {
		return 0
	}
	elapsed := now.Sub(last)
	if elapsed >= gap {
		return 0
	}
	return gap - elapsed
}

// markProbe records when a probe started. It is the reference for the next
// gap, so a probe that takes longer than the gap simply runs slower.
func (a *Agent) markProbe(now time.Time) {
	a.mu.Lock()
	a.lastProbe = now
	a.mu.Unlock()
}

// sleepCtx waits for d while honouring cancellation. An injected sleep is a
// test recorder and returns immediately, so only the real path needs a timer.
func sleepCtx(ctx context.Context, d time.Duration, sleep func(time.Duration)) error {
	if sleep != nil {
		sleep(d)
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// nextScheduled applies the adaptive politeness rules from DESIGN.md §6.3 and
// returns when the target should run next, plus a short reason when the
// interval changed.
func (a *Agent) nextScheduled(t Target, st state.State, res probe.Result, now time.Time) (time.Time, string) {
	interval := t.Interval
	reason := ""

	// A server that says when to come back is obeyed exactly. Jitter here would
	// be the monitor deciding it knows better than the header.
	if st == state.Blocked {
		if wait, ok := retryAfter(res.Header, now); ok {
			return now.Add(wait), "retry-after"
		}
	}

	switch st {
	case state.Blocked:
		a.mu.Lock()
		a.blockedStreak[t.ID]++
		streak := a.blockedStreak[t.ID]
		a.mu.Unlock()
		// The second consecutive block doubles, then x4, then x8. Past that the
		// monitor is being ignored, and asking less often is the politeness.
		if streak >= 2 {
			factor := 1 << uint(min(streak-1, 3))
			interval = t.Interval * time.Duration(factor)
			reason = fmt.Sprintf("blocked %d times in a row", streak)
		}
	case state.Down:
		a.mu.Lock()
		since, ok := a.downSince[t.ID]
		if !ok {
			since = now
			a.downSince[t.ID] = now
		}
		a.mu.Unlock()
		// Keep the configured interval, but watch for recovery for the first
		// five minutes: a service that came back should stop looking down.
		if now.Sub(since) < 5*time.Minute && interval > 30*time.Second {
			interval = 30 * time.Second
			reason = "recovery watch"
		}
	case state.Unmeasurable:
		// A target we cannot see is retried at the anchor cadence rather than
		// its configured one, so visibility returning is noticed promptly
		// without paying the target's normal cost.
		interval = schedule.DefaultInterval(schedule.TierAnchor)
		reason = "unmeasurable: anchor cadence"
	case state.Up, state.UpReachability, state.Degraded, state.Unknown, state.ConfigError:
		// The configured interval stands, and the blocked/down state is cleared
		// below.
	}

	// Clear the state that no longer applies.
	a.mu.Lock()
	if st != state.Blocked {
		delete(a.blockedStreak, t.ID)
	}
	if st != state.Down {
		delete(a.downSince, t.ID)
	}
	a.mu.Unlock()

	return now.Add(schedule.Next(interval, schedule.DefaultJitter(t.Tier), a.Rand)), reason
}

// retryAfter reads the header, in seconds or as an HTTP date, and caps it at an
// hour so a hostile header cannot park a target forever.
func retryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	if h == nil {
		return 0, false
	}
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if raw == "" {
		return 0, false
	}

	var wait time.Duration
	if n, err := strconv.Atoi(raw); err == nil {
		if n <= 0 {
			return 0, false
		}
		wait = time.Duration(n) * time.Second
	} else if at, err := http.ParseTime(raw); err == nil {
		wait = at.Sub(now)
	} else {
		return 0, false
	}
	if wait <= 0 {
		return 0, false
	}
	if wait > time.Hour {
		wait = time.Hour
	}
	return wait, true
}

// NextRun reports when a target is next due. Zero means "never scheduled".
func (a *Agent) NextRun(id string) time.Time {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.next[id]
}

// Pause stops probing. The agent keeps running so the UI and API stay
// available; it simply stops emitting outbound traffic.
func (a *Agent) Pause() {
	a.paused.Store(true)
	a.logger().Warn("probing paused", "event", "probe_paused", "component", "agent")
}

// Resume re-arms probing from the next Step.
func (a *Agent) Resume() {
	a.paused.Store(false)
	a.logger().Info("probing resumed", "event", "probe_resumed", "component", "agent")
}

// Paused reports whether probing is currently suppressed.
func (a *Agent) Paused() bool { return a.paused.Load() }

func (a *Agent) now() time.Time {
	if a.Now == nil {
		return time.Now()
	}
	return a.Now()
}

func (a *Agent) logger() *slog.Logger {
	if a.Logger != nil {
		return a.Logger
	}
	return slog.Default()
}

// logProbe emits the decision record from LOGGING.md §3 at DEBUG. One line per
// probe is the right volume for an opt-in level; the state change itself is
// logged by the store/incident layer at INFO.
func (a *Agent) logProbe(t Target, p store.Probe) {
	a.logger().Debug("probe",
		"event", "probe",
		"component", "agent",
		"target", t.Host,
		"vantage", t.Vantage,
		"state", string(p.State),
		"stage", p.Stage,
		"error_class", p.ErrorClass,
		"http_status", p.HTTPStatus,
		"latency_ms", p.LatencyMS,
		"confidence", p.Confidence,
		"reason", p.Reason,
	)
}

// divergeDNS asks every configured resolver, records each answer against that
// resolver's own baseline, and reports the ladder's verdict.
//
// The recorded probe stays the primary resolver's, with one exception: if the
// primary failed while another resolver answered, that is our resolver or path
// talking, not the name disappearing, so it becomes a divergence advisory
// instead of DOWN (CLASSIFIER.md §3.2).
func (a *Agent) divergeDNS(ctx context.Context, t Target, primary probe.Result, now time.Time) probe.Result {
	// The baselines are read first: a new address needs the resolver's learned
	// ASN and hosting suffix before the answer can be judged.
	baselines, err := a.Divergence.DNSBaselines(ctx, t.ID, now.Add(-dnsBaselineWindow))
	if err != nil {
		a.logger().Debug("dns baseline read failed",
			"event", "dns_baseline_read_failed", "component", "agent",
			"target", t.Host, "error", err)
		baselines = map[string]dnsdiv.Baseline{}
	}

	answers := make([]dnsdiv.Answer, 0, len(t.Resolvers))
	answered := 0
	for _, server := range t.Resolvers {
		r := a.DNSQuery(ctx, server, t.Query)
		ans := dnsdiv.Answer{
			Resolver:  server,
			At:        now,
			Addresses: dnsAddresses(r),
			Failure:   dnsFailure(r),
		}
		if ans.Failure == "" {
			answered++
			ans.CNAMESuffixes = dnsSuffixes(r.CNAMEs)
			ans.ASNs = a.lookupNewASNs(ctx, r.Addresses, baselines[server])
			if a.DNSQueryNS != nil {
				names, err := a.DNSQueryNS(ctx, server, t.Query)
				if err != nil {
					a.logger().Debug("dns delegation query failed",
						"event", "dns_delegation_failed", "component", "agent",
						"target", t.Host, "resolver", server, "error", err)
				} else {
					ans.Delegations = names
				}
			}
		}
		answers = append(answers, ans)
		if err := a.Divergence.RecordDNSAnswer(ctx, t.ID, ans); err != nil {
			a.logger().Debug("dns baseline write failed",
				"event", "dns_baseline_failed", "component", "agent",
				"target", t.Host, "resolver", server, "error", err)
		}
	}

	verdict := dnsdiv.Evaluate(answers, baselines)
	if verdict.Kind != "" {
		if err := a.Divergence.RecordDNSDivergence(ctx, t.ID, verdict, now); err != nil {
			a.logger().Debug("dns divergence write failed",
				"event", "dns_divergence_write_failed", "component", "agent",
				"target", t.Host, "error", err)
		}
		a.logger().Warn("dns divergence",
			"event", "dns_divergence", "component", "agent",
			"target", t.Host, "verdict", verdict.Kind,
			"confidence", verdict.Confidence, "detail", verdict.Detail)
	}

	if primary.Failed() && answered > 0 {
		primary.ErrorClass = "dns_divergence"
		primary.Err = fmt.Errorf("agent: %s failed while %d resolver(s) answered", t.Resolvers[0], answered)
	}
	return primary
}

// dnsASNLookupsPerProbe caps origin lookups: a resolver returning thirty new
// addresses must not turn one probe into thirty TXT queries.
const dnsASNLookupsPerProbe = 4

// lookupNewASNs resolves the origin ASN only for addresses this resolver has
// never returned. A known address already has its ASN in the baseline, and the
// cap keeps a churny CDN from becoming a lookup amplifier.
func (a *Agent) lookupNewASNs(ctx context.Context, addrs []netip.Addr, base dnsdiv.Baseline) []int {
	if a.LookupASN == nil {
		return nil
	}
	out := make([]int, 0, len(addrs))
	seen := make(map[int]struct{}, len(addrs))
	for _, addr := range addrs {
		if _, known := base.Addresses[addr.String()]; known {
			continue
		}
		if len(out) >= dnsASNLookupsPerProbe {
			break
		}
		asn, err := a.LookupASN(ctx, addr)
		if err != nil || asn <= 0 {
			continue
		}
		if _, dup := seen[asn]; dup {
			continue
		}
		seen[asn] = struct{}{}
		out = append(out, asn)
	}
	return out
}

// dnsSuffixes reduces the CNAME chain to the distinct registrable suffixes the
// divergence rule compares. The suffixes are a hosting label, never a verdict.
func dnsSuffixes(cnames []string) []string {
	out := make([]string, 0, len(cnames))
	seen := make(map[string]struct{}, len(cnames))
	for _, name := range cnames {
		suffix := dnsdiv.RegistrableSuffix(name)
		if suffix == "" {
			continue
		}
		if _, dup := seen[suffix]; dup {
			continue
		}
		seen[suffix] = struct{}{}
		out = append(out, suffix)
	}
	return out
}

// dnsBaselineWindow is the seven days CLASSIFIER.md §3.2 names.
const dnsBaselineWindow = 7 * 24 * time.Hour

func dnsAddresses(r probe.DNSResult) []string {
	if r.Failed() {
		return nil
	}
	out := make([]string, 0, len(r.Addresses))
	for _, addr := range r.Addresses {
		out = append(out, addr.String())
	}
	return out
}

// dnsFailure maps the instrument's class to the divergence engine's vocabulary.
func dnsFailure(r probe.DNSResult) string {
	if r.ErrorClass == "" {
		return ""
	}
	switch class := strings.TrimPrefix(r.ErrorClass, "dns_"); class {
	case "nxdomain", "nodata", "servfail", "refused", "timeout":
		return class
	default:
		return "error"
	}
}

func (a *Agent) primeLocked(now time.Time) {
	for _, t := range a.targets {
		if _, ok := a.next[t.ID]; ok {
			continue
		}
		// Cold start: spread first runs across the first interval so the whole
		// fleet does not fire in the same second (DESIGN.md §6.5).
		a.next[t.ID] = now.Add(schedule.FirstRun(t.Interval, a.Rand))
	}
	a.refreshNextDueLocked()
}

func (a *Agent) toProbe(t Target, res probe.Result, now time.Time) store.Probe {
	dnsBlocked := false
	if t.Instrument == "dns" && a.DNSBlocked != nil {
		dnsBlocked = a.DNSBlocked()
	}
	mtuBlocked := false
	if a.MTUBlocked != nil {
		mtuBlocked = a.MTUBlocked()
	}
	monitorPathBlocked := false
	if a.MonitorPathBlocked != nil {
		monitorPathBlocked = a.MonitorPathBlocked()
	}
	decision := decisionFor(t, res, dnsBlocked, mtuBlocked, monitorPathBlocked)

	detail := decision.Reason
	if res.Err != nil {
		detail = res.ErrorClass + ": " + res.Err.Error()
	}
	if res.Server != "" && res.Err == nil && res.Server != t.Address {
		if detail == "" {
			detail = "via " + res.Server
		} else {
			detail += " via " + res.Server
		}
	}

	return store.Probe{
		TargetID:   t.ID,
		VantageID:  t.Vantage,
		TS:         now,
		State:      decision.State,
		Stage:      stageFor(t, res.ErrorClass),
		ErrorClass: res.ErrorClass,
		HTTPStatus: res.Status,
		LatencyMS:  int(res.Latency / time.Millisecond),
		Confidence: string(decision.Confidence),
		Detail:     detail,
		Reason:     decision.Reason,
	}
}

// decisionFor gives non-HTTP success its own answer. A completed TCP or TLS
// handshake is reachability, not a missing HTTP status. dnsBlocked is the
// vantage's port-53 health and mtuBlocked its egress MTU health: a transport
// failure under either measures us, not the target.
func decisionFor(t Target, res probe.Result, dnsBlocked, mtuBlocked, monitorPathBlocked bool) classify.Result {
	expect := t.Expect
	if dnsBlocked {
		expect.DNSBlocked = true
	}
	if mtuBlocked {
		expect.MTUBlocked = true
	}
	if monitorPathBlocked {
		expect.MonitorPathBlocked = true
	}
	// A fallback result proves reachability, not the configured path. It is
	// deliberately not a clean UP even when its status would otherwise pass.
	if res.ReachabilityReason != "" && res.Err == nil && res.ErrorClass == "" {
		return classify.Result{
			State:      state.UpReachability,
			Confidence: classify.Low,
			Reason:     res.ReachabilityReason,
		}
	}
	// NTP is self-health: it can warn about this vantage's clock, but it never
	// says a target is up or down (CLASSIFIER.md §3.6).
	if t.Instrument == "ntp" {
		if res.Err != nil || res.ErrorClass != "" {
			return classify.Decide(expect, classify.Response{
				Err: res.Err, ErrorClass: res.ErrorClass,
			})
		}
		return classify.Result{
			State:      state.Unknown,
			Confidence: classify.Low,
			Reason:     "clock offset " + res.Offset.Round(time.Millisecond).String(),
		}
	}

	if t.Instrument != "" && t.Instrument != "http" && res.Err == nil && res.ErrorClass == "" {
		reason := "reachability only"
		if res.Authoritative {
			reason = "authoritative answer (zone served)"
		}
		return classify.Result{
			State:      state.UpReachability,
			Confidence: classify.Low,
			Reason:     reason,
		}
	}
	return classify.Decide(expect, classify.Response{
		Err:        res.Err,
		ErrorClass: res.ErrorClass,
		Status:     res.Status,
		Header:     res.Header,
		Body:       res.Body,
		FinalURL:   res.FinalURL,
	})
}

func stageFor(t Target, class string) string {
	switch {
	case strings.HasPrefix(class, "dns_"):
		return "dns"
	case strings.HasPrefix(class, "doh_"):
		return "doh"
	case strings.HasPrefix(class, "dot_"):
		return "dot"
	case strings.HasPrefix(class, "quic_"):
		return "quic"
	case strings.HasPrefix(class, "tcp_"):
		return "tcp"
	case strings.HasPrefix(class, "tls_"):
		return "tls"
	case strings.HasPrefix(class, "ntp_"):
		return "ntp"
	case strings.HasPrefix(class, "icmp_"):
		return "icmp"
	}
	switch t.Instrument {
	case "tls":
		return "tls"
	case "tcp", "tcpping":
		return "tcp"
	case "dns":
		return "dns"
	case "doh":
		return "doh"
	case "dot":
		return "dot"
	case "quic":
		return "quic"
	case "ntp":
		return "ntp"
	case "icmp":
		return "icmp"
	default:
		return "http"
	}
}
