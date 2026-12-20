package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/store"
)

func clearTorRotationEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"NETWEATHER_TOR",
		"NETWEATHER_TOR_VANTAGES",
		"NETWEATHER_TOR_EXIT_COUNTRY",
		"NETWEATHER_TOR_EXIT_COUNTRIES",
		"NETWEATHER_TOR_EXIT_SLOT",
		"NETWEATHER_TOR_SOCKS",
	} {
		t.Setenv(key, "")
	}
}

func TestParseTorRotationDefaults(t *testing.T) {
	clearTorRotationEnv(t)
	t.Setenv("NETWEATHER_TOR", "true")

	cfg, on, err := parseTorRotation()
	if err != nil {
		t.Fatal(err)
	}
	if !on {
		t.Fatal("rotation should be the default when Tor is on and nothing else is pinned")
	}
	want := []string{"US", "DE", "NL", "JP", "SG", "AU", "ZA"}
	if !reflect.DeepEqual(cfg.Countries, want) {
		t.Fatalf("countries = %v, want %v", cfg.Countries, want)
	}
	if cfg.Slot != defaultTorExitSlot {
		t.Fatalf("slot = %v, want %v", cfg.Slot, defaultTorExitSlot)
	}
	if cfg.Socks != defaultTorProxy {
		t.Fatalf("socks = %q, want %q", cfg.Socks, defaultTorProxy)
	}
	if cfg.Control != torControlAddr(defaultTorProxy) {
		t.Fatalf("control = %q, want %q", cfg.Control, torControlAddr(defaultTorProxy))
	}
}

func TestParseTorRotationCountries(t *testing.T) {
	clearTorRotationEnv(t)
	t.Setenv("NETWEATHER_TOR", "true")
	t.Setenv("NETWEATHER_TOR_EXIT_COUNTRIES", ", us, de,,NL ,")
	t.Setenv("NETWEATHER_TOR_SOCKS", "127.0.0.1:19050")

	cfg, on, err := parseTorRotation()
	if err != nil {
		t.Fatal(err)
	}
	if !on {
		t.Fatal("rotation should be on")
	}
	want := []string{"US", "DE", "NL"}
	if !reflect.DeepEqual(cfg.Countries, want) {
		t.Fatalf("countries = %v, want %v", cfg.Countries, want)
	}
	if cfg.Control != "127.0.0.1:9051" {
		t.Fatalf("control = %q", cfg.Control)
	}
}

func TestParseTorRotationCountriesRejectsBadLists(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"bad code", "USA"},
		{"digit", "1X"},
		{"duplicate", "US,us"},
		{"too many", "AA,AB,AC,AD,AE,AF,AG,AH,AI,AJ,AK,AL,AM"},
		{"empty result", " , , "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearTorRotationEnv(t)
			t.Setenv("NETWEATHER_TOR", "true")
			t.Setenv("NETWEATHER_TOR_EXIT_COUNTRIES", tc.raw)
			if _, _, err := parseTorRotation(); err == nil {
				t.Fatalf("accepted %q", tc.raw)
			}
		})
	}
}

func TestParseTorRotationSlotBounds(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want time.Duration
		bad  bool
	}{
		{"minimum", "30s", 30 * time.Second, false},
		{"maximum", "1h", time.Hour, false},
		{"custom", "90s", 90 * time.Second, false},
		{"too short", "29s", 0, true},
		{"too long", "1h1m", 0, true},
		{"invalid", "soon", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearTorRotationEnv(t)
			t.Setenv("NETWEATHER_TOR", "true")
			t.Setenv("NETWEATHER_TOR_EXIT_SLOT", tc.raw)
			cfg, _, err := parseTorRotation()
			if tc.bad {
				if err == nil {
					t.Fatalf("accepted slot %q", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Slot != tc.want {
				t.Fatalf("slot = %v, want %v", cfg.Slot, tc.want)
			}
		})
	}
}

func TestParseTorRotationDisabled(t *testing.T) {
	cases := []struct {
		name string
		tor  string
		env  map[string]string
	}{
		{"tor unset", "", nil},
		{"tor false", "false", nil},
		{"vantages wins", "true", map[string]string{"NETWEATHER_TOR_VANTAGES": "DE=tor-de:9050"}},
		{"exit country wins", "true", map[string]string{"NETWEATHER_TOR_EXIT_COUNTRY": "DE"}},
		{"none", "true", map[string]string{"NETWEATHER_TOR_EXIT_COUNTRIES": "none"}},
		{"off", "true", map[string]string{"NETWEATHER_TOR_EXIT_COUNTRIES": "OFF"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearTorRotationEnv(t)
			t.Setenv("NETWEATHER_TOR", tc.tor)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			cfg, on, err := parseTorRotation()
			if err != nil {
				t.Fatal(err)
			}
			if on {
				t.Fatalf("rotation should be off: %+v", cfg)
			}
		})
	}
}

type fakeControlServer struct {
	t     *testing.T
	ln    net.Listener
	reply func(string) string

	mu  sync.Mutex
	got []string
}

func newFakeControlServer(t *testing.T, reply func(string) string) *fakeControlServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeControlServer{t: t, ln: ln, reply: reply}
	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeControlServer) addr() string { return s.ln.Addr().String() }

