package web //nolint:testpackage // white-box tests pin which closed incidents the Atlas panel keeps

import "testing"

func TestRecentClosedIncidentsOrdersAndCaps(t *testing.T) {
	t.Parallel()

	rows := []incidentRow{
		{ID: "open", Open: true, ClosedAt: "2026-11-17 18:00", Headline: "still open"},
		{ID: "blank", ClosedAt: "", Headline: "no close time"},
		{ID: "c-drop", ClosedAt: "2026-11-17 13:00", Headline: "dropped"},
		{ID: "c-tie-a", ClosedAt: "2026-11-17 16:00", Headline: "tie a"},
		{ID: "c-new", ClosedAt: "2026-11-17 17:00", ClosedReason: "cluster cleared", Headline: "newest"},
		{ID: "c-old", ClosedAt: "2026-11-17 14:00", Headline: "older"},
		{ID: "c-mid", ClosedAt: "2026-11-17 15:00", Headline: "middle"},
		{ID: "c-tie-b", ClosedAt: "2026-11-17 16:00", Headline: "tie b"},
	}

	shown, truncated := recentClosedIncidents(rows, recentClosedLimit)
	if !truncated {
		t.Fatal("six closed rows should truncate at five")
	}
	want := []string{"c-new", "c-tie-b", "c-tie-a", "c-mid", "c-old"}
	if len(shown) != len(want) {
		t.Fatalf("shown = %d, want %d", len(shown), len(want))
	}
	for i, id := range want {
		if shown[i].ID != id {
			t.Fatalf("shown[%d] = %s, want %s", i, shown[i].ID, id)
		}
	}
	if shown[0].ClosedReason != "cluster cleared" {
		t.Fatalf("newest reason = %q", shown[0].ClosedReason)
	}

	all, truncated := recentClosedIncidents(rows, len(rows))
	if truncated || len(all) != 6 {
		t.Fatalf("uncapped closed = %d truncated=%v, want 6 and false", len(all), truncated)
	}
	if all[len(all)-1].ID != "c-drop" {
		t.Fatalf("oldest closed = %s, want c-drop", all[len(all)-1].ID)
	}

	for _, limit := range []int{0, -1} {
		shown, truncated = recentClosedIncidents(rows, limit)
		if shown != nil || truncated {
			t.Fatalf("limit %d = %v truncated=%v, want nil and false", limit, shown, truncated)
		}
	}

	shown, truncated = recentClosedIncidents(nil, recentClosedLimit)
	if shown != nil || truncated {
		t.Fatalf("empty = %v truncated=%v", shown, truncated)
	}
}
