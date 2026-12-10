package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/netx"
	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/seed"
	"github.com/Greg-2600/netweather/internal/store"
)

func coverageLogger() *logging.Logger {
	return &logging.Logger{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func openCoverageStore(t *testing.T) *store.Store {
	t.Helper()

	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "coverage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// runLoopUntil starts one producer loop and cancels it once done reports that
// the work under test has landed. Every loop here runs its first pass before
// waiting for a ticker, so the test never needs a deadline for the work itself.
func runLoopUntil(t *testing.T, start func(context.Context), done func() bool) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		start(ctx)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			cancel()
			<-finished
			t.Fatal("loop did not finish its first run")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not stop after cancellation")
	}
}

func TestTargetPortCoversEveryInstrumentShape(t *testing.T) {
	tests := []struct {
		name   string
		target agent.Target
		want   int
	}{
		{name: "icmp has no port", target: agent.Target{Instrument: "icmp"}, want: 0},
		{name: "http defaults to 443", target: agent.Target{Instrument: "http", URL: "https://example.com/"}, want: 443},
		{name: "plain http defaults to 80", target: agent.Target{Instrument: "http", URL: "http://example.com/"}, want: 80},
		{name: "http keeps an explicit port", target: agent.Target{Instrument: "http", URL: "https://example.com:8443/health"}, want: 8443},
		{name: "doh defaults to 443", target: agent.Target{Instrument: "doh", URL: "https://dns.example.com/dns-query"}, want: 443},
		{name: "doh keeps an explicit port", target: agent.Target{Instrument: "doh", URL: "https://dns.example.com:9443/dns-query"}, want: 9443},
		{name: "malformed url", target: agent.Target{Instrument: "http", URL: "://example.com"}, want: 0},
		{name: "tls address", target: agent.Target{Instrument: "tls", Address: "example.com:443"}, want: 443},
		{name: "tcp address", target: agent.Target{Instrument: "tcp", Address: "example.com:80"}, want: 80},
		{name: "dns address", target: agent.Target{Instrument: "dns", Address: "198.41.0.4:53"}, want: 53},
		{name: "address without a port", target: agent.Target{Instrument: "tls", Address: "example.com"}, want: 0},
		{name: "non numeric port", target: agent.Target{Instrument: "tcp", Address: "example.com:https"}, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := targetPort(tt.target); got != tt.want {
				t.Fatalf("targetPort(%+v) = %d, want %d", tt.target, got, tt.want)
			}
		})
	}
}

