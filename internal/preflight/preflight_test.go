package preflight_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/fakeinternet"
	"github.com/Greg-2600/netweather/internal/preflight"
	"github.com/Greg-2600/netweather/internal/probe"
)

func TestInstrumentsCheckAcceptsAnExpectedHTTPStatus(t *testing.T) {
	t.Parallel()

	inet := startInternet(t)
	checker := preflight.New(agent.Instruments{HTTP: probe.NewHTTPWithTransport(inet.Transport())})

	target := agent.Target{ID: "ok", Instrument: "http", URL: "https://ok.test/"}
	if err := checker.Check(context.Background(), target); err != nil {
		t.Fatalf("ok.test failed: %v", err)
	}
}

func TestInstrumentsCheckRejectsAnUnexpectedHTTPStatus(t *testing.T) {
	t.Parallel()

	inet := startInternet(t)
	checker := preflight.New(agent.Instruments{HTTP: probe.NewHTTPWithTransport(inet.Transport())})

	target := agent.Target{ID: "failing", Instrument: "http", URL: "https://failing.test/"}
	err := checker.Check(context.Background(), target)
	if err == nil || !strings.Contains(err.Error(), "unexpected HTTP status 503") {
		t.Fatalf("error = %v, want an unexpected-status failure", err)
	}
}

func TestInstrumentsCheckRejectsATransportFailure(t *testing.T) {
	t.Parallel()

	inet := startInternet(t)
	checker := preflight.New(agent.Instruments{HTTP: probe.NewHTTPWithTransport(inet.Transport())})

	target := agent.Target{ID: "missing", Instrument: "http", URL: "https://missing.test/"}
	if err := checker.Check(context.Background(), target); err == nil {
		t.Fatal("a host with no fake scenario passed")
	}
}

func TestInstrumentsCheckRejectsABrokenTLSHandshake(t *testing.T) {
	t.Parallel()

	inet := startInternet(t)
	checker := preflight.New(agent.Instruments{
		TLS: &probe.TLS{Dial: inet.DialContext, Config: inet.TLSConfig()},
	})

	target := agent.Target{ID: "expired", Instrument: "tls", Address: "expired.test:443"}
	err := checker.Check(context.Background(), target)
	if err == nil || !strings.Contains(err.Error(), "tls_cert_expired") {
		t.Fatalf("error = %v, want the expired-certificate class", err)
	}
}

