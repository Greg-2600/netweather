//go:build uitest

// Package uitest drives the real UI in a real browser. It is behind the uitest
// build tag so `go test ./...` stays fast and browser-free.
package uitest_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/verdict"
	"github.com/Greg-2600/netweather/internal/web"
	"github.com/mxschmitt/playwright-go"
)

const testToken = "test-token-0123456789"

var (
	pw      *playwright.Playwright
	browser playwright.Browser
)

func TestMain(m *testing.M) {
	if err := playwright.Install(); err != nil {
		fmt.Fprintln(os.Stderr, "playwright install failed:", err)
		os.Exit(1)
	}

	var err error
	pw, err = playwright.Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "playwright run failed:", err)
		os.Exit(1)
	}

	// Chromium runs on every pull request; the weekly job sets this to firefox
	// and webkit as well (QUALITY.md §5.8). One browser per run keeps the gate
	// honest: a WebKit failure must name WebKit.
	name := strings.ToLower(strings.TrimSpace(os.Getenv("NETWEATHER_UI_BROWSER")))
	if name == "" {
		name = "chromium"
	}
	var browserType playwright.BrowserType
	switch name {
	case "chromium":
		browserType = pw.Chromium
	case "firefox":
		browserType = pw.Firefox
	case "webkit":
		browserType = pw.WebKit
	default:
		fmt.Fprintf(os.Stderr, "unknown NETWEATHER_UI_BROWSER %q (want chromium, firefox, or webkit)\n", name)
		_ = pw.Stop()
		os.Exit(1)
	}

	browser, err = browserType.Launch(playwright.BrowserTypeLaunchOptions{
		Headless: playwright.Bool(true),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s launch failed: %v\n", name, err)
		_ = pw.Stop()
		os.Exit(1)
	}

	code := m.Run()

	_ = browser.Close()
	_ = pw.Stop()
	os.Exit(code)
}

func fixture() *board.Memory {
	return board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Sector: "financial/banking", State: board.StateUp},
		board.Target{ID: "2", Name: "United", Host: "united.com", Sector: "airline", State: board.StateDown},
		board.Target{ID: "3", Name: "Cloudflare", Host: "cloudflare.com", Sector: "cloud", State: board.StateBlocked},
	)
}

type harness struct {
	page    playwright.Page
	board   *board.Memory
	baseURL string
	logs    *fakeLogs
}

// fakeLogs is a controllable log ring: the UI test pushes one record and
// asserts what the browser does with it. It holds no history, because the
// board only cares about what arrives live.
type fakeLogs struct {
	ch chan logging.Record
}

func (f *fakeLogs) LogRecords(slog.Level, string, int) []logging.Record { return nil }
func (f *fakeLogs) Diagnostics() logging.Diagnostics                    { return logging.Diagnostics{} }
func (f *fakeLogs) ActiveScopes() []logging.Scope                       { return nil }
func (f *fakeLogs) Subscribe() (<-chan logging.Record, func())          { return f.ch, func() {} }

// fakeCorridors is the smallest real source the corridor page needs. It also
// supplies configured endpoints so the UI test can assert the hover text.
type fakeCorridors struct {
	statuses  []store.CorridorStatus
	series    map[string][]store.CorridorSample
	endpoints map[string][]string
}

func (f *fakeCorridors) CorridorStatus(context.Context, ...map[string]string) ([]store.CorridorStatus, error) {
	return f.statuses, nil
}

func (f *fakeCorridors) CorridorSeries(context.Context, time.Time, ...map[string]string) (map[string][]store.CorridorSample, error) {
	return f.series, nil
}

func (f *fakeCorridors) CorridorEndpoints(context.Context) map[string][]string {
	return f.endpoints
}

// newHarness starts the real handler on a random port and opens a page with a
// console-error collector attached. Screenshots land in testdata/out on failure.
func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWithBoard(t, fixture())
}

// newHarnessWithBoard is the same harness with an explicit board, for views that
// need a fixture the shared three-target board cannot supply (such as /hubs).
func newHarnessWithBoard(t *testing.T, m *board.Memory) *harness {
	t.Helper()
	return newHarnessWithDeps(t, m, nil)
}

// newHarnessWithDeps is the same harness with optional page dependencies, for
// views the shared three-target board cannot supply (such as /corridors).
func newHarnessWithDeps(t *testing.T, m *board.Memory, configure func(*web.Deps)) *harness {
	t.Helper()

	logs := &fakeLogs{ch: make(chan logging.Record, 8)}
	deps := web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    m,
		Watcher:   m,
		Logs:      logs,
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
	}
	if configure != nil {
		configure(&deps)
	}
	h, err := web.New(deps)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	ctx, err := browser.NewContext(playwright.BrowserNewContextOptions{
		Viewport: &playwright.Size{Width: 1280, Height: 800},
		HasTouch: playwright.Bool(true),
	})
	if err != nil {
		t.Fatalf("new context: %v", err)
	}
	t.Cleanup(func() { _ = ctx.Close() })

	page, err := ctx.NewPage()
	if err != nil {
		t.Fatalf("new page: %v", err)
	}
	page.SetDefaultTimeout(5000)

	var mu sync.Mutex
	var consoleErrors []string
	page.OnConsole(func(msg playwright.ConsoleMessage) {
		if msg.Type() == "error" {
			mu.Lock()
			consoleErrors = append(consoleErrors, msg.Text())
			mu.Unlock()
		}
	})
	page.OnPageError(func(err error) {
		mu.Lock()
		consoleErrors = append(consoleErrors, "pageerror: "+err.Error())
		mu.Unlock()
	})

	t.Cleanup(func() {
		if t.Failed() {
			dir := filepath.Join("..", "..", "..", "testdata", "out")
			if err := os.MkdirAll(dir, 0o755); err == nil {
				if shot, err := page.Screenshot(); err == nil {
					_ = os.WriteFile(filepath.Join(dir, t.Name()+".png"), shot, 0o644)
				}
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for _, e := range consoleErrors {
			// A deliberate 401 on the login form is asserted by the error box;
			// the browser logs every non-2xx resource as a console error.
			if strings.Contains(e, "favicon") || strings.Contains(e, "status of 401") {
				continue
			}
			// WebKit bug 329152 (also microsoft/playwright#43120 and #44015):
			// navigating away from the board or Atlas while its EventSource is
			// open cancels the same-origin /events request, and WebKit
			// mislabels that cancellation as an access-control page error. The
			// stream itself is healthy: TestLiveUpdateArrivesOverSSE asserts the
			// connection reaches the live state and that a board change is
			// delivered over it, and the request is seen server-side before the
			// navigation cancels it. Chromium and Firefox report the cancellation
			// faithfully and never emit this message, so this narrow skip cannot
			// mask a regression on those engines.
			if strings.Contains(e, "/events") && strings.Contains(e, "due to access control checks") {
				continue
			}
			t.Errorf("browser console error: %s", e)
		}
	})

	return &harness{page: page, board: m, baseURL: ts.URL, logs: logs}
}

func (h *harness) login(t *testing.T) {
	t.Helper()

	if _, err := h.page.Goto(h.baseURL + "/login"); err != nil {
		t.Fatalf("goto login: %v", err)
	}
	if err := h.page.Locator(`[data-testid="login-token"]`).Fill(testToken); err != nil {
		t.Fatal(err)
	}
	if err := h.page.Locator(`[data-testid="login-submit"]`).Click(); err != nil {
		t.Fatal(err)
	}
	if err := h.page.WaitForURL(h.baseURL + "/"); err != nil {
		t.Fatalf("did not land on the board: %v", err)
	}
}

func TestLoginRejectsWrongTokenThenAccepts(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	if _, err := h.page.Goto(h.baseURL + "/login"); err != nil {
		t.Fatal(err)
	}
	if err := h.page.Locator(`[data-testid="login-token"]`).Fill("wrong-token-000000"); err != nil {
		t.Fatal(err)
	}
	if err := h.page.Locator(`[data-testid="login-submit"]`).Click(); err != nil {
		t.Fatal(err)
	}

	expect := playwright.NewPlaywrightAssertions(5000)
	errBox := h.page.Locator(`[data-testid="login-error"]`)
	if err := expect.Locator(errBox).ToBeVisible(); err != nil {
		t.Fatalf("no error shown for a wrong token: %v", err)
	}
	if err := expect.Locator(errBox).ToContainText("not correct"); err != nil {
		t.Fatal(err)
	}

	// The form must still work after a failure.
	if err := h.page.Locator(`[data-testid="login-token"]`).Fill(testToken); err != nil {
		t.Fatal(err)
	}
	if err := h.page.Locator(`[data-testid="login-submit"]`).Click(); err != nil {
		t.Fatal(err)
	}
	if err := h.page.WaitForURL(h.baseURL + "/"); err != nil {
		t.Fatalf("second attempt did not log in: %v", err)
	}
}

type learningCounts map[string]int

func (c learningCounts) ScopeBaselineCounts(context.Context, string, time.Time) (map[string]int, error) {
	return map[string]int(c), nil
}

func TestGroupLearningBadgeIsPerScope(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Young Air", Host: "young.example", Sector: "airline", State: board.StateUp},
		board.Target{ID: "2", Name: "Old Cloud", Host: "cloud.example", Sector: "cloud", State: board.StateUp},
	)
	h := newHarnessWithDeps(t, m, func(d *web.Deps) {
		d.ScopeBaselines = learningCounts{"airline": 3, "cloud": 28}
	})
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	young := h.page.Locator(`[data-sector="airline"] [data-testid="sector-learning"]`)
	if err := expect.Locator(young).ToBeVisible(); err != nil {
		t.Fatalf("young sector learning note: %v", err)
	}
	if err := expect.Locator(young).ToContainText("learning 3/28"); err != nil {
		t.Fatal(err)
	}
	mature := h.page.Locator(`[data-sector="cloud"] [data-testid="sector-learning"]`)
	if err := expect.Locator(mature).ToHaveCount(0); err != nil {
		t.Fatalf("mature sector showed a learning note: %v", err)
	}
}