func (s *fakeControlServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *fakeControlServer) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		s.got = append(s.got, line)
		s.mu.Unlock()
		reply := s.reply(line)
		if reply == "" {
			return
		}
		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}

func (s *fakeControlServer) commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}

func TestTorControllerAuthenticatesAndSendsCommands(t *testing.T) {
	server := newFakeControlServer(t, func(line string) string {
		switch {
		case strings.HasPrefix(line, "AUTHENTICATE"):
			return "250 OK\r\n"
		case line == "SETCONF ExitNodes={DE} StrictNodes=1":
			return "250 OK\r\n"
		case line == "SIGNAL NEWNYM":
			return "250 OK\r\n"
		default:
			return "510 Unrecognized command\r\n"
		}
	})

	lines, err := (torController{addr: server.addr()}).command(context.Background(),
		"SETCONF ExitNodes={DE} StrictNodes=1", "SIGNAL NEWNYM")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"250 OK", "250 OK"}) {
		t.Fatalf("lines = %v", lines)
	}
	want := []string{
		`AUTHENTICATE "nwverify"`,
		"SETCONF ExitNodes={DE} StrictNodes=1",
		"SIGNAL NEWNYM",
	}
	if got := server.commands(); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %v, want %v", got, want)
	}
}

func TestTorControllerWrongPasswordIsAnError(t *testing.T) {
	server := newFakeControlServer(t, func(string) string {
		return "515 Authentication failed\r\n"
	})
	_, err := (torController{addr: server.addr()}).command(context.Background(), "SIGNAL NEWNYM")
	if err == nil || !strings.Contains(err.Error(), "515") || !strings.Contains(err.Error(), "Authentication failed") {
		t.Fatalf("err = %v, want the 515 status line", err)
	}
}

func TestTorControllerNon2xxIsAnError(t *testing.T) {
	server := newFakeControlServer(t, func(line string) string {
		if strings.HasPrefix(line, "AUTHENTICATE") {
			return "250 OK\r\n"
		}
		return "552 Unrecognized configuration key\r\n"
	})
	_, err := (torController{addr: server.addr()}).command(context.Background(), "SETCONF ExitNodes={DE} StrictNodes=1")
	if err == nil || !strings.Contains(err.Error(), "552") || !strings.Contains(err.Error(), "Unrecognized configuration key") {
		t.Fatalf("err = %v, want the 552 status line", err)
	}
}

func TestTorControllerMultiLineAndDataReplies(t *testing.T) {
	server := newFakeControlServer(t, func(line string) string {
		switch {
		case strings.HasPrefix(line, "AUTHENTICATE"):
			return "250 OK\r\n"
		case line == "GETINFO multi":
			return "250-key=value\r\n250 OK\r\n"
		case line == "GETINFO data":
			return "250+key=\r\nvalue\r\n.\r\n250 OK\r\n"
		default:
			return "510 Unrecognized command\r\n"
		}
	})

	c := torController{addr: server.addr()}
	lines, err := c.command(context.Background(), "GETINFO multi")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"250-key=value", "250 OK"}) {
		t.Fatalf("multi lines = %v", lines)
	}

	lines, err = c.command(context.Background(), "GETINFO data")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"250+key=", "value", "250 OK"}) {
		t.Fatalf("data lines = %v", lines)
	}
}

