package web_test

import (
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/web"
)

func TestIncidentAtomFeed(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		run  func(t *testing.T, base time.Time)
	}{
		{name: "empty timeline", run: testAtomEmpty},
		{name: "newest first", run: testAtomOrder},
		{name: "bound", run: testAtomBound},
		{name: "xml escaping round trip", run: testAtomEscape},
		{name: "operator fields stay out", run: testAtomOperatorFields},
		{name: "detail route id", run: testAtomSkipsBadID},
		{name: "missing detail", run: testAtomMissingDetail},
		{name: "board lookup failure", run: testAtomBoardDown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.run(t, base)
		})
	}
}

func testAtomEmpty(t *testing.T, _ time.Time) {
	t.Helper()

	log := &atomLog{}
	ts := newFeedServer(t, "", "", board.NewMemory(), log, nil)
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200\n%s", resp.StatusCode, raw)
	}
	if log.limit != 50 || log.openOnly {
		t.Fatalf("reader called with openOnly=%v limit=%d, want false and 50", log.openOnly, log.limit)
	}
	assertAtomContentType(t, resp)
	assertIncidentPageHeaders(t, client, ts, resp)
	if strings.Contains(raw, "<entry") {
		t.Fatalf("empty log rendered an entry:\n%s", raw)
	}
	doc := parseAtomFeed(t, raw)
	if doc.Title != "netweather incidents" || doc.ID != "tag:netweather,2026:incidents" {
		t.Fatalf("feed identity = %q %q", doc.Title, doc.ID)
	}
	if len(doc.Entries) != 0 {
		t.Fatalf("entries = %d, want 0", len(doc.Entries))
	}
	updated := parseAtomTime(t, doc.Updated)
	if !strings.HasSuffix(doc.Updated, "Z") || time.Since(updated) > time.Minute || updated.After(time.Now().Add(time.Minute)) {
		t.Fatalf("empty feed updated = %q, want a recent UTC timestamp", doc.Updated)
	}
	if !strings.Contains(raw, `xmlns="http://www.w3.org/2005/Atom"`) {
		t.Fatalf("feed is missing the atom namespace:\n%s", raw)
	}
	if !strings.HasPrefix(raw, xml.Header) {
		t.Fatalf("feed is missing the xml declaration:\n%s", raw)
	}
	assertFeedLinks(t, ts, doc)
}

func testAtomOrder(t *testing.T, base time.Time) {
	t.Helper()

	items := []store.Incident{
		{
			ID: "inc-new", OpenedAt: base.Add(3 * time.Hour),
			Headline: "newer outage", Scope: "sector", ScopeValue: "airline",
			Verdict: "SECRET-VERDICT-9f3a",
		},
		{
			ID: "inc-mid", OpenedAt: base.Add(time.Hour),
			ClosedAt: base.Add(4 * time.Hour), AnnotatedAt: base.Add(5 * time.Hour),
			Headline: "middle outage", Scope: "cdn", ScopeValue: "akamai",
			ClosedReason: "cluster cleared",
			Annotation:   "operator-annotation-TOKEN-9f3a",
			Verdict:      "SECRET-VERDICT-9f3a",
		},
		{
			ID: "inc-old", OpenedAt: base, ClosedAt: base.Add(30 * time.Minute),
			Headline: "older outage",
		},
	}
	log := &atomLog{
		items: items,
		targets: map[string][]string{
			"inc-new": {"svc-united", "svc-delta"},
			"inc-mid": {"svc-edge"},
		},
	}
	mem := board.NewMemory(
		board.Target{ID: "svc-united", Name: "United", Host: "10.1.1.1"},
		board.Target{ID: "svc-delta", Name: "Delta", Host: "10.1.1.2"},
		board.Target{ID: "svc-edge", Name: "Edge", Host: "10.1.1.3"},
	)
	ts := newFeedServer(t, "", "", mem, log, nil)
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	doc := parseAtomFeed(t, raw)
	wantIDs := []string{"inc-new", "inc-mid", "inc-old"}
	if len(doc.Entries) != len(wantIDs) {
		t.Fatalf("entries = %d, want %d\n%s", len(doc.Entries), len(wantIDs), raw)
	}
	for i, id := range wantIDs {
		entry := doc.Entries[i]
		if entry.ID != "tag:netweather,2026:incident:"+id {
			t.Errorf("entry %d id = %q", i, entry.ID)
		}
		if entry.Link.Href != ts.URL+"/incidents/"+id {
			t.Errorf("entry %d link = %q", i, entry.Link.Href)
		}
	}
	if doc.Entries[0].Title != "newer outage" || doc.Entries[1].Title != "middle outage" {
		t.Fatalf("titles = %q %q", doc.Entries[0].Title, doc.Entries[1].Title)
	}
	assertAtomTime(t, doc.Entries[0].Published, base.Add(3*time.Hour))
	assertAtomTime(t, doc.Entries[0].Updated, base.Add(3*time.Hour))
	assertAtomTime(t, doc.Entries[1].Published, base.Add(time.Hour))
	assertAtomTime(t, doc.Entries[1].Updated, base.Add(5*time.Hour))
	assertAtomTime(t, doc.Entries[2].Published, base)
	assertAtomTime(t, doc.Entries[2].Updated, base.Add(30*time.Minute))
	assertAtomTime(t, doc.Updated, base.Add(5*time.Hour))
	if doc.Entries[0].Summary != "open. sector=airline. Affected: United, Delta." {
		t.Errorf("open summary = %q", doc.Entries[0].Summary)
	}
	if doc.Entries[1].Summary != "closed (cluster cleared). cdn=akamai. Affected: Edge." {
		t.Errorf("closed summary = %q", doc.Entries[1].Summary)
	}
	if doc.Entries[2].Summary != "closed. Affected: none recorded." {
		t.Errorf("bare summary = %q", doc.Entries[2].Summary)
	}
	for _, hidden := range []string{"operator-annotation-TOKEN-9f3a", "SECRET-VERDICT-9f3a", "10.1.1.1", "10.1.1.2", "10.1.1.3"} {
		if strings.Contains(raw, hidden) {
			t.Errorf("feed contains %q", hidden)
		}
	}

	again, second := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	if again.StatusCode != http.StatusOK {
		t.Fatalf("second status = %d", again.StatusCode)
	}
	secondDoc := parseAtomFeed(t, second)
	if secondDoc.Entries[0].ID != doc.Entries[0].ID || secondDoc.Entries[1].ID != doc.Entries[1].ID {
		t.Fatal("entry ids changed between reads")
	}
}

