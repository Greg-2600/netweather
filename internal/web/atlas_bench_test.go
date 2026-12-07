package web //nolint:testpackage // the benchmark drives the unexported atlas builder directly

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

type countingAtlasSource struct {
	inner board.Source
	calls int
}

func (s *countingAtlasSource) Snapshot(ctx context.Context) ([]board.Target, error) {
	s.calls++
	return s.inner.Snapshot(ctx)
}

func atlasBenchTargets(n int) []board.Target {
	states := []board.State{
		board.StateUp, board.StateUp, board.StateUp, board.StateDown,
		board.StateDegraded, board.StateBlocked, board.StateUnknown,
	}
	out := make([]board.Target, n)
	for i := range out {
		out[i] = board.Target{
			ID:      fmt.Sprintf("target-%04d", i),
			Name:    fmt.Sprintf("Example Service %04d", i),
			Host:    fmt.Sprintf("service-%04d.example.com", i),
			Sector:  fmt.Sprintf("sector/%d", i%12),
			Country: fmt.Sprintf("%c%c", 'A'+rune(i%26), 'A'+rune((i/26)%26)),
			State:   states[i%len(states)],
			Since:   time.Now().Add(-time.Duration(i) * time.Minute),
		}
	}
	return out
}

// BenchmarkAtlasView measures one /atlas read model over a fleet large enough
// for the per-request copy cost to show. All sections must share one snapshot:
// the count check fails the benchmark if the render regresses to re-reading the
// fleet per section.
func BenchmarkAtlasView(b *testing.B) {
	const fleet = 1000
	mem := board.NewMemory(atlasBenchTargets(fleet)...)
	src := &countingAtlasSource{inner: mem}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &server{deps: Deps{Source: src, Logger: logger}, now: time.Now}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.buildAtlasView(context.Background(), boardParams{
			Group:   "sector",
			Density: densityComfortable,
		}); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if src.calls != b.N {
		b.Fatalf("Atlas render read the fleet %d times for %d renders, want one per render", src.calls, b.N)
	}
}
