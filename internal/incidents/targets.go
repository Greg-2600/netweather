package incidents

import (
	"context"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

// AffectedTarget is one target named by an incident, labelled through one
// point lookup. LastUp is set only when the target is currently down and a
// last-up instant is on record. ShowTimer reports whether the incident page
// renders a last-seen-up timer (true for any down target, including one with
// no up observation on record).
type AffectedTarget struct {
	ID        string
	Label     string
	LastUp    time.Time
	ShowTimer bool
}

// AffectedTargets resolves an incident's target ids in the reader's order. A
// target whose board row is missing or cannot be read keeps its raw id and has
// no timer. The page, CSV export, and API share this builder so they cannot
// disagree on labels or the last-seen-up instant.
func AffectedTargets(ctx context.Context, src board.Source, ids []string) []AffectedTarget {
	out := make([]AffectedTarget, 0, len(ids))
	for _, id := range ids {
		row := AffectedTarget{ID: id, Label: id}
		if t, ok, err := board.LookupTargetByID(ctx, src, id); err == nil && ok {
			row.Label = t.Name + " (" + t.Host + ")"
			if t.State == board.StateDown {
				row.ShowTimer = true
				if !t.LastUp.IsZero() {
					row.LastUp = t.LastUp.UTC()
				}
			}
		}
		out = append(out, row)
	}
	return out
}
