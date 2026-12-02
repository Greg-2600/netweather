package agent

import (
	"log/slog"
	"sync"
	"time"
)

// MonitorPathCacheTTL bounds how often the reference guard reads the store.
// The resolve self check runs on the maintenance cadence, so only the store
// query needs a short cache between probes.
const MonitorPathCacheTTL = 30 * time.Second

// MonitorPathGate combines the two ways the direct path can be known to be
// failing: the resolve self check and the reference guard. It caches the store
// backed guard and logs one transition event so an operator can see why the
// board turned unmeasurable.
type MonitorPathGate struct {
	// Resolve reports whether the resolve self check is failing. It is evaluated
	// on every call because it only reads the in-memory health gate.
	Resolve func() bool
	// Reference reports whether the reference guard says the direct vantage is
	// failing while Tor is alive. It reads the store, so a result is cached for
	// MonitorPathCacheTTL.
	Reference func() bool
	// Now is injectable for tests. Nil uses time.Now.
	Now    func() time.Time
	Logger *slog.Logger

	mu          sync.Mutex
	checked     time.Time
	reference   bool
	lastBlocked bool
	lastReason  string
}

// Blocked reports whether the monitor path is failing. A nil callback is not
// evidence of failure, and a reference read failure is represented by the
// callback returning false, which keeps this gate failing open.
func (g *MonitorPathGate) Blocked() bool {
	now := time.Now
	if g.Now != nil {
		now = g.Now
	}
	at := now()

	resolve := g.Resolve != nil && g.Resolve()

	g.mu.Lock()
	if g.checked.IsZero() || at.Sub(g.checked) >= MonitorPathCacheTTL {
		if g.Reference != nil {
			g.reference = g.Reference()
		} else {
			g.reference = false
		}
		g.checked = at
	}
	reference := g.reference
	blocked := resolve || reference
	previous := g.lastBlocked
	previousReason := g.lastReason
	reason := monitorPathReason(resolve, reference)
	if blocked {
		g.lastReason = reason
	}
	g.lastBlocked = blocked
	g.mu.Unlock()

	if blocked != previous && g.Logger != nil {
		if blocked {
			g.Logger.Warn("monitor path is failing",
				"event", "monitor_path_blocked",
				"component", "agent",
				"reason", reason)
		} else {
			g.Logger.Warn("monitor path recovered",
				"event", "monitor_path_recovered",
				"component", "agent",
				"reason", previousReason)
		}
	}
	return blocked
}

func monitorPathReason(resolve, reference bool) string {
	switch {
	case resolve && reference:
		return "resolve check and reference guard"
	case resolve:
		return "resolve check"
	case reference:
		return "reference guard"
	default:
		return ""
	}
}
