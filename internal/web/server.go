package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Greg-2600/netweather/internal/baseline"
	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/corridor"
	"github.com/Greg-2600/netweather/internal/httpzip"
	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/netx"
	"github.com/Greg-2600/netweather/internal/region"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/streamlimit"
	"github.com/Greg-2600/netweather/internal/vantagegeo"
	"github.com/Greg-2600/netweather/internal/verdict"
)

type server struct {
	deps    Deps
	auth    *authenticator
	tmpl    *template.Template
	now     func() time.Time
	streams *streamlimit.Limiter
}

// Optional-provider failures keep their original browser text and event names
// after the shared-builder extraction so existing alerting still matches.
var (
	errIncidentLogNotConfigured = errors.New("incident log is not configured")
	errCoverageNotConfigured    = errors.New("coverage is not configured")
	errFeedStatesFailed         = errors.New("feed states failed")
	errFeedEventsFailed         = errors.New("external events failed")
	errMaintenanceNotConfigured = errors.New("maintenance windows are not configured")
)

// New builds the browser-facing handler: login, board, target detail, and the
// SSE stream. The API is mounted separately; the two share the read model.
func New(deps Deps) (http.Handler, error) {
	if deps.Source == nil {
		return nil, errNoSource
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	tmpl, err := loadTemplates()
	if err != nil {
		return nil, fmt.Errorf("web: parse templates: %w", err)
	}

	s := &server{
		deps:    deps,
		auth:    newAuthenticator(deps.Token),
		tmpl:    tmpl,
		now:     time.Now,
		streams: deps.StreamLimit,
	}
	if s.streams == nil {
		s.streams = streamlimit.New(streamlimit.DefaultTotal, streamlimit.DefaultPerIP)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "User-agent: *\nDisallow: /\n")
	})
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.requireSession(http.HandlerFunc(s.handleLogout)).ServeHTTP)
	mux.Handle("/static/", noDirListing(withStaticETag(http.FileServer(http.FS(staticFS)))))
	mux.Handle("/events", s.requireSession(http.HandlerFunc(s.handleEvents)))
	legacyPage := func(next http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			// Browsers get the single Atlas page. Non-browser clients keep the
			// old route for compatibility with existing probes and tests.
			if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html") {
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			next.ServeHTTP(w, r)
		}
	}
	mux.HandleFunc("/targets/", s.requireSession(http.HandlerFunc(s.handleTarget)).ServeHTTP)
	// Sector and country group history exports. The HTML group strip lives on
	// the board and Atlas group headers; only the CSV is a route of its own.
	mux.HandleFunc("/sectors/", s.requireSession(http.HandlerFunc(s.handleGroupHistory)).ServeHTTP)
	mux.HandleFunc("/countries/", s.requireSession(http.HandlerFunc(s.handleGroupHistory)).ServeHTTP)
	// The corridor summary CSV is the same table the corridor page renders, in
	// the page's order. It keeps that page's session gate and is not a legacy
	// HTML page, so a browser Accept downloads the file directly.
	mux.HandleFunc("/corridors.csv", s.requireSession(http.HandlerFunc(s.handleCorridorsCSV)).ServeHTTP)
	// The corridor history export is a CSV under the corridor page's own
	// subtree. The HTML page stays at exactly /corridors, so a browser Accept
	// still redirects to the Atlas rather than reaching this handler.
	mux.HandleFunc("/corridors/", s.requireSession(http.HandlerFunc(s.handleCorridorHistory)).ServeHTTP)
	mux.HandleFunc("/incidents", legacyPage(s.requireSession(http.HandlerFunc(s.handleIncidents))))
	mux.HandleFunc("/incidents/", s.requireSession(http.HandlerFunc(s.handleIncident)).ServeHTTP)
	// The Atom feed is the same list, not a legacy HTML page. A browser Accept
	// must still receive the document, and the session gate is the one the
	// incidents list already uses.
	mux.HandleFunc("/incidents.atom", s.requireSession(http.HandlerFunc(s.handleIncidentFeed)).ServeHTTP)
	// The board snapshot CSV is the same filtered fleet the board renders, in
	// source order. It uses the board's session gate and is not redirected by
	// the browser Accept rule, because a browser may download it directly.
	mux.HandleFunc("/board.csv", s.requireSession(http.HandlerFunc(s.handleBoardCSV)).ServeHTTP)
	// The world country summary CSV is the same worst-first country rows the
	// world view renders. It keeps the world page's session gate and is not a
	// legacy HTML page, so a browser Accept downloads the file directly.
	mux.HandleFunc("/world.csv", s.requireSession(http.HandlerFunc(s.handleWorldCSV)).ServeHTTP)
	// The hub endpoint CSV is the same city-worst, endpoint-severity order the
	// hub view renders. It keeps the hubs page's session gate and is not a
	// legacy HTML page, so a browser Accept downloads the file directly.
	mux.HandleFunc("/hubs.csv", s.requireSession(http.HandlerFunc(s.handleHubsCSV)).ServeHTTP)
	// The incident log CSV is the same bounded list the incidents page reads,
	// not a legacy HTML page. It keeps that page's session gate and is not
	// redirected by the browser Accept rule.
	mux.HandleFunc("/incidents.csv", s.requireSession(http.HandlerFunc(s.handleIncidentsCSV)).ServeHTTP)
	// The maintenance calendar is the same list of declared windows, not a
	// legacy HTML page. A browser Accept still receives the document, and the
	// session gate is the one the incidents list and the Atom feed already use.
	mux.HandleFunc("/maintenance.ics", s.requireSession(http.HandlerFunc(s.handleMaintenanceFeed)).ServeHTTP)
	// The maintenance CSV is the same bounded selection as the calendar, as a
	// plain table. It is not a legacy HTML page, so a browser Accept downloads
	// the file directly, and it keeps the incidents-page session gate.
	mux.HandleFunc("/maintenance.csv", s.requireSession(http.HandlerFunc(s.handleMaintenanceCSV)).ServeHTTP)
	// The feed event CSV is the same bounded newest-first event list the feeds
	// page reads, with the same limit handling. It is not a legacy HTML page,
	// so a browser Accept downloads the file directly, behind the feeds gate.
	mux.HandleFunc("/feeds.csv", s.requireSession(http.HandlerFunc(s.handleFeedsCSV)).ServeHTTP)
	// The feed status CSV is the same feed-health table the feeds page renders,
	// from the same state read. It is not a legacy HTML page, so a browser
	// Accept downloads the file directly, behind the feeds gate.
	mux.HandleFunc("/feeds/status.csv", s.requireSession(http.HandlerFunc(s.handleFeedsStatusCSV)).ServeHTTP)
	// The coverage trend export lives under the coverage page's exact route,
	// so a browser Accept for /coverage still redirects to the Atlas while the
	// CSV inherits the same session gate as that page.
	mux.HandleFunc("/coverage/history.csv", s.requireSession(http.HandlerFunc(s.handleCoverageHistoryCSV)).ServeHTTP)
	// The blind-spot export shares the coverage page's session gate and is not
	// a legacy HTML page, so a browser Accept downloads the file directly.
	mux.HandleFunc("/coverage/blind-spots.csv", s.requireSession(http.HandlerFunc(s.handleCoverageBlindSpotsCSV)).ServeHTTP)
	// The sector table export shares the same coverage gate and is not a legacy
	// HTML page either, so a browser Accept downloads the file directly.
	mux.HandleFunc("/coverage/sectors.csv", s.requireSession(http.HandlerFunc(s.handleCoverageSectorsCSV)).ServeHTTP)
	// The stale-target export shares the same coverage gate and is not a legacy
	// HTML page either, so a browser Accept downloads the file directly.
	mux.HandleFunc("/coverage/stale-targets.csv", s.requireSession(http.HandlerFunc(s.handleCoverageStaleTargetsCSV)).ServeHTTP)
	// The IHI component export shares the health-index page's session gate and
	// is not a legacy HTML page, so a browser Accept downloads the file directly.
	mux.HandleFunc("/ihi.csv", s.requireSession(http.HandlerFunc(s.handleIHICSV)).ServeHTTP)
	// The diagnostics log-ring export shares the diagnostics page's session gate
	// and is not a legacy HTML page, so a browser Accept downloads the file directly.
	mux.HandleFunc("/diagnostics/logs.csv", s.requireSession(http.HandlerFunc(s.handleDiagnosticsLogsCSV)).ServeHTTP)
	// The active debug-scopes export shares the diagnostics page's session gate
	// and is not a legacy HTML page, so a browser Accept downloads the file directly.
	mux.HandleFunc("/diagnostics/scopes.csv", s.requireSession(http.HandlerFunc(s.handleDiagnosticsScopesCSV)).ServeHTTP)
	legacy := map[string]http.HandlerFunc{
		"/coverage":    s.requireSession(http.HandlerFunc(s.handleCoverage)).ServeHTTP,
		"/world":       s.requireSession(http.HandlerFunc(s.handleWorld)).ServeHTTP,
		"/hubs":        s.requireSession(http.HandlerFunc(s.handleHubs)).ServeHTTP,
		"/corridors":   s.requireSession(http.HandlerFunc(s.handleCorridors)).ServeHTTP,
		"/feeds":       s.requireSession(http.HandlerFunc(s.handleFeeds)).ServeHTTP,
		"/map":         s.requireSession(http.HandlerFunc(s.handleMap)).ServeHTTP,
		"/ihi":         s.requireSession(http.HandlerFunc(s.handleIHI)).ServeHTTP,
		"/diagnostics": s.requireSession(http.HandlerFunc(s.handleDiagnostics)).ServeHTTP,
		"/board":       s.requireSession(http.HandlerFunc(s.handleBoard)).ServeHTTP,
	}
	for path, handler := range legacy {
		mux.HandleFunc(path, legacyPage(http.HandlerFunc(handler)))
	}
	mux.HandleFunc("/icon/", s.requireSession(http.HandlerFunc(s.handleIcon)).ServeHTTP)
	mux.HandleFunc("/logo/", s.requireSession(http.HandlerFunc(s.handleLogo)).ServeHTTP)
	mux.Handle("/", s.requireSession(http.HandlerFunc(s.handleAtlas)))
	// /flag/ is public static artwork, like /static: it carries no target or
	// operator data, so it does not need the session. Dispatch it before mux
	// path cleaning so a traversal string reaches the strict validator and gets
	// the same 404 as an unknown code instead of a redirect.
	root := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/flag" || strings.HasPrefix(r.URL.Path, "/flag/") {
			handleFlag(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
	// Compression is inside the security-header middleware so CSP, nosniff and
	// the rest are already set when the body decision is made. It is safe to
	// mount around the whole browser surface because the shared middleware
	// never compresses HTML: every application page and the login form carry a
	// CSRF token (login also carries the access token), and gzipping a body
	// that mixes the request with a secret is the BREACH attack. Static text
	// assets (glossary.json, CSS, JS, SVG) and secret-free plain text still
	// compress. SSE is excluded by its content type and by Flush.
	return withRequestID(withAccessLog(deps.Logger, withSecurityHeaders(httpzip.WithCompression(rejectUnsafeLogoPath(root))))), nil
}

// noDirListing hides the embedded asset tree. http.FileServer renders an HTML
// index for any directory path, so a trailing slash returns 404 instead while
// every file under /static/ is still served unchanged.
func noDirListing(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/static/" || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// --- login -----------------------------------------------------------------

type loginView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure bool
	// NoAuth marks an instance running without a token. The page says so on
	// every render: an unauthenticated board is readable and actionable by
	// anyone who can reach it (NETWORKING.md 7.1).
	NoAuth bool
	Error  string
	CSRF   string
	Token  string
	// Next is the same-origin page to return to after a successful login. It
	// is validated by safeNext on the way in and on the way out
	// (THREAT_MODEL.md T9).
	Next string
}

// maxActionBody caps a UI POST body. A login form, an annotation, or a trace
// request is a few hundred bytes; anything larger is not a form this handler
// understands, and parsing it costs memory for no benefit (THREAT_MODEL.md T10).
const maxActionBody = 8 << 10