func testAtomBound(t *testing.T, base time.Time) {
	t.Helper()

	const total = 55
	items := make([]store.Incident, total)
	for i := range items {
		items[i] = store.Incident{
			ID:       fmt.Sprintf("inc-%02d", i),
			OpenedAt: base.Add(-time.Duration(i) * time.Minute),
			Headline: fmt.Sprintf("headline %02d", i),
			Scope:    "sector", ScopeValue: "airline",
		}
	}
	log := &atomLog{items: items}
	ts := newFeedServer(t, "", "", board.NewMemory(), log, nil)
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	doc := parseAtomFeed(t, raw)
	if len(doc.Entries) != 50 {
		t.Fatalf("entries = %d, want 50", len(doc.Entries))
	}
	if doc.Entries[0].Title != "headline 00" || doc.Entries[49].Title != "headline 49" {
		t.Fatalf("bounds = %q .. %q", doc.Entries[0].Title, doc.Entries[49].Title)
	}
	if strings.Contains(raw, "headline 50") || strings.Contains(raw, "inc-50") {
		t.Fatal("feed included the incident past the bound")
	}
	for i := 1; i < len(doc.Entries); i++ {
		prev := parseAtomTime(t, doc.Entries[i-1].Published)
		cur := parseAtomTime(t, doc.Entries[i].Published)
		if !prev.After(cur) {
			t.Fatalf("entry %d published %s is not after %s", i, cur, prev)
		}
	}
	if log.limit != 50 || log.openOnly {
		t.Fatalf("reader called with openOnly=%v limit=%d", log.openOnly, log.limit)
	}
	if log.byIDCalls != 50 {
		t.Fatalf("detail reads = %d, want 50", log.byIDCalls)
	}
}