func TestBoardRendersStatesAccessibly(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	tiles := h.page.Locator(`[data-testid="tile"]`)

	if err := expect.Locator(tiles).ToHaveCount(3); err != nil {
		t.Fatalf("tile count: %v", err)
	}

	down := h.page.Locator(`[data-target="united.com"]`)
	if err := expect.Locator(down).ToHaveAttribute("data-state", "down"); err != nil {
		t.Fatal(err)
	}
	// Colour is not the only carrier: the accessible name includes the state.
	if err := expect.Locator(down).ToHaveAccessibleName("United (united.com): Down"); err != nil {
		t.Fatalf("accessible name: %v", err)
	}

	// Every state must be distinguishable without colour.
	for _, sel := range []string{
		`[data-target="united.com"] .glyph`,
		`[data-target="cloudflare.com"] .glyph`,
		`[data-target="chase.com"] .glyph`,
	} {
		text, err := h.page.Locator(sel).TextContent()
		if err != nil || strings.TrimSpace(text) == "" {
			t.Errorf("%s has no glyph", sel)
		}
	}
}

func TestBoardRegionGroupingAndFilter(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateUp},
		board.Target{ID: "2", Name: "Deutsche", Host: "de.example", Country: "DE", State: board.StateUp},
		board.Target{ID: "3", Name: "IDN", Host: "xn.example", Country: "XN", State: board.StateUp},
		board.Target{ID: "4", Name: "Unplaced", Host: "unplaced.example", State: board.StateUp},
	)
	h := newHarnessWithBoard(t, m)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	if _, err := h.page.Goto(h.baseURL + "/?group=region"); err != nil {
		t.Fatalf("goto region grouping: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-group="region"]`)).ToHaveAttribute("aria-current", "true"); err != nil {
		t.Fatalf("region lens is not active: %v", err)
	}
	for _, bucket := range []string{"north-america", "europe", "unknown"} {
		if err := expect.Locator(h.page.Locator(`[data-sector="` + bucket + `"]`)).ToHaveCount(1); err != nil {
			t.Errorf("region bucket %q missing: %v", bucket, err)
		}
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="tile"]`)).ToHaveCount(4); err != nil {
		t.Errorf("region grouping lost a target: %v", err)
	}

	// The filter is a real control: an unknown code and an absent country share
	// the explicit unknown bucket, and the clear link keeps the chosen lens.
	if _, err := h.page.Goto(h.baseURL + "/?group=region&region=unknown"); err != nil {
		t.Fatalf("goto unknown-region filter: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="region-filter"]`)).ToBeVisible(); err != nil {
		t.Errorf("region filter chip missing: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="tile"]`)).ToHaveCount(2); err != nil {
		t.Errorf("unknown-region filter did not isolate both unplaced targets: %v", err)
	}
	clear := h.page.Locator(`[data-testid="clear-region"]`)
	href, err := clear.GetAttribute("href")
	if err != nil {
		t.Fatal(err)
	}
	if href != "/?group=region" {
		t.Errorf("clear-region href = %q, want %q", href, "/?group=region")
	}
}

func TestLiveUpdateArrivesOverSSE(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	tile := h.page.Locator(`[data-target="united.com"]`)

	if err := expect.Locator(tile).ToHaveAttribute("data-state", "down"); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="connection"]`)).ToHaveAttribute("data-state", "live"); err != nil {
		t.Fatalf("SSE did not connect: %v", err)
	}

	if _, changed := h.board.Set("2", board.StateUp); !changed {
		t.Fatal("fixture did not change")
	}

	if err := expect.Locator(tile).ToHaveAttribute("data-state", "up"); err != nil {
		t.Fatalf("tile did not update from SSE: %v", err)
	}
	if err := expect.Locator(tile.Locator(".state-text")).ToHaveText("Up"); err != nil {
		t.Fatalf("state label did not update: %v", err)
	}
	// The live update must keep the non-colour marker, not just the label:
	// rewriting the whole .state element used to delete it (DESIGN.md 10.7).
	if err := expect.Locator(tile.Locator(".glyph")).ToHaveText("●"); err != nil {
		t.Fatalf("state glyph did not survive the update: %v", err)
	}

	// The summary chip follows the tile, not the initial render.
	upChip := h.page.Locator(`[data-count-state="up"] b`)
	if err := expect.Locator(upChip).ToHaveText("2"); err != nil {
		t.Fatalf("up count did not update: %v", err)
	}
}

// TestWarnLogLineAppearsOnTheBoard proves the SSE log stream has a consumer:
// a WARN record pushed by the server shows up as a quiet, accessible notice,
// and the page does not need a reload to show it.
func TestWarnLogLineAppearsOnTheBoard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	if err := expect.Locator(h.page.Locator(`[data-testid="connection"]`)).ToHaveAttribute("data-state", "live"); err != nil {
		t.Fatalf("SSE did not connect: %v", err)
	}

	h.logs.ch <- logging.Record{
		Time: time.Now(), Level: slog.LevelWarn, LevelName: "WARN",
		Message: "self-check failed",
	}

	line := h.page.Locator(`[data-testid="log-line"]`)
	text, err := line.TextContent()
	if err != nil {
		t.Fatalf("log notice did not appear: %v", err)
	}
	if !strings.Contains(text, "WARN") || !strings.Contains(text, "self-check failed") {
		t.Fatalf("log notice text = %q", text)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="log-notice"]`)).ToHaveAttribute("role", "status"); err != nil {
		t.Fatalf("the notice is not announced: %v", err)
	}
}

func TestKeyboardReachesTiles(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	if err := h.page.Locator(".atlas-eyebrow").Click(); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 60; i++ {
		if err := h.page.Keyboard().Press("Tab"); err != nil {
			t.Fatal(err)
		}
		id, err := h.page.Evaluate(`() => document.activeElement?.dataset?.testid || ""`)
		if err != nil {
			t.Fatal(err)
		}
		if s, _ := id.(string); s == "tile" {
			return
		}
	}
	t.Fatal("tabbing never reached a tile")
}

func TestTargetDetailNavigation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)

	if err := h.page.Locator(`[data-target="united.com"]`).Click(); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-detail"]`)).ToBeVisible(); err != nil {
		t.Fatalf("target did not open in the Atlas detail panel: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="target-state"]`)).ToHaveText("Down"); err != nil {
		t.Fatal(err)
	}

	// The panel is a real working detail view, not the narrow login card. At
	// the harness width it should use most of the viewport.
	widthValue, err := h.page.Locator(`[data-testid="target-detail"]`).Evaluate("el => el.getBoundingClientRect().width", nil)
	if err != nil {
		t.Fatal(err)
	}
	width, ok := toFloat(widthValue)
	if !ok || width < 700 {
		t.Fatalf("target detail width = %v, want at least 700px", widthValue)
	}

	if err := h.page.Locator(`[data-testid="atlas-detail-close"]`).Click(); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-detail"]`)).ToBeHidden(); err != nil {
		t.Fatalf("detail panel did not close: %v", err)
	}
}

// groupHistoryBatch is the one daily batch read behind the board's sector and
// country group strips.
type groupHistoryBatch struct {
	series map[string][]store.Rollup
}

func (f groupHistoryBatch) SeriesForTargets(context.Context, []string, string, string, time.Time, time.Time) (map[string][]store.Rollup, error) {
	return f.series, nil
}

func TestBoardGroupDailyHistoryStrip(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	label := day.Format("2006-01-02") + " UTC, up, 100.0%"
	h := newHarnessWithDeps(t, fixture(), func(deps *web.Deps) {
		deps.SeriesBatch = groupHistoryBatch{series: map[string][]store.Rollup{
			"1": {{Bucket: day, N: 4, Up: 4}},
		}}
	})
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	banking := h.page.Locator(`[data-sector="financial/banking"]`)
	strip := banking.Locator(`[data-testid="sector-history"]`)
	if err := expect.Locator(strip).ToBeVisible(); err != nil {
		t.Fatalf("sector history strip: %v", err)
	}
	if err := expect.Locator(strip.Locator(`[data-testid="sector-history-day"]`)).ToHaveCount(30); err != nil {
		t.Fatalf("sector history cells: %v", err)
	}
	cell := strip.Locator(`[data-date="` + day.Format("2006-01-02") + `"]`)
	if err := expect.Locator(cell).ToHaveAttribute("title", label); err != nil {
		t.Fatal(err)
	}
	csv := banking.Locator(`[data-testid="sector-history-csv"]`)
	if err := expect.Locator(csv).ToHaveAttribute("href", "/sectors/financial/banking/history.csv"); err != nil {
		t.Fatal(err)
	}
}

// uptimeStripSeries is the daily and hourly rollups behind the target strip.
type uptimeStripSeries struct {
	byResolution map[string][]store.Rollup
}

func (f *uptimeStripSeries) Series(_ context.Context, _, _, resolution string, _, _ time.Time) ([]store.Rollup, error) {
	return f.byResolution[resolution], nil
}

