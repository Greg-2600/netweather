package incidents_test

import (
	"context"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/incidents"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestEvaluateEdgeCases(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name       string
		observedAt time.Time
		intervalS  int
		hasObs     bool
		malformed  bool
		wantOpened bool
	}{
		{name: "no observations", intervalS: 300},
		{
			name: "malformed observations have no grouping values", observedAt: now,
			intervalS: 300, hasObs: true, malformed: true,
		},
		{name: "zero probe time is stale", intervalS: 300, hasObs: true},
		{
			name:       "freshness boundary is inclusive",
			observedAt: now.Add(-(10*time.Minute + 30*time.Second)),
			intervalS:  300, hasObs: true, wantOpened: true,
		},
		{
			name:       "one nanosecond past freshness boundary is stale",
			observedAt: now.Add(-(10*time.Minute + 30*time.Second + time.Nanosecond)),
			intervalS:  300, hasObs: true,
		},
		{
			name:       "non-positive interval uses default boundary",
			observedAt: now.Add(-(10*time.Minute + 30*time.Second)),
			intervalS:  -1, hasObs: true, wantOpened: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var obs []store.Observation
			if tc.malformed {
				obs = []store.Observation{{Failing: true, ASN: 0}}
			} else if tc.hasObs {
				obs = failures(5, 6, tc.observedAt)
				for i := range obs {
					obs[i].IntervalS = tc.intervalS
				}
			}

			sink := newSink()
			inc, opened, err := incidents.Evaluate(context.Background(), &fakeSource{obs: obs}, sink, "local", now)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if opened != tc.wantOpened {
				t.Fatalf("opened = %v, want %v", opened, tc.wantOpened)
			}
			if opened && inc.ID == "" {
				t.Fatal("opened incident has empty ID")
			}
			if !opened && len(sink.incidents) != 0 {
				t.Fatalf("stored %d incidents without opening one", len(sink.incidents))
			}
		})
	}
}

func TestReconcileKeepsIncidentWithNoObservations(t *testing.T) {
	t.Parallel()

	sink := newSink()
	sink.incidents = []store.Incident{{ID: "inc-1", Scope: "sector", ScopeValue: "airline"}}

	closed, err := incidents.Reconcile(context.Background(), &fakeSource{}, sink, "local",
		time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if closed != 0 || len(sink.closed) != 0 {
		t.Fatalf("closed = %d, ids = %v; want no closures while observations are absent", closed, sink.closed)
	}
}

func TestTimelineWithZeroValueIncident(t *testing.T) {
	t.Parallel()

	got := incidents.Timeline(store.Incident{})
	want := []incidents.Milestone{{
		At:    time.Time{},
		State: "open",
		Text:  "Incident opened",
	}}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("zero-value timeline = %+v, want %+v", got, want)
	}
}

func TestAffectedTargetsEdgeCases(t *testing.T) {
	t.Parallel()

	if got := incidents.AffectedTargets(context.Background(), nil, nil); len(got) != 0 {
		t.Fatalf("empty target ids returned %+v", got)
	}

	lastUp := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.FixedZone("offset", 2*60*60))
	src := board.NewMemory(
		board.Target{ID: "down-with-up", Name: "Down", Host: "down.example", State: board.StateDown, LastUp: lastUp},
		board.Target{ID: "down-never-up", Name: "Never", Host: "never.example", State: board.StateDown},
		board.Target{ID: "up", Name: "Up", Host: "up.example", State: board.StateUp, LastUp: lastUp},
	)
	got := incidents.AffectedTargets(context.Background(), src, []string{"down-with-up", "missing", "down-never-up", "up", "down-with-up"})
	if len(got) != 5 {
		t.Fatalf("affected targets = %d, want 5: %+v", len(got), got)
	}
	if got[0].ID != "down-with-up" || got[0].Label != "Down (down.example)" ||
		!got[0].ShowTimer || !got[0].LastUp.Equal(lastUp.UTC()) || got[0].LastUp.Location() != time.UTC {
		t.Errorf("down target with last-up data = %+v", got[0])
	}
	if got[1] != (incidents.AffectedTarget{ID: "missing", Label: "missing"}) {
		t.Errorf("missing target = %+v, want raw ID without timer", got[1])
	}
	if got[2].ID != "down-never-up" || !got[2].ShowTimer || !got[2].LastUp.IsZero() {
		t.Errorf("down target without last-up data = %+v", got[2])
	}
	if got[3].ID != "up" || got[3].ShowTimer || !got[3].LastUp.IsZero() {
		t.Errorf("up target = %+v, want no timer or last-up timestamp", got[3])
	}
	if got[4] != got[0] {
		t.Errorf("duplicate target changed order or value: got %+v, first %+v", got[4], got[0])
	}
}
