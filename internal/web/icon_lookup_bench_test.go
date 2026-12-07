package web //nolint:testpackage // the benchmark drives the unexported icon handler directly

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

// snapshotOnlySource hides any optional lookup capability, so the benchmark can
// still measure the old full-fleet path after the lookup fast path lands.
type snapshotOnlySource struct {
	inner board.Source
}

func (s snapshotOnlySource) Snapshot(ctx context.Context) ([]board.Target, error) {
	return s.inner.Snapshot(ctx)
}

func iconBenchTargets(n int) []board.Target {
	out := make([]board.Target, n)
	for i := range out {
		out[i] = board.Target{
			ID:      fmt.Sprintf("target-%04d", i),
			Name:    fmt.Sprintf("Example Service %04d", i),
			Host:    fmt.Sprintf("service-%04d.example.com", i),
			Sector:  "cloud",
			Country: "US",
			State:   board.StateUp,
		}
	}
	return out
}

// BenchmarkTargetIcon measures one generated-icon request against a fleet large
// enough that the per-request read model is visible. The snapshot case is the
// old behaviour; the lookup case is the point read /icon and /logo now use.
func BenchmarkTargetIcon(b *testing.B) {
	const fleet = 1000
	targets := iconBenchTargets(fleet)
	mem := board.NewMemory(targets...)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	cases := []struct {
		name string
		src  board.Source
	}{
		{name: "snapshot", src: snapshotOnlySource{inner: mem}},
		{name: "lookup", src: mem},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			s := &server{deps: Deps{Source: tc.src, Logger: logger}}
			req := httptest.NewRequest(http.MethodGet, "/icon/target-0500.svg", nil)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rec := httptest.NewRecorder()
				s.handleIcon(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("status = %d, want 200", rec.Code)
				}
			}
		})
	}
}