// safeNext returns the same-origin path a login should return to, or "/". The
// login form carries the destination in a hidden field, so it is attacker
// controlled: an absolute URL, a protocol-relative "//host", a backslash that
// browsers normalise, or a control character all fall back to the board rather
// than turning the login page into an open redirect (THREAT_MODEL.md T9).
func safeNext(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	if strings.ContainsAny(raw, "\\\r\n\x00") {
		return "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" {
		return "/"
	}
	if u.Path == "" || !strings.HasPrefix(u.Path, "/") {
		return "/"
	}
	// Never bounce back into the auth machinery.
	switch u.Path {
	case "/login", "/logout":
		return "/"
	}
	return u.RequestURI()
}

// errorView is the browser surface's only error page. It carries a short
// statement and the request id, never the internal error: the detail is in the
// log line the handler already wrote (THREAT_MODEL.md T15).
type errorView struct {
	Insecure  bool
	NoAuth    bool
	Status    int
	Headline  string
	RequestID string
}

// renderError writes the generic page. It is deliberately not the API's JSON
// envelope: a browser asked for HTML.
func (s *server) renderError(w http.ResponseWriter, r *http.Request, status int, headline string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = s.tmpl.ExecuteTemplate(w, "error.html", errorView{
		Insecure:  s.insecure(r),
		NoAuth:    s.auth.disabled(),
		Status:    status,
		Headline:  headline,
		RequestID: requestIDFrom(r),
	})
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	now := s.now()

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if _, _, ok := s.auth.sessionFrom(r); ok {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		csrf := randomToken()
		s.auth.setCSRFCookie(w, csrf, now, s.secureCookie(r))
		s.renderLogin(w, r, http.StatusOK, loginView{
			CSRF: csrf,
			Next: safeNext(r.URL.Query().Get("next")),
		})

	case http.MethodPost:
		// A login form is a few hundred bytes. Cap the body so a large POST
		// cannot make the handler parse megabytes; the same 8 KiB ceiling the
		// API action bodies use applies here (THREAT_MODEL.md T10).
		r.Body = http.MaxBytesReader(w, r.Body, maxActionBody)
		if err := r.ParseForm(); err != nil {
			s.renderLogin(w, r, http.StatusBadRequest,
				loginView{Error: "Malformed form.", Next: safeNext(r.PostFormValue("next"))})
			return
		}
		// The destination travels with the form so a failed attempt does not
		// lose it; safeNext is the only thing that decides whether it is
		// usable (THREAT_MODEL.md T9).
		next := safeNext(r.PostFormValue("next"))
		if !s.auth.limit.Allow(s.clientIP(r)) || !s.auth.global.Allow("login") {
			w.Header().Set("Retry-After", "60")
			s.renderLogin(w, r, http.StatusTooManyRequests,
				loginView{Error: "Too many attempts. Wait a minute.", Next: next})
			return
		}
		if !s.auth.csrfMatches(r, r.PostFormValue("csrf")) {
			csrf := randomToken()
			s.auth.setCSRFCookie(w, csrf, now, s.secureCookie(r))
			s.renderLogin(w, r, http.StatusForbidden,
				loginView{Error: "Session expired. Try again.", CSRF: csrf, Next: next})
			return
		}
		if !s.auth.checkToken(r.PostFormValue("token")) {
			s.deps.Logger.Warn("login failed",
				"event", "login_failed", "component", "http", "client", s.clientIP(r))
			s.renderLogin(w, r, http.StatusUnauthorized, loginView{
				Error: "That token is not correct.",
				CSRF:  r.PostFormValue("csrf"),
				Next:  next,
			})
			return
		}
		s.auth.setSessionCookie(w, s.auth.issueSession(now, now), now, s.secureCookie(r))
		s.deps.Logger.Info("login ok", "event", "login_ok", "component", "http", "client", s.clientIP(r))
		// #nosec G710 -- next is the output of safeNext, which admits only a
		// same-origin path; the taint analyzer cannot see through that helper.
		http.Redirect(w, r, next, http.StatusSeeOther)

	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *server) renderLogin(w http.ResponseWriter, r *http.Request, status int, view loginView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	view.Token = s.auth.token
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = s.tmpl.ExecuteTemplate(w, "login.html", view)
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// A logout form is a few hundred bytes. Cap the body so the same 8 KiB
	// ceiling as the other browser POSTs applies before ParseForm reads it
	// (THREAT_MODEL.md T10).
	r.Body = http.MaxBytesReader(w, r.Body, maxActionBody)
	if err := r.ParseForm(); err != nil || !s.auth.csrfMatches(r, r.PostFormValue("csrf")) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.auth.clearSessionCookie(w, s.secureCookie(r))
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// --- board -----------------------------------------------------------------

// tileView is the per-target tile. It carries only the fields the board and
// target templates read: the drawer's certificate, DNS, ASN, prefix, probe,
// port and interval details come from the board.Target on the target page, so
// keeping copies here made every 1,000-target render allocate about 300 KB
// that no template ever read.
type tileView struct {
	ID    string
	Name  string
	Host  string
	State string
	Text  string
	Glyph string
	Class string
	Since string
	// LastUp is the "last seen up" timer, set only for a down target.
	LastUp ageView
	Aria   string
	// Flag is the bundled flag-icons code for the target's learned country, or
	// empty when no flag is embedded. Country is the code as text, including
	// XN and any other code with no artwork, so a missing flag is never a
	// broken image. An empty country renders neither.
	Flag    string
	Country string
	// StateTitle explains a label that is more specific than the stored state,
	// such as a bot challenge that is still stored as blocked.
	StateTitle string
	// ChallengeSince is the visible "blocked since" date for a bot-challenge
	// tile. A challenge stays BLOCKED in the store, so the first blocked date is
	// the state's own start time. Empty means the tile is not a bot challenge.
	ChallengeSince string
	Badge          string
	BadgeTitle     string
	Quarantined    bool
	// Measurability is the calibration verdict ("unmeasurable"). The live count
	// script needs it to keep the summary chip in step with the server, which
	// counts such a target as unmeasurable even when its stored state is blocked.
	Measurability string
	Icon          string
	// Spark is the 24-hour healthy-share shape, rendered only in comfortable
	// density. Empty means "no history", which the tile shows as nothing rather
	// than a fabricated line.
	Spark string
	// Local marks a DOWN tile while the global verdict says the monitor's own
	// path is the problem. The target keeps its confirmed state; only the
	// presentation is muted (DESIGN.md §3.3).
	Local bool
}

type countView struct {
	State string
	Label string
	Glyph string
	Class string
	Count int
}

type boardView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure bool
	// NoAuth marks an instance running without a token. The page says so on
	// every render: an unauthenticated board is readable and actionable by
	// anyone who can reach it (NETWORKING.md 7.1).
	NoAuth  bool
	Version string
	CSRF    string
	Groups  []groupView
	Counts  []countView
	Paused  bool
	// Group is the current grouping key, and GroupOptions is the toggle. The
	// board is about "airlines are down" only when the reader chose that lens.
	Group        string
	GroupOptions []toggleOption
	// Density is the tile-size lens, and DensityOptions is its toggle.
	Density        string
	DensityOptions []toggleOption
	// Country is the active country filter, uppercase ISO-3166-1 when set.
	// The clear link drops it without dropping focus or the grouping lens.
	Country    string
	CountryOff string
	// Region is the active continent filter. It is derived from each target's
	// country code, never a stored location. RegionOff clears only this filter.
	Region    string
	RegionOff string
	// Focus hides everything that is not DOWN or DEGRADED. The counts still
	// describe the whole fleet, so the summary does not lie about what is
	// hidden.
	Focus bool
	// Feeds is the staleness strip. A dead feed is visible rather than blank.
	Feeds       []feedView
	FeedNote    string
	FeedWarning bool
	// DNSObservations is the collapsed DNS divergence strip. A reader that
	// fails says so; an unconfigured one simply omits the strip.
	DNSObservations []dnsObservationView
	DNSNote         string
	// VantageNote states a recent egress move and what it did to the
	// baselines (DESIGN.md §7.5). Empty means no change in the last day or no
	// reader configured.
	VantageNote string
	// ConfigNote states the last rejected config edit. The previous target
	// set stays live; the note is how the operator learns the edit did not
	// take effect (THREAT_MODEL.md T36).
	ConfigNote string
	// BudgetNote is set only while the daily egress budget is spent. It is a
	// hard stop, so the board names the reason rather than showing old tiles as
	// if they were fresh (ACCEPTABLE_USE.md §4).
	BudgetNote string
	// TorBudget is the Tor vantage's daily volume line, or empty when Tor is
	// not configured. It is always shown while Tor is on, because a paused
	// corroboration source explains why regional evidence went quiet.
	TorBudget string
	// TorFooter is the footer disclosure of the Tor exit countries in use. It
	// is always present so the footer can state "not active" honestly.
	TorFooter torFooterView
	// ColdStartNote is set when most of the fleet has not been probed yet, so
	// a fresh install does not read as a quiet or broken monitor. It states
	// what is happening rather than implying health.
	ColdStartNote string
	// Health is the Internet Health Index summary (DESIGN.md §11). OK is false
	// when nothing could be scored, and the chip then states that instead of
	// rendering a zero as health.
	Health healthView
	// Verdict is the one global verdict from DESIGN.md §3.3 and its sentence.
	// An empty Verdict means the source is not wired, and the badge is omitted.
	Verdict verdict.Result
	// CoverageNote is set when the detector reports a coverage collapse. It is
	// an advisory, not a tile colour: a mass bot-wall rollout must not read as
	// a mass outage (DESIGN.md §7.2).
	CoverageNote string
	// Fleet is the overview line: judged health, its learned band, and the
	// counters that make the denominator visible (DESIGN.md §10.1).
	Fleet fleetView
	// Incidents is the "what's happening" summary: the newest open incidents,
	// headline and link only (DESIGN.md §10.1). HappeningNote states why the
	// list is empty when the reader is missing or the query failed.
	Incidents     []happeningView
	HappeningNote string
	// Maintenance lists declared windows that cover the current time and have
	// not been completed. Future and completed windows stay on the incidents
	// page. The list is context: it never changes a verdict.
	Maintenance     []maintenanceRow
	MaintenanceNote string
}

// happeningView is one open incident on the board summary. It is deliberately
// shallow: the incidents page carries attribution and evidence.
type happeningView struct {
	ID       string
	Headline string
	Scope    string
	OpenedAt string
}

// fleetView is the overview line as the board renders it. The percentages are
// strings so the template does no arithmetic.
type fleetView struct {
	OK      bool
	Health  string
	Band    string
	Widened bool
	Note    string
	Detail  string
}

// toFleetView formats one fleet reading. A scope with no judged targets says so
// rather than rendering 0%; a short baseline says "learning" rather than
// drawing an invented band.
func toFleetView(f store.FleetHealth, now time.Time) fleetView {
	view := fleetView{}
	if f.Judged == 0 {
		view.Note = "No judgeable targets yet."
		return view
	}
	view.OK = true
	view.Health = fmt.Sprintf("%.1f%%", f.Healthy*100)

	if f.Band {
		view.Band = fmt.Sprintf("%.1f-%.1f%%", f.Lower*100, f.Upper*100)
		view.Widened = f.Widened
	} else {
		view.Note = fmt.Sprintf("learning %d/%d baseline samples", f.Samples, f.Window)
	}

	last := "no probe yet"
	if !f.LastProbe.IsZero() {
		age := now.Sub(f.LastProbe)
		if age < 0 {
			age = 0
		}
		last = "last cycle " + age.Round(time.Second).String() + " ago"
	}
	view.Detail = fmt.Sprintf("%s · %d targets · %d unmeasurable",
		last, f.Total, f.Unmeasurable)
	return view
}

// healthView is the index as a page renders it. Weights are percentages and
// timestamps are short, because the number is a summary and the detail belongs
// on /ihi.
type healthView struct {
	OK      bool
	Score   int
	Parts   []healthPartView
	Dropped []healthDroppedView
	Note    string
}

type healthPartView struct {
	Name   string
	Score  int
	Weight string
	At     string
}

type healthDroppedView struct {
	Name   string
	Reason string
}

// toHealthView formats one index for both the board chip and the page.
func toHealthView(index ihi.Index) healthView {
	view := healthView{OK: len(index.Parts) > 0, Score: int(index.Score + 0.5)}
	if !view.OK {
		view.Note = "No component could be scored yet."
	}
	for _, part := range index.Parts {
		view.Parts = append(view.Parts, healthPartView{
			Name:   part.Name,
			Score:  int(part.Score + 0.5),
			Weight: fmt.Sprintf("%.0f%%", part.Weight*100),
			At:     part.At.UTC().Format("15:04"),
		})
	}
	for _, dropped := range index.Dropped {
		view.Dropped = append(view.Dropped, healthDroppedView{
			Name: dropped.Name, Reason: dropped.Reason,
		})
	}
	return view
}

// feedView is one feed's health on the board. Status is text, not only colour.
type feedView struct {
	Name   string
	Status string
	Age    string
	Detail string
	Stale  bool
}

// dnsObservationView is one divergence verdict in the board strip.
type dnsObservationView struct {
	Host       string
	Verdict    string
	Confidence string
	Detail     string
	At         string
}

// groupView is one slice of the board. Sectors are the default unit because
// "airlines are down" is a different claim from "one airline is down", and a
// flat wall of icons hides the difference. The same view serves every grouping
// key so the summary, collapse behaviour, and ordering cannot diverge.
type groupView struct {
	Name     string
	Label    string
	Count    int
	Worst    string
	WorstCls string
	Glyph    string
	Healthy  bool
	// Muted marks the unmeasurable bucket, which sits at the bottom and is
	// styled quietly: it is a visibility fact, not a failure (DESIGN.md §10.2).
	Muted   bool
	Targets []tileView
	// Flag is the bundled flag-icons code for a group built by country. Empty
	// for every other grouping and for a code with no embedded flag.
	// Country is that code as text when the group is a country bucket that
	// has no artwork (XN, or any unknown code). Empty for other groupings
	// and for the "country unknown" bucket.
	Flag    string
	Country string
	// Preview is a few member favicons so a collapsed group still shows marks.
	Preview []previewIcon
	// UpCount is how many members are up (including up by reachability). It is
	// counted before paging, so a collapsed header can say how many are fine.
	UpCount int
	// CollapseUp is set for a group that has a problem and more than
	// upCollapseThreshold up members: the up tiles then sit behind a nested
	// details element while every other state stays visible.
	CollapseUp bool
	// LongestDown is the longest down duration among the group's members, for
	// the header. It is the zero value when nothing is down.
	LongestDown ageView
	// Health is the judged share from DESIGN.md §10.1: up and degraded over
	// up, degraded, and down. Empty means the group has no judged targets, so
	// the header does not invent 0% or 100%. Down and Blocked are the counts
	// beside that percentage. Never-up targets are left out of both.
	Health      string
	HealthTitle string
	// Learning is set when this group is a sampled sector or country whose
	// own hour-of-week history is still below the usable baseline. Empty
	// means the group is mature, not a sampled scope, or the count could
	// not be read. It does not replace Health: the percentage is the current
	// judged share, and this note says that share is not a learned normal
	// (DESIGN.md §6.5).
	Learning      string
	LearningTitle string
	// History is the group's 30-day daily strip, summed over its members from
	// one daily read. Empty means this lens is not a sector or country, the
	// group is synthetic, or the read is not configured/failed. HistoryHref is
	// the matching CSV export.
	History     []uptimeDayView
	HistoryHref string
	Down        int
	Blocked     int
	// Hidden is how many of the group's tiles are behind a page link. Zero
	// means everything is rendered. MoreHref and AllHref are the paging links.
	Hidden   int
	MoreHref string
	AllHref  string
}

// previewIcon is one favicon in a group header. Src is always a same-origin
// path: a cached logo or the generated mark.
type previewIcon struct {
	Src  string
	Name string
}

// toggleOption is one entry in a board toggle (grouping or density).
type toggleOption struct {
	Key    string
	Label  string
	Active bool
	// Href switches this control while preserving the rest of the view state.
	// Built here so the template does not have to assemble query strings.
	Href string
}

// Board density modes from DESIGN.md §10.2.
const (
	densityCompact     = "compact"
	densityComfortable = "comfortable"
)

// boardParams is the view state every toggle link must preserve. Building hrefs
// from one struct is what stops the grouping toggle from dropping the country
// or region filter, or the density toggle from dropping focus mode.
type boardParams struct {
	Group   string
	Focus   bool
	Country string
	Region  string
	Density string
	// Show is how many tiles each group may render, keyed by group name. It is
	// only meaningful in comfortable density, where the documented rule is
	// "paginated by group, never all at once".
	Show map[string]int
}

// boardPageSize is the first page of tiles in one group. Compact never pages
// (it is designed to fit ~760 tiles); comfortable pages because the tiles are
// large.
const boardPageSize = 60

func (p boardParams) href() string {
	href := "/?group=" + p.Group
	if p.Focus {
		href += "&focus=problems"
	}
	if p.Country != "" {
		href += "&country=" + url.QueryEscape(p.Country)
	}
	if p.Region != "" {
		href += "&region=" + url.QueryEscape(p.Region)
	}
	if p.Density != "" && p.Density != densityCompact {
		href += "&density=" + p.Density
		// Show only travels with the density that uses it, so switching back to
		// compact cannot leave a stale paging parameter in a link.
		if len(p.Show) > 0 {
			keys := make([]string, 0, len(p.Show))
			for name := range p.Show {
				keys = append(keys, name)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, name := range keys {
				parts = append(parts, fmt.Sprintf("%s:%d", name, p.Show[name]))
			}
			href += "&show=" + url.QueryEscape(strings.Join(parts, ","))
		}
	}
	return href
}

// boardParamsFrom reads the board view controls shared by /, /board, and the
// snapshot CSV. Keeping one parser means the export cannot honour a filter the
// page ignores (or vice versa). group and density are layout only: the CSV uses
// them for neither its row set nor its order.
func boardParamsFrom(r *http.Request) boardParams {
	q := r.URL.Query()
	focus := false
	switch q.Get("focus") {
	case "problems", "problem":
		focus = true
	}
	return boardParams{
		Group:   normaliseGroupMode(q.Get("group")),
		Focus:   focus,
		Country: strings.ToUpper(strings.TrimSpace(q.Get("country"))),
		Region:  region.Normalise(q.Get("region")),
		Density: normaliseDensity(q.Get("density")),
		Show:    parseShow(q.Get("show")),
	}
}

// filterBoardTargets applies the board's focus, country, and region lenses in
// the order the board applies them. Source order is preserved: ordering and
// grouping happen after filtering because they are layout, not selection. The
// input slice is never mutated; an unfiltered view returns it unchanged.
func filterBoardTargets(targets []board.Target, params boardParams) []board.Target {
	if params.Focus {
		filtered := make([]board.Target, 0, len(targets))
		for _, t := range targets {
			if t.State == board.StateDown || t.State == board.StateDegraded {
				filtered = append(filtered, t)
			}
		}
		targets = filtered
	}
	if params.Country != "" {
		filtered := make([]board.Target, 0, len(targets))
		for _, t := range targets {
			if strings.EqualFold(t.Country, params.Country) {
				filtered = append(filtered, t)
			}
		}
		targets = filtered
	}
	if params.Region != "" {
		filtered := make([]board.Target, 0, len(targets))
		for _, t := range targets {
			if region.ForCountry(t.Country) == params.Region {
				filtered = append(filtered, t)
			}
		}
		targets = filtered
	}
	return targets
}

// parseShow reads the per-group page sizes. A malformed entry is ignored: the
// board still renders its first page rather than returning an error for a URL
// a human typed.
func parseShow(raw string) map[string]int {
	out := make(map[string]int)
	for _, part := range strings.Split(raw, ",") {
		name, number, ok := strings.Cut(strings.TrimSpace(part), ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		n, err := strconv.Atoi(strings.TrimSpace(number))
		if name == "" || err != nil || n <= 0 {
			continue
		}
		out[name] = n
	}
	return out
}

// pageGroups truncates each group to its page size and fills the paging links.
// Compact density is left alone: it is the lens that is meant to fit.
func pageGroups(groups []groupView, params boardParams) {
	for gi := range groups {
		total := len(groups[gi].Targets)
		limit := boardPageSize
		if n, ok := params.Show[groups[gi].Name]; ok && n > limit {
			limit = n
		}
		if total <= limit {
			continue
		}

		groups[gi].Targets = groups[gi].Targets[:limit]
		groups[gi].Hidden = total - limit

		more := params
		more.Show = cloneShow(params.Show)
		more.Show[groups[gi].Name] = limit + boardPageSize
		groups[gi].MoreHref = more.href()

		all := params
		all.Show = cloneShow(params.Show)
		all.Show[groups[gi].Name] = total
		groups[gi].AllHref = all.href()
	}
}

func cloneShow(in map[string]int) map[string]int {
	out := make(map[string]int, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

// normaliseDensity maps an unknown or empty value to the default. Compact is
// the documented default: at fleet scale the wall of tiles must fit.
func normaliseDensity(density string) string {
	if strings.EqualFold(strings.TrimSpace(density), densityComfortable) {
		return densityComfortable
	}
	return densityCompact
}

// densityOptions builds the density toggle with the active entry marked.
func densityOptions(active string, params boardParams) []toggleOption {
	modes := []struct{ key, label string }{
		{densityCompact, "Compact"},
		{densityComfortable, "Comfortable"},
	}
	out := make([]toggleOption, 0, len(modes))
	for _, m := range modes {
		next := params
		next.Density = m.key
		out = append(out, toggleOption{
			Key: m.key, Label: m.label, Active: m.key == active, Href: next.href(),
		})
	}
	return out
}

// groupModes is the documented toggle order (DESIGN.md §10.2): sector is the
// default, then the lenses that answer "is it one host, one network, one
// country, one continent, or one broken stage?".
var groupModes = []struct {
	Key   string
	Label string
}{
	{"sector", "Sector"},
	{"state", "State"},
	{"cdn", "CDN"},
	{"asn", "ASN"},
	{"country", "Country"},
	{"region", "Region"},
	{"stage", "Stage"},
}

// normaliseGroupMode maps an unknown or empty value to the default. An invalid
// value is a typo, not a 400: the board still renders.
func normaliseGroupMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	for _, m := range groupModes {
		if m.Key == mode {
			return mode
		}
	}
	return "sector"
}

// upCollapseThreshold is the largest number of up targets a group with a
// problem shows inline. Above it, the up tiles collapse behind a summary so the
// down, degraded and other attention states stay on screen.
const upCollapseThreshold = 5

func isUpState(st board.State) bool {
	return st == board.StateUp || st == board.StateUpReachability
}

// groupHealth is the sector line from DESIGN.md §10.1. The percentage is the
// same judged share the fleet overview uses: up and degraded over up,
// degraded, and down. Blocked, unknown, unmeasurable, and never-up targets are
// excluded from that share, because none of them is evidence of availability,
// and a group with no judged targets returns an empty percentage rather than
// a fabricated 0% or 100%.
func groupHealth(targets []board.Target, members []int) (pct, title string, down, blocked int) {
	var up, degraded int
	for _, i := range members {
		t := targets[i]
		switch {
		case neverUp(t):
			continue
		case isUpState(t.State):
			up++
		case t.State == board.StateDegraded:
			degraded++
		case t.State == board.StateDown:
			down++
		case t.State == board.StateBlocked:
			blocked++
		}
	}
	judged := up + degraded + down
	if judged == 0 {
		return "", "", down, blocked
	}
	pct = fmt.Sprintf("%.1f%%", float64(up+degraded)/float64(judged)*100)
	title = "Share of judged targets that are up or degraded. Down counts against it. Blocked, unknown, unmeasurable, and never-up targets are excluded."
	return pct, title, down, blocked
}

// scopeLearningTitle explains a short per-group baseline. It is the same fact
// on every young group, so the header does not invent a different reason per
// sector.
const scopeLearningTitle = "This group's own hour-of-week baseline is still short, so its health percentage is not a learned normal. Anomaly detection stays on the absolute floor until 21 of 28 weekly samples."

// baselineScope is a grouping lens that has its own hour-of-week sample series.
// ASN is a detector scope in the API, but SampleScopes does not write ASN rows,
// so an ASN group is not labelled learning 0/28 forever. CDN, state, region,
// and stage are presentation lenses, not baselines.
func baselineScope(mode string) (string, bool) {
	mode = normaliseGroupMode(mode)
	switch mode {
	case "sector", "country":
		return mode, true
	default:
		return "", false
	}
}

// scopeMember is the stored scope_value for a group, or false when the group
// is a synthetic bucket the sampler never writes ("other", "none").
func scopeMember(mode, name string) (string, bool) {
	switch normaliseGroupMode(mode) {
	case "sector":
		if name == "" || name == "other" {
			return "", false
		}
	case "country":
		if name == "" || name == "none" {
			return "", false
		}
	default:
		return "", false
	}
	return name, true
}

// annotateScopeLearning marks sector and country groups whose own baseline is
// still below 21 of 28 samples. A usable baseline, a failed read, and a
// missing reader each leave the note empty: absence is not a claim that the
// group is mature, and a failed read is not evidence the group is young
// (DESIGN.md §6.5).
func (s *server) annotateScopeLearning(ctx context.Context, groups []groupView, mode string) {
	scope, ok := baselineScope(mode)
	if !ok || s.deps.ScopeBaselines == nil {
		return
	}
	counts, err := s.deps.ScopeBaselines.ScopeBaselineCounts(ctx, scope, s.now())
	if err != nil {
		s.deps.Logger.Warn("scope baseline counts failed",
			"event", "scope_learning_failed", "component", "http", "scope", scope, "error", err)
		return
	}
	for i := range groups {
		if groups[i].Muted {
			continue
		}
		value, ok := scopeMember(mode, groups[i].Name)
		if !ok {
			continue
		}
		n := counts[value]
		if n < 0 {
			n = 0
		}
		if n >= baseline.MinSamples {
			continue
		}
		groups[i].Learning = fmt.Sprintf("learning %d/%d", n, baseline.Window)
		groups[i].LearningTitle = scopeLearningTitle
	}
}

// AttentionTargets are the tiles that stay visible. For a group that does not
// collapse its up tiles it is every tile.
func (g groupView) AttentionTargets() []tileView {
	if !g.CollapseUp {
		return g.Targets
	}
	out := make([]tileView, 0, len(g.Targets))
	for _, t := range g.Targets {
		if !isUpTile(t) {
			out = append(out, t)
		}
	}
	return out
}

// UpTargets are the up tiles that sit behind the nested disclosure. It is
// empty unless CollapseUp is set.
func (g groupView) UpTargets() []tileView {
	if !g.CollapseUp {
		return nil
	}
	out := make([]tileView, 0, len(g.Targets))
	for _, t := range g.Targets {
		if isUpTile(t) {
			out = append(out, t)
		}
	}
	return out
}

func isUpTile(t tileView) bool {
	return t.State == string(board.StateUp) || t.State == string(board.StateUpReachability)
}

// groupBy groups severity-ordered targets by mode, preserving the incoming
// order inside each group and putting the group with the worst state first.
// It takes indexes 0..len(targets) so callers that already hold an ordered
// index list can use groupByIndexes without rebuilding one.
func groupBy(targets []board.Target, mode string) []groupView {
	indexes := make([]int, len(targets))
	for i := range indexes {
		indexes[i] = i
	}
	return groupByIndexes(targets, indexes, mode)
}

// groupByIndexes groups the selected targets, in the order the indexes arrive.
// Keeping indexes instead of copying each board.Target lets the board reuse the
// fleet snapshot it already holds.
func groupByIndexes(targets []board.Target, indexes []int, mode string) []groupView {
	mode = normaliseGroupMode(mode)

	order := make([]string, 0, 8)
	labels := make(map[string]string, 8)
	// Group indexes, not targets. A board.Target is large because it carries
	// every drawer field, and a fleet of a thousand targets repeated a few
	// hundred times through slice growth was the largest per-render allocation.
	byName := make(map[string][]int)

	for _, i := range indexes {
		t := targets[i]
		name, label := groupKey(t, mode)
		if _, ok := byName[name]; !ok {
			order = append(order, name)
			labels[name] = label
		}
		byName[name] = append(byName[name], i)
	}

	groups := make([]groupView, 0, len(order))
	for _, name := range order {
		// The board orders the index list before grouping, and indexes
		// preserve that order inside each group. Copying every group through
		// board.Order again only to sort it back into the same order is pure
		// allocation.
		members := byName[name]
		worst := targets[members[0]].State // members are already severity-ordered

		healthy := true
		for _, i := range members {
			if t := targets[i]; t.State != board.StateUp && t.State != board.StateUpReachability {
				healthy = false
				break
			}
		}

		health, healthTitle, down, blocked := groupHealth(targets, members)
		group := groupView{
			Name:        name,
			Label:       labels[name],
			Count:       len(members),
			Worst:       worst.Text(),
			WorstCls:    worst.CSSClass(),
			Glyph:       worst.Glyph(),
			Healthy:     healthy,
			Targets:     make([]tileView, 0, len(members)),
			LongestDown: longestDown(targets, members, time.Now().UTC()),
			Health:      health,
			HealthTitle: healthTitle,
			Down:        down,
			Blocked:     blocked,
		}
		if mode == "country" && name != "none" {
			group.Country = strings.ToUpper(name)
			group.Flag = flagCode(name)
		}
		for _, i := range members {
			t := targets[i]
			if isUpState(t.State) {
				group.UpCount++
			}
			tile := toTile(t)
			group.Targets = append(group.Targets, tile)
			if tile.Icon != "" && len(group.Preview) < 4 {
				group.Preview = append(group.Preview, previewIcon{Src: tile.Icon, Name: tile.Name})
			}
		}
		group.CollapseUp = !healthy && group.UpCount > upCollapseThreshold
		groups = append(groups, group)
	}

	sort.SliceStable(groups, func(i, j int) bool {
		ri, rj := worstRank(groups[i]), worstRank(groups[j])
		if ri != rj {
			return ri < rj
		}
		return groups[i].Name < groups[j].Name
	})
	return groups
}

// groupKey returns the stable identity and the human label for one target under
// a grouping mode. An empty value is a fact ("not learned yet"), so it gets its
// own bucket rather than being folded into a named one.
// unmeasurableGroup is the quiet bucket at the bottom of the board. It is
// marked healthy so the template leaves it collapsed: a target the monitor
// cannot see is not an outage to expand.
func unmeasurableGroup(targets []board.Target, indexes []int, vantage string) groupView {
	members := append([]int(nil), indexes...)
	board.OrderIndexes(targets, members)
	state := board.StateUnmeasurable
	health, healthTitle, down, blocked := groupHealth(targets, members)
	group := groupView{
		Name: "unmeasurable", Label: "Unmeasurable on " + vantage, Count: len(members),
		Worst: state.Text(), WorstCls: state.CSSClass(), Glyph: state.Glyph(),
		Healthy: true, Muted: true,
		Targets:     make([]tileView, 0, len(members)),
		Health:      health,
		HealthTitle: healthTitle,
		Down:        down,
		Blocked:     blocked,
	}
	for _, i := range members {
		group.Targets = append(group.Targets, toTile(targets[i]))
	}
	return group
}

func groupKey(t board.Target, mode string) (name, label string) {
	switch mode {
	case "state":
		return string(t.State), t.State.Text()
	case "cdn":
		if t.CDN == "" {
			return "none", "No CDN learned"
		}
		return t.CDN, t.CDN
	case "asn":
		if t.ASN == 0 {
			return "0", "ASN not learned yet"
		}
		return strconv.Itoa(t.ASN), "AS" + strconv.Itoa(t.ASN)
	case "country":
		if t.Country == "" {
			return "none", "Country unknown"
		}
		return t.Country, t.Country
	case "region":
		// Derived from the existing country code. No schema field and no
		// measured location: Unknown is a bucket, not a guess.
		name := region.ForCountry(t.Country)
		if name == region.Unknown {
			return "unknown", "Region unknown"
		}
		return strings.ToLower(strings.ReplaceAll(name, " ", "-")), name
	case "stage":
		if t.Stage == "" {
			return "none", "No stage recorded"
		}
		return t.Stage, t.Stage
	default:
		if t.Sector == "" {
			return "other", "Other"
		}
		return t.Sector, t.Sector
	}
}

// groupOptions builds the toggle with the active entry marked. Focus mode and
// the country/region filters are preserved when switching lenses, because the
// controls answer different questions and silently resetting one is hostile.
func groupOptions(active string, params boardParams) []toggleOption {
	out := make([]toggleOption, 0, len(groupModes))
	for _, m := range groupModes {
		next := params
		next.Group = m.Key
		out = append(out, toggleOption{
			Key: m.Key, Label: m.Label, Active: m.Key == active, Href: next.href(),
		})
	}
	return out
}

func worstRank(g groupView) int {
	for _, st := range []board.State{
		board.StateDown, board.StateDegraded, board.StateBlocked,
		board.StateUnknown, board.StateConfigError, board.StateUnmeasurable,
		board.StateUpReachability, board.StateUp,
	} {
		if g.WorstCls == st.CSSClass() {
			return board.SeverityRank(st)
		}
	}
	return 99
}

// buildBoardView assembles the board's read model without writing a response.
// / and /atlas share this builder so the combined page cannot drift from the
// board's grouping, advisories, or state summary.
func (s *server) buildBoardView(ctx context.Context, params boardParams) (boardView, error) {
	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}
	targets, err := s.deps.Source.Snapshot(ctx)
	if err != nil {
		return boardView{}, err
	}
	// Failures first: the grid answers "what is down?", not "what is alphabetical".
	// Order indexes below, after filtering, so the shared fleet snapshot is
	// never copied just to sort or partition it.

	// Counts describe the whole fleet even in focus mode: the summary must not
	// claim there are no healthy targets just because they are hidden. A target
	// the calibration has marked unmeasurable is counted that way even when its
	// last confirmed state is BLOCKED, so the summary agrees with the quiet
	// section it is rendered in (DESIGN.md §3.2).
	counts := make(map[board.State]int)
	quarantined := 0
	for _, t := range targets {
		if t.Measurability == "unmeasurable" {
			counts[board.StateUnmeasurable]++
			continue
		}
		if neverUp(t) {
			quarantined++
			continue
		}
		counts[t.State]++
	}

	// Cold start: when most of the fleet has not been probed yet, the board
	// would otherwise look quiet or broken. State it plainly rather than
	// implying health (DESIGN.md §6.5, roadmap 2.2).
	totalTargets := len(targets)
	unknownTargets := counts[board.StateUnknown]
	coldStart := totalTargets > 0 && unknownTargets*2 >= totalTargets

	// The focus, country, and region lenses are the same selection the CSV
	// export uses. They are applied after the counts so the summary still
	// describes the whole fleet.
	focus := params.Focus
	country := params.Country
	regionFilter := params.Region
	targets = filterBoardTargets(targets, params)

	// Unmeasurable targets are a visibility fact, not a failure: give them their
	// own quiet section at the bottom instead of letting them sit among a
	// sector's problems (DESIGN.md §10.2). Keep indexes so neither partition
	// copies the large target structs.
	measurable := make([]int, 0, len(targets))
	var unmeasurable []int
	for i, t := range targets {
		// The confirmed state says what the last probe saw; measurability says
		// whether the target can be measured at all. A permanently bot-walled
		// target is collapsed even while its last state is BLOCKED
		// (DESIGN.md §3.2).
		if t.State == board.StateUnmeasurable || t.Measurability == "unmeasurable" {
			unmeasurable = append(unmeasurable, i)
			continue
		}
		measurable = append(measurable, i)
	}
	board.OrderIndexes(targets, measurable)
	groups := groupByIndexes(targets, measurable, params.Group)
	if len(unmeasurable) > 0 {
		groups = append(groups, unmeasurableGroup(targets, unmeasurable, vantage))
	}
	s.annotateScopeLearning(ctx, groups, params.Group)
	s.annotateGroupHistory(ctx, groups, params.Group)

	// Comfortable tiles are large, so each group shows one page at a time
	// (DESIGN.md §10.2). The paging links carry every other view control.
	if params.Density == densityComfortable {
		pageGroups(groups, params)
	}

	view := boardView{
		Version:        s.deps.Version,
		Groups:         groups,
		Focus:          focus,
		Group:          params.Group,
		GroupOptions:   groupOptions(params.Group, params),
		Density:        params.Density,
		DensityOptions: densityOptions(params.Density, params),
		Country:        country,
		Region:         regionFilter,
	}
	if coldStart {
		view.ColdStartNote = "First probes are still being scheduled across each target's interval, so most of the board is unknown for the first few minutes. Baselines need about 28 weeks of history before anomaly detection runs; until then the health line stays in learning mode."
	}
	if country != "" {
		clear := params
		clear.Country = ""
		view.CountryOff = clear.href()
	}
	if regionFilter != "" {
		clear := params
		clear.Region = ""
		view.RegionOff = clear.href()
	}
	if s.deps.Control != nil {
		view.Paused = s.deps.Control.Paused()
	}

	// Comfortable density shows a 24-hour shape per tile (DESIGN.md §10.2).
	// One query for the visible set, not one per tile; without a batch reader
	// the tiles simply omit it rather than paying a read per target.
	if params.Density == densityComfortable && s.deps.SeriesBatch != nil {
		vantage := s.deps.Vantage
		if vantage == "" {
			vantage = "local"
		}
		ids := make([]string, 0, len(targets))
		for _, group := range view.Groups {
			for _, tile := range group.Targets {
				ids = append(ids, tile.ID)
			}
		}
		now := time.Now().UTC()
		series, err := s.deps.SeriesBatch.SeriesForTargets(
			ctx, ids, vantage, "1h", now.Add(-24*time.Hour), now)
		if err != nil {
			s.deps.Logger.Warn("board sparkline history failed",
				"event", "board_spark_failed", "component", "http", "error", err)
		} else {
			for gi := range view.Groups {
				for ti := range view.Groups[gi].Targets {
					if points := series[view.Groups[gi].Targets[ti].ID]; len(points) > 0 {
						view.Groups[gi].Targets[ti].Spark = rollupSpark(points)
					}
				}
			}
		}
	}

	for _, st := range []board.State{
		board.StateDown, board.StateDegraded, board.StateBlocked,
		board.StateUnknown, board.StateConfigError, board.StateUnmeasurable,
		board.StateUpReachability, board.StateUp,
	} {
		if n := counts[st]; n > 0 {
			view.Counts = append(view.Counts, countView{
				State: string(st), Label: st.Text(), Glyph: st.Glyph(), Class: st.CSSClass(), Count: n,
			})
		}
	}
	if quarantined > 0 {
		view.Counts = append(view.Counts, countView{
			State: "quarantined", Label: "Quarantined", Glyph: "⊘",
			Class: "state-quarantined", Count: quarantined,
		})
	}

	// A dead feed is a failure mode, not a blank space (DESIGN.md P5). The strip
	// says "stale" and "never succeeded" explicitly; a missing source says so
	// rather than looking healthy.
	if s.deps.Feeds == nil {
		view.FeedNote = "Feed health is not configured on this instance."
	} else {
		states, err := s.deps.Feeds.FeedStates(ctx)
		switch {
		case err != nil:
			s.deps.Logger.Warn("feed health failed",
				"event", "feed_health_failed", "component", "http", "error", err)
			view.FeedNote = "Feed health is temporarily unavailable."
		case len(states) == 0:
			view.FeedNote = "No external feeds are enabled."
		default:
			now := time.Now().UTC()
			for _, f := range states {
				row := feedView{Name: f.Feed, Status: "ok"}
				if f.LastOKAt.IsZero() {
					row.Status = "never"
					row.Stale = true
				} else {
					age := now.Sub(f.LastOKAt)
					row.Age = age.Round(time.Minute).String()
					if age > 30*time.Minute {
						row.Status = "stale"
						row.Stale = true
					}
				}
				if f.ConsecutiveFailures > 0 {
					row.Detail = fmt.Sprintf("%d consecutive failure(s): %s",
						f.ConsecutiveFailures, f.LastErr)
					if !row.Stale {
						row.Status = "failing"
					}
				}
				if row.Stale {
					view.FeedWarning = true
				}
				view.Feeds = append(view.Feeds, row)
			}
		}
	}

	// A spent egress budget is a hard stop (ACCEPTABLE_USE.md §4). Say so on
	// the board: stale tiles with no explanation read as a broken monitor.
	if s.deps.Budget != nil && s.deps.Budget.Exhausted() {
		view.BudgetNote = fmt.Sprintf(
			"Daily probe budget reached, probing resumes at 00:00 UTC (%s of %s).",
			humanBytes(s.deps.Budget.Used()), humanBytes(s.deps.Budget.Allowance()))
	}

	// The Tor vantage has its own allowance; when it is spent the corroboration
	// path is paused until UTC midnight, and the board should say so rather
	// than leave a silent gap in regional evidence (DESIGN.md §5.7).
	if s.deps.TorBudget != nil && s.deps.TorBudget.Allowance() > 0 {
		used, allowance := s.deps.TorBudget.Used(), s.deps.TorBudget.Allowance()
		view.TorBudget = fmt.Sprintf("Tor budget: %s of %s used (%s left)",
			humanBytes(used), humanBytes(allowance), humanBytes(allowance-used))
		if s.deps.TorBudget.Exhausted() {
			view.TorBudget = fmt.Sprintf(
				"Tor budget spent (%s of %s). The Tor vantage is paused until 00:00 UTC.",
				humanBytes(used), humanBytes(allowance))
		}
	}

	view.TorFooter = s.torFooter(ctx)

	// A coverage collapse is an advisory, not a tile colour: a mass bot-wall
	// rollout must not read as a mass outage (DESIGN.md §7.2). The newest one
	// inside six hours gets a line; older advisories stay in the API.
	if s.deps.Anomalies != nil {
		anomalies, err := s.deps.Anomalies.Anomalies(ctx, 20)
		if err != nil {
			s.deps.Logger.Warn("anomalies failed",
				"event", "anomalies_failed", "component", "http", "error", err)
		}
		now := s.now()
		for _, a := range anomalies {
			if a.Kind != "coverage_drop" {
				continue
			}
			if now.Sub(a.TS) > 6*time.Hour {
				break
			}
			view.CoverageNote = fmt.Sprintf(
				"Coverage for %s fell to %.0f%% from a %.0f%% baseline at %s. That is a visibility loss, not an outage; the tiles keep their confirmed states.",
				scopeLabel(a), a.Observed*100, a.Baseline*100, formatTimestamp(a.TS))
			break
		}
	}

	// The DNS divergence strip is collapsed by design: an advisory is not a
	// board colour, and a failure here must not hide the board.
	if s.deps.DNSObservations != nil {
		records, err := s.deps.DNSObservations.RecentDNSDivergences(ctx, 10)
		switch {
		case err != nil:
			s.deps.Logger.Warn("dns observations failed",
				"event", "dns_observations_failed", "component", "http", "error", err)
			view.DNSNote = "DNS observations are temporarily unavailable."
		default:
			for _, record := range records {
				view.DNSObservations = append(view.DNSObservations, dnsObservationView{
					Host: record.Host, Verdict: record.Verdict,
					Confidence: record.Confidence, Detail: record.Detail,
					At: formatTimestamp(record.TS),
				})
			}
		}
	}

	// The index is a summary with its parts attached. A missing builder omits
	// the chip; a builder with nothing scoreable says so instead of showing 0.
	if s.deps.Health != nil {
		view.Health = toHealthView(s.deps.Health.Build(ctx))
	}

	// The one global verdict (DESIGN.md §3.3). It is a summary of signals that
	// are already on the page, so it is computed after they are read.
	if s.deps.Verdict != nil {
		view.Verdict = s.deps.Verdict.Build(ctx)
	}
	// A spent daily budget stops the direct vantage on purpose: Agent.Step
	// returns while the budget is suspended, until 00:00 UTC. The age rule
	// would call that silence STALE. The budget banner is the status, and the
	// tiles keep their last confirmed states, including real outages.
	if view.BudgetNote != "" && view.Verdict.Verdict == verdict.Stale {
		view.Verdict = verdict.Result{}
	}

	// The overview line (DESIGN.md §10.1): judged health, its learned band, and
	// the counters that explain the denominator. A failed read is a stated
	// line, not a blank that reads as calm.
	if s.deps.Fleet != nil {
		fleetVantage := s.deps.Vantage
		if fleetVantage == "" {
			fleetVantage = "local"
		}
		now := s.now()
		fleet, err := s.deps.Fleet.FleetHealth(ctx, fleetVantage, now)
		if err != nil {
			s.deps.Logger.Warn("fleet health failed",
				"event", "fleet_health_failed", "component", "http", "error", err)
			view.Fleet = fleetView{Note: "Fleet health is temporarily unavailable."}
		} else {
			view.Fleet = toFleetView(fleet, now)
		}
	}

	// "What's happening" is the incident summary from the overview sketch
	// (DESIGN.md §10.1): headline and link, never a second incidents page.
	// A missing reader, a failed query, and no open incidents are three
	// different statements and each says its own.
	if s.deps.Incidents == nil {
		view.HappeningNote = "The incident log is not configured on this instance."
	} else {
		open, err := s.deps.Incidents.Incidents(ctx, true, 3)
		switch {
		case err != nil:
			s.deps.Logger.Warn("board incidents failed",
				"event", "board_incidents_failed", "component", "http", "error", err)
			view.HappeningNote = "The incident log is temporarily unavailable."
		case len(open) == 0:
			view.HappeningNote = "No open incidents."
		default:
			for _, inc := range open {
				scope := inc.Scope
				if inc.ScopeValue != "" {
					scope += " " + inc.ScopeValue
				}
				view.Incidents = append(view.Incidents, happeningView{
					ID:       inc.ID,
					Headline: inc.Headline,
					Scope:    scope,
					OpenedAt: formatTimestamp(inc.OpenedAt),
				})
			}
		}
	}

	// Active maintenance is the same context the incidents page lists, limited
	// to windows that cover now. A missing reader omits the section. A failed
	// read is stated, and it does not replace the incident summary.
	if s.deps.Maintenance != nil {
		windows, err := s.deps.Maintenance.MaintenanceWindows(ctx, 50)
		if err != nil {
			s.deps.Logger.Warn("board maintenance failed",
				"event", "board_maintenance_failed", "component", "http", "error", err)
			view.MaintenanceNote = "Maintenance windows are temporarily unavailable."
		} else {
			now := s.now().UTC()
			for _, w := range windows {
				if !maintenanceActive(w, now) {
					continue
				}
				view.Maintenance = append(view.Maintenance, maintenanceRow{
					Window:     maintenanceWindowText(w),
					Components: w.Components,
					Reason:     w.Reason,
					State:      "planned",
				})
			}
		}
	}

	// LOCAL suppresses per-target red (DESIGN.md §3.3): the targets keep their
	// confirmed DOWN state, but a red grid while the monitor's own path is the
	// problem is the false alarm this rule exists to prevent. The mute is
	// presentation, not a state write.
	if view.Verdict.Verdict == verdict.Local {
		for gi := range view.Groups {
			for ti := range view.Groups[gi].Targets {
				if view.Groups[gi].Targets[ti].State == "down" {
					view.Groups[gi].Targets[ti].Local = true
				}
			}
		}
	}

	// A recent egress move invalidates every latency and anomaly baseline; the
	// board says so plainly rather than leaving the reader to wonder why the
	// numbers moved (DESIGN.md §7.5). The note expires after a day.
	if s.deps.VantageChanges != nil {
		change, ok, err := s.deps.VantageChanges.LatestVantageChange(ctx)
		switch {
		case err != nil:
			s.deps.Logger.Warn("vantage change read failed",
				"event", "vantage_change_read_failed", "component", "http", "error", err)
		case ok && s.now().Sub(change.At) <= 24*time.Hour:
			view.VantageNote = vantageSentence(change)
		}
	}

	// A rejected config edit keeps the previous target set live; the board says
	// so rather than leaving the operator to wonder why the new host is absent
	// (THREAT_MODEL.md T36).
	if s.deps.ConfigReload != nil {
		if at, detail, failed := s.deps.ConfigReload.LastReloadFailure(); failed {
			view.ConfigNote = fmt.Sprintf(
				"The last config reload was rejected at %s, so the previous targets are still live: %s",
				at.UTC().Format("2006-01-02 15:04 MST"), detail)
		}
	}

	return view, nil
}

// handleBoard renders the board from the same builder /atlas uses. Request
// parsing and response headers stay at the edge so the builder has no HTTP
// concerns of its own.
func (s *server) handleBoard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	params := boardParamsFrom(r)
	view, err := s.buildBoardView(r.Context(), params)
	if err != nil {
		s.deps.Logger.Error("board snapshot failed",
			"event", "board_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		s.renderError(w, r, http.StatusServiceUnavailable,
			"The board could not be read. The server log has the details for this request.")
		return
	}
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "board.html", view)
}

func tileIcon(t board.Target) string {
	if t.HasLogo {
		return logoURL(t.ID)
	}
	return iconURL(t.ID)
}

// formatSince prints the time the state started. A state from an earlier UTC
// day includes the date, so "23:12" is not read as something that happened today.
func formatSince(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.UTC()
	now = now.UTC()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04 MST")
	}
	return t.Format("2006-01-02 15:04 MST")
}

// isBotChallenge reports a classifier challenge sentence. The stored state
// stays blocked; only the label changes.
func isBotChallenge(detail string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(detail)), "challenge:")
}

