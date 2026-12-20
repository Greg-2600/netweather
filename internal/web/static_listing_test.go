package web_test

import (
	"net/http"
	"testing"
)

// TestStaticDirectoryListingIsHidden pins that the embedded asset tree is not
// browsable: the directory itself is a 404, while a real file is still served.
func TestStaticDirectoryListingIsHidden(t *testing.T) {
	t.Parallel()

	ts := newServer(t, testToken, fixture())
	client, _ := newClient(t)

	for _, path := range []string{"/static/", "/static/app/"} {
		resp, err := client.Get(ts.URL + path) //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		_ = body(t, resp)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", path, resp.StatusCode)
		}
	}

	resp, err := client.Get(ts.URL + "/static/app.css") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/static/app.css status = %d, want 200", resp.StatusCode)
	}
	if page == "" {
		t.Fatal("/static/app.css body is empty")
	}
}
