package preflight_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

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

func TestWriteReturnsAWriterError(t *testing.T) {
	t.Parallel()

	err := preflight.Write(failingWriter{}, []preflight.Report{{Target: "ok", Detail: "ok"}})
	if err == nil {
		t.Fatal("Write hid the writer error")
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