// botChallengeTarget reports a BLOCKED result whose classifier detail is a
// challenge signature. The stored state stays BLOCKED; only the label and the
// explanation change.
func botChallengeTarget(t board.Target) bool {
	return t.State == board.StateBlocked &&
		(isBotChallenge(t.Detail) || isBotChallenge(t.ErrorClass))
}

// challengeProviders maps the classifier's challenge signatures to the product
// that issued the wall. It is presentation only: an unknown signature keeps the
// generic label, and the stored state is unchanged. The order is fixed so two
// signatures in one detail still produce the same label.
var challengeProviders = []struct {
	name    string
	markers []string
}{
	{"AWS WAF", []string{"x-amzn-waf-action", "awswafintegration", "aws-waf"}},
	{"Cloudflare", []string{"cf-mitigated", "cf-error-details", "cf_chl", "cdn-cgi/challenge-platform"}},
	{"Akamai", []string{"akamai-403", "akamai-reference"}},
	{"DataDome", []string{"x-datadome", "captcha-delivery.com", "/ddm/"}},
	{"Imperva", []string{"x-iinfo", "incapsula"}},
	{"PerimeterX", []string{"x-px", "px-captcha", "/px/"}},
	{"Sucuri", []string{"x-sucuri-block"}},
	{"Kasada", []string{"x-kpsdk"}},
	{"Vercel", []string{"x-vercel-mitigated"}},
	{"Radware", []string{"radware"}},
}

// challengeProvider names the wall when a known signature is present. A
// challenge with no recognised signature is still a challenge, just unnamed.
func challengeProvider(t board.Target) string {
	haystack := strings.ToLower(strings.TrimSpace(t.Detail + " " + t.ErrorClass))
	for _, provider := range challengeProviders {
		for _, marker := range provider.markers {
			if strings.Contains(haystack, marker) {
				return provider.name
			}
		}
	}
	return ""
}

// displayState is the tile label. A bot challenge is not shown as a bare
// "Blocked", and every other state keeps its usual text.
func displayState(t board.Target) string {
	if botChallengeTarget(t) {
		return "Bot challenge"
	}
	return t.State.Text()
}

// stateTitle is the tooltip and target-page note for a bot-challenge label. It
// names the provider when the signature identifies one, so an AWS WAF 202 is
// not left as the raw header name. Other states have no extra title; the badge
// title already names their stage.
func stateTitle(t board.Target) string {
	if !botChallengeTarget(t) {
		return ""
	}
	detail := strings.TrimSpace(t.Detail)
	if detail == "" {
		detail = strings.TrimSpace(t.ErrorClass)
	}
	label := "Bot challenge"
	if provider := challengeProvider(t); provider != "" {
		label += " (" + provider + ")"
	}
	when := ""
	if !t.Since.IsZero() {
		when = " since " + t.Since.UTC().Format("2006-01-02 15:04 MST")
	}
	return label + when + ": " + detail + ". The host answered, but this vantage got a bot check; this is not an outage."
}

func toTile(t board.Target) tileView {
	now := time.Now().UTC()
	since := formatSince(t.Since, now)
	label := displayState(t)
	challengeSince := ""
	if t.State == board.StateBlocked && (isBotChallenge(t.Detail) || isBotChallenge(t.ErrorClass)) {
		challengeSince = since
	}

	aria := fmt.Sprintf("%s (%s): %s", t.Name, t.Host, label)
	if since != "" {
		aria += ", since " + since
	}
	lastUp := lastUpAge(t, time.Now().UTC())
	if lastUp.Show {
		if lastUp.Known {
			aria += ", last seen up " + lastUp.Ago + " ago"
		} else {
			aria += ", no up observation on record"
		}
	}

	country := displayCode(t)
	if country != "" {
		label := "country "
		if t.Sector == "us/hub" {
			label = "state "
		}
		aria += ", " + label + country
	}

	badge, badgeTitle := badgeFor(t)
	if badge != "" {
		aria += ", " + badgeTitle
	}

	return tileView{
		ID: t.ID, Name: t.Name, Host: t.Host,
		State: string(t.State), Text: label, StateTitle: stateTitle(t), Glyph: t.State.Glyph(),
		Class: t.State.CSSClass(), Since: since, ChallengeSince: challengeSince, LastUp: lastUp, Aria: aria,
		Flag: displayFlag(t), Country: country,
		Badge: badge, BadgeTitle: badgeTitle, Quarantined: neverUp(t), Icon: tileIcon(t),
		Measurability: t.Measurability,
	}
}

// formatCertExpiry prints a date rather than a timestamp: "when does this
// lapse" is a day-scale question, and an empty value means the last probe was
// not TLS.
func formatCertExpiry(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}

// formatTimestamp prints a minute-resolution timestamp, which is what an
// observation time needs. Empty means "never observed".
func formatTimestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04")
}

// scopeLabel names one anomaly's scope in a sentence. Global has no value, so
// it says "the fleet" rather than an empty string.
func scopeLabel(a store.Anomaly) string {
	if a.ScopeValue == "" {
		return "the fleet"
	}
	return a.Scope + " " + a.ScopeValue
}

// pinLabel says whether an issuer baseline exists. "Learned" is not "safe": the
// pin flags a change once, it does not certify the certificate (SCHEMA.md §8).
func pinLabel(known bool) string {
	if known {
		return "issuer learned"
	}
	return "not learned yet"
}

// chainLabel describes the learned chain shape. It is informational: a chain
// change is reported, never used as a verdict (CLASSIFIER.md §3.5).
func chainLabel(length int, intermediate string) string {
	if length <= 0 {
		return "not learned yet"
	}
	label := fmt.Sprintf("%d certificate(s)", length)
	if intermediate != "" {
		short := intermediate
		if len(short) > 16 {
			short = short[:16]
		}
		label += ", intermediate " + short + "…"
	}
	return label
}

// leafLabel shows a short leaf fingerprint. It is informational: leaves rotate
// on a schedule, so a change is not a verdict (CLASSIFIER.md §3.5).
func leafLabel(fingerprint string) string {
	if fingerprint == "" {
		return "not learned yet"
	}
	short := fingerprint
	if len(short) > 16 {
		short = short[:16]
	}
	return "sha256 " + short + "…"
}

// dnsLabel states the newest divergence verdict, or that none was observed. It
// is advisory: it never changes the tile's state (CLASSIFIER.md §3.2).
func dnsLabel(verdict, confidence, detail, at string) string {
	if verdict == "" {
		return "none observed"
	}
	label := verdict
	if confidence != "" {
		label += " (" + confidence + ")"
	}
	if at != "" {
		label += " at " + at
	}
	if detail != "" {
		label += ": " + detail
	}
	return label
}

// neverUp reports a DOWN target that has been probed but has no up observation
// on record. Such a target is quarantined from the DOWN total and marked on its
// tile, so a permanently broken target cannot inflate the outage count
// (ROADMAP §7.9). A target that has not been probed yet is UNKNOWN, not
// quarantined.
func neverUp(t board.Target) bool {
	return t.State == board.StateDown && t.LastUp.IsZero() && t.Stage != ""
}

// badgeFor is the corner marker from DESIGN.md §10.2: the stage or status that
// produced the current state, so a tile says "TLS" or "403" at a glance. A
// never-up target shows the quarantine marker instead, because that is the
// fact a reader needs before treating the red tile as a new outage.
func badgeFor(t board.Target) (string, string) {
	if neverUp(t) {
		return "NEVER UP", "no up observation on record; excluded from the DOWN total"
	}
	if t.ErrorClass != "" {
		switch {
		case strings.HasPrefix(t.ErrorClass, "dns_"):
			return "DNS", t.ErrorClass
		case strings.HasPrefix(t.ErrorClass, "tcp_"):
			return "TCP", t.ErrorClass
		case strings.HasPrefix(t.ErrorClass, "tls_"):
			return "TLS", t.ErrorClass
		case strings.HasPrefix(t.ErrorClass, "http_"):
			return "HTTP", t.ErrorClass
		default:
			return "ERR", t.ErrorClass
		}
	}
	if t.HTTPStatus > 0 {
		return strconv.Itoa(t.HTTPStatus), fmt.Sprintf("HTTP %d", t.HTTPStatus)
	}
	if t.Stage != "" {
		return strings.ToUpper(t.Stage), "stage " + t.Stage
	}
	return "", ""
}

// stripHealthy is the healthy observation count behind the 24-hour strip's
// bar and its CSV export. The rollup's "up" column already folds in
// up_reachability (store.counters), so only DEGRADED needs adding: it is not
// healthy, but it is not an outage either.
func stripHealthy(p store.Rollup) int {
	return p.Up + p.Degraded
}

// toStrip turns hourly buckets into a 24-hour strip. The bar conveys the share
// of healthy observations; the title carries the exact numbers and the EWMA
// latency, because an EWMA is not a percentile and the UI must not imply it is.
func toStrip(points []store.Rollup) []stripCell {
	out := make([]stripCell, 0, len(points))
	for _, p := range points {
		healthy := stripHealthy(p)

		share := 0.0
		if p.N > 0 {
			share = float64(healthy) / float64(p.N)
		}
		idx := int(share * float64(len(trendBlocks)-1))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(trendBlocks) {
			idx = len(trendBlocks) - 1
		}

		class := "strip-ok"
		switch {
		case p.Down > 0 && share < 0.5:
			class = "strip-down"
		case share < 0.9:
			class = "strip-warn"
		}

		latency := "no latency sample"
		if p.Ewma50MS > 0 {
			latency = fmt.Sprintf("EWMA %d ms", p.Ewma50MS)
		}
		out = append(out, stripCell{
			Char:  string(trendBlocks[idx]),
			Class: class,
			Title: fmt.Sprintf("%s UTC: %d/%d healthy, %s",
				p.Bucket.UTC().Format("15:04"), healthy, p.N, latency),
		})
	}
	return out
}

// uptimeWindow aggregates one retained-rollup window. Uptime is the share of
// judged observations that were up or degraded. Unknown and blocked
// observations, and buckets that do not exist, are excluded from both sides:
// none of them is evidence that a target was available or unavailable.
func uptimeWindow(label string, points []store.Rollup) uptimeWindowView {
	var up, judged int
	for _, p := range points {
		up += p.Up + p.Degraded
		judged += p.Up + p.Degraded + p.Down
	}
	window := uptimeWindowView{Label: label, Judged: judged}
	if judged > 0 {
		window.Known = true
		window.Percent = fmt.Sprintf("%.1f%%", 100*float64(up)/float64(judged))
	}
	return window
}

// buildTargetUptime reads the three bounded windows the drawer can defend from
// the retention policy: hourly rollups for 24 hours and 7 days, daily rollups
// for 30 days. The daily read is also the 30-cell strip, so a day is not
// queried on its own. A failed read is a missing panel, not a missing target.
func (s *server) buildTargetUptime(ctx context.Context, targetID, vantage string, now time.Time) ([]uptimeWindowView, []uptimeDayView, string) {
	if s.deps.Series == nil {
		return nil, nil, uptimeNotConfiguredNote
	}
	windows := []struct {
		label      string
		resolution string
		span       time.Duration
	}{
		{"24h", "1h", 24 * time.Hour},
		{"7d", "1h", 7 * 24 * time.Hour},
		{"30d", "1d", dailyUptimeWindow()},
	}
	out := make([]uptimeWindowView, 0, len(windows))
	var days []uptimeDayView
	for _, w := range windows {
		points, err := s.deps.Series.Series(ctx, targetID, vantage, w.resolution, now.Add(-w.span), now)
		if err != nil {
			s.deps.Logger.Warn("uptime series failed",
				"event", "uptime_series_failed", "component", "http",
				"target_id", targetID, "window", w.label, "error", err)
			return nil, nil, uptimeUnavailableNote
		}
		out = append(out, uptimeWindow(w.label, points))
		if w.resolution == "1d" {
			days = uptimeDays(now, points)
		}
	}
	return out, days, ""
}

type metaRow struct {
	Label string
	Value string
}

type changeRow struct {
	TS     string
	From   string
	To     string
	Reason string
}

// displayOr keeps empty enrichment honest instead of rendering an empty cell.
func displayOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// humanBytes formats a byte count for the budget banner. MB and GB are the only
// units the setting uses, and a decimal keeps 2 GB from rendering as "2048 MB".
// vantageSentence renders DESIGN.md §7.5's admission. The stored tuple is
// "ip,AS<number>,<CC>"; the literal address is deliberately left off the board,
// while the ASN and country are what a reader can act on.
func vantageSentence(c store.VantageChange) string {
	prevASN, prevCC := egressLabels(c.Previous)
	newASN, newCC := egressLabels(c.Current)

	var parts []string
	if prevASN != "" && newASN != "" && prevASN != newASN {
		parts = append(parts, prevASN+" → "+newASN)
	}
	if prevCC != "" && newCC != "" && prevCC != newCC {
		parts = append(parts, prevCC+" → "+newCC)
	}
	if len(parts) == 0 {
		return "Your egress changed. Baselines reset; expect about 24h of reduced anomaly sensitivity."
	}
	return fmt.Sprintf("Your egress changed (%s). Baselines reset; expect about 24h of reduced anomaly sensitivity.",
		strings.Join(parts, ", "))
}

// egressLabels extracts the ASN and country from a stored egress tuple. A
// failed self-check stores an empty value, which yields empty labels rather
// than a made-up one.
func egressLabels(tuple string) (asn, country string) {
	for _, part := range strings.Split(tuple, ",") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, "AS"):
			asn = part
		case len(part) == 2 && part == strings.ToUpper(part):
			country = part
		}
	}
	return asn, country
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func asnLabel(asn int) string {
	if asn <= 0 {
		return "not learned yet"
	}
	return fmt.Sprintf("AS%d", asn)
}

type targetView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure  bool
	NoAuth    bool
	Tile      tileView
	Probes    []probeView
	History   bool
	Strip     []stripCell
	StripNote string
	// Uptime is the bounded 24h/7d/30d history from retained rollups. Unknown,
	// blocked, and missing observations are excluded from the denominator
	// because they are not availability signals. UptimeDays is one cell per
	// UTC day in that same 30-day read.
	Uptime     []uptimeWindowView
	UptimeDays []uptimeDayView
	UptimeNote string
	Meta       []metaRow
	Changes    []changeRow
	ChangeNote string
	// Corroboration is feed evidence for this target's country or ASN. It is
	// never presented as the provider's own status (DESIGN.md §10.5).
	Corroboration     []targetCorroborationView
	CorroborationNote string
	// Provider is evidence from the operator's declared status page for this
	// target, and StatusURL is that page. Empty ProviderNote means the target
	// declared no page, so the panel is omitted rather than guessed.
	Provider     []targetCorroborationView
	ProviderNote string
	StatusURL    string
	// Compare is the "you vs official" sentence from DESIGN.md §8.4: when the
	// target is failing but its declared status page reports no incident, the
	// asymmetry is the most useful thing the drawer can say.
	Compare string
	// Why is the drawer's "Why?" panel: the newest log lines that name this
	// target (LOGGING.md §9). The state-change reasons above are the other half
	// of that answer.
	Why           []diagnosticsRecord
	WhyNote       string
	WhyConfigured bool
	// Vantages is every vantage's confirmed state for this target. A
	// disagreement is what makes REGIONAL distinct from a service outage
	// (DESIGN.md §7.1); RegionalNote names it in words.
	Vantages     []vantageStateView
	RegionalNote string
	// CSRF is the form token for the drawer's actions, and TraceEnabled gates
	// the on-demand traceroute button. A disabled capability renders the
	// reason in the trace page instead of a button that cannot work.
	CSRF         string
	TraceEnabled bool
	// TargetControl is the abuse-response path from ACCEPTABLE_USE.md §7: the
	// row and its history stay, the scheduler drops the target on the next
	// tick, and a config reload can bring it back. It is offered only when the
	// runtime control is wired.
	DisableEnabled bool
	// Sources is where this row came from and the hash of that payload
	// (THREAT_MODEL.md T35). SourcesNote states a failed or empty read; both
	// empty means the panel is omitted.
	Sources     []sourceView
	SourcesNote string
	// Maintenance lists active windows whose component tokens name this
	// target. It is context beside the verdict, not a change to it.
	Maintenance     []maintenanceRow
	MaintenanceNote string
}

// sourceView is one provenance row in the drawer.
type sourceView struct {
	Source    string
	FetchedAt string
	SHA256    string
	Short     string
}

// vantageStateView is one vantage's row in the drawer.
type vantageStateView struct {
	ID                  string
	Kind                string
	Role                string
	Country             string
	Continent           string
	State               string
	Text                string
	Glyph               string
	Since               string
	Primary             bool
	Measurability       string
	MeasurabilityReason string
}

// targetCorroborationView is one feed event near the target's scope.
type targetCorroborationView struct {
	Feed      string
	Evidence  string
	Kind      string
	Severity  string
	Place     string
	StartedAt string
	EndedAt   string
}

// feedEvidenceLabel states what an external event actually is. Statuspage rows
// are the operator's own report; RIS rows are IP-routing observations. Neither
// is a measurement of SMS or PSTN health, so the label is shown wherever feed
// evidence is rendered rather than left to a feed name to imply.
func feedEvidenceLabel(feed string) string {
	switch strings.ToLower(strings.TrimSpace(feed)) {
	case "statuspage":
		return "provider-reported"
	case "ris", "ris-live", "ris-live-ws":
		return "IP-routing corroboration"
	default:
		return "external corroboration"
	}
}

// toCorroborationRows renders feed events for the drawer. The place is the
// country or ASN the event names, never a guess.
func toCorroborationRows(events []store.ExternalEvent) []targetCorroborationView {
	out := make([]targetCorroborationView, 0, len(events))
	for _, e := range events {
		row := targetCorroborationView{
			Feed: e.Feed, Evidence: feedEvidenceLabel(e.Feed), Kind: e.Kind,
			Severity:  fmt.Sprintf("%.2f", e.Severity),
			StartedAt: e.StartedAt.UTC().Format("2006-01-02 15:04"),
			Place:     corroborationPlace(e.Country, e.ASN),
		}
		if !e.EndedAt.IsZero() {
			row.EndedAt = e.EndedAt.UTC().Format("2006-01-02 15:04")
		}
		out = append(out, row)
	}
	return out
}