func testAtomEscape(t *testing.T, base time.Time) {
	t.Helper()

	title := `5 & 6 <script>alert("x")</script>`
	name := `West & "East" <cdn>`
	log := &atomLog{
		items: []store.Incident{{
			ID: "inc-mark", OpenedAt: base,
			Headline: title, Scope: "sector", ScopeValue: "<air&line>",
		}},
		targets: map[string][]string{"inc-mark": {"svc-mark"}},
	}
	mem := board.NewMemory(board.Target{ID: "svc-mark", Name: name, Host: "10.2.2.2"})
	ts := newFeedServer(t, "", "", mem, log, nil)
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	assertAtomContentType(t, resp)
	for _, rawTag := range []string{"<script", "<cdn>", "<air"} {
		if strings.Contains(raw, rawTag) {
			t.Fatalf("unescaped %q in feed:\n%s", rawTag, raw)
		}
	}
	if !strings.Contains(raw, "&amp;") || !strings.Contains(raw, "&lt;") {
		t.Fatalf("markup was not escaped:\n%s", raw)
	}
	doc := parseAtomFeed(t, raw)
	if len(doc.Entries) != 1 {
		t.Fatalf("entries = %d\n%s", len(doc.Entries), raw)
	}
	entry := doc.Entries[0]
	if entry.Title != title {
		t.Fatalf("title = %q", entry.Title)
	}
	wantSummary := `open. sector=<air&line>. Affected: West & "East" <cdn>.`
	if entry.Summary != wantSummary {
		t.Fatalf("summary = %q", entry.Summary)
	}
	if strings.Contains(raw, "10.2.2.2") {
		t.Fatal("component host leaked into the escaped feed")
	}
}

func testAtomOperatorFields(t *testing.T, base time.Time) {
	t.Helper()

	log := &atomLog{
		items: []store.Incident{{
			ID: "inc-op", OpenedAt: base,
			Headline:   "Edge outage",
			Scope:      "sector",
			ScopeValue: "airline",
			Verdict:    "SECRET-VERDICT-9f3a",
			Annotation: "operator-annotation-TOKEN-9f3a",
		}},
		targets: map[string][]string{
			"inc-op": {"svc-named", "svc-noname", "svc-missing"},
		},
		attrs: []store.Attribution{{
			Rank: 1, Kind: "secret", Value: "attrib-secret-9f3a",
		}},
	}
	mem := board.NewMemory(
		board.Target{
			ID: "svc-named", Name: "Edge", Host: "10.8.0.4", Prefix: "10.8.0.0/24",
			Detail: "probe-detail-secret-9f3a", StatusURL: "https://ops.internal/status-token-9f3a",
			ErrorClass: "SECRET-ERROR-CLASS", CertLeafFingerprint: "cert-fp-secret-9f3a",
		},
		board.Target{ID: "svc-noname", Name: "", Host: "10.7.7.7"},
	)
	maint := &atomMaintenance{windows: []store.MaintenanceWindow{{
		Components: "10.9.9.9",
		Reason:     "MAINT-SECRET-9f3a",
	}}}
	ts := newFeedServer(t, testToken, "vantage-id-secret-9f3a", mem, log, maint)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, raw := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	doc := parseAtomFeed(t, raw)
	if len(doc.Entries) != 1 {
		t.Fatalf("entries = %d\n%s", len(doc.Entries), raw)
	}
	wantSummary := "open. sector=airline. Affected: Edge, svc-noname, svc-missing."
	if doc.Entries[0].Summary != wantSummary {
		t.Fatalf("summary = %q", doc.Entries[0].Summary)
	}
	if doc.Entries[0].Title != "Edge outage" {
		t.Fatalf("title = %q", doc.Entries[0].Title)
	}
	for _, hidden := range []string{
		"operator-annotation-TOKEN-9f3a",
		"SECRET-VERDICT-9f3a",
		"attrib-secret-9f3a",
		"10.8.0.4",
		"10.8.0.0/24",
		"10.7.7.7",
		"10.9.9.9",
		"probe-detail-secret-9f3a",
		"status-token-9f3a",
		"SECRET-ERROR-CLASS",
		"cert-fp-secret-9f3a",
		"MAINT-SECRET-9f3a",
		"vantage-id-secret-9f3a",
		testToken,
	} {
		if strings.Contains(raw, hidden) {
			t.Errorf("feed contains operator field %q", hidden)
		}
	}
}

func testAtomSkipsBadID(t *testing.T, base time.Time) {
	t.Helper()

	log := &atomLog{items: []store.Incident{
		{ID: "inc-ok", OpenedAt: base, Headline: "  "},
		{ID: "bad/id", OpenedAt: base.Add(-time.Minute), Headline: "hidden slash"},
		{ID: "", OpenedAt: base.Add(-2 * time.Minute), Headline: "hidden empty"},
	}}
	ts := newFeedServer(t, "", "", board.NewMemory(), log, nil)
	client, _ := newClient(t)

	_, raw := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	doc := parseAtomFeed(t, raw)
	if len(doc.Entries) != 1 || doc.Entries[0].Title != "inc-ok" {
		t.Fatalf("entries = %+v", doc.Entries)
	}
	if strings.Contains(raw, "hidden slash") || strings.Contains(raw, "hidden empty") || strings.Contains(raw, "bad/id") {
		t.Fatalf("rejected id was rendered:\n%s", raw)
	}
	if log.byIDCalls != 1 {
		t.Fatalf("detail reads = %d, want 1", log.byIDCalls)
	}
}

