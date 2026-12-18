package board

import "context"

// LookupTargetByID reads one target by id from src. A Source that implements
// Lookup answers with a point read; older or test sources fall back to a full
// snapshot. A nil source reports no target.
func LookupTargetByID(ctx context.Context, src Source, id string) (Target, bool, error) {
	if src == nil {
		return Target{}, false, nil
	}
	if lookup, ok := src.(Lookup); ok {
		return lookup.LookupTarget(ctx, id)
	}
	targets, err := src.Snapshot(ctx)
	if err != nil {
		return Target{}, false, err
	}
	for _, t := range targets {
		if t.ID == id {
			return t, true, nil
		}
	}
	return Target{}, false, nil
}