// corroborationPlace is the country or ASN an external event names, or a dash
// when it names neither. It never guesses a place from another field.
func corroborationPlace(country string, asn int) string {
	switch {
	case country != "":
		return country
	case asn > 0:
		return fmt.Sprintf("AS%d", asn)
	default:
		return "-"
	}
}

// stripCell is one hour of the 24-hour strip. The bar is characters because the
// page's CSP has no style-src; the title carries the exact numbers.
type stripCell struct {
	Char  string
	Class string
	Title string
}

// uptimeWindowView is one bounded uptime percentage. Judged is the number of
// observations that were actually a health signal; a window with none states
// that rather than showing a fabricated 100% or 0%.
type uptimeWindowView struct {
	Label   string
	Percent string
	Judged  int
	Known   bool
}

type probeView struct {
	TS         string
	State      string
	Text       string
	Glyph      string
	Stage      string
	ErrorClass string
	HTTPStatus int
	Latency    string
	Confidence string
	Detail     string
}

// toProbeView renders one stored observation for the probe tables. Times are
// local to the reader's clock, not the target's: the page is about "when did
// this happen to me".
func toProbeView(row store.ProbeRow) probeView {
	latency := "-"
	if row.LatencyMS > 0 {
		latency = fmt.Sprintf("%d ms", row.LatencyMS)
	}
	return probeView{
		TS:         row.TS.UTC().Format("15:04:05"),
		State:      string(row.State),
		Text:       row.State.Text(),
		Glyph:      row.State.Glyph(),
		Stage:      row.Stage,
		ErrorClass: row.ErrorClass,
		HTTPStatus: row.HTTPStatus,
		Latency:    latency,
		Confidence: row.Confidence,
		Detail:     row.Detail,
	}
}

func (s *server) handleTarget(w http.ResponseWriter, r *http.Request) {
	// The trace and disable actions are POSTs under the same subtree. The
	// daily history CSV, state-change CSV, and recent-probes CSV are GETs on
	// that same subtree. Each has its own method check, so they are dispatched
	// before the page's GET guard. All of them are mounted on /targets/ and
	// inherit that route's session gate.
	if strings.HasSuffix(r.URL.Path, "/trace") {
		s.handleTraceAction(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/disable") {
		s.handleTargetDisable(w, r)
		return
	}
	// CutSuffix keeps a target whose id is the bare filename on the page.
	// Only /targets/{id}/history.csv, /targets/{id}/hourly.csv,
	// /targets/{id}/changes.csv, /targets/{id}/probes.csv,
	// /targets/{id}/corroboration.csv, /targets/{id}/provider.csv,
	// /targets/{id}/sources.csv, /targets/{id}/vantages.csv,
	// /targets/{id}/maintenance.csv, and /targets/{id}/logs.csv are exports.
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetLogsCSVSuffix); ok {
		s.handleTargetLogsCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetMaintenanceCSVSuffix); ok {
		s.handleTargetMaintenanceCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetHourlyCSVSuffix); ok {
		s.handleTargetHourlyCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetHistoryCSVSuffix); ok {
		s.handleTargetHistoryCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetStateChangesCSVSuffix); ok {
		s.handleTargetStateChangesCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetRecentProbesCSVSuffix); ok {
		s.handleTargetRecentProbesCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetCorroborationCSVSuffix); ok {
		s.handleTargetCorroborationCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetProviderCSVSuffix); ok {
		s.handleTargetProviderCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetSourcesCSVSuffix); ok {
		s.handleTargetSourcesCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/targets/"), targetVantagesCSVSuffix); ok {
		s.handleTargetVantagesCSV(w, r, id)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	id := r.URL.Path[len("/targets/"):]

	// A detail page needs one target. Ask a point reader for it instead of
	// copying the whole fleet (up to the 2000-target cap) on every visit; older
	// sources still fall back to Snapshot inside lookupTarget.
	t, found, err := s.lookupTarget(r.Context(), id)
	if err != nil {
		s.deps.Logger.Error("target lookup failed",
			"event", "target_lookup_failed", "component", "http",
			"target_id", id, "request_id", requestIDFrom(r), "error", err)
		s.renderError(w, r, http.StatusServiceUnavailable,
			"The target could not be read. The server log has the details for this request.")
		return
	}
	if !found {
		http.Error(w, "no such target", http.StatusNotFound)
		return
	}
	view := targetView{Tile: toTile(t), Insecure: s.insecure(r)}
	view.CSRF, _ = s.auth.csrfFrom(r)
	view.DisableEnabled = s.deps.TargetControl != nil
	view.TraceEnabled = s.deps.TraceEnabled && s.deps.Tracer != nil &&
		s.deps.Resolver != nil && s.deps.TraceBudget != nil
	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}

	// Every vantage's answer, so a disagreement is shown rather than called
	// global (DESIGN.md §7.1). A failed read is a missing panel, not a
	// missing target.
	if s.deps.Vantages == nil {
		view.RegionalNote = targetVantagesNotConfiguredNote
	} else {
		rows, err := s.deps.Vantages.TargetVantages(r.Context(), t.ID)
		switch {
		case err != nil:
			s.deps.Logger.Warn("vantage comparison failed",
				"event", "vantage_comparison_failed", "component", "http",
				"target", t.Host, "error", err)
			view.RegionalNote = targetVantagesUnavailableNote
		case len(rows) == 0:
			view.RegionalNote = "No vantage has probed this target yet."
		default:
			primaryDown, otherUp := false, false
			for _, row := range rows {
				st := state.State(row.State)
				measurability := row.Measurability
				if measurability == "" {
					measurability = "ok"
				}
				view.Vantages = append(view.Vantages, vantageStateView{
					ID: row.ID, Kind: row.Kind, Role: row.Role,
					Country:   vantagegeo.Country(row.ID),
					Continent: vantagegeo.FromVantage(row.ID),
					State:     row.State, Text: st.Text(), Glyph: st.Glyph(),
					Since: formatTimestamp(row.Since), Primary: row.Role == "primary",
					Measurability:       measurability,
					MeasurabilityReason: row.MeasurabilityReason,
				})
				if row.Role == "primary" && st == state.Down {
					primaryDown = true
				}
				if row.Role != "primary" && (st == state.Up || st == state.UpReachability) {
					otherUp = true
				}
			}
			if primaryDown && otherUp {
				view.RegionalNote = "The primary vantage cannot reach this target but another vantage can: this is a regional path problem, not a service outage."
			}
		}
	}

	// Where the row came from (THREAT_MODEL.md T35). The drawer shows the
	// source and the payload hash so a poisoned list can be traced back to
	// the input that produced it. An unwired reader omits the panel; a
	// failed or empty read states its case rather than leaving it blank.
	if s.deps.Provenance != nil {
		sources, err := s.deps.Provenance.TargetSources(r.Context(), t.ID)
		switch {
		case err != nil:
			s.deps.Logger.Warn("target provenance failed",
				"event", "target_provenance_failed", "component", "http",
				"target", t.Host, "error", err)
			view.SourcesNote = targetSourcesUnavailableNote
		case len(sources) == 0:
			view.SourcesNote = "No provenance recorded for this target; it may predate the provenance table."
		default:
			for _, src := range sources {
				short := src.SHA256
				if len(short) > 12 {
					short = short[:12]
				}
				view.Sources = append(view.Sources, sourceView{
					Source:    src.Source,
					FetchedAt: formatTimestamp(src.FetchedAt),
					SHA256:    src.SHA256,
					Short:     short,
				})
			}
		}
	}

	now := targetPageNow()
	if s.deps.Series == nil {
		view.StripNote = targetStripNotConfiguredNote
	} else {
		points, err := s.deps.Series.Series(r.Context(), t.ID, vantage, targetStripResolution,
			now.Add(-targetStripWindow), now)
		switch {
		case err != nil:
			s.deps.Logger.Warn("series failed",
				"event", "series_failed", "component", "http", "target", t.Host, "error", err)
			view.StripNote = targetStripUnavailableNote
		case len(points) == 0:
			view.StripNote = targetStripEmptyNote
		default:
			view.Strip = toStrip(points)
		}
	}
	view.Uptime, view.UptimeDays, view.UptimeNote = s.buildTargetUptime(r.Context(), t.ID, vantage, now)

	// An active window is shown only when a component token names this
	// target. A failed read is stated; a window that does not match is
	// omitted rather than printed on every target.
	if s.deps.Maintenance != nil {
		windows, err := s.deps.Maintenance.MaintenanceWindows(r.Context(), targetMaintenanceLimit)
		if err != nil {
			s.deps.Logger.Warn("target maintenance failed",
				"event", "target_maintenance_failed", "component", "http",
				"target", t.Host, "error", err)
			view.MaintenanceNote = targetMaintenanceUnavailableNote
		} else {
			for _, w := range targetMaintenanceWindows(windows, t, s.now()) {
				view.Maintenance = append(view.Maintenance, maintenanceRow{
					Window:     maintenanceWindowText(w),
					Components: w.Components,
					Reason:     w.Reason,
					State:      "planned",
				})
			}
		}
	}

	view.Meta = []metaRow{
		{"Class", displayOr(t.Class, "unknown")},
		{"Sector", displayOr(t.Sector, "unclassified")},
		{"Country", displayOr(t.Country, "unknown")},
		{"Probe", displayOr(t.Probe, "http")},
		{"Port", strconv.Itoa(t.Port)},
		{"Tier", strconv.Itoa(t.Tier)},
		{"Interval", fmt.Sprintf("%ds", t.IntervalS)},
		{"ASN", asnLabel(t.ASN)},
		{"AS name", displayOr(t.ASName, "not learned yet")},
		{"AS country", displayOr(t.ASCountry, "not learned yet")},
		{"Internet exchanges", displayOr(t.IXNames, "not learned yet")},
		{"Prefix", displayOr(t.Prefix, "not learned yet")},
		{"CDN", displayOr(t.CDN, "not learned yet")},
		{"Certificate issuer", displayOr(t.CertIssuer, "not a TLS probe")},
		{"Certificate expires", displayOr(formatCertExpiry(t.CertNotAfter), "not a TLS probe")},
		{"Certificate pin", pinLabel(t.CertPinned)},
		{"Certificate chain", chainLabel(t.CertChainLen, t.CertIntermediateSPKI)},
		{"Leaf certificate", leafLabel(t.CertLeafFingerprint)},
		{"DNS divergence", dnsLabel(t.DNSVerdict, t.DNSConfidence, t.DNSDetail, formatTimestamp(t.DNSAt))},
		{"Measurability", displayOr(t.Measurability, "ok")},
	}

	// Why: the newest log lines that name this target. The state-change
	// reasons below are the other half of the answer, and a report without
	// both usually starts with "it went down and I do not know why".
	view.WhyConfigured = s.deps.Logs != nil
	if s.deps.Logs == nil {
		view.WhyNote = diagnosticsRingNotConfiguredNote
	} else {
		records := targetWhyRecords(s.deps.Logs, t.Host)
		if len(records) == 0 {
			view.WhyNote = "No recent log line names this target."
		}
		for _, rec := range records {
			view.Why = append(view.Why, toDiagnosticsRecord(rec))
		}
	}

	if s.deps.TargetCorroboration == nil {
		view.CorroborationNote = targetCorroborationNotConfiguredNote
	} else if t.Country == "" && t.ASN == 0 {
		view.CorroborationNote = targetCorroborationNoScopeNote
	} else {
		events, err := s.deps.TargetCorroboration.ScopeCorroboration(
			r.Context(), t.Country, t.ASN, targetPageNow().Add(-targetCorroborationWindow), targetCorroborationLimit)
		switch {
		case err != nil:
			s.deps.Logger.Warn("target corroboration failed",
				"event", "target_corroboration_failed", "component", "http",
				"target", t.Host, "error", err)
			view.CorroborationNote = targetCorroborationUnavailableNote
		case len(events) == 0:
			view.CorroborationNote = targetCorroborationEmptyNote
		default:
			view.Corroboration = toCorroborationRows(events)
		}
	}

	// Provider status: only when the operator declared a page. A target
	// with no declared provider has no provider claim, so the panel is
	// omitted rather than guessed (DESIGN.md §10.5).
	view.StatusURL = t.StatusURL
	providerOperational := false
	if t.StatusURL != "" {
		if s.deps.Provider == nil {
			view.ProviderNote = targetProviderNotConfiguredNote
		} else {
			events, err := s.deps.Provider.ProviderCorroboration(
				r.Context(), t.StatusURL, targetPageNow().Add(-targetProviderWindow), targetProviderLimit)
			switch {
			case err != nil:
				s.deps.Logger.Warn("provider corroboration failed",
					"event", "provider_corroboration_failed", "component", "http",
					"target", t.Host, "error", err)
				view.ProviderNote = targetProviderUnavailableNote
			case len(events) == 0:
				view.ProviderNote = "The provider's status page reports no incident in the last 24 hours."
				providerOperational = true
			default:
				view.Provider = toCorroborationRows(events)
			}
		}
	}

	// The most interesting sentence in the product (DESIGN.md §8.4): the
	// monitor cannot reach the target while the operator's declared status
	// page says there is nothing wrong. That asymmetry points at the local
	// path, a region, or a bot-wall rather than the service.
	failing := t.State == board.StateDown || t.State == board.StateDegraded ||
		t.State == board.StateBlocked
	if failing && providerOperational {
		view.Compare = fmt.Sprintf(
			"You: %s - official status: operational -> likely you, your region, or a bot-wall.",
			t.State.Text())
	}

	if s.deps.Changes == nil {
		view.ChangeNote = stateChangesNotConfiguredNote
	} else {
		changes, err := s.deps.Changes.StateChanges(r.Context(), t.ID, vantage, targetStateChangesLimit)
		switch {
		case err != nil:
			s.deps.Logger.Warn("state changes failed",
				"event", "state_changes_failed", "component", "http", "target", t.Host, "error", err)
			view.ChangeNote = stateChangesUnavailableNote
		case len(changes) == 0:
			view.ChangeNote = "No state changes recorded yet."
		default:
			for _, c := range changes {
				view.Changes = append(view.Changes, changeRow{
					TS:     c.TS.UTC().Format("2006-01-02 15:04:05"),
					From:   c.From.Text(),
					To:     c.To.Text(),
					Reason: c.Reason,
				})
			}
		}
	}

	if s.deps.History != nil {
		view.History = true

		rows, err := s.deps.History.RecentProbes(r.Context(), t.ID, vantage, targetRecentProbesLimit)
		if err != nil {
			s.deps.Logger.Warn("probe history failed",
				"event", "history_failed", "component", "http", "target", t.Host, "error", err)
		}
		for _, row := range rows {
			latency := "—"
			if row.LatencyMS > 0 {
				latency = fmt.Sprintf("%d ms", row.LatencyMS)
			}
			view.Probes = append(view.Probes, probeView{
				TS:         row.TS.UTC().Format("15:04:05"),
				State:      string(row.State),
				Text:       row.State.Text(),
				Glyph:      row.State.Glyph(),
				Stage:      row.Stage,
				ErrorClass: row.ErrorClass,
				HTTPStatus: row.HTTPStatus,
				Latency:    latency,
				Confidence: row.Confidence,
				Detail:     row.Detail,
			})
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "target.html", view)
}

// --- incidents -------------------------------------------------------------

type incidentRow struct {
	ID           string
	OpenedAt     string
	Scope        string
	ScopeValue   string
	Headline     string
	Confidence   string
	Open         bool
	ClosedAt     string
	ClosedReason string
}

type maintenanceRow struct {
	Window     string
	Components string
	Reason     string
	State      string
}

type incidentListView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure              bool
	NoAuth                bool
	Incidents             []incidentRow
	MaintenanceWindows    []maintenanceRow
	RecentClosed          []incidentRow
	RecentClosedTruncated bool
	RecentClosedLimit     int
	// Calendar is true when a maintenance reader is configured, so the page
	// can link the calendar without advertising a feed that returns 503.
	Calendar bool
}

// recentClosedLimit is how many resolved incidents the Atlas attention panel
// shows. A browser is redirected from /incidents to that panel, so this is the
// timeline a person actually sees. Five keeps a resolved outage on screen; the
// Atom feed still carries the newest 50.
const recentClosedLimit = 5

// recentClosedIncidents returns closed rows newest close first, capped at
// limit. Open rows and rows with no close time are left out. truncated is
// true when more closed rows existed than limit. A non-positive limit returns
// nothing. Equal close times break ties by id descending so the order does
// not follow whatever order the list query happened to use. Close times are
// UTC "2006-01-02 15:04", which sorts in the same order as the instants.
func recentClosedIncidents(rows []incidentRow, limit int) (shown []incidentRow, truncated bool) {
	if limit <= 0 {
		return nil, false
	}
	closed := make([]incidentRow, 0)
	for _, row := range rows {
		if row.Open || row.ClosedAt == "" {
			continue
		}
		closed = append(closed, row)
	}
	if len(closed) == 0 {
		return nil, false
	}
	sort.Slice(closed, func(i, j int) bool {
		if closed[i].ClosedAt != closed[j].ClosedAt {
			return closed[i].ClosedAt > closed[j].ClosedAt
		}
		return closed[i].ID > closed[j].ID
	})
	if len(closed) > limit {
		return closed[:limit], true
	}
	return closed, false
}

type attributionView struct {
	Rank    int
	Kind    string
	Value   string
	Failing int
	Total   int
	Share   string
	Score   string
}

type incidentDetailView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure          bool
	NoAuth            bool
	ID                string
	Headline          string
	Scope             string
	ScopeValue        string
	OpenedAt          string
	Confidence        string
	Closed            bool
	ClosedAt          string
	ClosedReason      string
	Timeline          []incidentTimelineView
	Attribution       []attributionView
	Targets           []incidentTargetView
	Corroboration     []corroborationView
	CorroborationNote string
	Annotation        string
	AnnotatedAt       string
	CSRF              string
	CanAnnotate       bool
	// Archive is the probes pinned around the event (SCHEMA.md §5). It is what
	// keeps an old incident readable after the raw 72-hour window is pruned.
	Archive     []probeView
	ArchiveNote string
}

// incidentTargetView is one affected target on the incident page. LastUp is set
// only while the target is currently down.
type incidentTargetView struct {
	ID     string
	Label  string
	LastUp ageView
}

// incidentTargets labels the incident's target ids and adds the "last seen up"
// timer for those that are down right now. An unreadable board just means no
// timers: the ids are still listed.
func (s *server) incidentTargets(ctx context.Context, ids []string) []incidentTargetView {
	now := time.Now().UTC()
	out := make([]incidentTargetView, 0, len(ids))
	for _, id := range ids {
		row := incidentTargetView{ID: id, Label: id}
		// An incident names a handful of targets; read those by id instead of
		// copying the whole fleet to label a short list. A failed read keeps the
		// raw id, exactly as the old whole-fleet fallback did.
		if s.deps.Source != nil {
			if t, ok, err := s.lookupTarget(ctx, id); err == nil && ok {
				row.Label = t.Name + " (" + t.Host + ")"
				row.LastUp = lastUpAge(t, now)
			}
		}
		out = append(out, row)
	}
	return out
}

type incidentTimelineView struct {
	Time     string
	DateTime string
	State    string
	Text     string
}

// incidentTimeline builds the exact milestones the incident page renders, in
// page order: opened, closed, and the operator annotation when recorded. The
// CSV export shares this helper so the page and the download cannot drift.
func incidentTimeline(inc store.Incident) []incidentTimelineView {
	out := []incidentTimelineView{{
		Time:     inc.OpenedAt.UTC().Format("2006-01-02 15:04"),
		DateTime: inc.OpenedAt.UTC().Format(time.RFC3339),
		State:    "open",
		Text:     "Incident opened",
	}}
	if !inc.ClosedAt.IsZero() {
		out = append(out, incidentTimelineView{
			Time:     inc.ClosedAt.UTC().Format("2006-01-02 15:04"),
			DateTime: inc.ClosedAt.UTC().Format(time.RFC3339),
			State:    "closed",
			Text:     "Incident closed",
		})
	}
	if !inc.AnnotatedAt.IsZero() {
		out = append(out, incidentTimelineView{
			Time:     inc.AnnotatedAt.UTC().Format("2006-01-02 15:04"),
			DateTime: inc.AnnotatedAt.UTC().Format(time.RFC3339),
			State:    "annotation",
			Text:     "Operator annotation recorded",
		})
	}
	return out
}

// corroborationView is one external event that overlapped the incident.
type corroborationView struct {
	Feed      string
	Evidence  string
	Kind      string
	Severity  string
	Place     string
	StartedAt string
	EndedAt   string
}

// buildIncidentsData assembles the incident list. The atlas shows the same rows
// and states a missing or failed log in its own section.
func (s *server) buildIncidentsData(ctx context.Context) (incidentListView, error) {
	if s.deps.Incidents == nil {
		return incidentListView{}, errIncidentLogNotConfigured
	}
	rows, err := s.deps.Incidents.Incidents(ctx, false, 100)
	if err != nil {
		return incidentListView{}, err
	}

	view := incidentListView{Incidents: make([]incidentRow, 0, len(rows))}
	for _, inc := range rows {
		row := incidentRow{
			ID: inc.ID, OpenedAt: inc.OpenedAt.UTC().Format("2006-01-02 15:04"),
			Scope: inc.Scope, ScopeValue: inc.ScopeValue, Headline: inc.Headline,
			Confidence: inc.Confidence, Open: inc.ClosedAt.IsZero(),
		}
		if !inc.ClosedAt.IsZero() {
			row.ClosedAt = inc.ClosedAt.UTC().Format("2006-01-02 15:04")
			row.ClosedReason = inc.ClosedReason
		}
		view.Incidents = append(view.Incidents, row)
	}
	view.RecentClosed, view.RecentClosedTruncated = recentClosedIncidents(view.Incidents, recentClosedLimit)
	view.RecentClosedLimit = recentClosedLimit

	// Planned work is context, not a second detector. A failed read is surfaced
	// rather than showing an incident list that looks complete without it.
	if s.deps.Maintenance != nil {
		view.Calendar = true
		windows, err := s.deps.Maintenance.MaintenanceWindows(ctx, 8)
		if err != nil {
			return incidentListView{}, err
		}
		for _, w := range windows {
			row := maintenanceRow{
				Window:     maintenanceWindowText(w),
				Components: w.Components,
				Reason:     w.Reason,
				State:      "planned",
			}
			if !w.CompletedAt.IsZero() {
				row.State = "completed"
			}
			view.MaintenanceWindows = append(view.MaintenanceWindows, row)
		}
	}
	return view, nil
}

func maintenanceWindowText(w store.MaintenanceWindow) string {
	return w.StartsAt.UTC().Format("2006-01-02 15:04") + " – " +
		w.EndsAt.UTC().Format("2006-01-02 15:04")
}

// maintenanceActive reports a window that covers now and has not been marked
// complete. The end instant is exclusive, so a window that has just ended is
// no longer context for the current page.
func maintenanceActive(w store.MaintenanceWindow, now time.Time) bool {
	if !w.CompletedAt.IsZero() {
		return false
	}
	now = now.UTC()
	return !now.Before(w.StartsAt.UTC()) && now.Before(w.EndsAt.UTC())
}

// maintenanceMatchesTarget reports whether an operator's component list names
// this target. Tokens are comma-separated and matched whole, case-insensitively.
// A bare token equals the target id, host, sector, class, or CDN. A key=value
// token names one of those fields. A substring is not a match: "banking" does
// not select sector "financial/banking". An empty token matches nothing, so a
// blank list is not applied to the whole fleet.
func maintenanceMatchesTarget(components string, t board.Target) bool {
	fields := map[string]string{
		"id":     t.ID,
		"host":   t.Host,
		"sector": t.Sector,
		"class":  t.Class,
		"cdn":    t.CDN,
	}
	for _, raw := range strings.Split(components, ",") {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		if key, value, ok := strings.Cut(token, "="); ok {
			key = strings.ToLower(strings.TrimSpace(key))
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			if got, known := fields[key]; known && strings.EqualFold(got, value) {
				return true
			}
			continue
		}
		for _, got := range fields {
			if got != "" && strings.EqualFold(got, token) {
				return true
			}
		}
	}
	return false
}

func (s *server) handleIncidents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view, err := s.buildIncidentsData(r.Context())
	if err != nil {
		if errors.Is(err, errIncidentLogNotConfigured) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		s.deps.Logger.Error("incident list failed", "event", "incident_list_failed", "component", "http", "error", err)
		http.Error(w, "incident log unavailable", http.StatusServiceUnavailable)
		return
	}
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "incidents.html", view)
}

