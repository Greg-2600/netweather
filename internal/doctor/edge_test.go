package doctor_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/doctor"
)

// A check may fail while still knowing something useful: the ntp check reports
// the measured offset alongside its error. The check's own detail must win;
// only an empty detail falls back to the error text.
func TestRunKeepsDetailWhenCheckFailsWithDetail(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("clock offset beyond 2s")
	runner := &doctor.Runner{Checks: []doctor.Check{
		{Name: "ntp (optional)", Run: func(context.Context) (string, error) {
			return "offset 3s, stratum 2", sentinel
		}},
		{Name: "resolver", Fatal: true, Run: func(context.Context) (string, error) {
			return "no answer from 1.1.1.1", sentinel
		}},
	}}

	results := runner.Run(context.Background())
	if results[0].Status != doctor.WARN || results[0].Detail != "offset 3s, stratum 2" {
		t.Fatalf("warn result = %+v, want warn with the check's own detail", results[0])
	}
	if results[1].Status != doctor.FAIL || results[1].Detail != "no answer from 1.1.1.1" {
		t.Fatalf("fail result = %+v, want fail with the check's own detail", results[1])
	}
}

// Checks observe the caller's context, so a canceled run surfaces as the
// check's error instead of being swallowed by the runner.
func TestRunPropagatesCanceledContextToChecks(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var seen error
	runner := &doctor.Runner{Checks: []doctor.Check{{
		Name: "resolver",
		Run: func(ctx context.Context) (string, error) {
			seen = ctx.Err()
			return "", ctx.Err()
		},
	}}}

	results := runner.Run(ctx)
	if !errors.Is(seen, context.Canceled) {
		t.Fatalf("check observed %v, want context.Canceled", seen)
	}
	if results[0].Status != doctor.WARN || results[0].Detail != context.Canceled.Error() {
		t.Fatalf("result = %+v, want warn with the context error as detail", results[0])
	}
}

func TestRunWithNoChecksReturnsNoResults(t *testing.T) {
	t.Parallel()

	results := (&doctor.Runner{}).Run(context.Background())
	if len(results) != 0 {
		t.Fatalf("results = %d, want 0", len(results))
	}
}

// An unnamed check is malformed input, but it still runs and reports.
func TestRunPreservesEmptyCheckName(t *testing.T) {
	t.Parallel()

	runner := &doctor.Runner{Checks: []doctor.Check{{
		Run: func(context.Context) (string, error) { return "ok", nil },
	}}}

	results := runner.Run(context.Background())
	if results[0].Name != "" || results[0].Status != doctor.OK {
		t.Fatalf("result = %+v, want an ok result with an empty name", results[0])
	}
}

func TestFailedWithNoResultsIsHealthy(t *testing.T) {
	t.Parallel()

	if doctor.Failed(nil) {
		t.Fatal("nil results reported a failure")
	}
	if doctor.Failed([]doctor.Result{}) {
		t.Fatal("empty results reported a failure")
	}
}

// The fatal flag alone does not make a host unusable: only a FAIL status does.
func TestFailedIgnoresFatalFlagWhenStatusOK(t *testing.T) {
	t.Parallel()

	results := []doctor.Result{{Name: "data dir", Fatal: true, Status: doctor.OK}}
	if doctor.Failed(results) {
		t.Fatalf("fatal flag was treated as a failure: %+v", results[0])
	}
}

// A status the doctor does not know yet (forward compatibility) must not trip
// the fatal-failure report: only FAIL does.
func TestFailedTreatsUnknownStatusAsHealthy(t *testing.T) {
	t.Parallel()

	results := []doctor.Result{{Name: "ntp", Status: doctor.Status("degraded")}}
	if doctor.Failed(results) {
		t.Fatalf("unknown status was treated as a failure: %+v", results[0])
	}
}

func TestWriteWithNoResultsWritesHeaderOnly(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := doctor.Write(&out, nil); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "CHECK  STATUS  DETAIL" {
		t.Fatalf("output = %q, want the header row only", got)
	}
}

// A result carrying a status the table does not know is rendered verbatim
// rather than dropped, so a future status stays visible in the output.
func TestWriteRendersUnknownStatusVerbatim(t *testing.T) {
	t.Parallel()

	results := []doctor.Result{{Name: "ntp", Status: doctor.Status("degraded"), Detail: "offset 3s"}}

	var out bytes.Buffer
	if err := doctor.Write(&out, results); err != nil {
		t.Fatalf("Write: %v", err)
	}
	for _, want := range []string{"ntp", "degraded", "offset 3s"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
}
