package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The routing contract of the browser surface (internal/web/server.go), driven
// end to end through web.New on an httptest server only: what the embedded
// /static/ routes serve and cache, which unknown paths answer 404, which
// methods each route accepts, and the headers every response carries. No
// listener is created beyond httptest's.

// checkBrowserSecurityHeaders asserts the headers the shared middleware puts on
// every browser response (THREAT_MODEL.md T12), whatever the status: a static
// asset, a 404, or a method refusal is still a response this browser loads.
func checkBrowserSecurityHeaders(t *testing.T, path string, header http.Header) {
	t.Helper()

	want := map[string]string{
		"Content-Security-Policy": "default-src 'self'; img-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"X-Robots-Tag":            "noindex, nofollow",
	}
	for name, value := range want {
		if got := header.Get(name); got != value {
			t.Errorf("%s: %s = %q, want %q", path, name, got, value)
		}
	}
	if got := header.Get("X-Request-ID"); got == "" {
		t.Errorf("%s: X-Request-ID is empty, want a per-request id", path)
	}
	if got := strings.Join(header.Values("Vary"), ", "); !strings.Contains(got, "Accept-Encoding") {
		t.Errorf("%s: Vary = %q, want it to name Accept-Encoding", path, got)
	}
}

// TestStaticRoutesServeEmbeddedAssetsWithCacheHeaders covers the public asset
// tree: every embedded kind keeps its content type, carries the weak validator,
// and swaps the default no-store for the revalidating public policy.
func TestStaticRoutesServeEmbeddedAssetsWithCacheHeaders(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	tests := []struct {
		path   string
		wantCT string
	}{
		{"/static/app.css", "text/css; charset=utf-8"},
		{"/static/app.js", "text/javascript; charset=utf-8"},
		{"/static/glossary.json", "application/json"},
		{"/static/favicon.svg", "image/svg+xml"},
	}
	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()

			resp, err := client.Get(ts.URL + tc.path) //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s status = %d, want 200; body=%q", tc.path, resp.StatusCode, page)
			}
			if got := resp.Header.Get("Content-Type"); got != tc.wantCT {
				t.Errorf("%s Content-Type = %q, want %q", tc.path, got, tc.wantCT)
			}
			etag := resp.Header.Get("ETag")
			if !strings.HasPrefix(etag, `W/"`) || !strings.HasSuffix(etag, `"`) {
				t.Errorf("%s ETag = %q, want a quoted weak validator", tc.path, etag)
			}
			if got := resp.Header.Get("Cache-Control"); got != "public, max-age=0, must-revalidate" {
				t.Errorf("%s Cache-Control = %q, want the revalidating public policy in place of the default no-store", tc.path, got)
			}
			if page == "" {
				t.Errorf("%s body is empty", tc.path)
			}
			checkBrowserSecurityHeaders(t, tc.path, resp.Header)
		})
	}
}

// TestUnknownStaticAssetPathsReturn404 pins the miss path of the embedded asset
// tree: an unknown file anywhere under /static/ is a plain-text 404, and the
// shared security middleware still signs the response.
//
// Cache-Control is deliberately not asserted here: the standard library file
// server strips it from its own error responses, so the no-store default is
// pinned on the responses netweather code writes instead.
func TestUnknownStaticAssetPathsReturn404(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	for _, path := range []string{"/static/nope.css", "/static/nope/deeper.css"} {
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		page := body(t, resp)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404; body=%q", path, resp.StatusCode, page)
		}
		if got := strings.TrimSpace(page); got != "404 page not found" {
			t.Errorf("%s body = %q, want the standard file-server 404", path, got)
		}
		if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Errorf("%s Content-Type = %q, want text/plain; charset=utf-8", path, got)
		}
		checkBrowserSecurityHeaders(t, path, resp.Header)
	}
}