func TestCheckAllReportsFailuresInOrder(t *testing.T) {
	t.Parallel()

	var seen []string
	checker := checkerFunc(func(ctx context.Context, target agent.Target) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("check did not receive a deadline")
		}
		seen = append(seen, target.ID)
		if target.ID == "bad" {
			return errors.New("bad status")
		}
		return nil
	})

	reports := preflight.CheckAll(context.Background(), []agent.Target{
		{ID: "ok"},
		{ID: "bad"},
	}, checker, 0)

	if strings.Join(seen, ",") != "ok,bad" {
		t.Fatalf("checked %v", seen)
	}
	if len(reports) != 2 || reports[0].Err != nil || reports[1].Err == nil {
		t.Fatalf("reports = %+v", reports)
	}
	if !preflight.Failed(reports) {
		t.Fatal("Failed did not report the bad target")
	}

	var out bytes.Buffer
	if err := preflight.Write(&out, reports); err != nil {
		t.Fatalf("Write: %v", err)
	}
	for _, want := range []string{"TARGET", "STATUS", "DETAIL", "ok", "bad", "fail", "bad status"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestFailedIgnoresPassingReports(t *testing.T) {
	t.Parallel()

	if preflight.Failed([]preflight.Report{{Target: "ok", Detail: "ok"}}) {
		t.Fatal("a passing report was treated as a failure")
	}
}

func TestInstrumentsCheckRejectsAnHTTPResponseWithoutStatus(t *testing.T) {
	t.Parallel()

	checker := preflight.New(agent.Instruments{HTTP: probe.NewHTTPWithTransport(statuslessTransport{})})

	target := agent.Target{ID: "statusless", Instrument: "http", URL: "https://statusless.test/"}
	err := checker.Check(context.Background(), target)
	if err == nil || err.Error() != "no HTTP status" {
		t.Fatalf("error = %v, want no HTTP status", err)
	}
}

func TestInstrumentsCheckReturnsAnUnclassifiedTransportError(t *testing.T) {
	t.Parallel()

	checker := preflight.New(agent.Instruments{})

	target := agent.Target{ID: "no-tls", Instrument: "tls", Address: "missing.test:443"}
	err := checker.Check(context.Background(), target)
	if err == nil || !strings.Contains(err.Error(), "tls instrument not configured") {
		t.Fatalf("error = %v, want the unconfigured instrument error", err)
	}
}

func TestInstrumentsCheckReportsAClassOnlyFailure(t *testing.T) {
	t.Parallel()

	// ICMP partial loss reports a class with no underlying error. Preflight
	// must still fail the target and name the class.
	ping := &probe.ICMP{
		Count:   2,
		Timeout: 50 * time.Millisecond,
		Open: func() (probe.EchoTransport, error) {
			return &partialEcho{reply: map[int]bool{1: true}}, nil
		},
		Resolve: func(context.Context, string) (netip.Addr, error) {
			return netip.MustParseAddr("192.0.2.9"), nil
		},
	}
	checker := preflight.New(agent.Instruments{ICMP: ping})

	target := agent.Target{ID: "lossy", Instrument: "icmp", Address: "anchor.example"}
	err := checker.Check(context.Background(), target)
	if err == nil || err.Error() != "icmp_loss_partial" {
		t.Fatalf("error = %v, want icmp_loss_partial", err)
	}
}

func TestWriteReturnsAWriterError(t *testing.T) {
	t.Parallel()

	err := preflight.Write(failingWriter{}, []preflight.Report{{Target: "ok", Detail: "ok"}})
	if err == nil {
		t.Fatal("Write hid the writer error")
	}
}

func TestWriteReturnsAWriterErrorFromAFlushedRow(t *testing.T) {
	t.Parallel()

	// A formfeed makes tabwriter flush the row immediately, so the writer error
	// surfaces from the row write rather than the final Flush.
	err := preflight.Write(failingWriter{}, []preflight.Report{{Target: "ok\f"}})
	if err == nil {
		t.Fatal("Write hid the row writer error")
	}
}

func TestWriteUsesAPlaceholderForAnEmptyDetail(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := preflight.Write(&out, []preflight.Report{{Target: "ok"}}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("output lines = %q", lines)
	}
	fields := strings.Fields(lines[1])
	if len(fields) != 3 || fields[2] != "-" {
		t.Fatalf("row = %q, want an empty-detail placeholder", lines[1])
	}
}

type checkerFunc func(context.Context, agent.Target) error

func (f checkerFunc) Check(ctx context.Context, target agent.Target) error {
	return f(ctx, target)
}

type statuslessTransport struct{}

func (statuslessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: 0,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("")),
		Request:    req,
	}, nil
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

// partialEcho answers only the sequence numbers in reply.
type partialEcho struct {
	reply map[int]bool
	seq   int
}

func (e *partialEcho) SendEcho(_ netip.Addr, _, seq int) error {
	e.seq = seq
	return nil
}

func (e *partialEcho) Recv(time.Time) (netip.Addr, probe.TraceMessage, error) {
	if !e.reply[e.seq] {
		return netip.Addr{}, probe.TraceMessage{}, errors.New("timeout")
	}
	return netip.MustParseAddr("192.0.2.9"), probe.TraceMessage{Kind: "echo_reply", Seq: e.seq}, nil
}

func (e *partialEcho) Close() error {
	return nil
}

func startInternet(t *testing.T) *fakeinternet.Internet {
	t.Helper()

	scenarios, err := fakeinternet.LoadScenarios("../../testdata/internet/scenarios.yaml")
	if err != nil {
		t.Fatalf("load scenarios: %v", err)
	}
	inet, err := fakeinternet.Start(scenarios)
	if err != nil {
		t.Fatalf("start fake internet: %v", err)
	}
	t.Cleanup(func() { _ = inet.Close() })
	return inet
}
