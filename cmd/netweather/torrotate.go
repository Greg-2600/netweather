package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/bytecap"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/netx"
	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/store"
)

const (
	defaultTorExitCountries = "US,DE,NL,JP,SG,AU,ZA"
	defaultTorExitSlot      = 5 * time.Minute
	minTorExitSlot          = 30 * time.Second
	maxTorExitSlot          = time.Hour
	maxTorExitCountries     = 12

	torRotateStepGap        = time.Second
	torRotateGrace          = 20 * time.Second
	torRotateUnavailableGap = 30 * time.Second
	torRotateVerifyTimeout  = 60 * time.Second
	torRotateVerifyRetry    = 3 * time.Second

	torRotatePinAttempts = 5
	torRotatePinRetry    = 5 * time.Second
)

// torRotation is the one-process exit rotation configuration. Every country is
// visited in order over the same SOCKS and control endpoints; the country is
// changed over the control port rather than by starting another Tor process.
type torRotation struct {
	Countries []string
	Slot      time.Duration
	Socks     string
	Control   string
}

// parseTorRotation reads the rotation settings. Rotation is the default only
// when Tor is enabled and neither the per-country sidecar list nor a single
// static exit country is configured. NETWEATHER_TOR_EXIT_COUNTRIES=none (or
// off) disables it as well, which keeps the old unpinned vantage available.
func parseTorRotation() (torRotation, bool, error) {
	var zero torRotation
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("NETWEATHER_TOR")), "true") {
		return zero, false, nil
	}
	if strings.TrimSpace(os.Getenv("NETWEATHER_TOR_VANTAGES")) != "" {
		return zero, false, nil
	}
	if strings.TrimSpace(os.Getenv("NETWEATHER_TOR_EXIT_COUNTRY")) != "" {
		return zero, false, nil
	}

	raw := strings.TrimSpace(os.Getenv("NETWEATHER_TOR_EXIT_COUNTRIES"))
	switch strings.ToLower(raw) {
	case "none", "off":
		return zero, false, nil
	}
	if raw == "" {
		raw = defaultTorExitCountries
	}

	countries, err := parseTorRotationCountries(raw)
	if err != nil {
		return zero, false, err
	}

	slot := defaultTorExitSlot
	if rawSlot := strings.TrimSpace(os.Getenv("NETWEATHER_TOR_EXIT_SLOT")); rawSlot != "" {
		d, err := time.ParseDuration(rawSlot)
		if err != nil {
			return zero, false, fmt.Errorf("NETWEATHER_TOR_EXIT_SLOT %q is not a duration", rawSlot)
		}
		if d < minTorExitSlot || d > maxTorExitSlot {
			return zero, false, fmt.Errorf("NETWEATHER_TOR_EXIT_SLOT %q must be between %s and %s", rawSlot, minTorExitSlot, maxTorExitSlot)
		}
		slot = d
	}

	socks := strings.TrimSpace(os.Getenv("NETWEATHER_TOR_SOCKS"))
	if socks == "" {
		socks = defaultTorProxy
	}
	return torRotation{
		Countries: countries,
		Slot:      slot,
		Socks:     socks,
		Control:   torControlAddr(socks),
	}, true, nil
}

func parseTorRotationCountries(raw string) ([]string, error) {
	var out []string
	seen := make(map[string]bool)
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		cc := strings.ToUpper(item)
		if !alpha2(cc) {
			return nil, fmt.Errorf("NETWEATHER_TOR_EXIT_COUNTRIES entry %q is not a two-letter country code", item)
		}
		if seen[cc] {
			return nil, fmt.Errorf("NETWEATHER_TOR_EXIT_COUNTRIES lists %s twice", cc)
		}
		seen[cc] = true
		out = append(out, cc)
	}
	if len(out) == 0 {
		return nil, errors.New("NETWEATHER_TOR_EXIT_COUNTRIES is set but empty")
	}
	if len(out) > maxTorExitCountries {
		return nil, fmt.Errorf("NETWEATHER_TOR_EXIT_COUNTRIES lists %d countries; the maximum is %d", len(out), maxTorExitCountries)
	}
	return out, nil
}