func TestTargetDailyUptimeStrip(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	label := day.Format("2006-01-02") + " UTC, up, 100.0%"
	h := newHarnessWithDeps(t, fixture(), func(deps *web.Deps) {
		deps.Series = &uptimeStripSeries{byResolution: map[string][]store.Rollup{
			"1d": {{Bucket: day, N: 4, Up: 4}},
			"1h": {{Bucket: now.Add(-time.Hour), N: 2, Up: 2}},
		}}
	})
	h.login(t)
	if _, err := h.page.Goto(h.baseURL + "/targets/2"); err != nil {
		t.Fatal(err)
	}

	expect := playwright.NewPlaywrightAssertions(5000)
	cells := h.page.Locator(`[data-testid="uptime-day"]`)
	if err := expect.Locator(cells).ToHaveCount(30); err != nil {
		t.Fatalf("day cells: %v", err)
	}
	cell := h.page.Locator(`[data-date="` + day.Format("2006-01-02") + `"]`)
	if err := expect.Locator(cell).ToHaveAttribute("aria-label", label); err != nil {
		t.Fatal(err)
	}
	if style, err := cell.GetAttribute("style"); err != nil || style != "" {
		t.Fatalf("cell style = %q, err = %v, want no inline style", style, err)
	}
	if err := cell.ScrollIntoViewIfNeeded(); err != nil {
		t.Fatal(err)
	}
	if err := cell.Hover(); err != nil {
		t.Fatal(err)
	}
	tip := cell.Locator(".uptime-day-tip")
	if err := expect.Locator(tip).ToBeVisible(); err != nil {
		t.Fatalf("hover did not show the day label: %v", err)
	}
	if err := expect.Locator(tip).ToHaveText(label); err != nil {
		t.Fatal(err)
	}
	if err := cell.Focus(); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(tip).ToBeVisible(); err != nil {
		t.Fatalf("keyboard focus did not show the day label: %v", err)
	}
	empty := h.page.Locator(`[data-state="nodata"]`).First()
	name, err := empty.GetAttribute("aria-label")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(name, "no data") || strings.Contains(name, "%") {
		t.Fatalf("no-data label = %q", name)
	}
	if err := expect.Locator(h.page.Locator(`[data-window="30d"]`)).ToHaveAttribute("data-uptime", "100.0%"); err != nil {
		t.Fatal(err)
	}
}