func (s *server) handleIncident(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/annotate") {
		s.handleIncidentAnnotate(w, r)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/incidents/"), incidentProbesCSVSuffix); ok {
		s.handleIncidentProbesCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/incidents/"), incidentAttributionCSVSuffix); ok {
		s.handleIncidentAttributionCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/incidents/"), incidentCorroborationCSVSuffix); ok {
		s.handleIncidentCorroborationCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/incidents/"), incidentTargetsCSVSuffix); ok {
		s.handleIncidentTargetsCSV(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/incidents/"), incidentTimelineCSVSuffix); ok {
		s.handleIncidentTimelineCSV(w, r, id)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Incidents == nil {
		http.Error(w, "incident log is not configured", http.StatusServiceUnavailable)
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/incidents/")
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "no such incident", http.StatusNotFound)
		return
	}

	inc, attrs, targets, err := s.deps.Incidents.IncidentByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "no such incident", http.StatusNotFound)
		return
	}
	if err != nil {
		s.deps.Logger.Error("incident load failed", "event", "incident_load_failed", "component", "http", "error", err)
		http.Error(w, "incident unavailable", http.StatusServiceUnavailable)
		return
	}

	view := incidentDetailView{
		Insecure: s.insecure(r),
		NoAuth:   s.auth.disabled(),
		ID:       inc.ID, Headline: inc.Headline, Scope: inc.Scope, ScopeValue: inc.ScopeValue,
		OpenedAt:   inc.OpenedAt.UTC().Format("2006-01-02 15:04"),
		Confidence: inc.Confidence, Closed: !inc.ClosedAt.IsZero(),
		Targets:  s.incidentTargets(r.Context(), targets),
		Timeline: incidentTimeline(inc),
	}
	if !inc.ClosedAt.IsZero() {
		view.ClosedAt = inc.ClosedAt.UTC().Format("2006-01-02 15:04")
		view.ClosedReason = inc.ClosedReason
	}
	for _, a := range attrs {
		view.Attribution = append(view.Attribution, attributionView{
			Rank: a.Rank, Kind: a.Kind, Value: a.Value,
			Failing: a.Failing, Total: a.Total,
			Share: fmt.Sprintf("%.0f%%", a.Share*100),
			Score: fmt.Sprintf("%.3f", a.Score),
		})
	}

	if s.deps.Corroboration == nil {
		view.CorroborationNote = incidentCorroborationNotConfiguredNote
	} else {
		events, err := s.deps.Corroboration.Corroboration(r.Context(), inc, time.Now().UTC(), incidentCorroborationLimit)
		switch {
		case err != nil:
			// The incident is the page; a failed corroboration query is a
			// missing panel, not a missing incident.
			s.deps.Logger.Warn("corroboration failed",
				"event", "corroboration_failed", "component", "http",
				"incident_id", inc.ID, "error", err)
			view.CorroborationNote = incidentCorroborationUnavailableNote
		case len(events) == 0:
			view.CorroborationNote = "No feed event overlapped this incident."
		default:
			for _, e := range events {
				row := corroborationView{
					Feed: e.Feed, Evidence: feedEvidenceLabel(e.Feed), Kind: e.Kind,
					Severity:  fmt.Sprintf("%.2f", e.Severity),
					StartedAt: e.StartedAt.UTC().Format("2006-01-02 15:04"),
					Place:     corroborationPlace(e.Country, e.ASN),
				}
				if !e.EndedAt.IsZero() {
					row.EndedAt = e.EndedAt.UTC().Format("2006-01-02 15:04")
				}
				view.Corroboration = append(view.Corroboration, row)
			}
		}
	}

	// The probes around the event. They are pinned when the incident opens, so
	// this panel still answers "what did it look like" after the raw 72-hour
	// window is gone (SCHEMA.md §5).
	if s.deps.IncidentProbes == nil {
		view.ArchiveNote = incidentProbesNotConfiguredNote
	} else {
		rows, err := s.deps.IncidentProbes.IncidentProbes(r.Context(), inc.ID, incidentArchiveProbeLimit)
		switch {
		case err != nil:
			s.deps.Logger.Warn("incident probes failed",
				"event", "incident_probes_failed", "component", "http",
				"incident_id", inc.ID, "error", err)
			view.ArchiveNote = incidentProbesUnavailableNote
		case len(rows) == 0:
			view.ArchiveNote = "No probes were pinned around this incident. The archive starts with the next one; the raw probes are pruned after 72 hours."
		default:
			for _, row := range rows {
				view.Archive = append(view.Archive, toProbeView(row))
			}
		}
	}

	view.Annotation = inc.Annotation
	if !inc.AnnotatedAt.IsZero() {
		view.AnnotatedAt = inc.AnnotatedAt.UTC().Format("2006-01-02 15:04")
	}
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.CanAnnotate = s.deps.Annotator != nil

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "incident.html", view)
}

// handleIncidentAnnotate stores the operator's ground truth from the incident
// page. It is the same write as the API action, behind a CSRF-checked form.
func (s *server) handleIncidentAnnotate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Annotator == nil {
		http.Error(w, "annotation is not configured", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxActionBody)
	if err := r.ParseForm(); err != nil || !s.auth.csrfMatches(r, r.PostFormValue("csrf")) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/incidents/")
	id := strings.TrimSuffix(rest, "/annotate")
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "no such incident", http.StatusNotFound)
		return
	}

	text := strings.TrimSpace(r.PostFormValue("annotation"))
	if text == "" || len(text) > 500 {
		http.Error(w, "annotation must be 1-500 characters", http.StatusBadRequest)
		return
	}

	if err := s.deps.Annotator.AnnotateIncident(r.Context(), id, text, time.Now().UTC()); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "no such incident", http.StatusNotFound)
			return
		}
		s.deps.Logger.Error("annotation failed",
			"event", "annotation_failed", "component", "http",
			"incident_id", id, "request_id", requestIDFrom(r), "error", err)
		http.Error(w, "annotation unavailable", http.StatusServiceUnavailable)
		return
	}

	s.deps.Logger.Info("incident annotated",
		"event", "incident_annotated", "component", "http",
		"incident_id", id, "request_id", requestIDFrom(r))

	// #nosec G710 -- fixed prefix plus an id validated to contain no slash.
	http.Redirect(w, r, "/incidents/"+id, http.StatusSeeOther)
}

// --- coverage --------------------------------------------------------------

type coverageRow struct {
	Kind      string
	Value     string
	Total     int
	Measured  int
	Coverage  string
	CoverageN float64
	// Low is the genuinely weak middle band: coverage below 0.80. Small is a
	// different advisory: fewer than 20 measurable targets, so the percentage
	// is noisy even when every target answers. Keeping them separate stops a
	// 100%-measured five-target sector from being called low.
	Low   bool
	Small bool
}

type staleRow struct {
	ID        string
	Host      string
	State     string
	LastProbe string
	Age       string
}

type feedStateView struct {
	Feed                string
	LastOKAt            string
	NextPollAt          string
	LastErr             string
	ConsecutiveFailures int
	Stale               bool
	Status              string
}

type feedEventView struct {
	Feed       string
	Evidence   string
	ExternalID string
	Kind       string
	Severity   float64
	Country    string
	ASN        int
	StartedAt  string
	EndedAt    string
	ObservedAt string
}

type feedsView struct {
	Insecure bool
	NoAuth   bool
	Version  string
	CSRF     string
	Feeds    []feedStateView
	Events   []feedEventView
}

type mapView struct {
	Insecure bool
	NoAuth   bool
	Version  string
	CSRF     string
	By       string
	Tiles    []*mapTile
	Sectors  []*mapSector
	Health   *healthSummary
}

// healthSummary is the at-a-glance answer to "how healthy is the internet?",
// with the worst offenders surfaced in urgency order.
type healthSummary struct {
	Total       int
	Healthy     int
	HealthyPct  int
	Down        int
	Blocked     int
	Impaired    int
	NoData      int
	LongestDown time.Duration
	Longest     string
	Top         []*mapTile
}

type coverageView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure      bool
	NoAuth        bool
	Total         int
	Measurable    int
	Unmeasurable  int
	Coverage      string
	Concentration concentrationView
	Classes       []coverageRow
	Sectors       []coverageRow
	BlindSpots    []coverageRow
	Stale         []staleRow
	Trend         []trendRow
	TrendNote     string
	TrendCSVHref  string
}

// concentrationView is the network-spread block from DESIGN.md §10.6. The
// percentages are strings so the template does no arithmetic.
type concentrationView struct {
	ASNs         int
	Countries    int
	TopASN       string
	TopASNShare  string
	Top10Share   string
	SingleAnchor int
	ThinSectors  int
}

// trendRow is one day of coverage drawn as a block bar. It uses characters
// rather than CSS widths because the page's CSP does not allow inline styles.
type trendRow struct {
	Day      string
	Bar      string
	Coverage string
	Measured string
}

var trendBlocks = []rune("▁▂▃▄▅▆▇█")

func toTrendRows(points []store.CoveragePoint) []trendRow {
	out := make([]trendRow, 0, len(points))
	for _, p := range points {
		share := 0.0
		if p.Total > 0 {
			share = float64(p.Measurable) / float64(p.Total)
		}
		idx := int(share * float64(len(trendBlocks)-1))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(trendBlocks) {
			idx = len(trendBlocks) - 1
		}
		// A repeated character makes a readable bar in a proportional font.
		bar := strings.Repeat(string(trendBlocks[idx]), 8)
		out = append(out, trendRow{
			Day:      p.Bucket.UTC().Format("2006-01-02"),
			Bar:      bar,
			Coverage: fmt.Sprintf("%.0f%%", share*100),
			Measured: fmt.Sprintf("%d/%d", p.Measurable, p.Total),
		})
	}
	return out
}

func toCoverageRows(buckets []store.CoverageBucket) []coverageRow {
	out := make([]coverageRow, 0, len(buckets))
	for _, b := range buckets {
		row := coverageRow{
			Kind: b.Kind, Value: b.Value, Total: b.Total, Measured: b.Measurable,
		}
		if b.Total > 0 {
			row.CoverageN = float64(b.Measurable) / float64(b.Total)
			row.Coverage = fmt.Sprintf("%.0f%%", row.CoverageN*100)
			row.Low = row.CoverageN < 0.80
			row.Small = !row.Low && b.Measurable < 20
		} else {
			row.Coverage = "-"
		}
		if row.Value == "" {
			row.Value = "(none)"
		}
		out = append(out, row)
	}
	return out
}

// handleCoverage renders the blind-spot panel for humans. It is the same data as
// GET /api/v1/coverage: measurement, not health.
// buildCoverageData assembles the blind-spot panel. The atlas renders the same
// totals and concentration, and states a missing provider in its own section.
func (s *server) buildCoverageData(ctx context.Context) (coverageView, error) {
	if s.deps.Coverage == nil {
		return coverageView{}, errCoverageNotConfigured
	}

	vantage := s.deps.Vantage
	if vantage == "" {
		vantage = "local"
	}

	now := time.Now().UTC()
	cov, err := s.deps.Coverage.Coverage(ctx, vantage, now)
	if err != nil {
		return coverageView{}, err
	}

	view := coverageView{
		Total:        cov.Totals.Total,
		Measurable:   cov.Totals.Measurable,
		Unmeasurable: cov.Totals.Unmeasurable,
		Concentration: concentrationView{
			ASNs:         cov.Concentration.ASNCount,
			Countries:    cov.Concentration.CountryCount,
			TopASNShare:  fmt.Sprintf("%.1f%%", cov.Concentration.TopASNShare*100),
			Top10Share:   fmt.Sprintf("%.1f%%", cov.Concentration.Top10Share*100),
			SingleAnchor: cov.Concentration.SingleAnchor,
			ThinSectors:  cov.Concentration.ThinSectors,
		},
		Classes:    toCoverageRows(cov.Classes),
		Sectors:    toCoverageRows(cov.Sectors),
		BlindSpots: toCoverageRows(cov.BlindSpots),
		Stale:      make([]staleRow, 0, len(cov.Stale)),
	}
	if cov.Concentration.TopASN > 0 {
		view.Concentration.TopASN = fmt.Sprintf("AS%d", cov.Concentration.TopASN)
		if cov.Concentration.TopASNName != "" {
			view.Concentration.TopASN += " " + cov.Concentration.TopASNName
		}
	}
	if cov.Totals.Total > 0 {
		view.Coverage = fmt.Sprintf("%.0f%%", 100*float64(cov.Totals.Measurable)/float64(cov.Totals.Total))
	}
	for _, st := range cov.Stale {
		row := staleRow{ID: st.ID, Host: st.Host, State: st.State}
		if st.LastProbe.IsZero() {
			row.LastProbe = "never"
			row.Age = "-"
		} else {
			row.LastProbe = st.LastProbe.UTC().Format("2006-01-02 15:04")
			row.Age = now.Sub(st.LastProbe).Round(time.Minute).String()
		}
		view.Stale = append(view.Stale, row)
	}

	if s.deps.CoverageTrend == nil {
		view.TrendNote = "Coverage history is not configured on this instance."
	} else {
		view.TrendCSVHref = "/coverage/history.csv?scope=global&days=14"
		points, err := s.deps.CoverageTrend.CoverageHistory(ctx, "global", "", 14)
		if err != nil {
			s.deps.Logger.Warn("coverage history failed",
				"event", "coverage_history_failed", "component", "http", "error", err)
			view.TrendNote = "Coverage history is temporarily unavailable."
		} else if len(points) == 0 {
			view.TrendNote = "No daily snapshots yet; history starts on the first full day."
		} else {
			view.Trend = toTrendRows(points)
		}
	}

	return view, nil
}

// handleCoverage renders the same coverage data the atlas embeds.
func (s *server) handleCoverage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view, err := s.buildCoverageData(r.Context())
	if err != nil {
		if errors.Is(err, errCoverageNotConfigured) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		s.deps.Logger.Error("coverage read failed", "event", "coverage_failed", "component", "http", "error", err)
		http.Error(w, "coverage unavailable", http.StatusServiceUnavailable)
		return
	}
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	var rendered bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&rendered, "coverage.html", view); err != nil {
		s.deps.Logger.Error("coverage template failed",
			"event", "template_failed", "component", "http", "template", "coverage.html", "error", err)
		http.Error(w, "coverage unavailable", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(rendered.Bytes())
}

// --- world -----------------------------------------------------------------

// worldView is the country-level board (DESIGN.md §10.3). It answers "which
// countries look unhappy?" before the target grid answers "which host?".
type worldView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure  bool
	NoAuth    bool
	Version   string
	CSRF      string
	Countries []countryView
	Unplaced  int
	// MapPoints and HubPoints place the same aggregates on a quiet
	// equirectangular projection. They are presentation data only: no learned
	// country is changed and no location field is added to the schema.
	MapPoints   []worldMapPoint
	HubPoints   []worldHubPoint
	MapUnmapped int
	HubUnmapped int
	// OverlayNote explains a missing or failed feed overlay, so an empty tile
	// is not mistaken for "no known event".
	OverlayNote string
	// LevelNote explains a missing or failed bounded level snapshot. It is kept
	// separate from OverlayNote: an event overlay can be healthy while the level
	// feed is not, and the page must not silence either fact.
	LevelNote string
}

// AttentionCountries are the country tiles that stay visible: any country with
// a target that is not up.
func (v worldView) AttentionCountries() []countryView {
	out := make([]countryView, 0, len(v.Countries))
	for _, c := range v.Countries {
		if !c.Healthy {
			out = append(out, c)
		}
	}
	return out
}

// UpCountries are the countries whose targets are all up.
func (v worldView) UpCountries() []countryView {
	out := make([]countryView, 0, len(v.Countries))
	for _, c := range v.Countries {
		if c.Healthy {
			out = append(out, c)
		}
	}
	return out
}

// CollapseUpCountries is set when more than upCollapseThreshold countries are
// entirely up, so they sit behind a disclosure and attention countries stay in
// view.
func (v worldView) CollapseUpCountries() bool {
	return len(v.UpCountries()) > upCollapseThreshold
}

// countryView is one country tile. State is carried as text and glyph as well
// as colour, like every other state surface.
type countryView struct {
	Code     string
	Count    int
	Worst    string
	WorstCls string
	Glyph    string
	Healthy  bool
	Counts   []countView
	Href     string
	// Flag is the bundled flag-icons code, or empty when no flag is embedded.
	// It is decorative: the code is always rendered as text, so a missing image
	// loses nothing (DESIGN.md §10.7).
	Flag string
	// Feed is the world-view overlay: the highest-severity external event for
	// this country, labelled with its feed and kind. It is evidence, never a
	// country-wide verdict.
	Feed         string
	FeedSeverity string
	// FeedLevel is the bounded per-country level from the ioda-level feed,
	// shown beside the raw score and source. It is relative evidence, not a
	// country-wide verdict.
	FeedLevel    string
	FeedLevelSrc string
	FeedLevelRaw string
}

// worldMapPoint is one country marker on the /world projection. The projection
// is an illustration of the same aggregate the tile grid already shows; it
// adds no new measurement and no schema field.
type worldMapPoint struct {
	Code     string
	X        string
	Y        string
	WorstCls string
	Worst    string
	Glyph    string
	Count    int
	Href     string
	Title    string
}

// worldHubPoint is one city marker on the /world projection. City/state come
// from the existing us/hub name convention, and the coordinate is an
// approximate city-centre anchor, never a verified hosting location.
type worldHubPoint struct {
	Label    string
	X        string
	Y        string
	WorstCls string
	Worst    string
	Glyph    string
	Count    int
	Href     string
	Title    string
}

// hubUSPoint is one city marker on the /hubs contiguous-US projection. It shows
// the same aggregate as the city block below, with the same explicit caveat:
// the anchor is the label's approximate city centre, not the endpoint host.
type hubUSPoint struct {
	Label    string
	City     string
	State    string
	X        string
	Y        string
	WorstCls string
	Worst    string
	Glyph    string
	Count    int
	Order    int
	Href     string
	Title    string
}

// Country anchors are geographic centres from the public mledoze/countries
// dataset (cca2 + latlng), projected once to equirectangular percentages:
// x = (lon + 180) / 360, y = (90 - lat) / 180. They place a marker; they do not
// claim the measured target is hosted at the centre.
const countryProjectionData = `AD:50.42:26.39 AE:65:36.67 AF:68.06:31.67 AG:32.83:40.53 AI:32.45:39.86 AL:55.56:27.22 AM:62.5:27.78 AO:55.14:56.94 AQ:50:100 AR:32.22:68.89 AS:2.78:57.96 AT:53.7:23.7 AU:86.94:65 AW:30.56:43.06 AX:55.53:16.6 AZ:63.19:27.5 BA:55:25.56 BB:33.46:42.69 BD:75:36.67 BE:51.11:21.76 BF:49.44:42.78 BG:56.94:26.11 BH:64.04:35.56 BI:58.33:51.94 BJ:50.63:44.72 BL:32.38:39.72 BM:32.01:32.04 BN:81.85:47.5 BO:31.94:59.44 BQ:31.04:43.23 BR:34.72:55.56 BS:28.89:36.53 BT:75.14:34.72 BV:50.94:80.24 BW:56.67:62.22 BY:57.78:20.56 BZ:25.35:40.42 CA:23.61:16.67 CC:76.9:56.94 CD:56.94:50 CF:55.83:46.11 CG:54.17:50.56 CH:52.22:23.89 CI:48.61:45.56 CK:5.62:61.8 CL:30.28:66.67 CM:53.33:46.67 CN:79.17:30.56 CO:30:47.78 CR:26.67:44.44 CU:27.78:38.06 CV:43.33:41.11 CW:30.85:43.27 CX:79.35:55.83 CY:59.17:30.56 CZ:54.31:22.36 DE:52.5:21.67 DJ:61.94:43.61 DK:52.78:18.89 DM:32.96:41.44 DO:30.37:39.44 DZ:50.83:34.44 EC:28.47:51.11 EE:57.22:17.22 EG:58.33:35 EH:46.39:36.39 ER:60.83:41.67 ES:48.89:27.78 ET:60.56:45.56 FI:57.22:14.44 FJ:98.61:60 FK:33.61:78.75 FM:93.96:46.16 FO:48.06:15.56 FR:50.56:24.44 GA:53.26:50.56 GB:49.44:20 GD:32.87:43.27 GE:62.08:26.67 GF:35.28:47.78 GG:49.28:22.52 GH:49.44:45.56 GI:48.51:29.93 GL:38.89:10 GM:45.4:42.52 GN:47.22:43.89 GP:32.89:40.97 GQ:52.78:48.89 GR:56.11:28.33 GS:39.72:80.28 GT:24.93:41.39 GU:90.22:42.52 GW:45.83:43.33 GY:33.61:47.22 HK:81.72:37.63 HM:70.14:79.5 HN:25.97:41.67 HR:54.31:24.91 HT:29.88:39.44 HU:55.56:23.89 ID:83.33:52.78 IE:47.78:20.56 IL:59.76:32.52 IM:48.75:19.86 IN:71.39:38.89 IO:69.86:53.33 IQ:62.22:31.67 IR:64.72:32.22 IS:45:13.89 IT:53.56:26.2 JE:49.4:22.64 JM:28.47:39.86 JO:60:32.78 JP:88.33:30 KE:60.56:49.44 KG:70.83:27.22 KH:79.17:42.78 KI:98.06:49.21 KM:62.29:56.76 KN:32.57:40.37 KP:85.28:27.78 KR:85.42:29.44 KW:62.71:33.61 KY:27.64:39.17 KZ:68.89:23.33 LA:79.17:40 LB:59.95:31.2 LC:33.06:42.29 LI:52.65:23.74 LK:72.5:46.11 LR:47.36:46.39 LS:57.92:66.39 LT:56.67:18.89 LU:51.71:22.36 LV:56.94:18.33 LY:54.72:36.11 MA:48.61:32.22 MC:52.06:25.7 MD:58.06:23.89 ME:55.36:26.39 MF:32.24:39.95 MG:63.06:61.11 MH:96.67:45 MK:56.11:26.76 ML:48.89:40.56 MM:77.22:37.78 MN:79.17:24.44 MO:81.54:37.69 MP:90.49:41.56 MQ:33.06:41.85 MR:46.67:38.89 MS:32.72:40.69 MT:54.05:30.09 MU:65.99:61.27 MV:70.28:48.19 MW:59.44:57.5 MX:21.67:37.22 MY:81.25:48.61 MZ:59.72:60.14 NA:54.72:62.22 NC:95.97:61.94 NE:52.22:41.11 NF:96.65:66.13 NG:52.22:44.44 NI:26.39:42.78 NL:51.6:20.83 NO:52.78:15.56 NP:73.33:34.44 NR:96.37:50.3 NU:2.81:60.57 NZ:98.33:72.78 OM:65.83:38.33 PA:27.78:45 PE:28.89:55.56 PF:11.11:58.33 PG:90.83:53.33 PH:83.89:42.78 PK:69.44:33.33 PL:55.56:21.11 PM:34.35:23.98 PN:13.86:63.93 PR:31.53:39.86 PS:59.78:32.28 PT:47.78:28.06 PW:87.36:45.83 PY:33.89:62.78 QA:64.24:35.83 RE:65.42:61.75 RO:56.94:24.44 RS:55.83:25.56 RU:77.78:16.67 RW:58.33:51.11 SA:62.5:36.11 SB:94.17:54.44 SC:65.46:52.55 SD:58.33:41.67 SE:54.17:15.56 SG:78.83:49.24 SH:48.41:58.86 SI:54.12:24.38 SJ:55.56:6.67 SK:55.42:22.96 SL:46.81:45.28 SM:53.45:25.69 SN:46.11:42.22 SO:63.61:44.44 SR:34.44:47.78 SS:58.33:46.11 ST:51.94:49.44 SV:25.3:42.31 SX:32.49:39.98 SY:60.56:30.56 SZ:58.75:64.72 TC:30.12:37.92 TD:55.28:41.67 TF:69.21:77.36 TG:50.32:45.56 TH:77.78:41.67 TJ:69.72:28.33 TK:2.22:55 TL:84.98:54.91 TM:66.67:27.78 TN:52.5:31.11 TO:1.39:61.11 TR:59.72:28.33 TT:33.06:43.89 TV:99.44:54.44 TW:83.61:36.94 TZ:59.72:53.33 UA:58.89:22.78 UG:58.89:49.44 UM:96.29:39.28 US:23.06:28.89 UY:34.44:68.33 UZ:67.78:27.22 VA:53.46:26.72 VC:33:42.64 VE:31.67:45.56 VG:32.05:39.76 VI:31.96:39.81 VN:79.95:41.02 VU:96.39:58.89 WF:1.06:57.39 WS:2.13:57.55 XK:55.88:26.3 YE:63.33:41.67 YT:62.55:57.13 ZA:56.67:66.11 ZM:58.33:58.33 ZW:58.33:61.11`

// Hub anchors use city centres from Natural Earth's 10m populated places and
// the same projection. They are placed from the configured City, ST label, so
// a diamond marks the label's approximate city centre, not the endpoint's
// hosting location.
const hubProjectionData = `Dallas, TX:23.11:31.79|New York, NY:29.45:27.38|Newark, NJ:29.40:27.39|San Francisco, CA:16.00:29.01|Seattle, WA:16.02:23.56|Miami, FL:27.71:35.67|Houston, TX:23.51:33.48|Minneapolis, MN:24.10:25.01|Detroit, MI:26.93:26.48|Salt Lake City, UT:18.91:27.35|Phoenix, AZ:18.87:31.42|Raleigh, NC:28.15:30.13|Las Vegas, NV:18.01:29.91|Washington, DC:28.61:28.39|Orlando, FL:27.39:34.16|Baltimore, MD:28.72:28.18|Portland, OR:15.92:24.71|Birmingham, AL:25.88:31.37|Pittsburgh, PA:27.78:27.54|Memphis, TN:24.99:30.48|New Orleans, LA:24.98:33.35|Louisville, KY:26.18:28.76|Savannah, GA:27.47:32.21|Chattanooga, TN:26.32:30.52|Boston, MA:30.26:26.48|San Diego, CA:17.46:31.82|Los Angeles, CA:17.16:31.08|Chicago, IL:25.66:26.75|Cleveland, OH:27.31:26.96|Oklahoma City, OK:22.91:30.29|St. Louis, MO:24.93:28.54|Boise, ID:17.71:25.77|Austin, TX:22.85:33.18|Denver, CO:20.84:27.92`

func parseProjectionData(data, sep string, upper bool) map[string][2]string {
	out := make(map[string][2]string)
	for _, item := range strings.FieldsFunc(data, func(r rune) bool { return strings.ContainsRune(sep, r) }) {
		parts := strings.Split(item, ":")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
			continue
		}
		key := parts[0]
		if upper {
			key = strings.ToUpper(key)
		}
		out[key] = [2]string{parts[1], parts[2]}
	}
	return out
}

// The /hubs projection uses the same 34 city labels in a contiguous-US Albers
// equal-area conic frame. Coordinates come from scripts/gen_us_projection.py,
// which reads the approximate Natural Earth city centres above and projects
// them through the same transform as static/us-projection.svg. They place a
// marker, never a measured endpoint location.
const hubUSProjectionData = `Dallas, TX:49.50:71.44|New York, NY:87.74:35.63|Newark, NJ:87.45:35.80|San Francisco, CA:5.32:42.92|Seattle, WA:11.48:8.73|Miami, FL:82.94:92.38|Houston, TX:52.24:82.47|Minneapolis, MN:55.37:26.92|Detroit, MI:72.24:34.29|Salt Lake City, UT:24.35:38.71|Phoenix, AZ:21.33:64.97|Raleigh, NC:82.06:55.99|Las Vegas, NV:16.91:53.57|Washington, DC:83.58:43.88|Orlando, FL:79.70:83.33|Baltimore, MD:84.08:42.31|Portland, OR:9.68:15.65|Birmingham, AL:67.98:67.38|Pittsburgh, PA:77.93:39.91|Memphis, TN:61.83:62.32|New Orleans, LA:62.49:81.05|Louisville, KY:68.83:50.03|Savannah, GA:79.04:70.65|Chattanooga, TN:70.51:61.35|Boston, MA:91.55:28.00|San Diego, CA:11.73:64.57|Los Angeles, CA:10.46:59.12|Chicago, IL:64.86:37.41|Cleveland, OH:74.76:36.88|Oklahoma City, OK:48.25:61.59|St. Louis, MO:60.96:49.65|Boise, ID:18.57:26.39|Austin, TX:47.65:80.47|Denver, CO:35.72:44.90`

