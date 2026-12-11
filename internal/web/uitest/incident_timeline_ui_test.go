//go:build uitest

package uitest_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/web"
	"github.com/mxschmitt/playwright-go"
)

type uiIncidents struct {
	items []store.Incident
}

func (f *uiIncidents) Incidents(context.Context, bool, int) ([]store.Incident, error) {
	return f.items, nil
}

func (f *uiIncidents) IncidentByID(_ context.Context, id string) (store.Incident, []store.Attribution, []string, error) {
	for _, inc := range f.items {
		if inc.ID == id {
			return inc, nil, nil, nil
		}
	}
	return store.Incident{}, nil, nil, sql.ErrNoRows
}

type uiMaintenance struct {
	rows []store.MaintenanceWindow
}

func (f *uiMaintenance) MaintenanceWindows(context.Context, int) ([]store.MaintenanceWindow, error) {
	return f.rows, nil
}

// TestAtlasClosedIncidentsStayVisible walks the page a browser actually
// renders. /incidents redirects here, so a resolved outage and the feed links
// have to be on this panel, and opening one has to show its timeline.
func TestAtlasClosedIncidentsStayVisible(t *testing.T) {
	t.Parallel()

	opened := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	h := newHarnessWithDeps(t, fixture(), func(d *web.Deps) {
		d.Incidents = &uiIncidents{items: []store.Incident{
			{
				ID: "inc-open", OpenedAt: opened, Scope: "sector", ScopeValue: "airline",
				Headline: "Airline targets failing", Confidence: "high",
			},
			{
				ID: "inc-closed", OpenedAt: opened.Add(-time.Hour), ClosedAt: opened.Add(time.Hour),
				Scope: "cdn", ScopeValue: "akamai", Headline: "Akamai targets failing",
				Confidence: "medium", ClosedReason: "cluster cleared",
			},
		}}
		d.Maintenance = &uiMaintenance{rows: []store.MaintenanceWindow{{
			ID: 1, Components: "dns", Reason: "switch upgrade",
			StartsAt: opened, EndsAt: opened.Add(2 * time.Hour),
		}}}
	})
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	closed := h.page.Locator(`[data-testid="atlas-closed-incident"]`)
	if err := expect.Locator(closed).ToBeVisible(); err != nil {
		t.Fatalf("closed incident: %v", err)
	}
	if err := expect.Locator(closed).ToContainText("Akamai targets failing"); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(closed).ToContainText("cluster cleared"); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-incident"]`)).ToContainText("Airline targets failing"); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="incident-feed-link"]`)).ToHaveAttribute("href", "/incidents.atom"); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="maintenance-calendar-link"]`)).ToHaveAttribute("href", "/maintenance.ics"); err != nil {
		t.Fatal(err)
	}

	if err := closed.Locator("a").Click(); err != nil {
		t.Fatal(err)
	}
	dialog := h.page.Locator(`[data-testid="atlas-detail"]`)
	if err := expect.Locator(dialog).ToBeVisible(); err != nil {
		t.Fatalf("closed incident did not open in the detail panel: %v", err)
	}
	if err := expect.Locator(dialog).ToContainText("Incident closed"); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(dialog).ToContainText("cluster cleared"); err != nil {
		t.Fatal(err)
	}
	if err := h.page.Locator(`[data-testid="atlas-detail-close"]`).Click(); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(dialog).ToBeHidden(); err != nil {
		t.Fatal(err)
	}

	feed, err := h.page.Evaluate(`async () => {
		const res = await fetch("/incidents.atom", { credentials: "same-origin" });
		return { status: res.status, type: res.headers.get("content-type") || "", text: await res.text() };
	}`)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := feed.(map[string]any)
	if !ok {
		t.Fatalf("feed evaluation returned %T", feed)
	}
	if status, ok := toFloat(got["status"]); !ok || status != 200 {
		t.Fatalf("atom status = %v (%T)", got["status"], got["status"])
	}
	typ, _ := got["type"].(string)
	text, _ := got["text"].(string)
	if !strings.Contains(typ, "application/atom+xml") {
		t.Fatalf("atom content-type = %q", typ)
	}
	if !strings.Contains(text, "Akamai targets failing") {
		t.Fatalf("atom feed missing the closed incident: %s", text)
	}

	if err := h.page.SetViewportSize(390, 800); err != nil {
		t.Fatal(err)
	}
	box, err := h.page.Locator(`[data-testid="atlas-incident-feeds"]`).Evaluate(`el => {
		const r = el.getBoundingClientRect();
		return { right: r.right, width: r.width, inner: window.innerWidth };
	}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	metrics, ok := box.(map[string]any)
	if !ok {
		t.Fatalf("viewport metrics returned %T", box)
	}
	right, rightOK := toFloat(metrics["right"])
	inner, innerOK := toFloat(metrics["inner"])
	if !rightOK || !innerOK || inner == 0 || right > inner+1 {
		t.Fatalf("feed links overflow the phone viewport: %+v", metrics)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-closed-incident"]`)).ToBeVisible(); err != nil {
		t.Fatalf("closed incident hidden on a phone: %v", err)
	}
}
