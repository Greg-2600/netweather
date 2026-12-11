package web_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/web"
)

// fakeScopeBaselines is the hour-of-week count the board reads once per page.
// scopes records every call so a lens that is not a baseline can be shown to
// stay quiet.
type fakeScopeBaselines struct {
	counts map[string]int
	scopes []string
	err    error
}

func (f *fakeScopeBaselines) ScopeBaselineCounts(_ context.Context, scope string, _ time.Time) (map[string]int, error) {
	f.scopes = append(f.scopes, scope)
	if f.err != nil {
		return nil, f.err
	}
	return f.counts, nil
}

func newServerWithScopeBaselines(t *testing.T, m *board.Memory, baselines web.ScopeBaselineReader) *httptest.Server {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:         m,
		Watcher:        m,
		ScopeBaselines: baselines,
		Token:          testToken,
		Version:        "test",
		StartedAt:      time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func learningBoard() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "a", Name: "Young", Host: "young.example", Sector: "airline", Country: "US", State: board.StateUp},
		board.Target{ID: "b", Name: "Mature", Host: "mature.example", Sector: "cloud", Country: "DE", State: board.StateUp},
		board.Target{ID: "c", Name: "New", Host: "new.example", Sector: "dns", Country: "JP", State: board.StateUnknown},
		board.Target{ID: "d", Name: "Loose", Host: "loose.example", State: board.StateUp, ASN: 64500},
	)
}

func TestGroupLearningFollowsTheScopeNotTheFleet(t *testing.T) {
	t.Parallel()

	baselines := &fakeScopeBaselines{counts: map[string]int{
		"airline": 20,
		"cloud":   21,
		"US":      4,
		"64500":   1,
	}}
	ts := newServerWithScopeBaselines(t, learningBoard(), baselines)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)

	airline := groupSummary(page, "airline")
	if !strings.Contains(airline, `data-testid="sector-learning"`) ||
		!strings.Contains(airline, "learning 20/28") ||
		!strings.Contains(airline, "absolute floor") {
		t.Fatalf("a 20-sample sector did not say it is learning:\n%s", airline)
	}
	if !strings.Contains(atlasGroupRow(page, "airline"), "learning 20/28") {
		t.Fatal("the atlas group table omitted the learning note")
	}

	cloud := groupSummary(page, "cloud")
	if strings.Contains(cloud, `data-testid="sector-learning"`) || strings.Contains(cloud, "learning ") {
		t.Fatalf("a 21-sample sector was called learning:\n%s", cloud)
	}

	dns := groupSummary(page, "dns")
	if !strings.Contains(dns, "learning 0/28") {
		t.Fatalf("a sector with no samples was treated as mature:\n%s", dns)
	}

	other := groupSummary(page, "other")
	if other == "" || strings.Contains(other, `data-testid="sector-learning"`) {
		t.Fatalf("the synthetic other bucket claimed a baseline:\n%s", other)
	}

	resp, err = client.Get(ts.URL + "/board") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	legacy := body(t, resp)
	if !strings.Contains(sectionAfter(legacy, `data-sector="airline"`), "learning 20/28") {
		t.Fatal("the standalone board omitted the learning note")
	}

	resp, err = client.Get(ts.URL + "/?group=country") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	countries := body(t, resp)
	us := groupSummary(countries, "US")
	if !strings.Contains(us, "learning 4/28") {
		t.Fatalf("country group missing its own count:\n%s", us)
	}
	if none := groupSummary(countries, "none"); none == "" || strings.Contains(none, `data-testid="sector-learning"`) {
		t.Fatalf("an unknown country claimed a baseline:\n%s", none)
	}

	for _, group := range []string{"asn", "cdn", "state", "region", "stage"} {
		resp, err = client.Get(ts.URL + "/?group=" + group) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		got := body(t, resp)
		if strings.Contains(got, `data-testid="sector-learning"`) {
			t.Fatalf("group %s rendered a learning note", group)
		}
	}

	if strings.Join(baselines.scopes, ",") != "sector,sector,sector,country" {
		t.Fatalf("baseline reads = %v, want sector (login, atlas, board) then country", baselines.scopes)
	}
}

// groupSummary is one board group's header, ending at the summary close so a
// later group's learning note cannot leak into the assertion.
func groupSummary(page, name string) string {
	marker := `data-testid="sector" data-sector="` + name + `"`
	start := strings.Index(page, marker)
	if start < 0 {
		return ""
	}
	rest := page[start:]
	end := strings.Index(rest, "</summary>")
	if end < 0 {
		return rest
	}
	return rest[:end]
}

// atlasGroupRow is one Atlas group-table row, ending at the row close.
func atlasGroupRow(page, name string) string {
	marker := `data-atlas-sector="` + name + `"`
	start := strings.Index(page, marker)
	if start < 0 {
		return ""
	}
	rest := page[start:]
	end := strings.Index(rest, "</tr>")
	if end < 0 {
		return rest
	}
	return rest[:end]
}

func TestGroupLearningOmitsTheNoteWhenTheCountFails(t *testing.T) {
	t.Parallel()

	ts := newServerWithScopeBaselines(t, learningBoard(), &fakeScopeBaselines{
		err: errBaseline,
	})
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if strings.Contains(page, `data-testid="sector-learning"`) {
		t.Fatal("a failed count was rendered as a learning note")
	}
	if !strings.Contains(page, `data-testid="sector-health"`) {
		t.Fatal("a failed count took the health percentage with it")
	}
}

type baselineError string

func (e baselineError) Error() string { return string(e) }

const errBaseline baselineError = "db down"