var (
	countryProjection = parseProjectionData(countryProjectionData, " \t\n\r", true)
	hubProjection     = parseProjectionData(hubProjectionData, "|", false)
	hubUSProjection   = parseProjectionData(hubUSProjectionData, "|", false)
)

// Corridor label anchors use the same equirectangular projection as /world.
// Coordinates are city centres from Natural Earth 10m populated places, except
// the three US cities already anchored for /hubs, which reuse those values so
// a code does not move between the two pages. They place an operator label,
// never an endpoint host or a measured network path.
const corridorProjectionData = `NYC:29.45:27.38|LON:49.97:21.39|SIN:78.85:49.28|TYO:88.82:30.17|LAX:17.16:31.08|SYD:92.00:68.84|MRS:51.49:25.95|BOM:70.24:39.43|MIA:27.71:35.67|SAO:37.05:63.09|FRA:52.41:22.17|JNB:57.79:64.54|SFO:16.00:29.01`

var corridorProjection = parseProjectionData(corridorProjectionData, "|", false)

// corridorSegment is one straight piece of a corridor line in the SVG's
// 1000x500 viewBox. A Pacific corridor produces two pieces: it leaves one edge
// and re-enters the other, instead of drawing the wrong way across the map.
type corridorSegment struct {
	X1, Y1, X2, Y2 string
}

// corridorLineSegments projects a from/to pair and splits at the antimeridian
// when the direct path is longer than half the world. Inputs are percentages
// from corridorProjection; outputs are viewBox coordinates.
func corridorLineSegments(from, to [2]float64) []corridorSegment {
	x1, y1 := from[0], from[1]
	x2, y2 := to[0], to[1]
	dx := x2 - x1
	if dx < 0 {
		dx = -dx
	}
	if dx <= 50 {
		return []corridorSegment{{
			X1: fmt.Sprintf("%.2f", x1*10), Y1: fmt.Sprintf("%.2f", y1*5),
			X2: fmt.Sprintf("%.2f", x2*10), Y2: fmt.Sprintf("%.2f", y2*5),
		}}
	}

	var yCross float64
	if x2 > x1 {
		// Direct eastward jump is too long: travel west through -180.
		unwrapped := x2 - 100
		yCross = y1 + ((0-x1)/(unwrapped-x1))*(y2-y1)
		return []corridorSegment{
			{X1: fmt.Sprintf("%.2f", x1*10), Y1: fmt.Sprintf("%.2f", y1*5), X2: "0.00", Y2: fmt.Sprintf("%.2f", yCross*5)},
			{X1: "1000.00", Y1: fmt.Sprintf("%.2f", yCross*5), X2: fmt.Sprintf("%.2f", x2*10), Y2: fmt.Sprintf("%.2f", y2*5)},
		}
	}
	// Direct westward jump is too long: travel east through +180.
	unwrapped := x2 + 100
	yCross = y1 + ((100-x1)/(unwrapped-x1))*(y2-y1)
	return []corridorSegment{
		{X1: fmt.Sprintf("%.2f", x1*10), Y1: fmt.Sprintf("%.2f", y1*5), X2: "1000.00", Y2: fmt.Sprintf("%.2f", yCross*5)},
		{X1: "0.00", Y1: fmt.Sprintf("%.2f", yCross*5), X2: fmt.Sprintf("%.2f", x2*10), Y2: fmt.Sprintf("%.2f", y2*5)},
	}
}

// handleWorld aggregates the board by country. A target with no learned
// country is counted separately rather than folded into a real code, because
// "unknown" is not a country.
// buildWorldData assembles the country tiles and the geographic projection.
// The atlas reuses every marker and note from this builder.
func (s *server) buildWorldData(ctx context.Context) (worldView, error) {
	targets, err := s.deps.Source.Snapshot(ctx)
	if err != nil {
		return worldView{}, err
	}

	// Keep indexes into the one shared snapshot. Copying every target into a
	// country slice repeated a large drawer struct across the whole fleet.
	byCountry := make(map[string][]int)
	unplaced := 0
	for i, t := range targets {
		code := strings.ToUpper(strings.TrimSpace(t.Country))
		if code == "" {
			unplaced++
			continue
		}
		byCountry[code] = append(byCountry[code], i)
	}

	// The projection reuses the same name convention as /hubs. A malformed
	// name is skipped rather than pinned to a guessed city centre.
	byHub := make(map[string][]int)
	for i, t := range targets {
		if t.Sector != "us/hub" {
			continue
		}
		city, state, _, ok := parseHubName(t.Name)
		if !ok {
			continue
		}
		byHub[city+", "+state] = append(byHub[city+", "+state], i)
	}

	view := worldView{Version: s.deps.Version, Unplaced: unplaced}

	// The overlay is one query for the whole page. A missing reader or a failed
	// query is stated, never rendered as "no known event".
	overlay := map[string]store.ExternalEvent{}
	if s.deps.CountryEvents == nil {
		view.OverlayNote = "Feed overlay is not configured on this instance."
	} else {
		events, err := s.deps.CountryEvents.RecentCountryEvents(
			ctx, time.Now().UTC().Add(-24*time.Hour))
		switch {
		case err != nil:
			s.deps.Logger.Warn("world overlay failed",
				"event", "world_overlay_failed", "component", "http", "error", err)
			view.OverlayNote = "Feed overlay is temporarily unavailable."
		case len(events) == 0:
			view.OverlayNote = "No country-scoped feed event in the last 24 hours."
		default:
			overlay = events
		}
	}

	// The bounded level snapshot is read once, like the event overlay. An empty
	// or failed level feed is stated separately so a quiet tile is never mistaken
	// for "no current level".
	levels := map[string]store.CountryLevel{}
	if s.deps.CountryLevels == nil {
		view.LevelNote = "Bounded country level is not configured on this instance."
	} else {
		stored, err := s.deps.CountryLevels.CountryLevels(ctx)
		switch {
		case err != nil:
			s.deps.Logger.Warn("world level snapshot failed",
				"event", "world_level_failed", "component", "http", "error", err)
			view.LevelNote = "Bounded country level is temporarily unavailable."
		case len(stored) == 0:
			view.LevelNote = "No country level snapshot has been stored yet."
		default:
			levels = stored
		}
	}

	for code, members := range byCountry {
		counts := make(map[board.State]int)
		worst := board.StateUp
		healthy := true
		for _, i := range members {
			t := targets[i]
			counts[t.State]++
			if board.SeverityRank(t.State) < board.SeverityRank(worst) {
				worst = t.State
			}
			if t.State != board.StateUp && t.State != board.StateUpReachability {
				healthy = false
			}
		}

		row := countryView{
			Code:     code,
			Count:    len(members),
			Worst:    worst.Text(),
			WorstCls: worst.CSSClass(),
			Glyph:    worst.Glyph(),
			Healthy:  healthy,
			Flag:     flagCode(code),
			Href:     "/?group=country&country=" + url.QueryEscape(code),
		}
		for _, st := range []board.State{
			board.StateDown, board.StateDegraded, board.StateBlocked,
			board.StateUnknown, board.StateConfigError, board.StateUnmeasurable,
			board.StateUpReachability, board.StateUp,
		} {
			if n := counts[st]; n > 0 {
				row.Counts = append(row.Counts, countView{
					State: string(st), Label: st.Text(), Glyph: st.Glyph(),
					Class: st.CSSClass(), Count: n,
				})
			}
		}
		if event, ok := overlay[code]; ok {
			row.Feed = event.Feed + " " + event.Kind
			row.FeedSeverity = fmt.Sprintf("%.2f", event.Severity)
		}
		if level, ok := levels[code]; ok {
			row.FeedLevel = fmt.Sprintf("%.2f", level.Level)
			row.FeedLevelSrc = level.Source
			row.FeedLevelRaw = formatCountryScore(level.Score)
		}
		view.Countries = append(view.Countries, row)
	}

	sort.SliceStable(view.Countries, func(i, j int) bool {
		ri, rj := board.SeverityRank(worstStateFromClass(view.Countries[i].WorstCls)),
			board.SeverityRank(worstStateFromClass(view.Countries[j].WorstCls))
		if ri != rj {
			return ri < rj
		}
		return view.Countries[i].Code < view.Countries[j].Code
	})

	// The projection is a second presentation of the rows above, not a second
	// source of truth. A country without a public geographic centre is counted
	// in a note rather than dropped from the tile grid.
	for _, row := range view.Countries {
		pos, ok := countryProjection[row.Code]
		if !ok {
			view.MapUnmapped++
			continue
		}
		title := fmt.Sprintf("%s — %d target(s), worst %s", row.Code, row.Count, row.Worst)
		if row.Feed != "" {
			title += "; " + row.Feed
		}
		if row.FeedLevel != "" {
			title += fmt.Sprintf("; %s relative level %s (raw %s)", row.FeedLevelSrc, row.FeedLevel, row.FeedLevelRaw)
		}
		view.MapPoints = append(view.MapPoints, worldMapPoint{
			Code: row.Code, X: pos[0], Y: pos[1],
			WorstCls: row.WorstCls, Worst: row.Worst, Glyph: row.Glyph,
			Count: row.Count, Href: row.Href, Title: title,
		})
	}

	for label, members := range byHub {
		pos, ok := hubProjection[label]
		if !ok {
			view.HubUnmapped++
			continue
		}
		cityTargets := make([]board.Target, 0, len(members))
		for _, i := range members {
			cityTargets = append(cityTargets, targets[i])
		}
		score := scoreHubCity(cityTargets)
		title := fmt.Sprintf("%s hub label anchor — %d endpoint(s), worst %s",
			label, len(members), score.text())
		if score.Note != "" {
			title += "; " + score.Note
		}
		title += ". Approximate city-centre coordinate; endpoint hosting location is not measured."
		view.HubPoints = append(view.HubPoints, worldHubPoint{
			Label: label, X: pos[0], Y: pos[1],
			WorstCls: score.Worst.CSSClass(), Worst: score.text(), Glyph: score.Worst.Glyph(),
			Count: len(members), Href: "/hubs", Title: title,
		})
	}
	sort.SliceStable(view.HubPoints, func(i, j int) bool {
		ri, rj := board.SeverityRank(worstStateFromClass(view.HubPoints[i].WorstCls)),
			board.SeverityRank(worstStateFromClass(view.HubPoints[j].WorstCls))
		if ri != rj {
			return ri < rj
		}
		return view.HubPoints[i].Label < view.HubPoints[j].Label
	})

	return view, nil
}

// handleWorld renders the country and projection view the atlas also embeds.
func (s *server) handleWorld(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view, err := s.buildWorldData(r.Context())
	if err != nil {
		s.deps.Logger.Error("world snapshot failed",
			"event", "world_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		s.renderError(w, r, http.StatusServiceUnavailable,
			"The world view could not be read. The server log has the details for this request.")
		return
	}
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "world.html", view)
}

// formatCountryScore keeps IODA's unbounded magnitude legible on a small tile.
// The raw value is not a percentage, so it is shown with a magnitude suffix
// beside the normalised relative level rather than as a fake 0-1 fraction.
func formatCountryScore(v float64) string {
	switch {
	case v >= 1e9:
		return fmt.Sprintf("%.1fB", v/1e9)
	case v >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.1fK", v/1e3)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

// worstStateFromClass reverses the CSS class a country tile carries. It keeps
// the ordering logic in one place instead of storing a second enum on the view.
func worstStateFromClass(class string) board.State {
	for _, st := range []board.State{
		board.StateDown, board.StateDegraded, board.StateBlocked,
		board.StateUnknown, board.StateConfigError, board.StateUnmeasurable,
		board.StateUpReachability, board.StateUp,
	} {
		if st.CSSClass() == class {
			return st
		}
	}
	return board.StateUnknown
}

// --- hubs ------------------------------------------------------------------

// hubsView is the US hub treemap. City and state come from the target name
// convention "<City>, <ST> hub — <site>" on sector "us/hub". It deliberately
// uses no schema field, so the stored schema stays at version 25.
type hubsView struct {
	Insecure bool
	NoAuth   bool
	Version  string
	CSRF     string
	// Sectors are city blocks; each block's Tiles are the individual public
	// endpoints in that city. The geometry and hover data reuse /map.
	Sectors []*mapSector
	Tiles   []*mapTile
	// ProblemSectors and HealthySectors are the same city blocks split by
	// whether any endpoint is not up. The atlas keeps problems expanded and
	// folds the healthy tail behind one phone-only disclosure; /hubs continues
	// to use Sectors so its approved layout does not change.
	ProblemSectors []*mapSector
	HealthySectors []*mapSector
	// USPoints are the same city aggregates placed on the Albers projection.
	// MapUnmapped counts hub labels with no published city-centre anchor.
	USPoints    []hubUSPoint
	MapUnmapped int
	Other       int
	Note        string
	// endpoints is the flattened city-then-endpoint order the CSV export
	// writes. It is filled from the same sorted blocks as the treemap so the
	// page and the file cannot disagree.
	endpoints []hubEndpointRow
}

// parseHubName reads the naming convention without a schema change. The state
// must be a two-letter uppercase code, so a malformed name is reported rather
// than silently grouped under a guessed city.
func parseHubName(name string) (city, state, site string, ok bool) {
	comma := strings.Index(name, ", ")
	if comma <= 0 {
		return "", "", "", false
	}
	rest := name[comma+2:]
	marker := " hub — "
	idx := strings.Index(rest, marker)
	if idx != 2 {
		return "", "", "", false
	}
	state = rest[:idx]
	for _, r := range state {
		if r < 'A' || r > 'Z' {
			return "", "", "", false
		}
	}
	city, site = name[:comma], rest[idx+len(marker):]
	if city == "" || site == "" {
		return "", "", "", false
	}
	return city, state, site, true
}

// hubAnchorID is the stable fragment id shared by the projection marker and the
// city block in the treemap, so clicking a map marker scrolls to its aggregate.
func hubAnchorID(cityState string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(cityState) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// hubCityScore is the state a city marker may claim. A bot challenge, an
// unmeasurable path, and a target that has never been up stay on their own
// tiles: none of them is a city outage, so they do not paint the marker while
// another endpoint can be judged (ROADMAP §7, issue #115).
type hubCityScore struct {
	Worst board.State
	// Label overrides Worst.Text when the only evidence is a bot challenge.
	// The stored state stays blocked; the city should not read as a bare block.
	Label string
	Note  string
}

func (s hubCityScore) text() string {
	if s.Label != "" {
		return s.Label
	}
	return s.Worst.Text()
}

// hubScoreExcluded reports an endpoint that must not set the city colour.
// A plain BLOCKED result (a filter that is not a bot challenge) still counts:
// that is a measurement of the endpoint, not a wall the monitor cannot see.
func hubScoreExcluded(t board.Target) bool {
	if t.Measurability == "unmeasurable" || t.State == board.StateUnmeasurable {
		return true
	}
	if t.State == board.StateBlocked && (isBotChallenge(t.Detail) || isBotChallenge(t.ErrorClass)) {
		return true
	}
	return neverUp(t)
}

func scoreHubCity(targets []board.Target) hubCityScore {
	if len(targets) == 0 {
		return hubCityScore{Worst: board.StateUnknown}
	}
	raw := targets[0].State
	var scored board.State
	have := false
	excluded := 0
	for _, t := range targets {
		if board.SeverityRank(t.State) < board.SeverityRank(raw) {
			raw = t.State
		}
		if hubScoreExcluded(t) {
			excluded++
			continue
		}
		if !have || board.SeverityRank(t.State) < board.SeverityRank(scored) {
			scored = t.State
			have = true
		}
	}
	if !have {
		label := ""
		if raw == board.StateBlocked {
			for _, t := range targets {
				if t.State == board.StateBlocked && (isBotChallenge(t.Detail) || isBotChallenge(t.ErrorClass)) {
					label = "Bot challenge"
					break
				}
			}
		}
		return hubCityScore{
			Worst: raw,
			Label: label,
			Note:  "every endpoint is a bot challenge, unmeasurable, or has never been up, so that state is the city score",
		}
	}
	if excluded > 0 && board.SeverityRank(scored) > board.SeverityRank(raw) {
		noun := "endpoints"
		if excluded == 1 {
			noun = "endpoint"
		}
		return hubCityScore{
			Worst: scored,
			Note: fmt.Sprintf("%d %s left out of the city score: a bot challenge, an unmeasurable path, or a never-up target is not a city outage",
				excluded, noun),
		}
	}
	return hubCityScore{Worst: scored}
}

// hubMapTile turns one hub endpoint into the same tile contract the health map
// uses: severity and duration set its area/colour, while the hover fields keep
// the site identity, endpoint, raw signal, and classifier explanation.
func hubMapTile(t board.Target, cityState, site, title string, now time.Time) *mapTile {
	d := targetStateDuration(t, now)
	stateLabel := tileStateLabelFor(t)
	detail := tileDetail(t)
	why := tileWhy(t)
	tile := &mapTile{
		Label: site, Ticker: compactLabel(site), Target: t.ID, Icon: tileIcon(t),
		State: string(t.State), Group: cityState, Color: tileStateColor(t.State),
		Detail: detail, Duration: humanDuration(d), DurationS: d.Seconds(),
		DurationLead: durationLead(t.State),
		Reason:       tilePlainReason(t), StateCls: t.State.CSSClass(), Flag: displayFlag(t),
		Kind: tileEntity(t), Endpoint: targetEndpoint(t), Why: why,
		StateLabel: stateLabel, Tip: title,
		Weight: tileWeight(t.State, d),
	}
	switch t.State {
	case board.StateUp, board.StateUpReachability:
		tile.Up = 1
	case board.StateDown:
		tile.Down = 1
	default:
		// Degraded, blocked, and no-data states are neither up nor a confirmed
		// outage for the block counters; their colour and area still reflect them.
	}
	return tile
}

// handleHubs groups the configured us/hub targets by city and state. It lays
// them out as a treemap: one block per city, one box per public endpoint. Bad
// endpoints are large, come first in the DOM, and keep their own hover detail.
// Unplaced hub targets are counted in a note, never folded into a guessed
// location.
// buildHubsData assembles the US hub projection and city treemap from the
// naming convention, with no new schema column. The atlas shares this view.
func (s *server) buildHubsData(ctx context.Context) (hubsView, error) {
	targets, err := s.deps.Source.Snapshot(ctx)
	if err != nil {
		return hubsView{}, err
	}

	byHub := make(map[string][]int)
	other := 0
	for i, t := range targets {
		if t.Sector != "us/hub" {
			continue
		}
		city, state, _, ok := parseHubName(t.Name)
		if !ok {
			other++
			continue
		}
		byHub[city+", "+state] = append(byHub[city+", "+state], i)
	}

	now := time.Now()
	view := hubsView{Version: s.deps.Version, Other: other}
	rowsByCity := make(map[string][]hubEndpointRow, len(byHub))

	for _, members := range byHub {
		city, state, _, _ := parseHubName(targets[members[0]].Name)
		cityState := city + ", " + state
		cityTargets := make([]board.Target, 0, len(members))
		for _, i := range members {
			cityTargets = append(cityTargets, targets[i])
		}
		score := scoreHubCity(cityTargets)
		worst := score.Worst
		sec := &mapSector{
			Label: cityState, City: city, State: state,
			Anchor: hubAnchorID(cityState),
			Count:  len(members), Color: tileStateColor(worst),
			Order: board.SeverityRank(worst),
			Worst: score.text(), WorstCls: worst.CSSClass(), Glyph: worst.Glyph(),
			ScoreNote: score.Note,
			StateFlag: stateFlag(state),
			// The board's sector grouping is the closest existing drill-down:
			// there is no city column in schema 25, so no fake filter is added.
			Href: "/?group=sector",
		}

		// Sort indexes, not a second copy of the target structs.
		sites := append([]int(nil), members...)
		sort.SliceStable(sites, func(i, j int) bool {
			ti, tj := targets[sites[i]], targets[sites[j]]
			ri, rj := board.SeverityRank(ti.State), board.SeverityRank(tj.State)
			if ri != rj {
				return ri < rj
			}
			return ti.Name < tj.Name
		})
		rows := make([]hubEndpointRow, 0, len(sites))
		for _, i := range sites {
			t := targets[i]
			_, _, site, ok := parseHubName(t.Name)
			if !ok {
				site = t.Name
			}
			reason := t.ErrorClass
			if reason == "" {
				reason = t.Stage
			}
			title := site + " — " + t.State.Text()
			if reason != "" {
				title += " — " + reason
			}
			tile := hubMapTile(t, cityState, site, title, now)
			sec.Area += float64(tile.Weight)
			sec.Tiles = append(sec.Tiles, tile)
			sec.Up += tile.Up
			sec.Down += tile.Down
			rows = append(rows, hubEndpointRow{
				City: city, State: state, Site: site, ID: t.ID, Host: t.Host,
				StateLabel: tile.StateLabel, Stage: t.Stage, ErrorClass: t.ErrorClass,
			})
		}
		rowsByCity[cityState] = rows
		// The projection is the same city aggregate in a geographic frame.
		// Only labels with a published approximate city-centre anchor are
		// placed; the rest are counted and reported rather than guessed.
		if anchor, ok := hubUSProjection[cityState]; ok {
			title := fmt.Sprintf("%s — %d endpoint(s), worst %s", cityState, len(members), score.text())
			if score.Note != "" {
				title += "; " + score.Note
			}
			title += "; approximate city centre, endpoint hosting location is not measured"
			view.USPoints = append(view.USPoints, hubUSPoint{
				Label: cityState, City: city, State: state,
				X: anchor[0], Y: anchor[1],
				WorstCls: worst.CSSClass(), Worst: score.text(), Glyph: worst.Glyph(),
				Count: len(members), Order: board.SeverityRank(worst),
				Href:  "#hub-" + hubAnchorID(cityState),
				Title: title,
			})
		} else {
			view.MapUnmapped++
		}

		view.Sectors = append(view.Sectors, sec)
	}

	// Match the map marker order to the treemap: worst aggregate first.
	sort.SliceStable(view.USPoints, func(i, j int) bool {
		a, b := view.USPoints[i], view.USPoints[j]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.Label < b.Label
	})

	// Keep the DOM/tab order in step with the picture: the unhealthiest city
	// block is packed first, and its worst endpoint is the first link in it.
	sort.SliceStable(view.Sectors, func(i, j int) bool {
		a, b := view.Sectors[i], view.Sectors[j]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		if a.Area != b.Area {
			return a.Area > b.Area
		}
		return a.Label < b.Label
	})
	layoutMap(view.Sectors)
	for _, sec := range view.Sectors {
		view.Tiles = append(view.Tiles, sec.Tiles...)
		view.endpoints = append(view.endpoints, rowsByCity[sec.Label]...)
		// The phone atlas keeps problem cities expanded and folds the healthy
		// tail behind one disclosure. /hubs keeps reading Sectors, so its
		// approved layout and ordering do not change.
		if hubSectorHasProblem(sec) {
			view.ProblemSectors = append(view.ProblemSectors, sec)
		} else {
			view.HealthySectors = append(view.HealthySectors, sec)
		}
	}

	switch {
	case len(view.Sectors) == 0 && other == 0:
		view.Note = "No us/hub targets are configured."
	case other > 0:
		view.Note = fmt.Sprintf("%d us/hub target(s) do not follow the city/state name convention and are not placed.", other)
	}

	return view, nil
}

// hubSectorHasProblem reports whether any endpoint in the city is not up. A
// blocked, unmeasurable, never-up, degraded, or down endpoint all count: the
// phone view keeps those cities expanded so a problem is never folded away.
func hubSectorHasProblem(sec *mapSector) bool {
	for _, tile := range sec.Tiles {
		if tile.State != string(board.StateUp) && tile.State != string(board.StateUpReachability) {
			return true
		}
	}
	return false
}

// handleHubs renders the hub view shared with the atlas.
func (s *server) handleHubs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view, err := s.buildHubsData(r.Context())
	if err != nil {
		s.deps.Logger.Error("hubs snapshot failed",
			"event", "hubs_failed", "component", "http",
			"request_id", requestIDFrom(r), "error", err)
		s.renderError(w, r, http.StatusServiceUnavailable,
			"The hub view could not be read. The server log has the details for this request.")
		return
	}
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "hubs.html", view)
}

// --- corridors -------------------------------------------------------------

// corridorsView is the corridor table (DESIGN.md §9/§10.4). It shows the newest
// sample and the open step change, not a sparkline: the detection rule is the
// product, and a sparkline without a baseline would invite the wrong question.
type corridorsView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure   bool
	NoAuth     bool
	Version    string
	CSRF       string
	Rows       []corridorRow
	Note       string
	SeriesNote string
	// MapPoints and MapLines place only the configured operator labels on the
	// shared equirectangular projection. They add no measured location and no
	// claim about the physical path between endpoints.
	MapPoints   []corridorMapPoint
	MapLines    []corridorMapLine
	MapUnmapped int
	// readErr records the first corridor read failure so the CSV export can
	// answer 503 while the page keeps its stated note and any current sample.
	readErr error
}

// corridorMapPoint is one label anchor shared by one or more corridors.
type corridorMapPoint struct {
	Code     string
	X        string
	Y        string
	StateCls string
	Glyph    string
	Count    int
	Title    string
}

// corridorMapLine is the visual link between two label anchors. Segments are
// split at the antimeridian so a Pacific pair does not draw across the Atlantic.
type corridorMapLine struct {
	ID       string
	StateCls string
	Title    string
	Segments []corridorSegment
}

type corridorPointAggregate struct {
	state board.State
	count int
}

type corridorRow struct {
	ID string
	// From and To are the configured operator labels. They stay on the view
	// so the projection never has to parse the human-readable Name back apart.
	From string
	To   string
	// Name is the readable operator label pair; ID stays visible underneath.
	Name string
	// Path is the configured endpoint pair when config supplies it, otherwise
	// the label pair. Hover text names both anchors in full.
	Path      string
	IDTitle   string
	PathTitle string
	// Vantage is the effective sampler ("Direct from monitor" or "Tor exit US")
	// and VantageTitle carries the series key for hover text.
	Vantage      string
	VantageTitle string
	RTT          string
	Baseline     string
	Spark        string
	// Band marks each spark bucket against the six-hour baseline: · inside,
	// ▲ above, ▼ below (DESIGN.md §10.4).
	Band      string
	Loss      string
	LossBar   string
	SampledAt string
	State     string
	StateCls  string
	Kind      string
	Detail    string
	Since     string
	// Trace is the one walk captured when the event opened, if any.
	Trace string
}

