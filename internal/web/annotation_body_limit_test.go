package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestIncidentAnnotationBodyIsCapped pins the same 8 KiB action-body ceiling
// the other browser POSTs use. Without it, the form parser reads the whole
// request into memory, so a session holder can turn a small annotation into an
// arbitrarily large body (THREAT_MODEL.md T10).
func TestIncidentAnnotationBodyIsCapped(t *testing.T) {
	t.Parallel()

	history := incidentsFixture()
	annotator := &fakeAnnotator{history: history}
	ts := newServerWithAnnotator(t, testToken, fixture(), history, annotator)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	_, page := getWithAccept(t, client, ts.URL+"/incidents/inc-open", "") //nolint:bodyclose // getWithAccept closes it
	csrf := csrfFrom(t, page)

	// The annotation itself is valid and small; the padding is what crosses
	// the limit. Without the cap this request is accepted and written.
	form := url.Values{
		"csrf":       {csrf},
		"annotation": {"ground truth"},
		"pad":        {strings.Repeat("x", (8<<10)+1)},
	}
	req, err := http.NewRequest(http.MethodPost,
		ts.URL+"/incidents/inc-open/annotate", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req) //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	_ = body(t, resp)

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("oversized annotation body = %d, want 403", resp.StatusCode)
	}
	if id, _ := annotator.last(); id != "" {
		t.Fatalf("oversized annotation body wrote %q, want no write", id)
	}
}