func TestPlannedAgentTargetsCoversConfigAndAnchorPaths(t *testing.T) {
	t.Run("shipped list", func(t *testing.T) {
		got, err := plannedAgentTargets("", nil)
		if err != nil {
			t.Fatalf("plannedAgentTargets: %v", err)
		}
		if len(got) != len(seed.Default()) {
			t.Fatalf("planned = %d, want the shipped %d", len(got), len(seed.Default()))
		}
	})

	t.Run("anchors only", func(t *testing.T) {
		anchors := []seed.Entry{{ID: "anchor-one", Name: "Anchor", Host: "198.41.0.4"}}
		got, err := plannedAgentTargets("", anchors)
		if err != nil {
			t.Fatalf("plannedAgentTargets: %v", err)
		}
		if len(got) != 1 || got[0].ID != "anchor-one" {
			t.Fatalf("planned = %+v, want only the anchor", got)
		}
	})

	t.Run("config plus anchors", func(t *testing.T) {
		dir := t.TempDir()
		cfg := filepath.Join(dir, "targets.yaml")
		body := `version: 1
targets:
  - name: Example
    host: example.com
    port: 443
    probe: http
    class: reference
    tier: 0
`
		if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		anchors := []seed.Entry{{ID: "anchor-one", Name: "Anchor", Host: "198.41.0.4"}}

		got, err := plannedAgentTargets(cfg, anchors)
		if err != nil {
			t.Fatalf("plannedAgentTargets: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("planned = %d, want the config target plus the anchor", len(got))
		}
		if got[0].Instrument != "http" || got[0].Host != "example.com" {
			t.Fatalf("config target = %+v", got[0])
		}
		if got[1].ID != "anchor-one" {
			t.Fatalf("anchor target = %+v", got[1])
		}
	})

	t.Run("invalid config", func(t *testing.T) {
		dir := t.TempDir()
		cfg := filepath.Join(dir, "targets.yaml")
		if err := os.WriteFile(cfg, []byte("version: 1\ntargets:\n  - name: broken\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := plannedAgentTargets(cfg, nil); err == nil {
			t.Fatal("an invalid target file was accepted")
		}
	})
}

func TestEnrichmentLoopStopsWhenDisabledOrCancelled(t *testing.T) {
	st := openCoverageStore(t)
	lg := coverageLogger()

	t.Run("disabled", func(t *testing.T) {
		t.Setenv("NETWEATHER_ENRICH", "false")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		enrichmentLoop(ctx, st, lg)
	})

	t.Run("empty store", func(t *testing.T) {
		t.Setenv("NETWEATHER_ENRICH", "")
		t.Setenv("NETWEATHER_PEERINGDB", "false")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		enrichmentLoop(ctx, st, lg)
	})
}

func TestConfigLoopReturnsWithoutAConfigOrWhenCancelled(t *testing.T) {
	t.Run("no config", func(t *testing.T) {
		t.Setenv("NETWEATHER_CONFIG", "")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		configLoop(ctx, nil, nil, nil, nil, reloadWork{})
	})

	t.Run("cancelled with a config", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "targets.yaml")
		if err := os.WriteFile(path, []byte("version: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CONFIG", path)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		configLoop(ctx, nil, nil, nil, nil, reloadWork{})
	})
}

func TestProbeLoopStopsWhenTheContextIsCancelled(t *testing.T) {
	st := openCoverageStore(t)
	ag := agent.New(nil, agent.Instruments{}, st)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	probeLoop(ctx, coverageLogger(), ag, nil)
}

func TestTCPProberReportsLatencyAndFailures(t *testing.T) {
	var nilProber *tcpProber
	if _, ok := nilProber.Probe(context.Background(), "example.com:443"); ok {
		t.Fatal("a nil prober reported success")
	}
	if _, ok := (&tcpProber{}).Probe(context.Background(), "example.com:443"); ok {
		t.Fatal("a prober without an instrument reported success")
	}

	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	tcp := probe.NewTCPWithDial(func(context.Context, string, string) (net.Conn, error) {
		return client, nil
	})
	if _, ok := (&tcpProber{tcp: tcp}).Probe(context.Background(), "example.com:443"); !ok {
		t.Fatal("a connected probe was reported as a failure")
	}

	failing := probe.NewTCPWithDial(func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("connection refused")
	})
	if _, ok := (&tcpProber{tcp: failing}).Probe(context.Background(), "example.com:443"); ok {
		t.Fatal("a refused probe was reported as a success")
	}
}