// corridorDisplay turns a configured corridor into a readable name, the real
// anchor pair, and two hover explanations. Endpoint order is near then far: the
// first sits in the From city and the second in the To city. Without endpoints
// the page falls back to the labels instead of guessing a host.
func corridorDisplay(id, from, to string, endpoints []string) (name, path, idTitle, pathTitle string) {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	labels := from + " → " + to
	if from == "" || to == "" {
		labels = "configured path"
	}
	name = labels
	path = labels

	if len(endpoints) == 0 {
		idTitle = fmt.Sprintf("Configured corridor id %s. Path labels: %s. Endpoint hosts are not available on this instance.", id, labels)
		pathTitle = fmt.Sprintf("Configured path labels: %s. Endpoint hosts are the measurement.", labels)
		return name, path, idTitle, pathTitle
	}

	hosts := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		hosts = append(hosts, corridorEndpointLabel(endpoint))
	}
	path = strings.Join(hosts, " → ")
	idTitle = fmt.Sprintf("Configured corridor id %s. Path labels: %s. Endpoints: %s.", id, labels, strings.Join(endpoints, " and "))
	order := "near"
	if len(endpoints) > 1 {
		order = fmt.Sprintf("near %s, far %s", endpoints[0], endpoints[1])
	}
	pathTitle = fmt.Sprintf("Configured endpoints (%s). Endpoint order is meaningful: the first is the near anchor in the From city and the second is the far anchor in the To city.", order)
	return name, path, idTitle, pathTitle
}

// corridorEndpointLabel drops the :443 suffix and the RIPE Atlas anchor
// suffix so the path column reads as a host pair. The full host:port string
// stays in hover text.
func corridorEndpointLabel(endpoint string) string {
	host := corridorEndpointHost(endpoint)
	host = strings.TrimSuffix(host, ".anchors.atlas.ripe.net")
	return host
}

// corridorEndpointHost drops the :443 suffix from a configured endpoint so the
// path column reads as a host pair. The full host:port string stays in hover
// text. Unknown shapes are shown as configured.
func corridorEndpointHost(endpoint string) string {
	if i := strings.LastIndex(endpoint, ":"); i > 0 {
		return endpoint[:i]
	}
	return endpoint
}

// corridorProjectionPoint parses a stored percentage anchor. A bad constant is
// skipped rather than rendered as a misleading marker at 0,0.
func corridorProjectionPoint(code string) ([2]float64, bool) {
	stored, ok := corridorProjection[strings.ToUpper(strings.TrimSpace(code))]
	if !ok || len(stored) != 2 {
		return [2]float64{}, false
	}
	x, errX := strconv.ParseFloat(stored[0], 64)
	y, errY := strconv.ParseFloat(stored[1], 64)
	if errX != nil || errY != nil {
		return [2]float64{}, false
	}
	return [2]float64{x, y}, true
}

// buildCorridorMap derives the projection entirely from the rows already on
// the page. It invents no geography and no route: a code must exist in the
// public city-centre anchor table, and a line is drawn only when both of its
// labels are known.
func buildCorridorMap(view *corridorsView, endpoints map[string][]string) {
	points := make(map[string]*corridorPointAggregate)
	for _, row := range view.Rows {
		state := worstStateFromClass(row.StateCls)
		from, fromOK := corridorProjectionPoint(row.From)
		to, toOK := corridorProjectionPoint(row.To)

		for _, code := range []string{row.From, row.To} {
			if _, ok := corridorProjection[strings.ToUpper(strings.TrimSpace(code))]; !ok {
				view.MapUnmapped++
				continue
			}
			code = strings.ToUpper(strings.TrimSpace(code))
			agg := points[code]
			if agg == nil {
				agg = &corridorPointAggregate{state: state}
				points[code] = agg
			}
			agg.count++
			if board.SeverityRank(state) < board.SeverityRank(agg.state) {
				agg.state = state
			}
		}

		if !fromOK || !toOK {
			continue
		}
		detail := "Endpoint hosts are not available on this instance."
		if configured := endpoints[row.ID]; len(configured) > 0 {
			detail = "Configured endpoints: " + strings.Join(configured, " → ") + "."
		}
		view.MapLines = append(view.MapLines, corridorMapLine{
			ID: row.ID, StateCls: row.StateCls,
			Segments: corridorLineSegments(from, to),
			Title: fmt.Sprintf("Corridor %s: %s → %s, %s. %s Operator labels are approximate city-centre anchors, not measured locations; this straight line is not the physical or undersea-cable path.",
				row.ID, row.From, row.To, row.State, detail),
		})
	}

	for code, agg := range points {
		pos, ok := corridorProjectionPoint(code)
		if !ok {
			continue
		}
		view.MapPoints = append(view.MapPoints, corridorMapPoint{
			Code: code,
			X:    fmt.Sprintf("%.2f", pos[0]), Y: fmt.Sprintf("%.2f", pos[1]),
			StateCls: agg.state.CSSClass(), Glyph: agg.state.Glyph(),
			Count: agg.count,
			Title: fmt.Sprintf("%s — used by %d corridor label occurrence(s), worst state %s. Approximate city-centre coordinate; endpoint hosting location is not measured.",
				code, agg.count, agg.state.Text()),
		})
	}
	sort.SliceStable(view.MapPoints, func(i, j int) bool {
		ri, rj := board.SeverityRank(worstStateFromClass(view.MapPoints[i].StateCls)),
			board.SeverityRank(worstStateFromClass(view.MapPoints[j].StateCls))
		if ri != rj {
			return ri < rj
		}
		return view.MapPoints[i].Code < view.MapPoints[j].Code
	})
}

// buildCorridorsData assembles the corridor table and its shared projection.
// The atlas uses the same rows so its overlay cannot disagree with the table.
func (s *server) buildCorridorsData(ctx context.Context) (corridorsView, error) {
	view := corridorsView{Version: s.deps.Version}

	var plans map[string]corridor.Plan
	if s.deps.CorridorPlans != nil {
		plans = s.deps.CorridorPlans.CorridorPlans(ctx)
	}

	vantageFor := func(id string) (string, string) {
		plan, ok := plans[id]
		if !ok || plan.Vantage == "" {
			return "Direct from monitor", "Vantage direct; series key unavailable."
		}
		if plan.Vantage == "direct" {
			return "Direct from monitor", "Vantage direct. Series " + plan.Series + "."
		}
		cc := strings.TrimPrefix(plan.Vantage, "tor:")
		return "Tor exit " + cc, "Vantage " + plan.Vantage + ". Series " + plan.Series + "."
	}

	var endpoints map[string][]string
	if s.deps.CorridorEndpoints != nil {
		endpoints = s.deps.CorridorEndpoints.CorridorEndpoints(ctx)
	}
	if plans != nil {
		if endpoints == nil {
			endpoints = make(map[string][]string, len(plans))
		}
		for id, plan := range plans {
			if len(plan.Endpoints) > 0 {
				endpoints[id] = append([]string(nil), plan.Endpoints...)
			}
		}
	}

	if s.deps.Corridors == nil {
		view.Note = "Corridors are not configured on this instance."
	} else {
		var statuses []store.CorridorStatus
		var err error
		if plans != nil {
			statuses, err = s.deps.Corridors.CorridorStatus(ctx, corridorSeriesMap(plans))
		} else {
			statuses, err = s.deps.Corridors.CorridorStatus(ctx)
		}
		switch {
		case err != nil:
			s.deps.Logger.Warn("corridor page failed",
				"event", "corridor_page_failed", "component", "http", "error", err)
			view.Note = "Corridors are temporarily unavailable."
			view.readErr = err
		case len(statuses) == 0:
			view.Note = "No corridors are configured. Add a `corridors:` section to the target file."
		default:
			var series map[string][]store.CorridorSample
			var seriesErr error
			seriesAvailable := true
			if plans != nil {
				series, seriesErr = s.deps.Corridors.CorridorSeries(
					ctx, time.Now().UTC().Add(-24*time.Hour), corridorSeriesMap(plans))
			} else {
				series, seriesErr = s.deps.Corridors.CorridorSeries(
					ctx, time.Now().UTC().Add(-24*time.Hour))
			}
			if seriesErr != nil {
				s.deps.Logger.Warn("corridor series failed",
					"event", "corridor_series_failed", "component", "http", "error", seriesErr)
				view.SeriesNote = "24-hour shapes are temporarily unavailable."
				view.readErr = seriesErr
				series = nil
				seriesAvailable = false
			}

			for _, status := range statuses {
				samples := series[status.Corridor.ID]
				spark, band := corridorShape(samples)
				name, path, idTitle, pathTitle := corridorDisplay(
					status.Corridor.ID, status.Corridor.From, status.Corridor.To,
					endpoints[status.Corridor.ID])
				vantage, vantageTitle := vantageFor(status.Corridor.ID)
				if status.Latest != nil && status.Latest.Vantage != "" {
					vantage, vantageTitle = corridorVantageLabel(status.Latest.Vantage, status.Latest.Series)
				}
				row := corridorRow{
					ID:   status.Corridor.ID,
					From: status.Corridor.From, To: status.Corridor.To,
					Name: name, Path: path,
					IDTitle: idTitle, PathTitle: pathTitle,
					Vantage: vantage, VantageTitle: vantageTitle,
					State: "waiting for a sample", StateCls: "state-unknown",
					RTT: "-", Baseline: baselineOf(samples), Spark: spark, Band: band,
					Loss: "-", LossBar: lossBarOf(0),
				}
				if status.Latest != nil {
					row.SampledAt = status.Latest.TS.UTC().Format("2006-01-02 15:04")
					row.RTT = fmt.Sprintf("%.0f ms", status.Latest.RTTMS)
					row.Loss = fmt.Sprintf("%.0f%%", status.Latest.Loss)
					row.LossBar = lossBarOf(status.Latest.Loss)
					if status.Latest.OK {
						row.State = "normal"
						row.StateCls = "state-up"
					} else {
						row.State = "no reply"
						row.StateCls = "state-down"
					}
					if seriesAvailable && len(samples) < corridorBaselineMinSamples {
						row.State = "collecting baseline"
						row.StateCls = "state-unknown"
					}
				}
				if status.Open != nil {
					row.State = "step change"
					row.StateCls = "state-down"
					row.Kind = status.Open.Kind
					row.Detail = status.Open.Detail
					row.Trace = status.Open.Trace
					row.Since = status.Open.StartedAt.UTC().Format("2006-01-02 15:04")
				}
				view.Rows = append(view.Rows, row)
			}
		}
	}

	buildCorridorMap(&view, endpoints)

	return view, nil
}

// corridorSeriesMap reduces resolved plans to the series key each corridor's
// history must match.
func corridorSeriesMap(plans map[string]corridor.Plan) map[string]string {
	out := make(map[string]string, len(plans))
	for id, plan := range plans {
		out[id] = plan.Series
	}
	return out
}

// corridorVantageLabel turns a stored vantage into the UI's plain wording.
func corridorVantageLabel(vantage, series string) (string, string) {
	if vantage == "" || vantage == "direct" {
		return "Direct from monitor", "Vantage direct. Series " + series + "."
	}
	return "Tor exit " + strings.TrimPrefix(vantage, "tor:"), "Vantage " + vantage + ". Series " + series + "."
}

// handleCorridors renders the corridor view shared with the atlas.
func (s *server) handleCorridors(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view, err := s.buildCorridorsData(r.Context())
	if err != nil {
		// The builder currently records provider failures as notes; keep the
		// page renderable and log here only if a hard failure is introduced.
		s.deps.Logger.Warn("corridor page failed",
			"event", "corridor_page_failed", "component", "http", "error", err)
	}
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "corridors.html", view)
}

// diagnosticsView is the in-app logging inspection page (LOGGING.md §9). The
// release image has no shell, so this is the only way to see the ring, the
// backpressure counters, and the debug scopes that are still on.
type diagnosticsView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure    bool
	NoAuth      bool
	Version     string
	CSRF        string
	Note        string
	Stats       []metaRow
	Scopes      []diagnosticsScope
	Records     []diagnosticsRecord
	RecordsNote string
}

type diagnosticsScope struct {
	ID       string
	Selector string
	Level    string
	Expires  string
}

type diagnosticsRecord struct {
	Time    string
	Level   string
	Message string
	Attrs   string
}

// ihiView is the /ihi page: the number, its parts, and what was left out.
type ihiView struct {
	// Insecure marks a plaintext browser connection so the page can say so
	// (NETWORKING.md 7.1, THREAT_MODEL.md T8).
	Insecure bool
	// NoAuth marks an instance running without a token. The page says so on
	// every render: an unauthenticated board is readable and actionable by
	// anyone who can reach it (NETWORKING.md 7.1).
	NoAuth  bool
	Version string
	CSRF    string
	Health  healthView
	Note    string
}

// ihiViewFromHealth wraps an already-computed index for the /ihi page and the
// atlas section, so both surfaces show the same number without recomputing it.
func (s *server) ihiViewFromHealth(health healthView) ihiView {
	view := ihiView{Version: s.deps.Version, Health: health}
	if s.deps.Health == nil {
		view.Note = "The health index is not configured on this instance."
	}
	return view
}

// buildIHIView assembles the index and its component breakdown. The atlas
// shows the same number and the same explicit "not configured" note.
func (s *server) buildIHIView(ctx context.Context) ihiView {
	if s.deps.Health == nil {
		return s.ihiViewFromHealth(healthView{})
	}
	return s.ihiViewFromHealth(toHealthView(s.deps.Health.Build(ctx)))
}

// handleIHI is the page behind the board's index chip. It carries the same
// number plus the weights, timestamps, and dropped components, because
// DESIGN.md §11 says the components are always one click away.
func (s *server) handleIHI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view := s.buildIHIView(r.Context())
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "ihi.html", view)
}

// buildDiagnosticsView assembles the log-ring summary. The atlas shows the
// same counters and states a missing ring rather than drawing empty statistics.
func (s *server) buildDiagnosticsView() diagnosticsView {
	view := diagnosticsView{Version: s.deps.Version}

	if s.deps.Logs == nil {
		view.Note = diagnosticsRingNotConfiguredNote
	} else {
		d := s.deps.Logs.Diagnostics()
		view.Stats = []metaRow{
			{"Log level", d.Level},
			{"Log format", d.Format},
			{"Log file", displayOr(d.File, "console only")},
			{"Ring", fmt.Sprintf("%d of %d records", d.RingRecords, d.RingCapacity)},
			{"Dropped lines", fmt.Sprintf("%d", d.Dropped)},
			{"Write errors", fmt.Sprintf("%d", d.WriteErrors)},
			{"Active debug scopes", fmt.Sprintf("%d", d.Scopes)},
			{"Log streams", fmt.Sprintf("%d", d.Streams)},
		}

		for _, scope := range s.deps.Logs.ActiveScopes() {
			view.Scopes = append(view.Scopes, diagnosticsScope{
				ID:       scope.ID,
				Selector: scopeSelector(scope),
				Level:    scope.Level,
				Expires:  scope.ExpiresAt.UTC().Format("2006-01-02 15:04"),
			})
		}

		records := diagnosticsRingRecords(s.deps.Logs)
		if len(records) == 0 {
			view.RecordsNote = "The ring holds no records at debug or above."
		}
		// Newest first: the line that explains the failure is almost always the
		// last one written.
		for _, rec := range records {
			view.Records = append(view.Records, toDiagnosticsRecord(rec))
		}
	}

	return view
}

func (s *server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view := s.buildDiagnosticsView()
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "diagnostics.html", view)
}

// buildFeedStateRows turns stored feed health into the rows the feeds page and
// the status CSV both render. Staleness is computed on read; a feed that has
// never succeeded is stale, a stale feed hides a later error label, and a fresh
// last error is labelled error rather than ok.
func buildFeedStateRows(states []store.FeedState, now time.Time) []feedStateView {
	const staleAfter = 30 * time.Minute
	rows := make([]feedStateView, 0, len(states))
	for _, st := range states {
		row := feedStateView{Feed: st.Feed, LastErr: st.LastErr, ConsecutiveFailures: st.ConsecutiveFailures}
		if !st.LastOKAt.IsZero() {
			row.LastOKAt = st.LastOKAt.UTC().Format(time.RFC3339)
			row.Stale = now.Sub(st.LastOKAt) > staleAfter
		} else {
			row.Stale = true
		}
		if !st.NextPollAt.IsZero() {
			row.NextPollAt = st.NextPollAt.UTC().Format(time.RFC3339)
		}
		switch {
		case row.Stale:
			row.Status = "stale"
		case row.LastErr != "":
			row.Status = "error"
		default:
			row.Status = "ok"
		}
		rows = append(rows, row)
	}
	return rows
}

// buildFeedsData assembles feed state and bounded recent events. The atlas
// asks for a shorter event list than /feeds but reads the same provider.
func (s *server) buildFeedsData(ctx context.Context, limit int) (feedsView, error) {
	var states []store.FeedState
	var events []store.ExternalEvent
	if s.deps.Feeds != nil {
		got, err := s.deps.Feeds.FeedStates(ctx)
		if err != nil {
			return feedsView{}, fmt.Errorf("%w: %w", errFeedStatesFailed, err)
		}
		states = got

		ev, err := s.deps.Feeds.ExternalEvents(ctx, limit)
		if err != nil {
			return feedsView{}, fmt.Errorf("%w: %w", errFeedEventsFailed, err)
		}
		events = ev
	}

	rows := buildFeedStateRows(states, time.Now().UTC())

	eventRows := make([]feedEventView, 0, len(events))
	for _, e := range events {
		row := feedEventView{
			Feed: e.Feed, Evidence: feedEvidenceLabel(e.Feed),
			ExternalID: e.ExternalID, Kind: e.Kind,
			Severity: e.Severity, Country: e.Country, ASN: e.ASN,
			StartedAt:  e.StartedAt.UTC().Format(time.RFC3339),
			ObservedAt: e.ObservedAt.UTC().Format(time.RFC3339),
		}
		if !e.EndedAt.IsZero() {
			row.EndedAt = e.EndedAt.UTC().Format(time.RFC3339)
		}
		eventRows = append(eventRows, row)
	}

	return feedsView{Version: s.deps.Version, Feeds: rows, Events: eventRows}, nil
}

// handleFeeds renders the feed view shared with the atlas.
func (s *server) handleFeeds(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	limit, err := parseFeedsLimit(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	view, err := s.buildFeedsData(r.Context(), limit)
	if err != nil {
		switch {
		case errors.Is(err, errFeedStatesFailed):
			s.deps.Logger.Error("feed states failed", "event", "feed_states_failed", "component", "http", "error", err)
		case errors.Is(err, errFeedEventsFailed):
			s.deps.Logger.Error("external events failed", "event", "feed_events_failed", "component", "http", "error", err)
		default:
			s.deps.Logger.Error("feed page failed", "event", "feed_page_failed", "component", "http", "error", err)
		}
		http.Error(w, "feeds unavailable", http.StatusServiceUnavailable)
		return
	}
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tmpl.ExecuteTemplate(w, "feeds.html", view)
}

// buildMapData assembles the health treemap. /map and the atlas hero use the
// same clusters, weights, and hover explanations.
func (s *server) buildMapData(ctx context.Context, by string) (mapView, error) {
	switch by {
	case "health", "sector", "country", "asn":
	default:
		by = "health"
	}

	targets, err := s.deps.Source.Snapshot(ctx)
	if err != nil {
		return mapView{}, err
	}

	now := time.Now()
	groups := map[string]*mapSector{}
	var order []string
	health := &healthSummary{}
	var attention []*mapTile
	for _, t := range targets {
		d := targetStateDuration(t, now)

		key := ""
		switch by {
		case "health":
			key = healthClusterKey(t.State, d)
		case "country":
			key = t.Country
		case "asn":
			if t.ASName != "" {
				key = t.ASName
			} else if t.ASN != 0 {
				key = fmt.Sprintf("AS%d", t.ASN)
			}
		default:
			key = t.Sector
		}
		if key == "" {
			key = "unknown"
		}

		sec, ok := groups[key]
		if !ok {
			label := key
			if def, found := healthClusterByKey[key]; by == "health" && found {
				label = def.Label
			}
			sec = &mapSector{Label: label}
			groups[key] = sec
			order = append(order, key)
		}

		weight := tileWeight(t.State, d)
		dur := humanDuration(d)
		detail := tileDetail(t)
		kind := tileEntity(t)
		why := tileWhy(t)
		stateLabel := tileStateLabelFor(t)
		endpoint := targetEndpoint(t)
		tile := &mapTile{
			Label: t.Name, Ticker: compactLabel(t.Name), Target: t.ID, Icon: tileIcon(t),
			State: string(t.State), Group: sec.Label, Color: tileStateColor(t.State),
			Detail: detail, Duration: dur, DurationS: d.Seconds(),
			DurationLead: durationLead(t.State),
			Reason:       tilePlainReason(t), StateCls: t.State.CSSClass(), Flag: displayFlag(t),
			Kind: kind, Endpoint: endpoint, Why: why, StateLabel: stateLabel,
			Tip:    mapTip(t.Name, kind, stateLabel, detail, dur, why),
			Weight: weight,
		}
		switch t.State {
		case board.StateUp, board.StateUpReachability:
			tile.Up = 1
			health.Healthy++
		case board.StateDown:
			tile.Down = 1
			health.Down++
			if d > health.LongestDown {
				health.LongestDown = d
			}
		case board.StateBlocked:
			health.Blocked++
		case board.StateDegraded, board.StateConfigError:
			health.Impaired++
		default:
			health.NoData++
		}
		// Everything that is not healthy is a candidate for the front panel.
		if tile.Up == 0 {
			attention = append(attention, tile)
		}
		sec.Count++
		sec.Area += float64(weight)
		sec.Tiles = append(sec.Tiles, tile)
	}

	health.Total = len(targets)
	if health.Total > 0 {
		health.HealthyPct = int(math.Round(float64(health.Healthy) / float64(health.Total) * 100))
	}
	health.Longest = humanDuration(health.LongestDown)
	sort.Slice(attention, func(i, j int) bool {
		if attention[i].Weight != attention[j].Weight {
			return attention[i].Weight > attention[j].Weight
		}
		if attention[i].DurationS != attention[j].DurationS {
			return attention[i].DurationS > attention[j].DurationS
		}
		return attention[i].Label < attention[j].Label
	})
	if len(attention) > healthTopN {
		attention = attention[:healthTopN]
	}
	health.Top = attention

	// Give each cluster its colour and, in health mode, its urgency order.
	sectors := make([]*mapSector, 0, len(order))
	for _, key := range order {
		sec := groups[key]
		up, down := 0, 0
		for _, tl := range sec.Tiles {
			up += tl.Up
			down += tl.Down
		}
		sec.Up, sec.Down = up, down
		if by == "health" {
			if def, found := healthClusterByKey[key]; found {
				sec.Order, sec.Color = def.Order, def.Color
			}
		} else {
			score := 0.0
			if sec.Count > 0 {
				score = (float64(up) - float64(down)) / float64(sec.Count)
			}
			sec.Color = healthColor(score, sec.Count)
		}
		sectors = append(sectors, sec)
	}
	// layoutSectors packs urgent clusters at the top-left, but the template
	// ranges over this slice. Sort it too so the DOM/tab order agrees with the
	// picture: a keyboard user reaches the outage before the healthy majority.
	sort.SliceStable(sectors, func(i, j int) bool {
		if sectors[i].Order != sectors[j].Order {
			return sectors[i].Order < sectors[j].Order
		}
		return sectors[i].Area > sectors[j].Area
	})
	layoutMap(sectors)

	// A flat view is kept for callers/tests that just want the whole tile set.
	var flat []*mapTile
	for _, sec := range sectors {
		flat = append(flat, sec.Tiles...)
	}

	return mapView{
		Version: s.deps.Version,
		By:      by,
		Tiles:   flat,
		Sectors: sectors,
		Health:  health,
	}, nil
}

// handleMap renders the same treemap the atlas embeds.
func (s *server) handleMap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view, err := s.buildMapData(r.Context(), r.URL.Query().Get("by"))
	if err != nil {
		s.deps.Logger.Error("map snapshot failed", "event", "map_snapshot_failed", "component", "http", "error", err)
		http.Error(w, "map unavailable", http.StatusServiceUnavailable)
		return
	}
	csrf, _ := s.auth.csrfFrom(r)
	view.CSRF = csrf
	view.Insecure = s.insecure(r)
	view.NoAuth = s.auth.disabled()
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	_ = s.tmpl.ExecuteTemplate(w, "map.html", view)
}

const healthTopN = 8

const longOutage = 30 * time.Minute

// healthClusterDef is one band of the health-clustered map. Lower Order is
// packed first so a reader sees the worst news before the healthy majority.
type healthClusterDef struct {
	Label string
	Color string
	Order int
}

var healthClusterByKey = map[string]healthClusterDef{
	"outages-long":   {Label: "Long-running outages", Color: "#8f1d1d", Order: 0},
	"outages-recent": {Label: "Recent outages", Color: "#b12525", Order: 1},
	"blocked":        {Label: "Blocked / filtered", Color: "#c2661a", Order: 2},
	"impaired":       {Label: "Degraded / config errors", Color: "#b1b125", Order: 3},
	"no-data":        {Label: "No data yet", Color: "#7d8590", Order: 4},
	"healthy":        {Label: "Healthy", Color: "#25b125", Order: 5},
}

func healthClusterKey(st board.State, d time.Duration) string {
	switch st {
	case board.StateDown:
		if d >= longOutage {
			return "outages-long"
		}
		return "outages-recent"
	case board.StateBlocked:
		return "blocked"
	case board.StateDegraded, board.StateConfigError:
		return "impaired"
	case board.StateUnknown, board.StateUnmeasurable:
		return "no-data"
	default:
		return "healthy"
	}
}

// tileWeight is the area a target gets on the map. Severity sets the base and
// time spent in a bad state multiplies it, so a long outage is unmistakable
// rather than one tile among hundreds. Capped so one target cannot swallow the
// whole map.
func tileWeight(st board.State, d time.Duration) int {
	if d < 0 {
		d = 0
	}
	base := 8 - board.SeverityRank(st)
	if base < 1 {
		base = 1
	}
	mult := 1.0
	switch st {
	case board.StateDown:
		mult = 1 + d.Minutes()/30 // doubles every half hour
		if mult > 8 {
			mult = 8
		}
	case board.StateDegraded, board.StateBlocked:
		mult = 1 + d.Minutes()/120
		if mult > 3 {
			mult = 3
		}
	default:
		// Healthy, unknown and config-error states keep the base multiplier.
	}
	w := int(float64(base)*mult + 0.5)
	if w < 1 {
		w = 1
	}
	if w > 64 {
		w = 64
	}
	return w
}