func testAtomMissingDetail(t *testing.T, base time.Time) {
	t.Helper()

	log := &atomLog{
		items: []store.Incident{{
			ID: "inc-gone", OpenedAt: base, Headline: "still listed",
			Scope: "sector", ScopeValue: "airline",
		}},
		missing: map[string]bool{"inc-gone": true},
	}
	ts := newFeedServer(t, "", "", board.NewMemory(), log, nil)
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	doc := parseAtomFeed(t, raw)
	if len(doc.Entries) != 1 || doc.Entries[0].Summary != "open. sector=airline. Affected: none recorded." {
		t.Fatalf("summary = %+v", doc.Entries)
	}
}

func testAtomBoardDown(t *testing.T, base time.Time) {
	t.Helper()

	log := &atomLog{
		items: []store.Incident{{
			ID: "inc-board", OpenedAt: base, Headline: "named by id",
			Scope: "cdn", ScopeValue: "fastly",
		}},
		targets: map[string][]string{"inc-board": {"svc-1"}},
	}
	ts := newFeedServer(t, "", "", atomBoardError{}, log, nil)
	client, _ := newClient(t)

	resp, raw := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", resp.StatusCode, raw)
	}
	doc := parseAtomFeed(t, raw)
	if len(doc.Entries) != 1 || doc.Entries[0].Summary != "open. cdn=fastly. Affected: svc-1." {
		t.Fatalf("summary = %+v", doc.Entries)
	}
}

