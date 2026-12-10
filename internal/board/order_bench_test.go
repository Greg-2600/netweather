package board_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

func orderBenchTargets(n int) []board.Target {
	states := []board.State{
		board.StateUp, board.StateUp, board.StateUp, board.StateDown,
		board.StateDegraded, board.StateBlocked, board.StateUnknown,
	}
	out := make([]board.Target, n)
	for i := range out {
		out[i] = board.Target{
			ID:    fmt.Sprintf("target-%04d", i),
			Name:  fmt.Sprintf("Example Service %04d", i),
			Host:  fmt.Sprintf("service-%04d.example.com", i),
			State: states[i%len(states)],
			Since: time.Now().Add(-time.Duration(i) * time.Minute),
		}
	}
	return out
}

// BenchmarkOrder measures the old shape of a board render: copy the whole
// fleet, then sort the copies by severity, name and host.
func BenchmarkOrder(b *testing.B) {
	targets := orderBenchTargets(1000)
	b.ReportAllocs()
	for range b.N {
		_ = board.Order(targets)
	}
}

// BenchmarkOrderIndexes measures ordering the same fleet through indexes into
// the one snapshot the render already holds. Only the int slice moves.
func BenchmarkOrderIndexes(b *testing.B) {
	targets := orderBenchTargets(1000)
	indexes := make([]int, len(targets))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for i := range indexes {
			indexes[i] = i
		}
		board.OrderIndexes(targets, indexes)
	}
}
