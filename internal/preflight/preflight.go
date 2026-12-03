// Package preflight sanity-checks a target before it is added to the fleet.
//
// It runs the same instruments the monitor uses, but it never records a state:
// a failed check is a configuration mistake to fix, not an outage to report.
package preflight

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
)

// DefaultTimeout bounds one target's check. A slow target is still worth
// reporting, but a sanity check must not stall the whole seed.
const DefaultTimeout = 15 * time.Second

// Checker runs one target and returns a configuration error when it does not
// answer as configured.
type Checker interface {
	Check(ctx context.Context, t agent.Target) error
}

// Instruments is a Checker backed by the production instruments.
type Instruments struct {
	Run agent.Instruments
}

// New returns a Checker over the given instruments.
func New(run agent.Instruments) *Instruments {
	return &Instruments{Run: run}
}

// Check probes one target. For HTTP it also verifies the expected status; for
// every other instrument a transport failure is the failure.
func (c *Instruments) Check(ctx context.Context, t agent.Target) error {
	r := c.Run.Run(ctx, t)
	if r.Failed() {
		return probeFailure(r.ErrorClass, r.Err)
	}
	if t.Instrument == "http" || t.Instrument == "" {
		if r.Status == 0 {
			return errors.New("no HTTP status")
		}
		if !t.Expect.StatusAllowed(r.Status) {
			return fmt.Errorf("unexpected HTTP status %d", r.Status)
		}
	}
	return nil
}

func probeFailure(class string, err error) error {
	if err == nil {
		return errors.New(class)
	}
	if class == "" {
		return err
	}
	return fmt.Errorf("%s: %w", class, err)
}

// Report is one target's outcome.
type Report struct {
	Target string
	Detail string
	Err    error
}

// CheckAll checks each target with its own timeout, so one slow host cannot
// consume the whole run. The results are in the same order as the input.
func CheckAll(ctx context.Context, targets []agent.Target, checker Checker, timeout time.Duration) []Report {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	reports := make([]Report, 0, len(targets))
	for _, t := range targets {
		checkCtx, cancel := context.WithTimeout(ctx, timeout)
		err := checker.Check(checkCtx, t)
		cancel()

		detail := "ok"
		if err != nil {
			detail = err.Error()
		}
		reports = append(reports, Report{Target: t.ID, Detail: detail, Err: err})
	}
	return reports
}

// Failed reports whether any target failed the check.
func Failed(reports []Report) bool {
	for _, r := range reports {
		if r.Err != nil {
			return true
		}
	}
	return false
}

// Write renders the report as a table. The status is text as well as a column,
// so the output is readable in a log and with NO_COLOR.
func Write(out io.Writer, reports []Report) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(w, "TARGET\tSTATUS\tDETAIL"); err != nil {
		return err
	}
	for _, r := range reports {
		status := "ok"
		if r.Err != nil {
			status = "fail"
		}
		detail := r.Detail
		if detail == "" {
			detail = "-"
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\n", r.Target, status, detail); err != nil {
			return err
		}
	}
	return w.Flush()
}
