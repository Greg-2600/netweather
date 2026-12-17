package incidents

import (
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// Milestone is one point on an incident's public timeline: opened, closed, or
// the time an operator annotation was recorded. The page, CSV export, and API
// share this builder so they cannot drift on order or wording.
type Milestone struct {
	At    time.Time
	State string
	Text  string
}

// Timeline returns an incident's milestones in page order: opened first, then
// closed when present, then the annotation milestone when one is recorded.
// Annotation text stays on the incident itself rather than becoming a
// milestone sentence.
func Timeline(inc store.Incident) []Milestone {
	out := []Milestone{{
		At:    inc.OpenedAt.UTC(),
		State: "open",
		Text:  "Incident opened",
	}}
	if !inc.ClosedAt.IsZero() {
		out = append(out, Milestone{
			At:    inc.ClosedAt.UTC(),
			State: "closed",
			Text:  "Incident closed",
		})
	}
	if !inc.AnnotatedAt.IsZero() {
		out = append(out, Milestone{
			At:    inc.AnnotatedAt.UTC(),
			State: "annotation",
			Text:  "Operator annotation recorded",
		})
	}
	return out
}