func TestCorridorLoopHandlesEmptyMissingAndPausedConfigs(t *testing.T) {
	lg := coverageLogger()

	t.Run("no corridors", func(t *testing.T) {
		st := openCoverageStore(t)
		path := filepath.Join(t.TempDir(), "targets.yaml")
		if err := os.WriteFile(path, []byte("version: 1\ncorridors: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CONFIG", path)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		corridorLoop(ctx, st, nil, lg, nil)
	})

	t.Run("missing config", func(t *testing.T) {
		st := openCoverageStore(t)
		t.Setenv("NETWEATHER_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		corridorLoop(ctx, st, nil, lg, nil)
	})

	t.Run("paused", func(t *testing.T) {
		st := openCoverageStore(t)
		path := filepath.Join(t.TempDir(), "targets.yaml")
		body := `version: 1
corridors:
  - id: paused
    from: A
    to: B
    endpoints: []
`
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NETWEATHER_CONFIG", path)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		corridorLoop(ctx, st, func() bool { return true }, lg, nil)
	})
}

// corridorTestProber succeeds for the near endpoint and fails the far one, so
// the loop records a loss sample without opening a socket.
type corridorTestProber struct{ near string }

func (p corridorTestProber) Probe(_ context.Context, address string) (time.Duration, bool) {
	if address == p.near {
		return 10 * time.Millisecond, true
	}
	return 0, false
}

func TestCorridorLoopOpensAStepEventWithOneTrace(t *testing.T) {
	ctx := context.Background()
	st := openCoverageStore(t)
	lg := coverageLogger()

	path := filepath.Join(t.TempDir(), "targets.yaml")
	body := `version: 1
corridors:
  - id: edge
    from: A
    to: B
    endpoints: ["127.0.0.1:443", "127.0.0.2:443"]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_CONFIG", path)

	if err := st.UpsertCorridors(ctx, []store.Corridor{{ID: "edge", From: "A", To: "B"}}); err != nil {
		t.Fatal(err)
	}
	const series = "direct|127.0.0.1:443,127.0.0.2:443"
	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 6; i++ {
		if err := st.RecordCorridorSample(ctx, store.CorridorSample{
			CorridorID: "edge", TS: base.Add(time.Duration(i) * time.Minute),
			RTTMS: 100, Loss: 0, OK: true,
			Vantage: "direct", Series: series,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RecordCorridorSample(ctx, store.CorridorSample{
		CorridorID: "edge", TS: base.Add(6 * time.Minute), Loss: 100, OK: false,
		Vantage: "direct", Series: series,
	}); err != nil {
		t.Fatal(err)
	}

	traceCalled := false
	traceStep := func(context.Context, string) (string, error) {
		traceCalled = true
		return "trace text", nil
	}
	probers := &corridorProberSet{direct: corridorTestProber{near: "127.0.0.1:443"}}
	runLoopUntil(t, func(loopCtx context.Context) {
		corridorLoopWithTor(loopCtx, st, nil, lg, traceStep,
			newCorridorVantageResolver(nil, lg).resolve, probers, false)
	}, func() bool {
		statuses, err := st.CorridorStatus(context.Background())
		if err != nil {
			return false
		}
		for _, status := range statuses {
			if status.Corridor.ID == "edge" && status.Open != nil {
				return status.Open.Trace == "trace text"
			}
		}
		return false
	})

	if !traceCalled {
		t.Fatal("a step change did not capture one trace")
	}
	events, err := st.CorridorEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Kind != "loss_step" || events[0].Trace != "trace text" {
		t.Fatalf("events = %+v, want one traced loss step", events)
	}
}

func TestCorridorLoopClosesARecoveredEvent(t *testing.T) {
	ctx := context.Background()
	st := openCoverageStore(t)
	lg := coverageLogger()

	path := filepath.Join(t.TempDir(), "targets.yaml")
	body := `version: 1
corridors:
  - id: calm
    from: A
    to: B
    endpoints: ["127.0.0.1:443", "127.0.0.2:443"]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_CONFIG", path)

	if err := st.UpsertCorridors(ctx, []store.Corridor{{ID: "calm", From: "A", To: "B"}}); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC().Add(-time.Hour)
	if err := st.OpenCorridorEvent(ctx, store.CorridorEvent{
		ID: "ce-calm", CorridorID: "calm", Kind: "loss_step", StartedAt: started, Detail: "loss",
	}); err != nil {
		t.Fatal(err)
	}

	runLoopUntil(t, func(loopCtx context.Context) {
		corridorLoop(loopCtx, st, nil, lg, nil)
	}, func() bool {
		statuses, err := st.CorridorStatus(context.Background())
		if err != nil {
			return false
		}
		for _, status := range statuses {
			if status.Corridor.ID == "calm" {
				return status.Open == nil
			}
		}
		return false
	})

	events, err := st.CorridorEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ID != "ce-calm" || events[0].EndedAt.IsZero() {
		t.Fatalf("events = %+v, want the recovered event closed", events)
	}
}

func TestNewAgentWithBuildsTheDirectAgent(t *testing.T) {
	st := openCoverageStore(t)
	lg := coverageLogger()

	ag := newAgentWith(nil, st, lg, netx.New(), "netweather-test-agent")
	if ag == nil {
		t.Fatal("newAgentWith returned nil")
	}
	if ag.TargetCount() != 0 {
		t.Fatalf("targets = %d, want none", ag.TargetCount())
	}
	if ag.Pins == nil || ag.Divergence == nil || ag.DNSQuery == nil || ag.LookupASN == nil || ag.DNSQueryNS == nil {
		t.Fatal("newAgentWith left a direct-agent seam unset")
	}
}

func TestDoctorCommandRejectsBadArgumentsBeforeAnyCheck(t *testing.T) {
	if err := doctorCommand([]string{"--not-a-flag"}, io.Discard); err == nil {
		t.Fatal("doctor accepted an unknown flag")
	}
	if err := doctorCommand([]string{"unexpected"}, io.Discard); err == nil {
		t.Fatal("doctor accepted an unexpected argument")
	}
}
