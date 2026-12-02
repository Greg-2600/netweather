package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestReadControlReplyBranches(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    []string
		wantErr string
	}{
		{"single line", "250 OK\r\n", []string{"250 OK"}, ""},
		{"multi line", "250-key=a\r\n250 OK\r\n", []string{"250-key=a", "250 OK"}, ""},
		{"data reply", "250+key=\r\nvalue\r\n.\r\n250 OK\r\n", []string{"250+key=", "value", "250 OK"}, ""},
		{"data reply at eof", "250+key=\r\nvalue\r\n.\r\n", []string{"250+key=", "value"}, ""},
		{"blank lines skipped", "\r\n250 OK\r\n", []string{"250 OK"}, ""},
		{"short line", "25\r\n", nil, "malformed reply"},
		{"error status", "552 nope\r\n", nil, "control reply"},
		{"unknown separator", "250!OK\r\n", nil, "malformed reply"},
		{"unterminated data", "250+key=\r\nvalue\r\n", nil, "EOF"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readControlReply(bufio.NewReader(strings.NewReader(tc.input)))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("lines = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadControlLineHandlesAPartialFinalLine(t *testing.T) {
	if got, err := readControlLine(bufio.NewReader(strings.NewReader("250 OK"))); err != nil || got != "250 OK" {
		t.Fatalf("partial line = %q, %v", got, err)
	}
	if got, err := readControlLine(bufio.NewReader(strings.NewReader("250 OK\r"))); err != nil || got != "250 OK" {
		t.Fatalf("carriage return line = %q, %v", got, err)
	}
	if got, err := readControlLine(bufio.NewReader(strings.NewReader(""))); !errors.Is(err, io.EOF) || got != "" {
		t.Fatalf("empty reader = %q, %v", got, err)
	}
}

func TestTorControllerCommandErrorPaths(t *testing.T) {
	if _, err := (torController{}).command(context.Background(), "SIGNAL NEWNYM"); err == nil {
		t.Fatal("an empty control address was accepted")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()
	if _, err := (torController{addr: closedAddr}).command(context.Background(), "SIGNAL NEWNYM"); err == nil || !strings.Contains(err.Error(), "dial") {
		t.Fatalf("dial error = %v", err)
	}

	t.Run("authenticate read failure", func(t *testing.T) {
		server := newFakeControlServer(t, func(string) string { return "" })
		if _, err := (torController{addr: server.addr()}).command(context.Background(), "SIGNAL NEWNYM"); err == nil || !strings.Contains(err.Error(), "authenticate") {
			t.Fatalf("auth error = %v", err)
		}
	})

	t.Run("command read failure", func(t *testing.T) {
		server := newFakeControlServer(t, func(line string) string {
			if strings.HasPrefix(line, "AUTHENTICATE") {
				return "250 OK\r\n"
			}
			return ""
		})
		if _, err := (torController{addr: server.addr()}).command(context.Background(), "SIGNAL NEWNYM"); err == nil || !strings.Contains(err.Error(), "SIGNAL NEWNYM") {
			t.Fatalf("command error = %v", err)
		}
	})
}

func TestTorControllerCommandUsesTheContextDeadline(t *testing.T) {
	server := newFakeControlServer(t, func(string) string { return "250 OK\r\n" })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	lines, err := (torController{addr: server.addr()}).command(ctx, "SIGNAL NEWNYM")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"250 OK"}) {
		t.Fatalf("lines = %v", lines)
	}
}

func TestTorRotationVerifierRejectsABadProxy(t *testing.T) {
	verify := torRotationVerifier("not-a-proxy", "")
	if err := verify(context.Background(), "DE"); err == nil {
		t.Fatal("an invalid SOCKS address was accepted")
	}
}

func TestTorRotationVerifierStopsWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	verify := torRotationVerifier("127.0.0.1:1", "")
	if err := verify(ctx, "DE"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestTorRotorTurnSlotFallsBackToTheDefault(t *testing.T) {
	var nilRotor *torRotor
	if got := nilRotor.turnSlot(); got != defaultTorExitSlot {
		t.Fatalf("nil turnSlot = %v", got)
	}
	for _, slot := range []time.Duration{0, -time.Second} {
		if got := (&torRotor{slot: slot}).turnSlot(); got != defaultTorExitSlot {
			t.Fatalf("turnSlot(%v) = %v", slot, got)
		}
	}
	if got := (&torRotor{slot: time.Minute}).turnSlot(); got != time.Minute {
		t.Fatalf("turnSlot = %v, want the configured slot", got)
	}
}

func TestSleepContextHonoursZeroAndCancellation(t *testing.T) {
	if err := sleepContext(context.Background(), 0); err != nil {
		t.Fatalf("zero delay = %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepContext(cancelled, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("zero delay with cancelled context = %v", err)
	}
	if err := sleepContext(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("short delay = %v", err)
	}
	if err := sleepContext(cancelled, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled delay = %v", err)
	}
}

func TestTorRotorRunHandlesEmptyMembersAndDefaultSeams(t *testing.T) {
	var nilRotor *torRotor
	nilRotor.Run(context.Background())
	(&torRotor{}).Run(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &torRotor{members: []torMember{{
		cc: "DE", id: "tor-de",
		step: fakeRotorStep(func(context.Context) (int, error) {
			t.Fatal("step ran after the context was cancelled")
			return 0, nil
		}),
	}}}
	r.Run(ctx)
}

func TestTorRotorRunUsesTheDefaultNotify(t *testing.T) {
	logger, _ := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	steps := 0
	r := &torRotor{
		members: []torMember{{
			cc: "DE", id: "tor-de",
			step: fakeRotorStep(func(context.Context) (int, error) {
				steps++
				if steps == 1 {
					return 1, nil
				}
				cancel()
				return 0, nil
			}),
		}},
		pin:    func(context.Context, string) error { return nil },
		verify: func(context.Context, string) error { return nil },
		ensure: func(context.Context, string) error { return nil },
		sleep:  func(context.Context, time.Duration) error { return nil },
		now:    time.Now,
		logger: logger,
	}
	r.Run(ctx)
	if steps != 2 {
		t.Fatalf("step called %d times, want one full pass", steps)
	}
}

func TestBuildTorRotationRejectsAFleetWithoutTCPTargets(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "rotation-none.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	lg := &logging.Logger{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	_, _, _, _, err = buildTorRotation(ctx, st,
		[]agent.Target{{ID: "dns", Instrument: "dns"}}, lg, "netweather/test",
		torRotation{Countries: []string{"DE"}, Socks: "127.0.0.1:19050", Control: "127.0.0.1:9051", Slot: time.Minute})
	if err == nil || !strings.Contains(err.Error(), "no tcp-based targets") {
		t.Fatalf("err = %v, want the missing-target error", err)
	}
}

func openRotationStore(t *testing.T) (*store.Store, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "agents.db"))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = st.Close()
		cancel()
	})
	return st, cancel
}

