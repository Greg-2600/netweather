package incidents_test

import (
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/incidents"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestTimelineOrderAndWording(t *testing.T) {
	t.Parallel()

	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	closed := time.Date(2026, 11, 17, 14, 30, 0, 0, time.FixedZone("CET", 2*60*60))
	annotated := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)

	got := incidents.Timeline(store.Incident{
		OpenedAt: opened, ClosedAt: closed, AnnotatedAt: annotated,
		Annotation: "AWS us-east-1, confirmed",
	})
	if len(got) != 3 {
		t.Fatalf("milestones = %d, want 3", len(got))
	}
	want := []incidents.Milestone{
		{At: opened, State: "open", Text: "Incident opened"},
		{At: time.Date(2026, 11, 17, 12, 30, 0, 0, time.UTC), State: "closed", Text: "Incident closed"},
		{At: annotated, State: "annotation", Text: "Operator annotation recorded"},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("milestone %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestTimelineOmitsUnsetMilestones(t *testing.T) {
	t.Parallel()

	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	got := incidents.Timeline(store.Incident{OpenedAt: opened})
	if len(got) != 1 || got[0].State != "open" || got[0].Text != "Incident opened" {
		t.Fatalf("open-only timeline = %+v", got)
	}

	got = incidents.Timeline(store.Incident{
		OpenedAt: opened,
		ClosedAt: opened.Add(time.Hour),
	})
	if len(got) != 2 || got[0].State != "open" || got[1].State != "closed" {
		t.Fatalf("closed timeline = %+v", got)
	}
}