func TestIncidentAtomFeedAccess(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	one := func() *atomLog {
		return &atomLog{items: []store.Incident{{
			ID: "inc-1", OpenedAt: base, Headline: "visible outage",
		}}}
	}

	t.Run("session matches the incidents list", func(t *testing.T) {
		t.Parallel()
		ts := newFeedServer(t, testToken, "", board.NewMemory(), one(), nil)
		_, jar := newClient(t)
		anon := noRedirectClient(jar)

		feedResp, feedBody := getWithAccept(t, anon, ts.URL+"/incidents.atom", "text/html") //nolint:bodyclose // body() closes it
		if feedResp.StatusCode != http.StatusSeeOther {
			t.Fatalf("anonymous feed status = %d, want 303\n%s", feedResp.StatusCode, feedBody)
		}
		if loc := feedResp.Header.Get("Location"); loc != "/login?next=%2Fincidents.atom" {
			t.Fatalf("anonymous feed location = %q", loc)
		}
		if strings.Contains(feedBody, "<feed") || strings.Contains(feedBody, "visible outage") {
			t.Fatalf("anonymous response carried the feed:\n%s", feedBody)
		}

		listResp, _ := getWithAccept(t, anon, ts.URL+"/incidents", "") //nolint:bodyclose // body() closes it
		if listResp.StatusCode != http.StatusSeeOther {
			t.Fatalf("anonymous incidents list status = %d, want 303", listResp.StatusCode)
		}

		client, jar := newClient(t)
		login(t, ts, client, testToken)
		htmlClient := noRedirectClient(jar)
		resp, raw := getWithAccept(t, htmlClient, ts.URL+"/incidents.atom", "text/html") //nolint:bodyclose // body() closes it
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("authenticated feed status = %d\n%s", resp.StatusCode, raw)
		}
		assertAtomContentType(t, resp)
		if !strings.Contains(raw, "visible outage") {
			t.Fatalf("authenticated feed missing the incident:\n%s", raw)
		}
	})

	t.Run("open when the incidents list is open", func(t *testing.T) {
		t.Parallel()
		ts := newFeedServer(t, "", "", board.NewMemory(), one(), nil)
		client, _ := newClient(t)
		feedResp, feedBody := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
		listResp, listBody := getWithAccept(t, client, ts.URL+"/incidents", "")      //nolint:bodyclose // body() closes it
		if feedResp.StatusCode != http.StatusOK || listResp.StatusCode != http.StatusOK {
			t.Fatalf("feed %d list %d", feedResp.StatusCode, listResp.StatusCode)
		}
		if !strings.Contains(listBody, `href="/incidents.atom"`) {
			t.Fatalf("incidents list is missing the alternate link:\n%s", listBody)
		}
		assertAtomContentType(t, feedResp)
		if !strings.Contains(feedBody, "visible outage") {
			t.Fatalf("open feed missing the incident:\n%s", feedBody)
		}
	})

	t.Run("head", func(t *testing.T) {
		t.Parallel()
		ts := newFeedServer(t, "", "", board.NewMemory(), one(), nil)
		client, _ := newClient(t)
		resp, err := client.Head(ts.URL + "/incidents.atom") //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		body := body(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HEAD status = %d", resp.StatusCode)
		}
		assertAtomContentType(t, resp)
		if body != "" {
			t.Fatalf("HEAD body = %q", body)
		}
	})

	t.Run("method", func(t *testing.T) {
		t.Parallel()
		ts := newFeedServer(t, "", "", board.NewMemory(), one(), nil)
		client, _ := newClient(t)
		resp, err := client.PostForm(ts.URL+"/incidents.atom", url.Values{}) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		page := body(t, resp)
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("POST status = %d\n%s", resp.StatusCode, page)
		}
		if allow := resp.Header.Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("Allow = %q", allow)
		}
		if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("error response dropped security headers: %v", resp.Header)
		}
	})

	t.Run("reader missing", func(t *testing.T) {
		t.Parallel()
		ts := newFeedServer(t, "", "", board.NewMemory(), nil, nil)
		client, _ := newClient(t)
		resp, page := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(page, "incident log is not configured") {
			t.Fatalf("status %d body %q", resp.StatusCode, page)
		}
	})

	t.Run("list error", func(t *testing.T) {
		t.Parallel()
		log := &atomLog{listErr: errors.New("db down"), items: []store.Incident{{
			ID: "inc-1", Headline: "visible outage",
		}}}
		ts := newFeedServer(t, "", "", board.NewMemory(), log, nil)
		client, _ := newClient(t)
		resp, page := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(page, "incident log unavailable") {
			t.Fatalf("status %d body %q", resp.StatusCode, page)
		}
		if strings.Contains(page, "visible outage") || strings.Contains(page, "db down") {
			t.Fatalf("error response leaked detail: %q", page)
		}
	})

	t.Run("detail error", func(t *testing.T) {
		t.Parallel()
		log := &atomLog{
			items:   []store.Incident{{ID: "inc-1", OpenedAt: base, Headline: "visible outage"}},
			byIDErr: errors.New("detail down"),
		}
		ts := newFeedServer(t, "", "", board.NewMemory(), log, nil)
		client, _ := newClient(t)
		resp, page := getWithAccept(t, client, ts.URL+"/incidents.atom", "") //nolint:bodyclose // body() closes it
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(page, "incident log unavailable") {
			t.Fatalf("status %d body %q", resp.StatusCode, page)
		}
		if strings.Contains(page, "visible outage") || strings.Contains(page, "detail down") {
			t.Fatalf("error response leaked detail: %q", page)
		}
	})
}

