package web_test

import (
	"net/http"
	"strings"
	"testing"
)

// TestStaticAssetsRevalidateWithETag pins the repeated-load win: the embedded
// CSS/JS/SVG assets are not re-downloaded when the browser already has the
// bytes. The security middleware keeps no-store on every page, so this is the
// one public, secret-free surface where a conditional GET is safe.
func TestStaticAssetsRevalidateWithETag(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/static/app.css") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	first := body(t, resp)
	etag := resp.Header.Get("ETag")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first GET status = %d, want 200", resp.StatusCode)
	}
	if first == "" {
		t.Fatal("first GET body is empty")
	}
	if !strings.HasPrefix(etag, `W/"`) || !strings.HasSuffix(etag, `"`) {
		t.Fatalf("ETag = %q, want a quoted weak tag", etag)
	}
	if cc := resp.Header.Get("Cache-Control"); strings.Contains(cc, "no-store") || !strings.Contains(cc, "must-revalidate") {
		t.Fatalf("Cache-Control = %q, want a revalidating public policy", cc)
	}

	// A normal repeat request returns the same bytes and the same validator.
	resp, err = client.Get(ts.URL + "/static/app.css") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	second := body(t, resp)
	if resp.StatusCode != http.StatusOK || second != first {
		t.Fatalf("repeat GET status/body = %d/%d bytes, want 200/%d bytes", resp.StatusCode, len(second), len(first))
	}
	if got := resp.Header.Get("ETag"); got != etag {
		t.Fatalf("repeat ETag = %q, want %q", got, etag)
	}

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/static/app.css", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", etag)
	resp, err = client.Do(req) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	notModified := body(t, resp)
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional GET status = %d, want 304", resp.StatusCode)
	}
	if notModified != "" {
		t.Fatalf("304 body = %q, want empty", notModified)
	}
	if got := resp.Header.Get("ETag"); got != etag {
		t.Fatalf("304 ETag = %q, want %q", got, etag)
	}
}

// TestStaticAssetETagMatchesListsAndWeakTags covers the If-None-Match forms a
// browser or proxy may send, and confirms a different validator still gets the
// body.
func TestStaticAssetETagMatchesListsAndWeakTags(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/static/app.css") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	etag := resp.Header.Get("ETag")
	strong := strings.TrimPrefix(etag, "W/")

	tests := []struct {
		name   string
		header string
		want   int
	}{
		{"exact weak", etag, http.StatusNotModified},
		{"same opaque strong", strong, http.StatusNotModified},
		{"list", `"other", ` + etag, http.StatusNotModified},
		{"star", "*", http.StatusNotModified},
		{"different", `"other"`, http.StatusOK},
	}
	for _, tc := range tests {
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/static/app.css", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("If-None-Match", tc.header)
		resp, err := client.Do(req) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		page := body(t, resp)
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
		if tc.want == http.StatusOK && page == "" {
			t.Errorf("%s: 200 body is empty", tc.name)
		}
	}
}

// TestStaticAssetETagOnHead keeps the validator available to a HEAD probe
// without sending a body.
func TestStaticAssetETagOnHead(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	resp, err := client.Get(ts.URL + "/static/app.css") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)
	etag := resp.Header.Get("ETag")

	req, err := http.NewRequest(http.MethodHead, ts.URL+"/static/app.css", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", etag)
	resp, err = client.Do(req) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("HEAD conditional status = %d, want 304", resp.StatusCode)
	}
	if page != "" {
		t.Fatalf("HEAD 304 body = %q, want empty", page)
	}
}