// torController is the minimal control-port client used by rotation. The only
// writes it performs are AUTHENTICATE, SETCONF ExitNodes/StrictNodes, and
// SIGNAL NEWNYM; no configuration can inject a different command.
type torController struct {
	addr string
}

func (c torController) command(ctx context.Context, cmds ...string) ([]string, error) {
	if strings.TrimSpace(c.addr) == "" {
		return nil, errors.New("tor control: no control address")
	}

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return nil, fmt.Errorf("tor control: dial: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}
	reader := bufio.NewReader(conn)

	if _, err := fmt.Fprintf(conn, "AUTHENTICATE %q\r\n", torControlPassword); err != nil {
		return nil, fmt.Errorf("tor control: authenticate: %w", err)
	}
	if _, err := readControlReply(reader); err != nil {
		return nil, fmt.Errorf("tor control: authenticate: %w", err)
	}

	var out []string
	for _, cmd := range cmds {
		if _, err := fmt.Fprintf(conn, "%s\r\n", cmd); err != nil {
			return out, fmt.Errorf("tor control: send %q: %w", cmd, err)
		}
		lines, err := readControlReply(reader)
		out = append(out, lines...)
		if err != nil {
			return out, fmt.Errorf("tor control: %s: %w", cmd, err)
		}
	}
	return out, nil
}

func readControlReply(reader *bufio.Reader) ([]string, error) {
	var out []string
	dataEnded := false
	for {
		line, err := readControlLine(reader)
		if err != nil {
			if errors.Is(err, io.EOF) && dataEnded {
				return out, nil
			}
			return out, err
		}
		dataEnded = false
		if line == "" {
			continue
		}
		if len(line) < 4 {
			return out, fmt.Errorf("malformed reply %q", line)
		}
		if line[0] != '2' {
			return out, fmt.Errorf("control reply %s", line)
		}
		out = append(out, line)
		switch line[3] {
		case ' ':
			return out, nil
		case '-':
			continue
		case '+':
			for {
				data, err := readControlLine(reader)
				if err != nil {
					return out, err
				}
				if data == "." {
					dataEnded = true
					break
				}
				out = append(out, data)
			}
		default:
			return out, fmt.Errorf("malformed reply %q", line)
		}
	}
}

func readControlLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && line != "" {
			return strings.TrimRight(line, "\r\n"), nil
		}
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (c torController) pinExit(ctx context.Context, cc string) error {
	cc = strings.ToUpper(strings.TrimSpace(cc))
	if !alpha2(cc) {
		return fmt.Errorf("exit country %q is not a two-letter code", cc)
	}
	_, err := c.command(ctx,
		"SETCONF ExitNodes={"+cc+"} StrictNodes=1",
		"SIGNAL NEWNYM",
	)
	return err
}

// torPinConnectionError reports whether a pin failed because the control port
// was not reachable rather than because Tor rejected the request. A Tor process
// that has just started refuses connections for a few seconds before its
// control port is ready.
func torPinConnectionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "use of closed network connection")
}

// torRotationVerifier checks the country through the same SOCKS hop the probes
// use, using Tor's own GeoIP database only. A fresh HTTP instrument is built for
// every attempt so an idle keep-alive connection cannot keep the previous
// country's circuit alive. A mismatch right after a switch may be a stale
// circuit, so every error is retried until the 60 second ceiling.
func torRotationVerifier(socks, control string) func(context.Context, string) error {
	return func(ctx context.Context, cc string) error {
		dial, err := netx.Socks5(socks)
		if err != nil {
			return err
		}
		lookup := func(ctx context.Context, addr netip.Addr) (int, string) {
			return 0, torGeoIPCountry(ctx, control, addr.Unmap().String())
		}
		deadline := time.Now().Add(torRotateVerifyTimeout)
		var last error
		for {
			exitProbe := probe.NewHTTPWithDial(probe.DialFunc(dial))
			_, last = torExitCountry(ctx, exitProbe, lookup, cc)
			if last == nil {
				return nil
			}
			if !time.Now().Before(deadline) {
				return last
			}
			if err := sleepContext(ctx, torRotateVerifyRetry); err != nil {
				return err
			}
		}
	}
}

