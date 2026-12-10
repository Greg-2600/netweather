package agent_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/state"
)

func botWall() probe.Result {
	return probe.Result{
		Status: http.StatusAccepted,
		Header: http.Header{"X-Amzn-Waf-Action": {"challenge"}},
	}
}

func TestBotWallFallsBackToRobotsTxt(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := newProber()
	p.set("https://blocked.example:8443/health", botWall())
	p.set("https://blocked.example:8443/robots.txt", probe.Result{
		Status:  http.StatusOK,
		Latency: 7 * time.Millisecond,
	})

	sink := &fakeSink{}
	a := agent.New([]agent.Target{{
		ID:         "wall",
		Host:       "blocked.example",
		URL:        "https://blocked.example:8443/health",
		Instrument: "http",
		Vantage:    "local",
		Interval:   5 * time.Minute,
	}}, p, sink)
	a.Now = at(now)
	a.Rand = zeroRand

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}

	batch := sink.batch()
	if len(batch) != 1 {
		t.Fatalf("recorded %d probes, want 1", len(batch))
	}
	got := batch[0]
	if got.State != state.UpReachability {
		t.Fatalf("state = %s, want up_reachability", got.State)
	}
	if got.HTTPStatus != http.StatusOK {
		t.Errorf("http status = %d, want the robots 200", got.HTTPStatus)
	}
	if got.Reason != "robots.txt fallback: origin answered 200 (reachability only)" {
		t.Errorf("reason = %q", got.Reason)
	}
	if got.LatencyMS != 7 {
		t.Errorf("latency = %d, want 7", got.LatencyMS)
	}
	if p.count("https://blocked.example:8443/health") != 1 {
		t.Error("the original path was not probed exactly once")
	}
	if p.count("https://blocked.example:8443/robots.txt") != 1 {
		t.Error("the robots path was not probed exactly once")
	}
}

func TestRobotsFallbackAcceptsNotFound(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := newProber()
	p.set("https://blocked.example/", botWall())
	p.set("https://blocked.example/robots.txt", probe.Result{Status: http.StatusNotFound})

	sink := &fakeSink{}
	a := agent.New([]agent.Target{target("wall", "blocked.example")}, p, sink)
	a.Now = at(now)
	a.Rand = zeroRand

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}
	got := sink.batch()[0]
	if got.State != state.UpReachability || got.HTTPStatus != http.StatusNotFound {
		t.Fatalf("state = %s status = %d, want up_reachability 404", got.State, got.HTTPStatus)
	}
}

func TestRobotsFallbackOnlyForBotWalls(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		status int
	}{
		{"auth wall", http.StatusUnauthorized},
		{"forbidden", http.StatusForbidden},
		{"rate limited", http.StatusTooManyRequests},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
			p := newProber()
			p.set("https://blocked.example/", probe.Result{Status: tc.status})
			p.set("https://blocked.example/robots.txt", probe.Result{Status: http.StatusOK})

			sink := &fakeSink{}
			a := agent.New([]agent.Target{target("wall", "blocked.example")}, p, sink)
			a.Now = at(now)
			a.Rand = zeroRand

			if _, err := a.Step(context.Background()); err != nil {
				t.Fatalf("Step: %v", err)
			}
			if got := sink.batch()[0].State; got != state.Blocked {
				t.Fatalf("state = %s, want the original blocked", got)
			}
			if p.count("https://blocked.example/robots.txt") != 0 {
				t.Fatal("a non-wall block was retried against robots.txt")
			}
		})
	}
}

func TestRobotsFallbackKeepsBlockedWhenRobotsAlsoFails(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := newProber()
	p.set("https://blocked.example/", botWall())
	p.set("https://blocked.example/robots.txt", probe.Result{Status: http.StatusServiceUnavailable})

	sink := &fakeSink{}
	a := agent.New([]agent.Target{target("wall", "blocked.example")}, p, sink)
	a.Now = at(now)
	a.Rand = zeroRand

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}
	got := sink.batch()[0]
	if got.State != state.Blocked {
		t.Fatalf("state = %s, want blocked", got.State)
	}
	if got.HTTPStatus != http.StatusAccepted {
		t.Errorf("status = %d, want the original 202", got.HTTPStatus)
	}
}

func TestCloudFrontEdgeErrorFallsBackToRobots(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := newProber()
	p.set("https://blocked.example/", probe.Result{
		Status: http.StatusServiceUnavailable,
		Header: http.Header{"X-Cache": {"Error from cloudfront"}},
	})
	p.set("https://blocked.example/robots.txt", probe.Result{Status: http.StatusOK})

	sink := &fakeSink{}
	a := agent.New([]agent.Target{target("wall", "blocked.example")}, p, sink)
	a.Now = at(now)
	a.Rand = zeroRand

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := sink.batch()[0].State; got != state.UpReachability {
		t.Fatalf("state = %s, want up_reachability", got)
	}
	if p.count("https://blocked.example/robots.txt") != 1 {
		t.Fatal("the CloudFront edge error was not retried against robots.txt")
	}
}

func TestRobotsFallbackIgnoresAnUnusableURL(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := newProber()
	p.set("not-a-url", botWall())

	sink := &fakeSink{}
	a := agent.New([]agent.Target{{
		ID:         "wall",
		Host:       "blocked.example",
		URL:        "not-a-url",
		Instrument: "http",
		Vantage:    "local",
		Interval:   5 * time.Minute,
	}}, p, sink)
	a.Now = at(now)
	a.Rand = zeroRand

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := sink.batch()[0].State; got != state.Blocked {
		t.Fatalf("state = %s, want blocked", got)
	}
}

func TestRobotsFallbackSkipsTargetsAlreadyOnRobots(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := newProber()
	p.set("https://blocked.example/robots.txt", botWall())

	sink := &fakeSink{}
	a := agent.New([]agent.Target{{
		ID:         "wall",
		Host:       "blocked.example",
		URL:        "https://blocked.example/robots.txt",
		Instrument: "http",
		Vantage:    "local",
		Interval:   5 * time.Minute,
	}}, p, sink)
	a.Now = at(now)
	a.Rand = zeroRand

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := sink.batch()[0].State; got != state.Blocked {
		t.Fatalf("state = %s, want blocked", got)
	}
	if p.count("https://blocked.example/robots.txt") != 1 {
		t.Fatalf("requests = %d, want the single configured probe", p.count("https://blocked.example/robots.txt"))
	}
}

func TestRobotsFallbackDoesNotRunForOtherInstruments(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := newProber()
	p.set("https://blocked.example/", botWall())

	sink := &fakeSink{}
	a := agent.New([]agent.Target{{
		ID:         "tls",
		Host:       "blocked.example",
		URL:        "https://blocked.example/",
		Instrument: "tls",
		Vantage:    "local",
		Interval:   5 * time.Minute,
	}}, p, sink)
	a.Now = at(now)
	a.Rand = zeroRand

	if _, err := a.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := p.count("https://blocked.example/robots.txt"); got != 0 {
		t.Fatalf("a non-HTTP instrument made %d robots requests", got)
	}
}