func rotationTestLogger() *logging.Logger {
	return &logging.Logger{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestNewTorAgentsBuildsTheUnpinnedStaticVantage(t *testing.T) {
	clearTorRotationEnv(t)
	t.Setenv("NETWEATHER_TOR", "true")
	t.Setenv("NETWEATHER_TOR_EXIT_COUNTRIES", "none")
	t.Setenv("NETWEATHER_TOR_SOCKS", "127.0.0.1:19050")
	t.Setenv("NETWEATHER_TOR_MAX", "2")
	st, cancel := openRotationStore(t)
	defer cancel()
	ctx := context.Background()

	direct := []agent.Target{
		{ID: "b", Instrument: "tcp", Interval: time.Minute},
		{ID: "a", Instrument: "http", Interval: time.Minute},
	}
	agents, budgets, specs, rotor, err := newTorAgents(ctx, st, direct, rotationTestLogger(), "netweather/test")
	if err != nil {
		t.Fatal(err)
	}
	if rotor != nil {
		t.Fatal("the static vantage returned a rotation controller")
	}
	if len(agents) != 1 || len(budgets) != 1 || len(specs) != 1 {
		t.Fatalf("agents=%d budgets=%d specs=%d", len(agents), len(budgets), len(specs))
	}
	if specs[0].ID != "tor" || specs[0].Country != "" {
		t.Fatalf("spec = %+v, want the unpinned static vantage", specs[0])
	}
	exits, err := st.TorExits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 1 || exits[0].VantageID != "tor" {
		t.Fatalf("exits = %+v, want the static vantage registered", exits)
	}
}

func TestNewTorAgentsSkipsEveryUnavailableStaticVantage(t *testing.T) {
	clearTorRotationEnv(t)
	t.Setenv("NETWEATHER_TOR", "true")
	t.Setenv("NETWEATHER_TOR_EXIT_COUNTRIES", "none")
	t.Setenv("NETWEATHER_TOR_VANTAGES", "DE=127.0.0.1:1")
	st, cancel := openRotationStore(t)
	defer cancel()

	direct := []agent.Target{{ID: "dns", Instrument: "dns"}}
	_, _, _, _, err := newTorAgents(context.Background(), st, direct, rotationTestLogger(), "netweather/test")
	if err == nil || !strings.Contains(err.Error(), "no tor vantage could be started") {
		t.Fatalf("err = %v, want the all-unavailable error", err)
	}
}

func TestNewTorAgentsRejectsBadConfiguration(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"bad rotation list", map[string]string{"NETWEATHER_TOR_EXIT_COUNTRIES": "USA"}},
		{"bad vantage list", map[string]string{"NETWEATHER_TOR_EXIT_COUNTRIES": "none", "NETWEATHER_TOR_VANTAGES": "DE"}},
		{"bad tor cap", map[string]string{"NETWEATHER_TOR_EXIT_COUNTRIES": "none", "NETWEATHER_TOR_MAX": "0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearTorRotationEnv(t)
			t.Setenv("NETWEATHER_TOR", "true")
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			st, cancel := openRotationStore(t)
			defer cancel()
			if _, _, _, _, err := newTorAgents(context.Background(), st, nil, rotationTestLogger(), "netweather/test"); err == nil {
				t.Fatal("invalid configuration was accepted")
			}
		})
	}
}