func newFeedServer(t *testing.T, token, vantage string, source board.Source, history web.IncidentHistory, maint web.MaintenanceWindowReader) *httptest.Server {
	t.Helper()
	if source == nil {
		source = board.NewMemory()
	}
	h, err := web.New(web.Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:      source,
		Incidents:   history,
		Maintenance: maint,
		Token:       token,
		Vantage:     vantage,
		Version:     "test",
		StartedAt:   time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

type atomLog struct {
	items     []store.Incident
	targets   map[string][]string
	attrs     []store.Attribution
	missing   map[string]bool
	listErr   error
	byIDErr   error
	limit     int
	openOnly  bool
	byIDCalls int
}

func (f *atomLog) Incidents(_ context.Context, openOnly bool, limit int) ([]store.Incident, error) {
	f.openOnly = openOnly
	f.limit = limit
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.items, nil
}

func (f *atomLog) IncidentByID(_ context.Context, id string) (store.Incident, []store.Attribution, []string, error) {
	f.byIDCalls++
	if f.byIDErr != nil {
		return store.Incident{}, nil, nil, f.byIDErr
	}
	if f.missing[id] {
		return store.Incident{}, nil, nil, sql.ErrNoRows
	}
	for _, inc := range f.items {
		if inc.ID == id {
			return inc, f.attrs, f.targets[id], nil
		}
	}
	return store.Incident{}, nil, nil, sql.ErrNoRows
}

type atomMaintenance struct {
	windows []store.MaintenanceWindow
}

func (f *atomMaintenance) MaintenanceWindows(context.Context, int) ([]store.MaintenanceWindow, error) {
	return f.windows, nil
}

type atomBoardError struct{}

func (atomBoardError) Snapshot(context.Context) ([]board.Target, error) {
	return nil, errors.New("board down")
}

func assertAtomContentType(t *testing.T, resp *http.Response) {
	t.Helper()
	if got := resp.Header.Get("Content-Type"); got != "application/atom+xml; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
}

func assertIncidentPageHeaders(t *testing.T, client *http.Client, ts *httptest.Server, feed *http.Response) {
	t.Helper()
	page, _ := getWithAccept(t, client, ts.URL+"/incidents", "") //nolint:bodyclose // body() closes it
	for _, header := range []string{
		"X-Content-Type-Options",
		"X-Frame-Options",
		"Referrer-Policy",
		"Cache-Control",
		"X-Robots-Tag",
		"Content-Security-Policy",
		"ETag",
		"Last-Modified",
	} {
		if got, want := feed.Header.Get(header), page.Header.Get(header); got != want {
			t.Errorf("%s = %q, incidents page has %q", header, got, want)
		}
	}
	if got := feed.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := feed.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
}

func assertFeedLinks(t *testing.T, ts *httptest.Server, doc atomDoc) {
	t.Helper()
	var self, alt string
	for _, link := range doc.Links {
		switch link.Rel {
		case "self":
			self = link.Href
			if link.Type != "application/atom+xml" {
				t.Errorf("self type = %q", link.Type)
			}
		case "alternate":
			alt = link.Href
			if link.Type != "text/html" {
				t.Errorf("alternate type = %q", link.Type)
			}
		}
	}
	if self != ts.URL+"/incidents.atom" {
		t.Errorf("self href = %q", self)
	}
	if alt != ts.URL+"/incidents" {
		t.Errorf("alternate href = %q", alt)
	}
}

func assertAtomTime(t *testing.T, raw string, want time.Time) {
	t.Helper()
	got := parseAtomTime(t, raw)
	if !got.Equal(want.UTC()) {
		t.Errorf("time = %s, want %s", got, want.UTC())
	}
	if !strings.HasSuffix(raw, "Z") {
		t.Errorf("time %q is not UTC", raw)
	}
}

func parseAtomTime(t *testing.T, raw string) time.Time {
	t.Helper()
	got, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return got
}

type atomDoc struct {
	XMLName xml.Name       `xml:"http://www.w3.org/2005/Atom feed"`
	Title   string         `xml:"http://www.w3.org/2005/Atom title"`
	ID      string         `xml:"http://www.w3.org/2005/Atom id"`
	Updated string         `xml:"http://www.w3.org/2005/Atom updated"`
	Links   []atomLinkDoc  `xml:"http://www.w3.org/2005/Atom link"`
	Entries []atomEntryDoc `xml:"http://www.w3.org/2005/Atom entry"`
}

type atomLinkDoc struct {
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
	Href string `xml:"href,attr"`
}

type atomEntryDoc struct {
	ID        string      `xml:"http://www.w3.org/2005/Atom id"`
	Title     string      `xml:"http://www.w3.org/2005/Atom title"`
	Updated   string      `xml:"http://www.w3.org/2005/Atom updated"`
	Published string      `xml:"http://www.w3.org/2005/Atom published"`
	Link      atomLinkDoc `xml:"http://www.w3.org/2005/Atom link"`
	Summary   string      `xml:"http://www.w3.org/2005/Atom summary"`
}

func parseAtomFeed(t *testing.T, raw string) atomDoc {
	t.Helper()
	var doc atomDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal feed: %v\n%s", err, raw)
	}
	again, err := xml.Marshal(doc)
	if err != nil {
		t.Fatalf("remarshal feed: %v", err)
	}
	var back atomDoc
	if err := xml.Unmarshal(again, &back); err != nil {
		t.Fatalf("second unmarshal: %v\n%s", err, again)
	}
	if back.Title != doc.Title || back.ID != doc.ID || back.Updated != doc.Updated || len(back.Entries) != len(doc.Entries) {
		t.Fatalf("round trip changed the feed: %+v vs %+v", doc, back)
	}
	for i := range doc.Entries {
		if back.Entries[i] != doc.Entries[i] {
			t.Fatalf("round trip changed entry %d: %+v vs %+v", i, doc.Entries[i], back.Entries[i])
		}
	}
	return doc
}