func TestCorridorNameAndHover(t *testing.T) {
	t.Parallel()

	corridors := &fakeCorridors{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
		}},
		endpoints: map[string][]string{"nyc-lon": {"www.nytimes.com:443", "www.bbc.co.uk:443"}},
	}
	h := newHarnessWithDeps(t, fixture(), func(deps *web.Deps) {
		deps.Corridors = corridors
		deps.CorridorEndpoints = corridors
	})
	h.login(t)

	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatal(err)
	}
	ordered, err := h.page.Evaluate(`() => {
		const p = document.querySelector('[data-testid="atlas-projection"]');
		const t = document.querySelector('[data-testid="atlas-corridors"]');
		return !!p && !!t && (p.compareDocumentPosition(t) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := ordered.(bool); !ok {
		t.Fatal("corridor projection must render above the table")
	}
	expect := playwright.NewPlaywrightAssertions(5000)
	row := h.page.Locator(`[data-testid="corridor-row"][data-corridor="nyc-lon"]`)
	if err := expect.Locator(row.Locator(".corridor-name")).ToHaveText("NYC → LON"); err != nil {
		t.Fatal(err)
	}
	if text, err := row.TextContent(); err != nil || !strings.Contains(text, "nyc-lon") {
		t.Fatalf("corridor row text = %q, err = %v", text, err)
	}
	if err := expect.Locator(row.Locator(".corridor-path")).ToHaveText("www.nytimes.com → www.bbc.co.uk"); err != nil {
		t.Fatal(err)
	}

	for _, cell := range []struct{ selector, want string }{
		{":nth-child(1)", "www.nytimes.com:443 and www.bbc.co.uk:443"},
		{":nth-child(2)", "Vantage direct"},
		{":nth-child(3)", "near www.nytimes.com:443, far www.bbc.co.uk:443"},
	} {
		value, err := row.Locator("td"+cell.selector).Evaluate("el => el.getAttribute('title')", nil)
		if err != nil {
			t.Fatal(err)
		}
		title, ok := value.(string)
		if !ok || !strings.Contains(title, cell.want) {
			t.Fatalf("hover title = %v, want it to contain %q", value, cell.want)
		}
	}

	// The projection places only the operator labels and says plainly that the
	// straight line is not a measured or physical path.
	marker := h.page.Locator(`[data-testid="atlas-map-corridor"]`).First()
	if err := expect.Locator(marker).ToBeVisible(); err != nil {
		t.Fatal(err)
	}
	line := h.page.Locator(`[data-testid="atlas-map-line"]`).First()
	if err := expect.Locator(line).ToBeVisible(); err != nil {
		t.Fatal(err)
	}
	value, err := line.Evaluate("el => el.getAttribute('aria-label')", nil)
	if err != nil {
		t.Fatal(err)
	}
	lineTitle, ok := value.(string)
	if !ok || strings.TrimSpace(lineTitle) == "" {
		t.Fatalf("projection line label = %v", value)
	}
}

func TestDiagnosticsLinkAndPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)

	if err := h.page.Locator(`[data-testid="atlas-diagnostics"] > summary`).Click(); err != nil {
		t.Fatalf("the diagnostics disclosure did not open: %v", err)
	}
	section := h.page.Locator(`[data-testid="atlas-diagnostics"]`)
	if err := expect.Locator(section).ToBeVisible(); err != nil {
		t.Fatalf("the diagnostics section did not render: %v", err)
	}
	if heading, err := section.Locator("h2").TextContent(); err != nil || !strings.Contains(heading, "Diagnostics") {
		t.Fatalf("heading = %q, err = %v", heading, err)
	}
	// The harness wires an empty ring, so the section must state that instead
	// of rendering an empty records table.
	if text, err := section.TextContent(); err != nil || !strings.Contains(text, "records") {
		t.Fatalf("empty ring not stated: %q, err = %v", text, err)
	}
}

func TestMobileViewportDoesNotOverflow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	if err := h.page.SetViewportSize(390, 844); err != nil {
		t.Fatal(err)
	}
	h.login(t)

	overflow, err := h.page.Evaluate(`() => document.documentElement.scrollWidth - window.innerWidth`)
	if err != nil {
		t.Fatal(err)
	}
	if px, ok := toFloat(overflow); !ok || px > 1 {
		t.Fatalf("horizontal overflow at 390px: %v", overflow)
	}
}

// TestAtlasPhonePageHeightStaysCompact uses a fleet with more hubs and
// corridors than the tiny shared fixture and pins the phone page under the
// compact target. The same fixture was about 18,955px tall before the phone
// compaction, so this guards the reduction rather than a cosmetic pixel count.
func TestAtlasPhonePageHeightStaysCompact(t *testing.T) {
	t.Parallel()

	cities := []struct{ city, state string }{
		{"Atlanta", "GA"},
		{"Boston", "MA"},
		{"Chicago", "IL"},
		{"Dallas", "TX"},
		{"Denver", "CO"},
		{"Detroit", "MI"},
		{"Houston", "TX"},
		{"Los Angeles", "CA"},
		{"Miami", "FL"},
		{"New York", "NY"},
		{"Philadelphia", "PA"},
		{"Phoenix", "AZ"},
		{"San Diego", "CA"},
		{"San Francisco", "CA"},
		{"Seattle", "WA"},
		{"Austin", "TX"},
		{"Portland", "OR"},
		{"Minneapolis", "MN"},
		{"Nashville", "TN"},
		{"Charlotte", "NC"},
		{"Orlando", "FL"},
		{"St. Louis", "MO"},
		{"Pittsburgh", "PA"},
		{"Cleveland", "OH"},
		{"Kansas City", "MO"},
		{"Salt Lake City", "UT"},
		{"Raleigh", "NC"},
		{"Richmond", "VA"},
		{"Sacramento", "CA"},
		{"Buffalo", "NY"},
	}
	targets := make([]board.Target, 0, len(cities)*4+40)
	for i, c := range cities {
		for j := 0; j < 4; j++ {
			state := board.StateUp
			errorClass := ""
			if i < 8 && j == 0 {
				state = board.StateDown
				errorClass = "http_timeout"
			}
			targets = append(targets, board.Target{
				ID: fmt.Sprintf("hub-%d-%d", i, j), Name: fmt.Sprintf("%s, %s hub — site%d", c.city, c.state, j),
				Host: fmt.Sprintf("hub%d-%d.example", i, j), Country: "US",
				Sector: "us/hub", State: state, ErrorClass: errorClass,
			})
		}
	}
	countries := []string{"US", "DE", "FR", "JP", "BR", "GB", "CA", "AU", "IN", "NL", "SE", "ES", "IT", "PL", "KR"}
	for i := 0; i < 40; i++ {
		state := board.StateUp
		switch {
		case i%9 == 0:
			state = board.StateDown
		case i%7 == 0:
			state = board.StateDegraded
		}
		targets = append(targets, board.Target{
			ID: fmt.Sprintf("svc-%d", i), Name: fmt.Sprintf("Service %d", i),
			Host: fmt.Sprintf("svc%d.example", i), Country: countries[i%len(countries)],
			Sector: []string{"cloud", "financial/banking", "airline", "media"}[i%4], State: state,
		})
	}

	corridors := &fakeCorridors{endpoints: map[string][]string{}}
	start := time.Now().Add(-time.Hour)
	for i := 0; i < 15; i++ {
		id := fmt.Sprintf("c-%d", i)
		latest := store.CorridorSample{CorridorID: id, TS: start, RTTMS: float64(80 + i), Loss: float64(i % 2), OK: true}
		corridors.statuses = append(corridors.statuses, store.CorridorStatus{
			Corridor: store.Corridor{ID: id, From: fmt.Sprintf("NYC%d", i), To: fmt.Sprintf("LON%d", i)},
			Latest:   &latest,
		})
		corridors.endpoints[id] = []string{"one.example:443", "two.example:443"}
	}

	h := newHarnessWithDeps(t, board.NewMemory(targets...), func(deps *web.Deps) {
		deps.Corridors = corridors
		deps.CorridorEndpoints = corridors
	})
	h.login(t)
	if err := h.page.SetViewportSize(390, 844); err != nil {
		t.Fatal(err)
	}
	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto atlas: %v", err)
	}
	raw, err := h.page.Evaluate(`() => document.documentElement.scrollHeight`)
	if err != nil {
		t.Fatal(err)
	}
	height, ok := toFloat(raw)
	if !ok {
		t.Fatalf("page height = %T", raw)
	}
	if height > 11500 {
		t.Fatalf("phone page height = %vpx at 390px, want under the compact target", height)
	}
	open, err := h.page.Locator(`[data-testid="atlas-hub-healthy"]`).Evaluate("el => el.open", nil)
	if err != nil {
		t.Fatal(err)
	}
	if isOpen, _ := open.(bool); isOpen {
		t.Fatal("healthy hubs must stay folded on the phone page")
	}
}

// TestAtlasPhoneHeaderSummaryAndHealthyHubs covers the three phone layout fixes
// at 390px: the header puts brand, pill, and Sign out on one row with a separate
// scrolling link strip; the summary sentence sits directly above the count
// grid; and the healthy hub tail starts folded while problem cities stay visible.
func TestAtlasPhoneHeaderSummaryAndHealthyHubs(t *testing.T) {
	t.Parallel()

	h := newHarnessWithBoard(t, board.NewMemory(
		board.Target{ID: "up", Name: "Chase", Host: "chase.example", Country: "US", Sector: "cloud", State: board.StateUp},
		board.Target{ID: "down", Name: "United", Host: "united.example", Country: "US", Sector: "airline", State: board.StateDown, ErrorClass: "http_timeout"},
		board.Target{ID: "blocked", Name: "Cloudflare", Host: "cloudflare.example", Country: "US", Sector: "cloud", State: board.StateBlocked},
		board.Target{
			ID: "dfw", Name: "Dallas, TX hub — DFW airport", Host: "dfw.example",
			Country: "US", Sector: "us/hub", State: board.StateDown, ErrorClass: "http_timeout",
		},
		board.Target{
			ID: "bos", Name: "Boston, MA hub — city portal", Host: "bos.example",
			Country: "US", Sector: "us/hub", State: board.StateUp,
		},
		board.Target{
			ID: "aus", Name: "Austin, TX hub — city portal", Host: "aus.example",
			Country: "US", Sector: "us/hub", State: board.StateUp,
		},
	))

	if err := h.page.SetViewportSize(390, 844); err != nil {
		t.Fatal(err)
	}
	h.login(t)

	const layout = `() => {
		const problems = [];
		const vw = document.documentElement.clientWidth;
		if (document.documentElement.scrollWidth > vw + 1) {
			problems.push('page overflow ' + document.documentElement.scrollWidth);
		}
		const bar = document.querySelector('.atlas-bar');
		const brand = bar && bar.querySelector('.brand');
		const pill = bar && bar.querySelector('.status-pill');
		const signout = bar && bar.querySelector('[data-testid="logout"]');
		const nav = bar && bar.querySelector('.atlas-nav');
		const version = bar && bar.querySelector('[data-testid="version"]');
		if (!bar || !brand || !pill || !signout || !nav) return 'missing header control';
		const box = (el) => el.getBoundingClientRect();
		const inside = (a, b) => a.left >= b.left - 1 && a.right <= b.right + 1;
		const overlaps = (a, b) => !(a.right <= b.left + 1 || b.right <= a.left + 1 || a.bottom <= b.top + 1 || b.bottom <= a.top + 1);
		const barBox = box(bar);
		for (const [name, el] of [['brand', brand], ['pill', pill], ['signout', signout], ['nav', nav]]) {
			const b = box(el);
			if (b.right > vw + 1 || b.left < -1) problems.push(name + ' is off page');
			if (!inside(b, barBox)) problems.push(name + ' is outside the header');
		}
		if (version && getComputedStyle(version).display !== 'none') {
			for (const a of nav.querySelectorAll('a')) {
				if (overlaps(box(a), box(version))) problems.push('nav overlaps version');
			}
		}
		for (const a of nav.querySelectorAll('a')) {
			if (overlaps(box(a), box(signout))) problems.push('nav overlaps Sign out');
			if (overlaps(box(a), box(pill))) problems.push('nav overlaps the status pill');
		}
		const rowBottom = Math.max(box(brand).bottom, box(pill).bottom, box(signout).bottom);
		const rowCenters = [box(brand), box(pill), box(signout)].map((b) => (b.top + b.bottom) / 2);
		if (Math.max(...rowCenters) - Math.min(...rowCenters) > 1) problems.push('brand, pill and Sign out split rows');
		if (box(nav).top < rowBottom - 1) problems.push('link strip shares the control row');
		if (getComputedStyle(nav).overflowX !== 'auto') problems.push('link strip is not scrollable');

		const sentence = document.querySelector('[data-testid="atlas-summary-sentence"]');
		const rail = document.querySelector('[data-testid="atlas-stat-rail"]');
		if (!sentence || !rail) {
			problems.push('missing summary sentence or stat rail');
		} else {
			const first = [...rail.querySelectorAll('.atlas-stat')].find((el) => getComputedStyle(el).display !== 'none');
			if (!first) {
				problems.push('no visible summary tiles');
			} else {
				const gap = box(first).top - box(sentence).bottom;
				if (gap < 0 || gap > 16.5) problems.push('summary sentence to tiles gap ' + gap);
			}
			for (const el of rail.querySelectorAll('.atlas-stat[hidden]')) {
				if (getComputedStyle(el).display !== 'none') problems.push('zero count tile is visible');
			}
		}

		const healthy = document.querySelector('[data-testid="atlas-hub-healthy"]');
		if (!healthy) problems.push('missing healthy hub disclosure');
		else if (healthy.open) problems.push('healthy hubs are open at phone width');
		return problems.join('\n');
	}`

	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto atlas: %v", err)
	}
	raw, err := h.page.Evaluate(layout)
	if err != nil {
		t.Fatal(err)
	}
	if msg, _ := raw.(string); msg != "" {
		t.Fatalf("phone layout at 390px:\n%s", msg)
	}

	expect := playwright.NewPlaywrightAssertions(5000)
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hub"][data-city="Dallas"]`)).ToBeVisible(); err != nil {
		t.Fatalf("problem hub is not visible: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hub"][data-city="Boston"]`)).ToBeHidden(); err != nil {
		t.Fatalf("healthy hub should start folded: %v", err)
	}
	if err := h.page.Locator(`[data-testid="atlas-hub-healthy-summary"]`).Click(); err != nil {
		t.Fatalf("open healthy hubs: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hub"][data-city="Boston"]`)).ToBeVisible(); err != nil {
		t.Fatalf("healthy hub did not expand: %v", err)
	}

	// Desktop keeps one flat treemap: the healthy cards move back into the outer
	// grid and the now-empty disclosure is hidden.
	if err := h.page.SetViewportSize(1280, 900); err != nil {
		t.Fatal(err)
	}
	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto desktop atlas: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hub"][data-city="Boston"]`)).ToBeVisible(); err != nil {
		t.Fatalf("healthy hub is not visible on desktop: %v", err)
	}
	detailDisplay, err := h.page.Locator(`[data-testid="atlas-hub-healthy"]`).Evaluate("el => getComputedStyle(el).display", nil)
	if err != nil {
		t.Fatal(err)
	}
	if display, _ := detailDisplay.(string); display != "none" {
		t.Fatalf("healthy hub disclosure is still in the desktop grid: %q", display)
	}
	parent, err := h.page.Locator(`[data-testid="atlas-hub"][data-city="Boston"]`).
		Evaluate("el => el.parentElement && el.parentElement.getAttribute('data-testid')", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := parent.(string); got != "atlas-hub-treemap" {
		t.Fatalf("healthy hub parent = %q, want the flat hub grid", got)
	}
	summaryDisplay, err := h.page.Locator(`[data-testid="atlas-hub-healthy-summary"]`).Evaluate("el => getComputedStyle(el).display", nil)
	if err != nil {
		t.Fatal(err)
	}
	if display, _ := summaryDisplay.(string); display != "none" {
		t.Fatalf("healthy hub summary is visible on desktop: %q", display)
	}
}

// toFloat normalises the several numeric types a JS evaluation can decode to.
func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

// TestStateShapesDifferByMoreThanColour is the browser-side check for
// DESIGN.md §10.7: every state changes the ring style and, in compact density,
// the fill pattern, so a reader who cannot tell red from green still sees a
// different tile.
func TestStateShapesDifferByMoreThanColour(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	raw, err := h.page.Evaluate(`() => {
		const pick = (host, prop) => {
			const el = document.querySelector('[data-target="' + host + '"]');
			return el ? getComputedStyle(el).getPropertyValue(prop) : '';
		};
		return {
			upStyle: pick('chase.com', 'border-top-style'),
			upWidth: pick('chase.com', 'border-top-width'),
			downStyle: pick('united.com', 'border-top-style'),
			downWidth: pick('united.com', 'border-top-width'),
			blockedStyle: pick('cloudflare.com', 'border-top-style'),
			blockedWidth: pick('cloudflare.com', 'border-top-width'),
			downPattern: pick('united.com', 'background-image'),
		};
	}`)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("evaluation returned %T", raw)
	}
	str := func(key string) string {
		value, _ := got[key].(string)
		return value
	}

	if str("upStyle") != "solid" || str("upWidth") != "1px" {
		t.Errorf("up ring = %q/%q, want solid/1px", str("upStyle"), str("upWidth"))
	}
	if str("downStyle") != "solid" || str("downWidth") != "2px" {
		t.Errorf("down ring = %q/%q, want solid/2px", str("downStyle"), str("downWidth"))
	}
	if str("blockedStyle") != "dotted" {
		t.Errorf("blocked ring = %q, want dotted", str("blockedStyle"))
	}
	if str("upStyle") == str("blockedStyle") || str("upWidth") == str("downWidth") {
		t.Error("states differ only by colour")
	}
	if !strings.Contains(str("downPattern"), "linear-gradient") {
		t.Errorf("down tile has no compact pattern: %q", str("downPattern"))
	}
}