// torMember is one country in the rotation. The step seam is the country's
// agent, which is only ever stepped while its country is pinned.
type torMember struct {
	cc   string
	id   string
	step interface {
		Step(context.Context) (int, error)
	}
}

// torRotor switches the single Tor process through the configured countries and
// probes during each turn. The seams are injectable so the schedule is tested
// without a Tor process, a control port, or the network.
type torRotor struct {
	members []torMember
	pin     func(context.Context, string) error
	verify  func(context.Context, string) error
	ensure  func(context.Context, string) error
	notify  func()
	sleep   func(context.Context, time.Duration) error
	now     func() time.Time
	logger  *slog.Logger
	slot    time.Duration
	// corridors samples that country's corridors right after it is verified and
	// registered, before the agent steps. Optional: a rotor without it behaves
	// exactly as before.
	corridors func(ctx context.Context, cc string)
}

// Run visits every country in order, forever, until ctx is done. A country that
// cannot be pinned or verified is skipped after a warning and a 30 second wait;
// it is never registered, so an unavailable country cannot appear in the footer.
func (r *torRotor) Run(ctx context.Context) {
	if r == nil || len(r.members) == 0 {
		return
	}
	now := r.now
	if now == nil {
		now = time.Now
	}
	sleep := r.sleep
	if sleep == nil {
		sleep = sleepContext
	}
	notify := r.notify
	if notify == nil {
		notify = func() {}
	}
	logger := r.logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	ensured := make(map[string]bool, len(r.members))
	for {
		for _, member := range r.members {
			if ctx.Err() != nil {
				return
			}

			pinErr := r.pin(ctx, member.cc)
			for attempt := 1; pinErr != nil && torPinConnectionError(pinErr) && attempt < torRotatePinAttempts; attempt++ {
				if err := sleep(ctx, torRotatePinRetry); err != nil {
					return
				}
				pinErr = r.pin(ctx, member.cc)
			}
			if pinErr != nil {
				warnUnavailable(logger, member, pinErr)
				if err := sleep(ctx, torRotateUnavailableGap); err != nil {
					return
				}
				continue
			}
			if ctx.Err() != nil {
				return
			}
			if err := r.verify(ctx, member.cc); err != nil {
				warnUnavailable(logger, member, err)
				if err := sleep(ctx, torRotateUnavailableGap); err != nil {
					return
				}
				continue
			}
			if ctx.Err() != nil {
				return
			}
			logger.Info("tor exit country verified",
				"event", "tor_exit_verified",
				"vantage", member.id, "country", member.cc)

			if !ensured[member.id] {
				if err := r.ensure(ctx, member.id); err != nil {
					logger.Warn("tor vantage could not be registered",
						"event", "tor_exit_unavailable",
						"vantage", member.id, "country", member.cc, "error", err)
					if err := sleep(ctx, torRotateUnavailableGap); err != nil {
						return
					}
					continue
				}
				ensured[member.id] = true
			}
			if ctx.Err() != nil {
				return
			}
			start := now()
			deadline := start.Add(r.turnSlot())
			// Corridors for this country are sampled while its exit is pinned
			// and verified, before the agent spends the rest of the slot. The
			// 90-second bound is part of the turn, so probing keeps most of it.
			if r.corridors != nil {
				r.corridors(ctx, member.cc)
			}
			if ctx.Err() != nil {
				return
			}

			ranAny := false
			for {
				if ctx.Err() != nil {
					return
				}
				if !now().Before(deadline) {
					break
				}
				n, _ := member.step.Step(ctx)
				if ctx.Err() != nil {
					return
				}
				if n > 0 {
					ranAny = true
					notify()
				}
				if n == 0 && ranAny {
					break
				}
				if !ranAny && !now().Before(start.Add(torRotateGrace)) {
					break
				}
				if err := sleep(ctx, torRotateStepGap); err != nil {
					return
				}
			}
		}
	}
}

// turnSlot is the configured turn length, with the documented default when the
// rotor was built without one.
func (r *torRotor) turnSlot() time.Duration {
	if r == nil || r.slot <= 0 {
		return defaultTorExitSlot
	}
	return r.slot
}