func humanDuration(d time.Duration) string {
	if d <= 0 {
		return "—"
	}
	m := int(d.Minutes())
	if m < 1 {
		return "<1m"
	}
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	h := m / 60
	if h < 24 {
		return fmt.Sprintf("%dh %02dm", h, m%60)
	}
	return fmt.Sprintf("%dd %dh", h/24, h%24)
}

// tickerAliases keep multi-word names that would otherwise all read "UNITED"
// recognisable on a small tile. The full expanded name is always in the tooltip
// and in the Worst-right-now panel.
var tickerAliases = map[string]string{
	"United Kingdom":          "UK",
	"United States":           "US",
	"United Arab Emirates":    "UAE",
	"North Korea":             "N.KOREA",
	"South Korea":             "S.KOREA",
	"Congo - Brazzaville":     "CONGO-B",
	"Congo - Kinshasa":        "CONGO-K",
	"Hong Kong SAR China":     "HONG KONG",
	"Macau SAR China":         "MACAU",
	"Palestinian Territories": "PALESTINE",
	"Uzbekistan":              "UZBEK",
	"Kazakhstan":              "KAZAKH",
	"Madagascar":              "MADAGASCAR",
}

// compactLabel makes a short, readable ticker for small tiles. ccTLD names are
// expanded ("NP ccTLD" is stored as "Nepal ccTLD"), so the ticker is built from
// the country name rather than the opaque two-letter code. IDN names carry the
// Unicode form in parentheses ("Egypt (مصر)"); only the English part is used
// here. The full name stays in the tooltip. Domain-like names use their longest
// label ("aarp" from "x.nic.aarp"), which is more recognisable than a letter.
func compactLabel(name string) string {
	s := strings.TrimSpace(name)
	for _, suffix := range []string{" ccTLD", " DNS", " HTTP", " anchor"} {
		s = strings.TrimSuffix(s, suffix)
	}
	if i := strings.Index(s, " ("); i > 0 {
		s = strings.TrimSpace(s[:i])
	}
	if alias, ok := tickerAliases[s]; ok {
		return alias
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return "?"
	}
	// "Root server A", "Root server J"… otherwise all collapse to "ROOT" and
	// four separate outages look like one repeated label.
	if len(fields) >= 3 && strings.EqualFold(fields[0], "root") && strings.EqualFold(fields[1], "server") {
		return "ROOT " + strings.ToUpper(fields[2])
	}
	tok := fields[0]
	if strings.Contains(tok, ".") {
		best := ""
		for _, part := range strings.Split(tok, ".") {
			part = strings.Trim(part, "-_")
			if len(part) > len(best) {
				best = part
			}
		}
		tok = best
	}
	if len(fields) > 1 && utf8.RuneCountInString(tok)+1+utf8.RuneCountInString(fields[1]) <= 10 {
		tok += " " + strings.Trim(fields[1], "&.-")
	}
	tok = strings.ToUpper(strings.Trim(tok, ".-_/& "))
	if utf8.RuneCountInString(tok) > 10 {
		tok = string([]rune(tok)[:10])
	}
	if tok == "" {
		return "?"
	}
	return tok
}

func tileDetail(t board.Target) string {
	if t.ErrorClass != "" {
		return t.ErrorClass
	}
	return string(t.State)
}

// targetStateDuration is the time a target has held its current state. Future
// or unset timestamps are treated as no duration rather than a huge age.
func targetStateDuration(t board.Target, now time.Time) time.Duration {
	if t.Since.IsZero() || t.Since.After(now) {
		return 0
	}
	return now.Sub(t.Since)
}

// targetEndpoint is the compact endpoint line shared by the map and hub hover
// cards. It never invents a host or port; a missing host is shown as unknown.
func targetEndpoint(t board.Target) string {
	endpoint := strings.TrimSpace(t.Host)
	if endpoint != "" && t.Port > 0 {
		endpoint = fmt.Sprintf("%s:%d", endpoint, t.Port)
	}
	if probe := strings.ToUpper(strings.TrimSpace(t.Probe)); probe != "" {
		endpoint = strings.TrimSpace(endpoint + " · " + probe)
	}
	if endpoint == "" {
		return "—"
	}
	return endpoint
}

// mapAspect approximates the treemap's pixel width/height on a desktop. Laying
// out in aspect-correct units keeps boxes near-square instead of stretched into
// slivers where a name cannot fit.
const mapAspect = 2.8

// mapWidthPx / mapHeightPx are conservative estimates of the rendered treemap
// used only to decide which label fits; the layout itself stays percentage-based.
// Gating on estimated pixels rather than on a fraction of the parent block
// avoids showing a full name in a 20px tile just because that tile is 40% of a
// tiny cluster. Under-estimating is deliberate: a colour-only cell with a full
// tooltip is better than an ellipsised name.
const (
	mapWidthPx  = 900.0
	mapHeightPx = 480.0
)

// textWidthPx crudely measures a label at the tile font sizes. Non-Latin
// glyphs are wider, so this errs on the side of the shorter ticker label.
func textWidthPx(s string) float64 {
	w := 0.0
	for _, r := range s {
		switch {
		case r == ' ':
			w += 4
		case r > 127:
			w += 11
		default:
			w += 8
		}
	}
	return w
}

func layoutMap(sectors []*mapSector) {
	layoutW, layoutH := 100.0*mapAspect, 100.0
	layoutSectors(sectors, layoutW, layoutH)
	for _, sec := range sectors {
		// Normalise the cluster back into percentages for the template.
		sec.X, sec.W = sec.X/layoutW*100, sec.W/layoutW*100
		sec.Y, sec.H = sec.Y/layoutH*100, sec.H/layoutH*100
		// A header needs ~22px; only reserve one when the block can spare it.
		sec.ShowHead = sec.W >= 7 && sec.H >= 8

		// Pack tiles in aspect-correct units for this block, then convert to
		// percentages of the block for the template.
		tw, th := sec.W*mapAspect, sec.H
		if tw <= 0 || th <= 0 {
			continue
		}
		layoutTiles(sec.Tiles, 0, 0, tw, th)
		for _, tl := range sec.Tiles {
			tl.X, tl.W = tl.X/tw*100, tl.W/tw*100
			tl.Y, tl.H = tl.Y/th*100, tl.H/th*100
			// Estimate the tile's real pixel box, then show the longest label
			// that fits without ellipsis. A box too small for any text stays a
			// colour-only heat-map cell with the full detail in its tooltip.
			pxW := tl.W / 100 * sec.W / 100 * mapWidthPx
			pxH := tl.H / 100 * sec.H / 100 * mapHeightPx
			tl.ShowFull = pxW >= textWidthPx(tl.Label)+18 && pxH >= 34
			tl.ShowTicker = !tl.ShowFull && pxW >= textWidthPx(tl.Ticker)+16 && pxH >= 18
			tl.ShowSub = tl.ShowFull && pxW >= 80 && pxH >= 52
		}
	}
}

// tileStateColor maps a health state onto the same diverging green→yellow→red
// scale a stock map uses for price change, so colour intensity reads as
// severity: deep green for healthy, amber for degraded/blocked, deep red for
// down, and neutral grey where there is no signal yet. It never invents a
// numeric change — the state vocabulary is the source of truth.
func tileStateColor(st board.State) string {
	switch st {
	case board.StateUp:
		return healthColor(1, 1)
	case board.StateUpReachability:
		return healthColor(0.7, 1)
	case board.StateDegraded:
		return healthColor(0.2, 1)
	case board.StateBlocked:
		return healthColor(-0.45, 1)
	case board.StateConfigError:
		return healthColor(-0.2, 1)
	case board.StateDown:
		return healthColor(-1, 1)
	case board.StateUnknown:
		return "#b1b125"
	default: // unmeasurable and anything without a health signal
		return "#6b7280"
	}
}

func healthColor(score float64, total int) string {
	if total == 0 {
		return "#6b7280"
	}
	if score > 1 {
		score = 1
	}
	if score < -1 {
		score = -1
	}
	hue := 120.0 * (score + 1) / 2.0
	// HSL -> hex, because html/template's CSS sanitizer rejects hsl() in
	// inline style attributes and emits "ZgotmplZ".
	h, s, l := hue, 0.65, 0.42
	c := (1 - math.Abs(2*l-1)) * s
	hp := h / 60.0
	x := c * (1 - math.Abs(math.Mod(hp, 2)-1))
	var r, g, b float64
	switch {
	case hp < 1:
		r, g, b = c, x, 0
	case hp < 2:
		r, g, b = x, c, 0
	case hp < 3:
		r, g, b = 0, c, x
	case hp < 4:
		r, g, b = 0, x, c
	case hp < 5:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	m := l - c/2
	return fmt.Sprintf("#%02x%02x%02x", int((r+m)*255+0.5), int((g+m)*255+0.5), int((b+m)*255+0.5))
}

// scopeSelector renders the selectors a scope names. A scope always names at
// least one; "everything" is not expressible (LOGGING.md §6).
func scopeSelector(scope logging.Scope) string {
	parts := make([]string, 0, 4)
	if scope.Target != "" {
		parts = append(parts, "target="+scope.Target)
	}
	if scope.Vantage != "" {
		parts = append(parts, "vantage="+scope.Vantage)
	}
	if scope.Component != "" {
		parts = append(parts, "component="+scope.Component)
	}
	if scope.ErrorClass != "" {
		parts = append(parts, "error_class="+scope.ErrorClass)
	}
	return strings.Join(parts, ", ")
}

// toDiagnosticsRecord flattens one ring record for display. Attributes are
// sorted so the same line always renders the same way.
func toDiagnosticsRecord(rec logging.Record) diagnosticsRecord {
	return diagnosticsRecord{
		Time:    rec.Time.UTC().Format("15:04:05.000"),
		Level:   rec.LevelName,
		Message: rec.Message,
		Attrs:   formatDiagnosticsAttrs(rec.Attrs),
	}
}

// rollupSpark renders up to 24 hourly buckets as block characters by healthy
// share. An empty bucket is drawn mid-scale rather than as a gap: a missing
// hour is "no probes", not zero availability.
func rollupSpark(points []store.Rollup) string {
	if len(points) < 2 {
		return ""
	}

	shares := make([]float64, 0, len(points))
	for _, p := range points {
		if p.N <= 0 {
			shares = append(shares, 0.5)
			continue
		}
		shares = append(shares, float64(p.Up)/float64(p.N))
	}

	const columns = 24
	if len(shares) > columns {
		buckets := make([]float64, 0, columns)
		size := float64(len(shares)) / columns
		for i := 0; i < columns; i++ {
			start := int(float64(i) * size)
			end := int(float64(i+1) * size)
			if end <= start {
				end = start + 1
			}
			if end > len(shares) {
				end = len(shares)
			}
			sum := 0.0
			for _, v := range shares[start:end] {
				sum += v
			}
			buckets = append(buckets, sum/float64(end-start))
		}
		shares = buckets
	}

	blocks := []rune("▁▂▃▄▅▆▇█")
	var out strings.Builder
	for _, share := range shares {
		index := int(math.Round(share * float64(len(blocks)-1)))
		if index < 0 {
			index = 0
		}
		if index >= len(blocks) {
			index = len(blocks) - 1
		}
		out.WriteRune(blocks[index])
	}
	return out.String()
}

// corridorBaselineWindow is the six-hour window the corridor detection rule
// compares against (DESIGN.md §9).
const corridorBaselineWindow = 6 * time.Hour

// corridorBaselineMinSamples is the sample count below which the page says the
// corridor is still collecting a baseline rather than calling it normal.
const corridorBaselineMinSamples = 8

// sparkColumns is how many buckets a corridor shape may draw.
const sparkColumns = 24

// successfulRTTs keeps the samples that measured something. A failure has no
// RTT, and pretending it had one would bend the shape.
func successfulRTTs(samples []store.CorridorSample) []float64 {
	rtts := make([]float64, 0, len(samples))
	for _, s := range samples {
		if s.OK {
			rtts = append(rtts, s.RTTMS)
		}
	}
	return rtts
}

// downsample averages values into at most columns buckets.
func downsample(values []float64, columns int) []float64 {
	if len(values) <= columns {
		return values
	}
	out := make([]float64, 0, columns)
	size := float64(len(values)) / float64(columns)
	for i := 0; i < columns; i++ {
		start := int(float64(i) * size)
		end := int(float64(i+1) * size)
		if end <= start {
			end = start + 1
		}
		if end > len(values) {
			end = len(values)
		}
		sum := 0.0
		for _, v := range values[start:end] {
			sum += v
		}
		out = append(out, sum/float64(end-start))
	}
	return out
}

// sparkFromBuckets renders buckets as block characters. Fewer than two have no
// shape to draw, and a fabricated one would be worse than an empty cell.
func sparkFromBuckets(buckets []float64) string {
	if len(buckets) < 2 {
		return ""
	}

	low, high := buckets[0], buckets[0]
	for _, v := range buckets {
		if v < low {
			low = v
		}
		if v > high {
			high = v
		}
	}

	blocks := []rune("▁▂▃▄▅▆▇█")
	var out strings.Builder
	for _, v := range buckets {
		if high == low {
			out.WriteRune(blocks[len(blocks)/2])
			continue
		}
		index := int(math.Round((v - low) / (high - low) * float64(len(blocks)-1)))
		if index < 0 {
			index = 0
		}
		if index >= len(blocks) {
			index = len(blocks) - 1
		}
		out.WriteRune(blocks[index])
	}
	return out.String()
}

// medianAndSigma returns the median and the sample standard deviation.
func medianAndSigma(values []float64) (median, sigma float64) {
	if len(values) < 2 {
		return 0, 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	median = sorted[mid]
	if len(sorted)%2 == 0 {
		median = (sorted[mid-1] + sorted[mid]) / 2
	}
	sum := 0.0
	for _, v := range values {
		d := v - median
		sum += d * d
	}
	return median, math.Sqrt(sum / float64(len(values)-1))
}

// corridorShape renders the 24-hour RTT shape and the baseline band markers.
//
// The band is the six-hour window the detection rule compares against, with the
// same material floor the rule uses, drawn on the same buckets as the
// sparkline: '·' inside, '▲' above, '▼' below. The newest bucket is excluded
// from its own band, mirroring the detector's two-sample persistence: a spike
// must not widen the band that is supposed to catch it.
func corridorShape(samples []store.CorridorSample) (spark, band string) {
	buckets := downsample(successfulRTTs(samples), sparkColumns)
	if len(buckets) < 2 {
		return "", ""
	}
	spark = sparkFromBuckets(buckets)

	ref := samples[len(samples)-1].TS
	cutoff := ref.Add(-corridorBaselineWindow)
	newest := len(samples) / sparkColumns
	if newest < 1 {
		newest = 1
	}
	limit := len(samples) - newest

	window := make([]float64, 0, len(samples))
	for i := 0; i < limit; i++ {
		s := samples[i]
		if s.OK && !s.TS.Before(cutoff) {
			window = append(window, s.RTTMS)
		}
	}
	if len(window) < 2 {
		return spark, ""
	}

	median, sigma := medianAndSigma(window)
	margin := 3 * sigma
	if floor := 0.10 * median; floor > margin {
		margin = floor
	}

	var out strings.Builder
	for _, v := range buckets {
		switch {
		case v > median+margin:
			out.WriteRune('▲')
		case v < median-margin:
			out.WriteRune('▼')
		default:
			out.WriteRune('·')
		}
	}
	return spark, out.String()
}

// lossBarOf renders a five-cell bar; the percentage beside it is the text, so
// colour is never the only carrier.
func lossBarOf(loss float64) string {
	const cells = 5
	filled := int(math.Round(loss / 100 * cells))
	if filled < 0 {
		filled = 0
	}
	if filled > cells {
		filled = cells
	}
	return strings.Repeat("▰", filled) + strings.Repeat("▱", cells-filled)
}

// baselineOf reports the median successful RTT over the window, which is the
// number the step rule compares against.
func baselineOf(samples []store.CorridorSample) string {
	rtts := make([]float64, 0, len(samples))
	for _, s := range samples {
		if s.OK {
			rtts = append(rtts, s.RTTMS)
		}
	}
	if len(rtts) == 0 {
		return "-"
	}
	sort.Float64s(rtts)
	mid := len(rtts) / 2
	median := rtts[mid]
	if len(rtts)%2 == 0 {
		median = (rtts[mid-1] + rtts[mid]) / 2
	}
	return fmt.Sprintf("%.0f ms", median)
}

// --- events ----------------------------------------------------------------

type stateEvent struct {
	Target      string `json:"target"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Text        string `json:"state_text"`
	Glyph       string `json:"glyph"`
	Class       string `json:"class"`
	Since       string `json:"since,omitempty"`
	Quarantined bool   `json:"quarantined,omitempty"`
}

// stateEventFrom is the one wire shape for a tile's state, used by both the
// connect snapshot and every delta so the client has a single parser.
func stateEventFrom(host, name string, st board.State, sinceAt time.Time, quarantined bool) stateEvent {
	since := ""
	if !sinceAt.IsZero() {
		since = sinceAt.UTC().Format("15:04 MST")
	}
	return stateEvent{
		Target: host, Name: name, State: string(st),
		Text: st.Text(), Glyph: st.Glyph(),
		Class: st.CSSClass(), Since: since, Quarantined: quarantined,
	}
}

// stateEventForState adapts the light StateSource read to that wire shape.
func stateEventForState(t board.StateTarget) stateEvent {
	return stateEventFrom(t.Host, t.Name, t.State, t.Since, t.Quarantined())
}

// changedStateIDs returns the sorted IDs whose state differs from the previous
// snapshot, appending to dst so a long-lived stream can reuse its buffer. Only
// the changed IDs are sorted: an agent batch that moves one target must not
// build and sort an ID slice for the whole fleet once per connected stream.
func changedStateIDs(dst []string, prev, current map[string]board.StateTarget) []string {
	for id, t := range current {
		if before, seen := prev[id]; seen && before.State == t.State {
			continue
		}
		dst = append(dst, id)
	}
	sort.Strings(dst)
	return dst
}

// snapshotEvent is the one full state a connection receives, immediately after
// the preamble. Deltas follow it; a change is never amplified into a whole
// grid, but the grid is sent once because the page was rendered before this
// stream existed.
type snapshotEvent struct {
	Targets []stateEvent `json:"targets"`
}

// logEvent is one WARN-or-above line on the UI stream. The full ring stays in
// the diagnostics page; this is the "something to notice right now" feed.
type logEvent struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

// handleEvents streams one state snapshot per connection and then deltas only.
// The page renders the full board, but that render and this connection are not
// atomic: a change in the gap would otherwise be inside the baseline and never
// shown, leaving the page stale until the next change. The snapshot is bounded
// by connections, not by changes, so one event still cannot amplify into a
// whole grid.
func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	release, ok := s.streams.Acquire(s.clientIP(r))
	if !ok {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "too many concurrent event streams", http.StatusTooManyRequests)
		return
	}
	defer release()

	// The server sets WriteTimeout for normal requests; SSE outlives it.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	// Subscribe before the preamble is written. Writing "retry:" first would
	// let a change land in the gap between the client seeing the preamble and
	// this handler subscribing, which is a lost wake-up rather than a slow one.
	var ch <-chan struct{}
	watcher := s.deps.Watcher
	if watcher != nil {
		boardCh, cancel := watcher.Subscribe()
		defer cancel()
		ch = boardCh
	}

	var incidentCh <-chan struct{}
	if s.deps.IncidentWatcher != nil {
		incCh, incCancel := s.deps.IncidentWatcher.Subscribe()
		defer incCancel()
		incidentCh = incCh
	}

	// Log lines ride the same stream but are best-effort: a slow reader drops
	// lines, never state (LOGGING.md §9).
	var logCh <-chan logging.Record
	if s.deps.Logs != nil {
		ch, stop := s.deps.Logs.Subscribe()
		defer stop()
		logCh = ch
	}

	// Capture the baseline at subscription time, before the preamble is
	// visible. Taking it after the flush lets a change that lands between the
	// client reading "retry:" and this snapshot be folded into the baseline and
	// never sent: a lost wake-up, not a slow one.
	var last map[string]board.StateTarget
	if watcher != nil {
		last = s.stateSnapshot(r.Context())
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if _, err := io.WriteString(w, "retry: 3000\n\n"); err != nil {
		return
	}
	flusher.Flush()

	if watcher == nil {
		s.heartbeatOnly(w, r, flusher)
		return
	}

	// One snapshot per connection, then deltas only. The page HTML was
	// rendered before this stream existed, so a change in that gap would
	// otherwise be inside the baseline and never shown; the page would stay
	// stale until the next change. This is bounded by connections, never by
	// changes, so a diff still cannot amplify one event into a whole grid.
	ids := make([]string, 0, len(last))
	for id := range last {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	events := make([]stateEvent, 0, len(ids))
	for _, id := range ids {
		events = append(events, stateEventForState(last[id]))
	}
	if data, err := json.Marshal(snapshotEvent{Targets: events}); err == nil {
		if _, err := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", data); err != nil {
			return
		}
		flusher.Flush()
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	// Reused across deltas on this connection. One agent batch usually moves a
	// handful of targets, so the buffer stays small; only a fleet-wide change
	// ever grows it.
	changed := make([]string, 0, 16)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-incidentCh:
			// The incident pages reload on this event rather than patching rows
			// client-side: the table is small, and a reload cannot show a stale
			// attribution or close reason.
			data, err := json.Marshal(map[string]string{
				"updated_at": time.Now().UTC().Format(time.RFC3339),
			})
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: incident\ndata: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		case rec, ok := <-logCh:
			if !ok {
				logCh = nil
				continue
			}
			// WARN and above: an INFO stream would bury the state deltas.
			if rec.Level < slog.LevelWarn {
				continue
			}
			data, err := json.Marshal(logEvent{
				Time:    rec.Time.UTC().Format("15:04:05"),
				Level:   rec.LevelName,
				Message: rec.Message,
			})
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: log\ndata: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		case <-ch:
			current := s.stateSnapshot(r.Context())
			changed = changedStateIDs(changed[:0], last, current)
			for _, id := range changed {
				data, err := json.Marshal(stateEventForState(current[id]))
				if err != nil {
					continue
				}
				if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", data); err != nil {
					return
				}
			}
			last = current
			flusher.Flush()
		}
	}
}

func (s *server) heartbeatOnly(w http.ResponseWriter, r *http.Request, flusher http.Flusher) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// clientIP is the address a per-client limit and a log line should name. It is
// the peer unless the peer is inside a configured trusted proxy, in which case
// the rightmost untrusted X-Forwarded-For entry wins (NETWORKING.md §7.3).
// Without configured proxies the header is ignored, because a spoofable header
// must not multiply a client's budget.
func (s *server) clientIP(r *http.Request) string {
	ip := netx.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), s.deps.TrustedProxies)
	if ip == "" {
		return "unknown"
	}
	return ip
}

// insecure reports whether the browser's connection to this instance is
// plaintext. There is no TLS in the binary, so a non-TLS request is the
// ordinary case; a TLS-terminating proxy supplies X-Forwarded-Proto, which is
// believed only from a configured trusted proxy (NETWORKING.md §7.1, T8).
func (s *server) insecure(r *http.Request) bool {
	if r.TLS != nil {
		return false
	}
	if netx.TrustedPeer(r.RemoteAddr, s.deps.TrustedProxies) {
		proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
		if strings.EqualFold(proto, "https") {
			return false
		}
	}
	return true
}

// stateSnapshot is the live-delta read. A Source that implements
// board.StateSource answers with the narrow state projection; any other source
// falls back to the full board so a custom implementation keeps working.
func (s *server) stateSnapshot(ctx context.Context) map[string]board.StateTarget {
	if src, ok := s.deps.Source.(board.StateSource); ok {
		rows, err := src.StateSnapshot(ctx)
		if err != nil {
			return map[string]board.StateTarget{}
		}
		out := make(map[string]board.StateTarget, len(rows))
		for _, t := range rows {
			out[t.ID] = t
		}
		return out
	}

	targets, err := s.deps.Source.Snapshot(ctx)
	if err != nil {
		return map[string]board.StateTarget{}
	}
	out := make(map[string]board.StateTarget, len(targets))
	for _, t := range targets {
		out[t.ID] = board.StateTarget{
			ID: t.ID, Host: t.Host, Name: t.Name, State: t.State,
			Since: t.Since, LastUp: t.LastUp, Probed: t.Stage != "",
		}
	}
	return out
}

// torFooterView is the footer disclosure of Tor exits. Only country level
// facts are carried: no exit address, relay fingerprint or circuit detail.
type torFooterView struct {
	// Active is true when this process runs Tor vantages.
	Active bool
	// Note is the plain sentence for a state with nothing to list.
	Note  string
	Exits []torExitView
}

// torExitView is one Tor exit country with real counts.
type torExitView struct {
	Country string
	Flag    string
	Label   string
	Targets int
	// Unmeasurable is how many of Targets this exit cannot see. It is omitted
	// from the footer sentence when zero so a healthy exit stays quiet.
	Unmeasurable int
	// Seen is false until a probe has gone through the exit.
	Seen         bool
	LastSeen     string // RFC 3339 UTC, for the time element
	LastSeenText string // "2006-01-02 15:04 UTC", for the title and the text
}

func (s *server) torFooter(ctx context.Context) torFooterView {
	notActive := torFooterView{Note: "Tor probing is not active."}
	if s.deps.TorExits == nil {
		return notActive
	}
	exits, err := s.deps.TorExits.TorExits(ctx)
	if err != nil {
		s.deps.Logger.Warn("tor exits failed",
			"event", "tor_exits_failed", "component", "http", "error", err)
		return torFooterView{Active: true, Note: "Tor exit data is temporarily unavailable."}
	}
	if len(exits) == 0 {
		return notActive
	}

	view := torFooterView{Active: true}
	seen := 0
	for _, e := range exits {
		row := torExitView{Country: e.Country, Targets: e.Targets, Unmeasurable: e.Unmeasurable, Flag: flagCode(e.Country)}
		if e.Country == "" {
			row.Label = "Exit country not pinned"
		} else {
			row.Label = e.Country
		}
		if !e.LastSeen.IsZero() && e.Targets > 0 {
			row.Seen = true
			row.LastSeen = e.LastSeen.UTC().Format(time.RFC3339)
			row.LastSeenText = e.LastSeen.UTC().Format("2006-01-02 15:04 MST")
			seen++
		}
		view.Exits = append(view.Exits, row)
	}
	if seen == 0 {
		view.Note = "No Tor exit has been used yet. Exits are listed once a probe has gone through them."
	}
	return view
}