func TestFeedsPageRenders(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)

	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto /: %v", err)
	}
	if err := expect.Locator(h.page.Locator("h1")).ToHaveText("Atlas"); err != nil {
		t.Fatalf("heading = %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-feeds"]`)).ToBeVisible(); err != nil {
		t.Fatalf("feeds section not visible: %v", err)
	}
	if err := h.page.Locator(`[data-testid="atlas-feeds"] > summary`).
		Click(playwright.LocatorClickOptions{Position: &playwright.Position{X: 24, Y: 20}}); err != nil {
		t.Fatalf("feeds disclosure did not open: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-feeds-note"]`)).ToBeVisible(); err != nil {
		t.Fatalf("feeds note not visible: %v", err)
	}
}

func TestMapPageRenders(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)

	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto /: %v", err)
	}
	if err := expect.Locator(h.page.Locator("h1")).ToHaveText("Atlas"); err != nil {
		t.Fatalf("heading = %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-targets"]`)).ToBeVisible(); err != nil {
		t.Fatalf("targets section not visible: %v", err)
	}
	if err := h.page.Locator(`[data-testid="atlas-treemap-details"] > summary`).Click(); err != nil {
		t.Fatalf("treemap disclosure did not open: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="treemap"]`)).ToBeVisible(); err != nil {
		t.Fatalf("treemap not visible: %v", err)
	}
}

func TestHubsPageRenders(t *testing.T) {
	t.Parallel()
	h := newHarnessWithBoard(t, board.NewMemory(
		board.Target{
			ID: "hub-1", Name: "Dallas, TX hub — DFW airport", Host: "dfw.example",
			Sector: "us/hub", State: board.StateDown, ErrorClass: "http_timeout",
		},
		board.Target{
			ID: "hub-2", Name: "Boston, MA hub — city portal", Host: "bos.example",
			Sector: "us/hub", State: board.StateUp,
		},
	))
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)

	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto /: %v", err)
	}
	if err := expect.Locator(h.page.Locator("h1")).ToHaveText("Atlas"); err != nil {
		t.Fatalf("heading = %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hubs"]`)).ToBeVisible(); err != nil {
		t.Fatalf("hubs section not visible: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hub-treemap"]`)).ToBeVisible(); err != nil {
		t.Fatalf("hub treemap not visible: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hub"]`)).ToHaveCount(2); err != nil {
		t.Fatalf("hub city count: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hub-tile"]`)).ToHaveCount(2); err != nil {
		t.Fatalf("hub endpoint count: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-hub"]`).First()).
		ToHaveAttribute("data-city", "Dallas"); err != nil {
		t.Fatalf("worst hub not first: %v", err)
	}

	// The Atlas projection is above the hub treemap and plots the same anchors.
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-map-hub"]`).First()).ToBeVisible(); err != nil {
		t.Fatalf("hub projection marker not visible: %v", err)
	}
	ordered, err := h.page.Evaluate(`() => {
		const p = document.querySelector('[data-testid="atlas-projection"]');
		const t = document.querySelector('[data-testid="atlas-hub-treemap"]');
		return !!p && !!t && (p.compareDocumentPosition(t) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := ordered.(bool); !ok {
		t.Fatal("hub projection must render above the treemap")
	}
}

func TestWorldProjectionRenders(t *testing.T) {
	t.Parallel()
	h := newHarnessWithBoard(t, board.NewMemory(
		board.Target{ID: "1", Name: "Chase", Host: "chase.com", Country: "US", State: board.StateDown},
		board.Target{ID: "2", Name: "Deutsche", Host: "de.example", Country: "DE", State: board.StateUp},
		board.Target{
			ID: "3", Name: "Dallas, TX hub — DFW airport", Host: "dfw.example",
			Country: "US", Sector: "us/hub", State: board.StateDown,
		},
	))
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)

	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto /: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-projection"]`)).ToBeVisible(); err != nil {
		t.Fatalf("projection section not visible: %v", err)
	}
	ordered, err := h.page.Evaluate(`() => {
		const p = document.querySelector('[data-testid="atlas-projection"]');
		const g = document.querySelector('[data-testid="atlas-world"]');
		return !!p && !!g && (p.compareDocumentPosition(g) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := ordered.(bool); !ok {
		t.Fatal("world projection must render above the country grid")
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-map-country"]`)).ToHaveCount(2); err != nil {
		t.Fatalf("country marker count: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-map-hub"]`)).ToHaveCount(1); err != nil {
		t.Fatalf("hub marker count: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-map-hub"]`)).
		ToHaveAttribute("data-atlas-title", "Dallas, TX"); err != nil {
		t.Fatalf("hub marker label: %v", err)
	}
}

func TestAtlasMapFirstHoverAndPin(t *testing.T) {
	t.Parallel()
	h := newHarnessWithBoard(t, board.NewMemory(
		board.Target{
			ID: "1", Name: "Chase", Host: "chase.com", Country: "US",
			Sector: "financial/banking", State: board.StateUp,
		},
		board.Target{
			ID: "2", Name: "United", Host: "united.com", Country: "DE",
			Sector: "airline", State: board.StateDown,
		},
		board.Target{
			ID: "3", Name: "Dallas, TX hub — DFW airport", Host: "dfw.example",
			Country: "US", Sector: "us/hub", State: board.StateDown,
		},
	))
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)

	if _, err := h.page.Goto(h.baseURL + "/atlas"); err != nil {
		t.Fatalf("goto /atlas: %v", err)
	}
	if err := h.page.SetViewportSize(1440, 1000); err != nil {
		t.Fatalf("set atlas screenshot viewport: %v", err)
	}
	_, _ = h.page.Evaluate(`() => {
		document.querySelector('[data-testid="insecure-transport"]')?.remove();
		document.querySelector('[data-testid="logout"]')?.closest('form')?.remove();
	}`)
	if shot, err := h.page.Screenshot(); err == nil {
		dir := filepath.Join("..", "..", "..", "docs", "screenshots")
		if err := os.MkdirAll(dir, 0o755); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "atlas.png"), shot, 0o644)
		}
	}
	if err := expect.Locator(h.page.Locator("h1")).ToHaveText("Atlas"); err != nil {
		t.Fatalf("heading = %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-subtitle"]`)).ToHaveCount(0); err != nil {
		t.Fatalf("atlas subtitle must be gone: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-projection"]`)).ToBeVisible(); err != nil {
		t.Fatalf("atlas projection not visible: %v", err)
	}

	ordered, err := h.page.Evaluate(`() => {
		const p = document.querySelector('[data-testid="atlas-projection"]');
		const g = document.querySelector('[data-testid="atlas-groups"]');
		return !!p && !!g && (p.compareDocumentPosition(g) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := ordered.(bool); !ok {
		t.Fatal("atlas projection must render above the detail sections")
	}

	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-map-country"]`)).ToHaveCount(2); err != nil {
		t.Fatalf("country marker count: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-map-hub"]`)).ToHaveCount(1); err != nil {
		t.Fatalf("hub marker count: %v", err)
	}
	if err := h.page.Locator(`[data-testid="atlas-treemap-details"] > summary`).Click(); err != nil {
		t.Fatalf("treemap disclosure did not open: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="treemap"]`)).ToBeVisible(); err != nil {
		t.Fatalf("atlas treemap not visible: %v", err)
	}

	// The hover card is CSS-only: the server rendered its text, and no script
	// creates it. Focus/hover reveals it; clicking pins the same text below.
	marker := h.page.Locator(`[data-testid="atlas-map-country"][data-atlas-title="US"]`)
	card := marker.Locator(".atlas-hover")
	if err := expect.Locator(card).ToBeHidden(); err != nil {
		t.Fatalf("hover card should start hidden: %v", err)
	}
	if err := marker.Hover(); err != nil {
		t.Fatalf("hover marker: %v", err)
	}
	if err := expect.Locator(card).ToBeVisible(); err != nil {
		t.Fatalf("hover card did not appear: %v", err)
	}

	panel := h.page.Locator(`[data-testid="atlas-pin"]`)
	if err := marker.Click(); err != nil {
		t.Fatalf("click marker: %v", err)
	}
	if err := expect.Locator(panel).ToHaveAttribute("data-pinned", "true"); err != nil {
		t.Fatalf("pin state: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-pin-title"]`)).
		ToHaveText("Country · US"); err != nil {
		t.Fatalf("pinned title = %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-pin-link"]`)).ToHaveCount(0); err != nil {
		t.Fatalf("pinned panel should not offer a full-view link: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="atlas-search"]`)).ToHaveCount(0); err != nil {
		t.Fatalf("atlas filter should be gone: %v", err)
	}
	detail, err := h.page.Locator(`[data-testid="atlas-pin-detail"]`).TextContent()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(detail), "full view") {
		t.Fatalf("pin copy still promises a full view: %q", detail)
	}
	if err := h.page.Locator(`[data-testid="atlas-unpin"]`).Click(); err != nil {
		t.Fatalf("unpin: %v", err)
	}
	if err := expect.Locator(panel).ToHaveAttribute("data-pinned", "false"); err != nil {
		t.Fatalf("unpin state: %v", err)
	}

	assets, err := h.page.Evaluate(`() => {
		const scripts = Array.from(document.scripts);
		return {
			inline: scripts.filter((s) => !s.src).length,
			external: scripts.filter((s) => s.src && !s.src.startsWith(location.origin + '/static/')).length,
			refs: Array.from(document.querySelectorAll('[src],[href]')).filter((el) => {
				const v = el.getAttribute('src') || el.getAttribute('href') || '';
				return /^https?:\/\//i.test(v);
			}).length
		};
	}`)
	if err != nil {
		t.Fatal(err)
	}
	counts, ok := assets.(map[string]any)
	if !ok {
		t.Fatalf("asset audit = %v", assets)
	}
	for _, key := range []string{"inline", "external", "refs"} {
		got, ok := toFloat(counts[key])
		if !ok || got != 0 {
			t.Fatalf("atlas asset audit = %v, want only same-origin scripts and no external refs", assets)
		}
	}
}