// TestStaticValidatorsRequireGetOrHead pins the method gate inside the asset
// cache middleware: a HEAD keeps the validator without a body, and a method the
// middleware does not tag downloads the identity bytes with the default
// no-store instead of a revalidation policy.
func TestStaticValidatorsRequireGetOrHead(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/static/app.css") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK || page == "" {
		t.Fatalf("GET status/body = %d/%d bytes, want 200 with content", resp.StatusCode, len(page))
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("GET ETag = empty, want a validator")
	}

	head, err := http.NewRequest(http.MethodHead, ts.URL+"/static/app.css", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = client.Do(head) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, resp); page != "" {
		t.Errorf("HEAD body = %d bytes, want empty", len(page))
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("HEAD status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("ETag"); got != etag {
		t.Errorf("HEAD ETag = %q, want the GET validator %q", got, etag)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/css; charset=utf-8" {
		t.Errorf("HEAD Content-Type = %q, want the GET type", got)
	}

	post, err := http.NewRequest(http.MethodPost, ts.URL+"/static/app.css", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = client.Do(post) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if posted := body(t, resp); posted != page {
		t.Errorf("POST body = %d bytes, want the GET bytes (%d)", len(posted), len(page))
	}
	if got := resp.Header.Get("ETag"); got != "" {
		t.Errorf("POST ETag = %q, want none outside GET and HEAD", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("POST Cache-Control = %q, want the default no-store", got)
	}
}

// TestRobotsRouteAnswersEveryMethodWithCrawlRefusal covers the one plain route
// registered before the session gate: the body is the exact refusal, the type
// is plain text with the default caching, and the route answers a stray method
// the same way instead of a 405 from the mux.
func TestRobotsRouteAnswersEveryMethodWithCrawlRefusal(t *testing.T) {
	t.Parallel()

	const wantBody = "User-agent: *\nDisallow: /\n"

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	get := func(t *testing.T, method string) *http.Response {
		t.Helper()

		req, err := http.NewRequest(method, ts.URL+"/robots.txt", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := get(t, http.MethodGet) //nolint:bodyclose // body() closes it
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK || page != wantBody {
		t.Fatalf("GET robots = %d %q, want 200 %q", resp.StatusCode, page, wantBody)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("GET robots Content-Type = %q, want text/plain; charset=utf-8", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("GET robots Cache-Control = %q, want the default no-store", got)
	}
	checkBrowserSecurityHeaders(t, "/robots.txt", resp.Header)

	resp = get(t, http.MethodHead) //nolint:bodyclose // body() closes it
	if page := body(t, resp); page != "" {
		t.Errorf("HEAD robots body = %d bytes, want empty", len(page))
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("HEAD robots status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("HEAD robots Content-Type = %q, want text/plain; charset=utf-8", got)
	}

	resp = get(t, http.MethodPost) //nolint:bodyclose // body() closes it
	if page := body(t, resp); resp.StatusCode != http.StatusOK || page != wantBody {
		t.Errorf("POST robots = %d %q, want 200 %q", resp.StatusCode, page, wantBody)
	}
}

// TestPageRoutesRefuseNonGetOrHeadMethods pins the method gate of the session
// pages as seen through the full handler chain: a refused method answers 405
// with the methods the route accepts, keeps the default caching, and is still
// signed by the shared middleware.
func TestPageRoutesRefuseNonGetOrHeadMethods(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	tests := []struct {
		method    string
		path      string
		wantAllow string
	}{
		{http.MethodPut, "/", "GET, HEAD"},
		{http.MethodPatch, "/targets/1", "GET, HEAD"},
		{http.MethodDelete, "/login", "GET, POST"},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequest(tc.method, ts.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req) //nolint:bodyclose // body() closes it
			if err != nil {
				t.Fatal(err)
			}
			page := body(t, resp)
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s = %d %q, want 405", tc.method, tc.path, resp.StatusCode, page)
			}
			if got := resp.Header.Get("Allow"); got != tc.wantAllow {
				t.Errorf("%s %s Allow = %q, want %q", tc.method, tc.path, got, tc.wantAllow)
			}
			if !strings.Contains(page, "method not allowed") {
				t.Errorf("%s %s body = %q, want a method-not-allowed message", tc.method, tc.path, page)
			}
			if got := resp.Header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("%s %s Cache-Control = %q, want the default no-store", tc.method, tc.path, got)
			}
			checkBrowserSecurityHeaders(t, tc.method+" "+tc.path, resp.Header)
		})
	}
}

// TestUnknownTopLevelPathIsTheAtlasBehindTheSessionGate pins the catch-all
// route: for a browser the board surface is the single Atlas page, so an
// unknown top-level path renders it for a session, while an anonymous request
// is answered by the login redirect before any handler runs. The 404s live
// inside the defined subtrees, not here.
func TestUnknownTopLevelPathIsTheAtlasBehindTheSessionGate(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())

	client, _ := newClient(t)
	login(t, ts, client, testToken)
	resp, err := client.Get(ts.URL + "/no-such-page") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unknown path with a session = %d %q, want 200", resp.StatusCode, page)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want the HTML page type", got)
	}
	if !strings.Contains(page, "/static/atlas.js") {
		t.Errorf("body is not the Atlas page (no atlas script): %.80q", page)
	}

	// A fresh jar is an anonymous browser: the session gate redirects before the
	// catch-all renders, and the unknown path survives as the login destination.
	_, anonJar := newClient(t)
	noRedirect := noRedirectClient(anonJar)
	resp, err = noRedirect.Get(ts.URL + "/no-such-page") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous unknown path = %d %q, want a 303 login redirect", resp.StatusCode, page)
	}
	if got := resp.Header.Get("Location"); got != "/login?next="+url.QueryEscape("/no-such-page") {
		t.Errorf("login redirect Location = %q, want the unknown path carried into the login", got)
	}
	checkBrowserSecurityHeaders(t, "/no-such-page", resp.Header)
}

// TestEveryBrowserResponseCarriesADistinctRequestID covers the request-id
// middleware through the full chain: ids are present on success and error
// responses alike and never repeat, so a page and its log line name the same
// request and two requests stay distinguishable.
func TestEveryBrowserResponseCarriesADistinctRequestID(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	ids := map[string]string{}
	for _, path := range []string{"/robots.txt", "/static/app.css", "/static/nope.css"} {
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, resp)
		id := resp.Header.Get("X-Request-ID")
		if id == "" {
			t.Errorf("%s: X-Request-ID missing", path)
			continue
		}
		if first, seen := ids[id]; seen {
			t.Errorf("%s reuses the id %q first seen on %s", path, id, first)
		}
		ids[id] = path
	}
}