func TestTorControllerPinExitTextAndValidation(t *testing.T) {
	server := newFakeControlServer(t, func(line string) string {
		if strings.HasPrefix(line, "AUTHENTICATE") {
			return "250 OK\r\n"
		}
		return "250 OK\r\n"
	})
	if err := (torController{addr: server.addr()}).pinExit(context.Background(), "de"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`AUTHENTICATE "nwverify"`,
		"SETCONF ExitNodes={DE} StrictNodes=1",
		"SIGNAL NEWNYM",
	}
	if got := server.commands(); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %v, want %v", got, want)
	}

	for _, bad := range []string{"usa", "1x", ""} {
		if err := (torController{addr: "127.0.0.1:1"}).pinExit(context.Background(), bad); err == nil {
			t.Fatalf("pinExit accepted %q", bad)
		}
	}
}

func TestTorControllerPinExitBracesAndRejectsInvalid(t *testing.T) {
	server := newFakeControlServer(t, func(line string) string {
		if strings.HasPrefix(line, "AUTHENTICATE") {
			return "250 OK\r\n"
		}
		return "250 OK\r\n"
	})

	if err := (torController{addr: server.addr()}).pinExit(context.Background(), "de"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cmd := range server.commands() {
		if !strings.Contains(cmd, "SETCONF ExitNodes=") {
			continue
		}
		found = true
		if cmd != "SETCONF ExitNodes={DE} StrictNodes=1" {
			t.Fatalf("pinExit sent %q, want the country in braces", cmd)
		}
	}
	if !found {
		t.Fatal("pinExit sent no SETCONF command")
	}

	for _, bad := range []string{"1X", "USA", "{DE}", "D E", ""} {
		before := len(server.commands())
		if err := (torController{addr: server.addr()}).pinExit(context.Background(), bad); err == nil {
			t.Fatalf("pinExit accepted %q", bad)
		}
		if after := len(server.commands()); after != before {
			t.Fatalf("pinExit sent a command for invalid code %q: %v", bad, server.commands()[before:])
		}
	}
}

type fakeRotorStep func(context.Context) (int, error)

func (f fakeRotorStep) Step(ctx context.Context) (int, error) { return f(ctx) }

func newRotorTestLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

func TestTorRotorPinsVerifiesEnsuresThenSteps(t *testing.T) {
	logger, _ := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []string
	current := ""
	calls := 0
	step := fakeRotorStep(func(context.Context) (int, error) {
		events = append(events, "step:"+current)
		if current != "DE" {
			t.Fatalf("step ran while %q was pinned", current)
		}
		calls++
		switch calls {
		case 1:
			return 3, nil
		case 2:
			return 0, nil
		default:
			t.Fatal("step ran again after a full pass ended the turn")
			return 0, nil
		}
	})

	pins := 0
	r := &torRotor{
		members: []torMember{{cc: "DE", id: "tor-de", step: step}},
		pin: func(_ context.Context, cc string) error {
			pins++
			if pins == 2 {
				cancel()
			}
			events = append(events, "pin:"+cc)
			current = cc
			return nil
		},
		verify: func(_ context.Context, cc string) error {
			events = append(events, "verify:"+cc)
			return nil
		},
		ensure: func(_ context.Context, id string) error {
			events = append(events, "ensure:"+id)
			return nil
		},
		notify: func() { events = append(events, "notify") },
		sleep:  func(context.Context, time.Duration) error { return nil },
		now:    time.Now,
		logger: logger,
	}
	r.Run(ctx)

	want := []string{"pin:DE", "verify:DE", "ensure:tor-de", "step:DE", "notify", "step:DE", "pin:DE"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if calls != 2 {
		t.Fatalf("step called %d times, want exactly one full pass", calls)
	}
}

func TestTorRotorSamplesCorridorsAfterVerificationBeforeStep(t *testing.T) {
	logger, _ := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []string
	current := ""
	step := fakeRotorStep(func(context.Context) (int, error) {
		events = append(events, "step:"+current)
		cancel()
		return 1, nil
	})

	r := &torRotor{
		members: []torMember{{cc: "ZA", id: "tor-za", step: step}},
		pin: func(_ context.Context, cc string) error {
			current = cc
			events = append(events, "pin:"+cc)
			return nil
		},
		verify: func(_ context.Context, cc string) error {
			events = append(events, "verify:"+cc)
			return nil
		},
		ensure: func(_ context.Context, id string) error {
			events = append(events, "ensure:"+id)
			return nil
		},
		corridors: func(_ context.Context, cc string) {
			events = append(events, "corridors:"+cc)
			if current != "ZA" {
				t.Fatalf("corridors ran while %q was pinned", current)
			}
		},
		sleep:  func(context.Context, time.Duration) error { return nil },
		now:    time.Now,
		logger: logger,
	}
	r.Run(ctx)

	want := []string{"pin:ZA", "verify:ZA", "ensure:tor-za", "corridors:ZA", "step:ZA"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

func TestTorRotorEnsuresOncePerIDAcrossCycles(t *testing.T) {
	logger, _ := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pins, verifies, ensures, steps := 0, 0, 0, 0
	step := fakeRotorStep(func(context.Context) (int, error) {
		steps++
		if steps >= 4 {
			cancel()
			return 0, nil
		}
		if steps%2 == 1 {
			return 1, nil
		}
		return 0, nil
	})

	r := &torRotor{
		members: []torMember{{cc: "DE", id: "tor-de", step: step}},
		pin: func(context.Context, string) error {
			pins++
			return nil
		},
		verify: func(context.Context, string) error {
			verifies++
			return nil
		},
		ensure: func(context.Context, string) error {
			ensures++
			return nil
		},
		sleep:  func(context.Context, time.Duration) error { return nil },
		now:    time.Now,
		logger: logger,
	}
	r.Run(ctx)

	if pins < 2 || verifies < 2 {
		t.Fatalf("pins=%d verifies=%d, want at least two cycles", pins, verifies)
	}
	if ensures != 1 {
		t.Fatalf("ensure called %d times, want once per id", ensures)
	}
}

func TestTorRotorSkipsFailingCountryAndKeepsGoing(t *testing.T) {
	logger, logs := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []string
	var sleeps []time.Duration
	current := ""
	makeStep := func(cc string) fakeRotorStep {
		return func(context.Context) (int, error) {
			events = append(events, "step:"+cc)
			if current != cc {
				t.Fatalf("step for %s ran while %q was pinned", cc, current)
			}
			cancel()
			return 0, nil
		}
	}

	r := &torRotor{
		members: []torMember{
			{cc: "DE", id: "tor-de", step: makeStep("DE")},
			{cc: "JP", id: "tor-jp", step: makeStep("JP")},
		},
		pin: func(_ context.Context, cc string) error {
			events = append(events, "pin:"+cc)
			current = cc
			return nil
		},
		verify: func(_ context.Context, cc string) error {
			events = append(events, "verify:"+cc)
			if cc == "DE" {
				return errors.New("no exit in that country")
			}
			return nil
		},
		ensure: func(_ context.Context, id string) error {
			events = append(events, "ensure:"+id)
			return nil
		},
		sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
		now:    time.Now,
		logger: logger,
	}
	r.Run(ctx)

	want := []string{"pin:DE", "verify:DE", "pin:JP", "verify:JP", "ensure:tor-jp", "step:JP"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if len(sleeps) == 0 || sleeps[0] != torRotateUnavailableGap {
		t.Fatalf("sleeps = %v, want the unavailable wait", sleeps)
	}
	text := logs.String()
	for _, want := range []string{"event=tor_exit_unavailable", "vantage=tor-de", "country=DE"} {
		if !strings.Contains(text, want) {
			t.Errorf("log missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "127.0.0.1") || strings.Contains(text, "9050") {
		t.Errorf("log leaked an address:\n%s", text)
	}
}

func TestTorRotorRetriesPinConnectionErrorThenUsesCountry(t *testing.T) {
	logger, _ := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []string
	var sleeps []time.Duration
	pins := 0
	r := &torRotor{
		members: []torMember{{
			cc: "DE", id: "tor-de",
			step: fakeRotorStep(func(context.Context) (int, error) {
				events = append(events, "step:DE")
				cancel()
				return 0, nil
			}),
		}},
		pin: func(_ context.Context, cc string) error {
			pins++
			events = append(events, "pin:"+cc)
			if pins < 3 {
				return &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
			}
			return nil
		},
		verify: func(_ context.Context, cc string) error {
			events = append(events, "verify:"+cc)
			return nil
		},
		ensure: func(_ context.Context, id string) error {
			events = append(events, "ensure:"+id)
			return nil
		},
		sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
		now:    time.Now,
		logger: logger,
	}
	r.Run(ctx)

	want := []string{"pin:DE", "pin:DE", "pin:DE", "verify:DE", "ensure:tor-de", "step:DE"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if len(sleeps) != 2 {
		t.Fatalf("sleeps = %v, want two retry waits", sleeps)
	}
	for _, d := range sleeps {
		if d != torRotatePinRetry {
			t.Fatalf("sleeps = %v, want each wait to be %v", sleeps, torRotatePinRetry)
		}
	}
}

func TestTorRotorNeverRegistersAFailingCountry(t *testing.T) {
	logger, logs := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ensures := 0
	r := &torRotor{
		members: []torMember{{
			cc: "DE", id: "tor-de",
			step: fakeRotorStep(func(context.Context) (int, error) {
				t.Fatal("step ran for a country that never verified")
				return 0, nil
			}),
		}},
		pin: func(context.Context, string) error { return nil },
		verify: func(context.Context, string) error {
			return errors.New("verification failed")
		},
		ensure: func(context.Context, string) error {
			ensures++
			return nil
		},
		sleep: func(context.Context, time.Duration) error {
			cancel()
			return nil
		},
		now:    time.Now,
		logger: logger,
	}
	r.Run(ctx)

	if ensures != 0 {
		t.Fatalf("ensure called %d times for an unverified country", ensures)
	}
	if !strings.Contains(logs.String(), "event=tor_exit_unavailable") {
		t.Fatalf("missing unavailable log:\n%s", logs.String())
	}
}

func TestTorRotorStepOnlyWhileThatCountryIsPinned(t *testing.T) {
	logger, _ := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	current := ""
	makeStep := func(cc string) fakeRotorStep {
		calls := 0
		return func(context.Context) (int, error) {
			if current != cc {
				t.Fatalf("step for %s ran while %q was pinned", cc, current)
			}
			calls++
			if calls%2 == 1 {
				return 2, nil
			}
			if cc == "JP" {
				cancel()
			}
			return 0, nil
		}
	}

	r := &torRotor{
		members: []torMember{
			{cc: "DE", id: "tor-de", step: makeStep("DE")},
			{cc: "JP", id: "tor-jp", step: makeStep("JP")},
		},
		pin: func(_ context.Context, cc string) error {
			current = cc
			return nil
		},
		verify: func(context.Context, string) error { return nil },
		ensure: func(context.Context, string) error { return nil },
		sleep:  func(context.Context, time.Duration) error { return nil },
		now:    time.Now,
		logger: logger,
	}
	r.Run(ctx)
}

func TestTorRotorContextCancelStopsRun(t *testing.T) {
	logger, _ := newRotorTestLogger()
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	done := make(chan struct{})

	r := &torRotor{
		members: []torMember{{
			cc: "DE", id: "tor-de",
			step: fakeRotorStep(func(context.Context) (int, error) { return 0, nil }),
		}},
		pin: func(ctx context.Context, _ string) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		},
		verify: func(context.Context, string) error { return nil },
		ensure: func(context.Context, string) error { return nil },
		now:    time.Now,
		logger: logger,
	}

	go func() {
		r.Run(ctx)
		close(done)
	}()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop after the context was cancelled")
	}
}

func TestNewTorAgentsRotationBuildsWithoutStartupVerification(t *testing.T) {
	clearTorRotationEnv(t)
	t.Setenv("NETWEATHER_TOR", "true")
	t.Setenv("NETWEATHER_TOR_EXIT_COUNTRIES", "de,jp")
	t.Setenv("NETWEATHER_TOR_SOCKS", "127.0.0.1:19050")
	t.Setenv("NETWEATHER_TOR_EXIT_SLOT", "1m")

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "rotation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	direct := []agent.Target{
		{ID: "a", Instrument: "http", Interval: time.Minute},
		{ID: "b", Instrument: "tcp", Interval: time.Minute},
	}
	lg := &logging.Logger{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	agents, budgets, specs, rotor, err := newTorAgents(ctx, st, direct, lg, "netweather/test")
	if err != nil {
		t.Fatal(err)
	}
	if rotor == nil {
		t.Fatal("rotation mode did not return a rotor")
	}
	if len(agents) != 2 || len(budgets) != 2 || len(specs) != 2 {
		t.Fatalf("agents=%d budgets=%d specs=%d", len(agents), len(budgets), len(specs))
	}
	if specs[0].ID != "tor-de" || specs[0].Country != "DE" || specs[1].ID != "tor-jp" || specs[1].Country != "JP" {
		t.Fatalf("specs = %+v", specs)
	}
	if specs[0].Socks != "127.0.0.1:19050" || specs[0].Control != "127.0.0.1:9051" {
		t.Fatalf("spec endpoints = %+v", specs[0])
	}
	exits, err := st.TorExits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 0 {
		t.Fatalf("rotation registered vantages at startup: %+v", exits)
	}
}