func evalMap(t *testing.T, page playwright.Page, expr string) map[string]any {
	t.Helper()
	v, err := page.Evaluate(expr)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("evaluate = %T %#v", v, v)
	}
	return m
}

// TestSelectingAGroupKeepsScrollAndFocus is the browser check for the board
// lens: choosing a group updates the board where it sits, leaves the address
// bar on that group, and does not reload or throw focus and scroll to the top.

func TestSelectingAGroupKeepsScrollAndFocus(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto /: %v", err)
	}

	link := h.page.Locator(`[data-testid="atlas-group-state"]`)
	// The group control sits higher on the new landing page, so it can start
	// inside the first viewport. Scroll it to the middle first: the test needs
	// a non-zero scroll position for a jump back to the top to be visible.
	if _, err := h.page.Evaluate(`() => {
		const el = document.querySelector('[data-testid="atlas-group-state"]');
		el.scrollIntoView({block: "center"});
	}`, nil); err != nil {
		t.Fatalf("scroll to group control: %v", err)
	}
	before := evalMap(t, h.page, `() => {
		window.__persist = 1;
		const el = document.querySelector('[data-testid="atlas-group-state"]');
		el.focus();
		return { y: window.scrollY, top: el.getBoundingClientRect().top, len: history.length };
	}`)
	beforeY, ok := toFloat(before["y"])
	if !ok || beforeY < 80 {
		t.Fatalf("group control was not below the fold (scrollY=%v); a jump to the top would not show up", before["y"])
	}
	beforeTop, _ := toFloat(before["top"])
	beforeLen, _ := toFloat(before["len"])

	if err := h.page.Keyboard().Press("Enter"); err != nil {
		t.Fatalf("activate group: %v", err)
	}
	if err := expect.Locator(link).ToHaveAttribute("aria-current", "true"); err != nil {
		t.Fatalf("state lens did not become current: %v", err)
	}
	after := evalMap(t, h.page, `() => {
		const el = document.activeElement;
		return {
			y: window.scrollY,
			top: el ? el.getBoundingClientRect().top : -9999,
			len: history.length,
			persist: window.__persist || 0,
			focus: el ? (el.getAttribute("data-testid") || "") : "",
			search: location.search,
		};
	}`)
	if persist, ok := toFloat(after["persist"]); !ok || persist != 1 {
		t.Fatalf("selecting a group reloaded the page: %#v", after)
	}
	if after["focus"] != "atlas-group-state" {
		t.Fatalf("focus moved to %q, want the group control", after["focus"])
	}
	search, _ := after["search"].(string)
	if !strings.Contains(search, "group=state") {
		t.Fatalf("url search = %q, want group=state", search)
	}
	afterY, _ := toFloat(after["y"])
	if afterY < 80 {
		t.Fatalf("scroll jumped toward the top: before %v after %v", beforeY, afterY)
	}
	afterTop, _ := toFloat(after["top"])
	if math.Abs(afterTop-beforeTop) > 24 {
		t.Fatalf("group control moved in the viewport: before %v after %v", beforeTop, afterTop)
	}
	afterLen, _ := toFloat(after["len"])
	if afterLen != beforeLen {
		t.Fatalf("history length %v -> %v; group changes must use replaceState", beforeLen, afterLen)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="board"] [data-sector="down"]`)).ToHaveCount(1); err != nil {
		t.Fatalf("board did not regroup by state: %v", err)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="board"] [data-sector="financial/banking"]`)).ToHaveCount(0); err != nil {
		t.Fatalf("sector grouping survived the state lens: %v", err)
	}
	groups, err := h.page.Locator(`[data-testid="atlas-groups"]`).TextContent()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(groups, "Down") || strings.Contains(groups, "financial/banking") {
		t.Fatalf("atlas group table was not updated: %q", groups)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="connection"]`)).ToHaveAttribute("data-state", "live"); err != nil {
		t.Fatalf("live connection was not restored: %v", err)
	}
	if _, changed := h.board.Set("2", board.StateUp); !changed {
		t.Fatal("fixture did not change")
	}
	if err := expect.Locator(h.page.Locator(`[data-target="united.com"]`)).ToHaveAttribute("data-state", "up"); err != nil {
		t.Fatalf("live update missed the regrouped tile: %v", err)
	}

	atlasLink := h.page.Locator(`[data-testid="atlas-group-cdn"]`)
	if err := atlasLink.ScrollIntoViewIfNeeded(); err != nil {
		t.Fatal(err)
	}
	atlasBefore := evalMap(t, h.page, `() => {
		const el = document.querySelector('[data-testid="atlas-group-cdn"]');
		return { top: el.getBoundingClientRect().top, len: history.length };
	}`)
	if err := atlasLink.Click(); err != nil {
		t.Fatalf("click atlas group: %v", err)
	}
	if err := expect.Locator(atlasLink).ToHaveAttribute("aria-current", "true"); err != nil {
		t.Fatalf("cdn lens did not become current: %v", err)
	}
	atlasAfter := evalMap(t, h.page, `() => {
		const el = document.activeElement;
		return {
			top: el ? el.getBoundingClientRect().top : -9999,
			len: history.length,
			persist: window.__persist || 0,
			focus: el ? (el.getAttribute("data-testid") || "") : "",
			search: location.search,
		};
	}`)
	if persist, ok := toFloat(atlasAfter["persist"]); !ok || persist != 1 {
		t.Fatalf("atlas group click reloaded the page: %#v", atlasAfter)
	}
	if atlasAfter["focus"] != "atlas-group-cdn" {
		t.Fatalf("atlas group focus = %q", atlasAfter["focus"])
	}
	search, _ = atlasAfter["search"].(string)
	if !strings.Contains(search, "group=cdn") {
		t.Fatalf("url search = %q, want group=cdn", search)
	}
	aBefore, _ := toFloat(atlasBefore["top"])
	aAfter, _ := toFloat(atlasAfter["top"])
	if math.Abs(aAfter-aBefore) > 24 {
		t.Fatalf("atlas group control moved: before %v after %v", aBefore, aAfter)
	}
	lenBefore, _ := toFloat(atlasBefore["len"])
	lenAfter, _ := toFloat(atlasAfter["len"])
	if lenBefore != lenAfter {
		t.Fatalf("history length changed on atlas group click: %v -> %v", lenBefore, lenAfter)
	}
	if err := expect.Locator(h.page.Locator(`[data-testid="board"] [data-sector="none"]`)).ToHaveCount(1); err != nil {
		t.Fatalf("board did not regroup by CDN: %v", err)
	}

	if err := h.page.Locator(`[data-testid="atlas-group-cdn"]`).Click(); err != nil {
		t.Fatal(err)
	}
	still := evalMap(t, h.page, `() => ({ persist: window.__persist || 0, search: location.search })`)
	if persist, ok := toFloat(still["persist"]); !ok || persist != 1 {
		t.Fatal("clicking the active group reloaded the page")
	}
	search, _ = still["search"].(string)
	if !strings.Contains(search, "group=cdn") {
		t.Fatalf("active group click changed the url to %q", search)
	}
}

type fixedHealth struct {
	index ihi.Index
}

func (f fixedHealth) Build(context.Context) ihi.Index { return f.index }

func TestIHIChipOpensTheExplanation(t *testing.T) {
	t.Parallel()
	h := newHarnessWithDeps(t, fixture(), func(d *web.Deps) {
		d.Health = fixedHealth{index: ihi.Index{
			Score: 82,
			Parts: []ihi.Part{{
				Name: "Own health", Score: 90, Weight: 1,
				At: time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
			}},
		}}
	})
	h.login(t)

	expect := playwright.NewPlaywrightAssertions(5000)
	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto /: %v", err)
	}
	chip := h.page.Locator(`[data-testid="atlas-ihi-chip"]`)
	if err := expect.Locator(chip).ToHaveAccessibleName("Health index 82 of 100, higher is healthier"); err != nil {
		t.Fatal(err)
	}
	title, err := chip.GetAttribute("title")
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range []string{"Higher is healthier", "external outages", "does not open an incident"} {
		if !strings.Contains(title, phrase) {
			t.Errorf("tooltip missing %q: %q", phrase, title)
		}
	}
	if err := chip.Click(); err != nil {
		t.Fatalf("open health index: %v", err)
	}
	placed := evalMap(t, h.page, `() => {
		const el = document.getElementById("atlas-ihi");
		const top = el ? el.getBoundingClientRect().top : -9999;
		return { hash: location.hash, top: top, height: window.innerHeight, text: el ? el.innerText : "" };
	}`)
	if placed["hash"] != "#atlas-ihi" {
		t.Fatalf("hash = %q, want #atlas-ihi", placed["hash"])
	}
	top, _ := toFloat(placed["top"])
	viewport, _ := toFloat(placed["height"])
	// The merged summary sits above the section and the closed disclosures
	// below it leave too little document to pin the heading to y=0. What
	// matters is that clicking the chip brings the explanation into view.
	if top < -5 || top > viewport-40 {
		t.Fatalf("health index section did not scroll into place (top=%v, viewport=%v)", top, viewport)
	}
	text, _ := placed["text"].(string)
	for _, phrase := range []string{"Higher is healthier", "external outages", "Health index"} {
		if !strings.Contains(text, phrase) {
			t.Errorf("section text missing %q", phrase)
		}
	}
}

type staticHealth struct{ index ihi.Index }

func (s staticHealth) Build(context.Context) ihi.Index { return s.index }

type staticVerdict struct{ res verdict.Result }

func (s staticVerdict) Build(context.Context) verdict.Result { return s.res }

func TestAtlasStatRailFitsAtPhoneAndDesktop(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	h := newHarnessWithDeps(t, board.NewMemory(
		board.Target{ID: "up", Name: "Up", Host: "up.example", Country: "US", Sector: "cloud", State: board.StateUp},
		board.Target{ID: "reach", Name: "Reach", Host: "reach.example", Country: "DE", Sector: "cloud", State: board.StateUpReachability},
		board.Target{ID: "deg", Name: "Deg", Host: "deg.example", Country: "FR", Sector: "cloud", State: board.StateDegraded},
		board.Target{ID: "blk", Name: "Blk", Host: "blk.example", Country: "JP", Sector: "cloud", State: board.StateBlocked},
		board.Target{ID: "unm", Name: "Unm", Host: "unm.example", Country: "BR", Sector: "cloud", State: board.StateBlocked, Measurability: "unmeasurable"},
		board.Target{ID: "cfg", Name: "Cfg", Host: "cfg.example", Country: "US", Sector: "cloud", State: board.StateConfigError},
		board.Target{ID: "q", Name: "Never", Host: "never.example", Country: "US", Sector: "cloud", State: board.StateDown, Stage: "http"},
		board.Target{ID: "down", Name: "Down", Host: "down.example", Country: "GB", Sector: "airline", State: board.StateDown, Stage: "http", LastUp: now},
	), func(deps *web.Deps) {
		deps.Health = staticHealth{index: ihi.Index{
			Score: 88,
			Parts: []ihi.Part{{Name: "Own health", Score: 88, Weight: 1, At: now}},
		}}
		deps.Verdict = staticVerdict{res: verdict.Result{Verdict: verdict.Stale, Detail: "no probe"}}
	})
	h.login(t)

	const layout = `() => {
		const vw = document.documentElement.clientWidth;
		const problems = [];
		if (document.querySelector('[data-testid="atlas-search"], #atlas-filter')) problems.push("filter still present");
		if (document.querySelector('[data-testid="atlas-pin-link"]')) problems.push("full-view link still present");
		if (document.documentElement.scrollWidth > vw + 1) {
			problems.push("page overflow " + document.documentElement.scrollWidth);
		}
		const rail = document.querySelector('[data-testid="atlas-stat-rail"]');
		const stats = rail ? [...rail.querySelectorAll(".atlas-stat")] : [];
		if (!rail || stats.length < 8) problems.push("stat count " + stats.length);
		const railBox = rail ? rail.getBoundingClientRect() : null;
		if (railBox && (railBox.right > vw + 1 || railBox.left < -1)) problems.push("rail off page");
		const rows = new Map();
		const labelRows = new Map();
		for (const el of stats) {
			const b = el.getBoundingClientRect();
			const id = el.getAttribute("data-testid") || "";
			if (b.right > vw + 1 || b.left < -1) problems.push("offpage " + id);
			if (railBox && (b.right > railBox.right + 1 || b.left < railBox.left - 1)) problems.push("outside rail " + id);
			if (el.scrollWidth > el.clientWidth + 1) problems.push("clipped " + id);
			for (const node of el.querySelectorAll("*")) {
				const r = node.getBoundingClientRect();
				if (r.width < 1 && r.height < 1) continue;
				if (r.right > b.right + 1 || r.left < b.left - 1 || r.bottom > b.bottom + 1 || r.top < b.top - 1) {
					problems.push("spill " + id + " " + (node.textContent || "").trim().slice(0, 40));
					break;
				}
			}
			const key = Math.round(b.top / 4) * 4;
			const heights = rows.get(key) || [];
			heights.push(b.height);
			rows.set(key, heights);
			const label = el.querySelector(".atlas-stat-label");
			if (!label) {
				problems.push("missing label " + id);
			} else {
				const bottoms = labelRows.get(key) || [];
				bottoms.push(label.getBoundingClientRect().bottom);
				labelRows.set(key, bottoms);
			}
		}
		for (const [top, heights] of rows) {
			const min = Math.min(...heights);
			const max = Math.max(...heights);
			if (max - min > 2) problems.push("row " + top + " heights differ");
		}
		for (const [top, bottoms] of labelRows) {
			const min = Math.min(...bottoms);
			const max = Math.max(...bottoms);
			if (max - min > 3) problems.push("row " + top + " labels misaligned");
		}
		const down = document.querySelector('[data-testid="atlas-stat-down"]');
		const reach = document.querySelector('[data-testid="atlas-stat-up_reachability"]');
		const unm = document.querySelector('[data-testid="atlas-stat-unmeasurable"]');
		if (!down || !reach || !unm) problems.push("missing comparison stats");
		else if (reach.getBoundingClientRect().width + 1 < down.getBoundingClientRect().width) {
			problems.push("reachability box is narrower than Down");
		}
		const verdict = document.querySelector('[data-testid="atlas-verdict-stat"]');
		const ihi = document.querySelector('[data-testid="atlas-ihi-chip"]');
		if (!verdict || !ihi) problems.push("missing verdict or IHI box");
		return problems.join("\n");
	}`

	for _, width := range []int{1280, 390} {
		if err := h.page.SetViewportSize(width, 900); err != nil {
			t.Fatal(err)
		}
		if _, err := h.page.Goto(h.baseURL + "/atlas"); err != nil {
			t.Fatalf("goto atlas at %d: %v", width, err)
		}
		raw, err := h.page.Evaluate(layout)
		if err != nil {
			t.Fatalf("measure %d: %v", width, err)
		}
		if msg, _ := raw.(string); msg != "" {
			t.Fatalf("stat rail at %dpx:\n%s", width, msg)
		}
	}
}

func TestAtlasHeaderChipsFitAtPhoneAndDesktop(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	h := newHarnessWithDeps(t, fixture(), func(deps *web.Deps) {
		deps.Version = "v1.0.9-123-gabcdef0123456789"
		deps.Health = staticHealth{index: ihi.Index{
			Score: 88,
			Parts: []ihi.Part{{Name: "Own health", Score: 88, Weight: 1, At: now}},
		}}
		deps.Verdict = staticVerdict{res: verdict.Result{Verdict: verdict.Stale, Detail: "no probe"}}
	})
	h.login(t)

	// The approved landing page has one status pill in the header. The verdict
	// and the health index live in the merged #atlas-summary rail, so this test
	// checks the pill count, a single-line section nav, and summary boxes that
	// stay inside the page at phone and desktop widths.
	const layout = `() => {
		const vw = document.documentElement.clientWidth;
		const problems = [];
		const bar = document.querySelector('.atlas-bar');
		if (!bar) return 'missing atlas header';
		const barBox = bar.getBoundingClientRect();
		if (barBox.right > vw + 1 || barBox.left < -1) problems.push('header off page');

		const pills = bar.querySelectorAll('.status-pill');
		if (pills.length !== 1) problems.push('status pill count ' + pills.length);
		const oldChips = bar.querySelectorAll('.verdict, .ihi-chip');
		if (oldChips.length) problems.push('separate header chips ' + oldChips.length);

		const controls = [...bar.querySelectorAll('.brand, .atlas-brand-tag, .status-pill, .atlas-nav, .muted, .controls')];
		for (const el of controls) {
			const b = el.getBoundingClientRect();
			if (b.width < 1 && b.height < 1) continue;
			const id = el.getAttribute('data-testid') || el.className || el.tagName;
			if (b.right > vw + 1 || b.left < -1) problems.push('offpage header ' + id);
			if (b.right > barBox.right + 1 || b.left < barBox.left - 1) problems.push('outside header ' + id);
		}

		const nav = bar.querySelector('.atlas-nav');
		if (!nav) {
			problems.push('missing section nav');
		} else {
			const navBox = nav.getBoundingClientRect();
			if (navBox.width < 40 || navBox.height < 1) problems.push('section nav is not visible');
			if (navBox.right > vw + 1 || navBox.left < -1) problems.push('section nav is off page');
			const tops = new Set([...nav.querySelectorAll('a')].map((a) => Math.round(a.getBoundingClientRect().top)));
			if (tops.size !== 1) problems.push('section nav wrapped to ' + tops.size + ' lines');
		}
		if (document.documentElement.scrollWidth > vw + 1) {
			problems.push('page overflow ' + document.documentElement.scrollWidth);
		}

		const summary = document.querySelector('#atlas-summary');
		if (!summary) {
			problems.push('missing summary panel');
		} else {
			for (const [name, selector] of [
				['verdict', '[data-testid="atlas-verdict-stat"]'],
				['health index', '[data-testid="atlas-ihi-chip"]'],
			]) {
				const el = summary.querySelector(selector);
				if (!el) {
					problems.push('summary missing ' + name + ' box');
					continue;
				}
				const b = el.getBoundingClientRect();
				if (b.right > vw + 1 || b.left < -1) problems.push('offpage summary ' + name);
				if (el.scrollWidth > el.clientWidth + 1) problems.push('clipped summary ' + name);
				const style = getComputedStyle(el);
				if (style.minWidth !== '0px') problems.push('summary min-width ' + name + ' = ' + style.minWidth);
				if (style.overflowWrap !== 'anywhere') problems.push('summary overflow-wrap ' + name + ' = ' + style.overflowWrap);
			}
		}
		return problems.join("\n");
	}`

	for _, width := range []int{1280, 390} {
		if err := h.page.SetViewportSize(width, 900); err != nil {
			t.Fatal(err)
		}
		if _, err := h.page.Goto(h.baseURL + "/atlas"); err != nil {
			t.Fatalf("goto atlas at %d: %v", width, err)
		}
		raw, err := h.page.Evaluate(layout)
		if err != nil {
			t.Fatalf("measure %d: %v", width, err)
		}
		if msg, _ := raw.(string); msg != "" {
			t.Fatalf("atlas chips at %dpx:\n%s", width, msg)
		}
	}
}

func TestAtlasGlossaryTooltips(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	corridors := &fakeCorridors{
		statuses: []store.CorridorStatus{{
			Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"},
			Latest:   &store.CorridorSample{CorridorID: "nyc-lon", TS: start, RTTMS: 83, OK: true},
		}},
		endpoints: map[string][]string{"nyc-lon": {"www.nytimes.com:443", "www.bbc.co.uk:443"}},
	}
	m := board.NewMemory(
		board.Target{
			ID: "down", Name: "Down service", Host: "down.example", Country: "US",
			Sector: "cloud", State: board.StateDown, ErrorClass: "http_timeout",
			Stage: "http", Since: start.Add(-2 * time.Hour),
		},
		board.Target{ID: "up", Name: "Up service", Host: "up.example", Country: "US", Sector: "cloud", State: board.StateUp},
	)
	h := newHarnessWithDeps(t, m, func(deps *web.Deps) {
		deps.Corridors = corridors
		deps.CorridorEndpoints = corridors
	})
	h.login(t)
	if _, err := h.page.Goto(h.baseURL + "/"); err != nil {
		t.Fatalf("goto atlas: %v", err)
	}

	expect := playwright.NewPlaywrightAssertions(5000)
	tip := h.page.Locator("#gloss-tip")
	rtt := h.page.Locator(`th[data-gloss="rtt"]`)
	if err := expect.Locator(rtt).ToHaveAttribute("data-gloss-term", "rtt"); err != nil {
		t.Fatalf("RTT header was not decorated: %v", err)
	}

	// Hover scrolls the header into view, so settle the scroll position first.
	// Otherwise a viewport-relative box would move even though the layout did not.
	if err := rtt.ScrollIntoViewIfNeeded(); err != nil {
		t.Fatalf("scroll to RTT header: %v", err)
	}
	before := elementBox(t, rtt)
	if err := rtt.Hover(); err != nil {
		t.Fatalf("hover RTT header: %v", err)
	}
	if err := expect.Locator(tip).ToBeVisible(); err != nil {
		t.Fatalf("hover did not open the tip: %v", err)
	}
	if err := expect.Locator(tip.Locator(".gloss-tip-title")).ToHaveText("RTT"); err != nil {
		t.Fatalf("hover tip title: %v", err)
	}
	after := elementBox(t, rtt)
	for i := range before {
		if math.Abs(after[i]-before[i]) > 0.5 {
			t.Fatalf("opening the tip shifted the decorated header: before=%v after=%v", before, after)
		}
	}

	if err := h.page.Keyboard().Press("Escape"); err != nil {
		t.Fatal(err)
	}
	if err := expect.Locator(tip).ToBeHidden(); err != nil {
		t.Fatalf("Escape did not close the tip: %v", err)
	}

	if err := rtt.Locator(".gloss-btn").Focus(); err != nil {
		t.Fatalf("focus the glossary button: %v", err)
	}
	if err := expect.Locator(tip).ToBeVisible(); err != nil {
		t.Fatalf("keyboard focus did not open the tip: %v", err)
	}
	if err := h.page.Keyboard().Press("Escape"); err != nil {
		t.Fatal(err)
	}

	detail := h.page.Locator(`[data-testid="atlas-worst-row"] .worst-detail`).First()
	if err := expect.Locator(detail).ToHaveAttribute("data-gloss-term", "http_timeout"); err != nil {
		t.Fatalf("Worst right now reason code was not decorated: %v", err)
	}
	if err := detail.Hover(); err != nil {
		t.Fatalf("hover reason code: %v", err)
	}
	if err := expect.Locator(tip.Locator(".gloss-tip-title")).ToHaveText("HTTP timeout"); err != nil {
		t.Fatalf("reason code tip title: %v", err)
	}
	if err := h.page.Keyboard().Press("Escape"); err != nil {
		t.Fatal(err)
	}

	// A phone viewport with touch input: a tap opens the header tip, and a tap
	// on a decorated label inside a link opens the tip without navigating.
	if err := h.page.SetViewportSize(390, 844); err != nil {
		t.Fatal(err)
	}
	// Stacked phone tables hide the <thead>, so the RTT value cell carries the
	// same glossary term where the label remains readable.
	rtt = h.page.Locator(`td[data-gloss="rtt"]`).First()
	if err := expect.Locator(rtt).ToHaveAttribute("data-gloss-term", "rtt"); err != nil {
		t.Fatalf("RTT value lost its decoration at phone width: %v", err)
	}
	if err := rtt.ScrollIntoViewIfNeeded(); err != nil {
		t.Fatalf("scroll RTT value into view: %v", err)
	}
	if err := rtt.Tap(); err != nil {
		t.Fatalf("tap RTT value: %v", err)
	}
	if err := expect.Locator(tip).ToBeVisible(); err != nil {
		t.Fatalf("tap did not open the tip: %v", err)
	}
	if err := h.page.Keyboard().Press("Escape"); err != nil {
		t.Fatal(err)
	}

	detail = h.page.Locator(`[data-testid="atlas-worst-row"] .worst-detail`).First()
	beforeURL := h.page.URL()
	if err := detail.Tap(); err != nil {
		t.Fatalf("tap reason code: %v", err)
	}
	if err := expect.Locator(tip).ToBeVisible(); err != nil {
		t.Fatalf("tap on a decorated label did not open the tip: %v", err)
	}
	if got := h.page.URL(); got != beforeURL {
		t.Fatalf("tap on a decorated label navigated to %q, want to stay on %q", got, beforeURL)
	}
	if err := expect.Locator(tip.Locator(".gloss-tip-title")).ToHaveText("HTTP timeout"); err != nil {
		t.Fatalf("tap reason code title: %v", err)
	}
	if err := h.page.Keyboard().Press("Escape"); err != nil {
		t.Fatal(err)
	}

	// A tap also makes Chromium send compatibility mouse events. On v1.0.23 a
	// mouseout on the tapped label scheduled a close 180ms later, so the tip
	// vanished about 0.2s after it opened. Replay the sequence seen live and
	// keep the tip open.
	dispatchCompatMouse := func(label playwright.Locator) error {
		_, err := label.Evaluate(`(el) => {
			const body = document.body;
			const opts = (related) => ({bubbles: true, cancelable: true, view: window, relatedTarget: related});
			body.dispatchEvent(new MouseEvent("mouseover", opts(el)));
			el.dispatchEvent(new MouseEvent("mouseover", opts(body)));
			el.dispatchEvent(new MouseEvent("mouseout", opts(body)));
			body.dispatchEvent(new MouseEvent("mouseover", opts(el)));
		}`, nil)
		return err
	}
	tapStaysOpen := func(label playwright.Locator, title string) {
		t.Helper()
		if err := label.ScrollIntoViewIfNeeded(); err != nil {
			t.Fatalf("scroll %q into view: %v", title, err)
		}
		if err := label.Tap(); err != nil {
			t.Fatalf("tap %q: %v", title, err)
		}
		if err := expect.Locator(tip).ToBeVisible(); err != nil {
			t.Fatalf("tap %q did not open the tip: %v", title, err)
		}
		if err := dispatchCompatMouse(label); err != nil {
			t.Fatalf("dispatch compatibility mouse events for %q: %v", title, err)
		}
		h.page.WaitForTimeout(500)
		if err := expect.Locator(tip).ToBeVisible(); err != nil {
			t.Fatalf("tip for %q closed after compatibility mouse events: %v", title, err)
		}
		if err := expect.Locator(tip.Locator(".gloss-tip-title")).ToHaveText(title); err != nil {
			t.Fatalf("tip title after tap on %q: %v", title, err)
		}
		if err := h.page.Keyboard().Press("Escape"); err != nil {
			t.Fatal(err)
		}
		if err := expect.Locator(tip).ToBeHidden(); err != nil {
			t.Fatalf("Escape did not close the tip for %q: %v", title, err)
		}
	}
	tapStaysOpen(h.page.Locator(`td[data-gloss="rtt"]`).First(), "RTT")
	heading := h.page.Locator(`h2#atlas-corridors-title`)
	if err := expect.Locator(heading).ToHaveAttribute("data-gloss-term", "corridor"); err != nil {
		t.Fatalf("Corridors heading was not decorated: %v", err)
	}
	tapStaysOpen(heading, "Corridor")
}

func elementBox(t *testing.T, loc playwright.Locator) [4]float64 {
	t.Helper()
	// Document coordinates, so a scroll that brings the element into view for
	// the hover does not look like a layout shift.
	raw, err := loc.Evaluate(`el => {
		const r = el.getBoundingClientRect();
		return [r.left + window.scrollX, r.top + window.scrollY, r.width, r.height];
	}`, nil)
	if err != nil {
		t.Fatalf("measure element: %v", err)
	}
	values, ok := raw.([]any)
	if !ok || len(values) != 4 {
		t.Fatalf("measure element returned %T", raw)
	}
	var box [4]float64
	for i, value := range values {
		n, ok := toFloat(value)
		if !ok {
			t.Fatalf("measure element value %d = %T", i, value)
		}
		box[i] = n
	}
	return box
}
