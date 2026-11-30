package doctor_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Greg-2600/netweather/internal/doctor"
)

func TestRunnerUsesWallClockWhenNowUnset(t *testing.T) {
	t.Parallel()

	runner := &doctor.Runner{
		Checks: []doctor.Check{{
			Name: "clock",
			Run: func(context.Context) (string, error) {
				return "ok", nil
			},
		}},
	}

	results := runner.Run(context.Background())
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}
	if results[0].Dur < 0 {
		t.Fatalf("duration = %v, want non-negative", results[0].Dur)
	}
}

func TestWriteReturnsRowWriteError(t *testing.T) {
	t.Parallel()

	results := []doctor.Result{{
		Name:   "disk",
		Status: doctor.OK,
		Detail: "\n",
	}}
	if err := doctor.Write(failingWriter{}, results); !errors.Is(err, errWrite) {
		t.Fatalf("Write error = %v, want %v", err, errWrite)
	}
}

type failingWriter struct{}

var errWrite = errors.New("write failed")

func (failingWriter) Write([]byte) (int, error) {
	return 0, errWrite
}