func warnUnavailable(logger *slog.Logger, member torMember, err error) {
	logger.Warn("tor exit country unavailable; continuing with the next country",
		"event", "tor_exit_unavailable",
		"vantage", member.id, "country", member.cc, "error", err)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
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

// buildTorRotationMember builds one country's agent over the shared Tor SOCKS
// listener. Unlike buildTorVantage it does no startup verification and does not
// register the vantage; the rotor does both only after the country is pinned and
// verified at runtime.
func buildTorRotationMember(ctx context.Context, st *store.Store, direct []agent.Target, lg *logging.Logger,
	userAgent string, spec torSpec, maxTargets, dailyMB int,
) (*agent.Agent, *bytecap.Budget, error) {
	dial, err := netx.Socks5(spec.Socks)
	if err != nil {
		return nil, nil, err
	}

	budget := bytecap.New(int64(dailyMB) << 20)
	budget.OnExhausted = func(used int64) {
		lg.Warn("tor daily volume budget exhausted; the vantage stops until UTC midnight",
			"event", "tor_budget_exhausted", "component", "agent",
			"used_bytes", used, "limit_bytes", budget.Limit,
			"vantage", spec.ID, "proxy", spec.Socks)
	}
	torDial := probe.DialFunc(budget.Wrap(dial))

	selected := selectTorTargets(direct, maxTargets, spec.ID, torUnmeasurable(ctx, st, lg.Logger, spec.ID))
	if len(selected) == 0 {
		return nil, nil, fmt.Errorf("%s: no tcp-based targets are configured", spec.ID)
	}
	for i := range selected {
		selected[i].Vantage = spec.ID
	}

	torHTTP := probe.NewHTTPWithDial(torDial)
	torHTTP.UserAgent = userAgent
	runner := agent.Instruments{
		HTTP: torHTTP,
		TLS:  probe.NewTLSWithDial(torDial),
		TCP:  probe.NewTCPWithDial(torDial),
	}
	ag := agent.New(selected, timeoutRunner{inner: runner, timeout: torProbeTimeout}, st)
	ag.Logger = lg.Logger
	ag.Pace = torPace
	ag.Suspend = budget.Exhausted

	lg.Info("tor rotation vantage enabled",
		"event", "tor_enabled", "component", "agent",
		"vantage", spec.ID, "proxy", spec.Socks,
		"country", spec.Country, "targets", len(selected), "pace", torPace.String())
	return ag, budget, nil
}

// buildTorRotation builds one agent per country and the rotor that switches the
// shared process between them. There is no verification here: rotation mode must
// not delay or fail startup, and a country is only registered after a runtime
// verification succeeds.
func buildTorRotation(ctx context.Context, st *store.Store, direct []agent.Target, lg *logging.Logger,
	userAgent string, cfg torRotation,
) ([]*agent.Agent, []*bytecap.Budget, []torSpec, *torRotor, error) {
	maxTargets, dailyMB, err := torLimits()
	if err != nil {
		return nil, nil, nil, nil, err
	}

	var (
		agents  []*agent.Agent
		budgets []*bytecap.Budget
		specs   []torSpec
		members []torMember
	)
	for _, cc := range cfg.Countries {
		spec := torSpec{
			Country: cc,
			Socks:   cfg.Socks,
			Control: cfg.Control,
			ID:      "tor-" + strings.ToLower(cc),
		}
		ag, budget, err := buildTorRotationMember(ctx, st, direct, lg, userAgent, spec, maxTargets, dailyMB)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		agents = append(agents, ag)
		budgets = append(budgets, budget)
		specs = append(specs, spec)
		members = append(members, torMember{cc: cc, id: spec.ID, step: ag})
	}

	rotor := &torRotor{
		members: members,
		pin:     torController{addr: cfg.Control}.pinExit,
		verify:  torRotationVerifier(cfg.Socks, cfg.Control),
		ensure: func(ctx context.Context, id string) error {
			return st.EnsureVantage(ctx, id, "socks5", "corroboration")
		},
		sleep:  sleepContext,
		now:    time.Now,
		logger: lg.Logger,
		slot:   cfg.Slot,
	}
	return agents, budgets, specs, rotor, nil
}
