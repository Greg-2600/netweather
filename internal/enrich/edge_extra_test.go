package enrich_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/enrich"
)

func TestASNRejectsMalformedOriginFields(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"too few fields": "13335",
		"empty asn":      " | 1.1.1.0/24",
		"empty prefix":   "13335 | ",
		"NA asn":         "NA | 1.1.1.0/24",
		"non-digit asn":  "13x35 | 1.1.1.0/24",
		"zero asn":       "0 | 1.1.1.0/24",
	}
	for name, answer := range cases {
		name, answer := name, answer
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := &fakeResolver{txt: map[string][]string{
				"1.1.1.1.origin.asn.cymru.com": {answer},
			}}
			if _, _, err := enrich.ASN(context.Background(), r, netip.MustParseAddr("1.1.1.1")); err == nil {
				t.Fatalf("ASN accepted a malformed answer %q", answer)
			}
		})
	}
}

func TestOrgHandlesSparseAnswers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		answer      string
		wantName    string
		wantCountry string
		wantErr     bool
	}{
		{name: "too few fields", answer: "13335", wantErr: true},
		{name: "NA country", answer: "13335 | NA"},
		{name: "empty country", answer: "13335 |  | arin"},
		{name: "short answer", answer: "13335 | us | arin", wantCountry: "US"},
		{name: "name with pipes", answer: "13335 | GB | arin | 2010-01-01 | NAME | SUFFIX", wantName: "NAME | SUFFIX", wantCountry: "GB"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &fakeResolver{txt: map[string][]string{
				"AS64500.asn.cymru.com": {tc.answer},
			}}
			name, country, err := enrich.Org(context.Background(), r, 64500)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Org accepted a malformed answer %q", tc.answer)
				}
				return
			}
			if err != nil {
				t.Fatalf("Org: %v", err)
			}
			if name != tc.wantName || country != tc.wantCountry {
				t.Fatalf("Org(%q) = %q, %q; want %q, %q", tc.answer, name, country, tc.wantName, tc.wantCountry)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func okPeerDBResponse(r *http.Request, body string) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func TestPeerDBBlankBaseURLUsesTheDefault(t *testing.T) {
	t.Parallel()

	var gotURL string
	db := &enrich.PeerDB{
		BaseURL:  "  ",
		MaxNames: 2,
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL.String()
			return okPeerDBResponse(r, `{"data":[{"name":"AMS-IX"}]}`)
		})},
	}

	names, err := db.IXNames(context.Background(), 64500)
	if err != nil {
		t.Fatalf("IXNames: %v", err)
	}
	if len(names) != 1 || names[0] != "AMS-IX" {
		t.Fatalf("names = %+v", names)
	}
	want := enrich.DefaultPeerDBBase + "/netixlan?asn=64500"
	if gotURL != want {
		t.Fatalf("request URL = %q, want %q", gotURL, want)
	}
}

func TestPeerDBInitializesNilCacheAndCapsAtTheDefault(t *testing.T) {
	t.Parallel()

	var requests int
	db := &enrich.PeerDB{
		BaseURL:  "https://peeringdb.invalid/api",
		MaxNames: 0,
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			requests++
			return okPeerDBResponse(r, `{"data":[
			  {"name":"G"},{"name":"F"},{"name":"E"},{"name":"D"},
			  {"name":"C"},{"name":"B"},{"name":"A"}
			]}`)
		})},
	}

	names, err := db.IXNames(context.Background(), 64500)
	if err != nil {
		t.Fatalf("IXNames: %v", err)
	}
	if len(names) != 6 || names[0] != "A" || names[5] != "F" {
		t.Fatalf("names = %+v, want the first six alphabetically", names)
	}

	names[0] = "mutated"
	again, err := db.IXNames(context.Background(), 64500)
	if err != nil {
		t.Fatalf("IXNames cached: %v", err)
	}
	if again[0] != "A" {
		t.Fatalf("cached slice was mutated through the returned copy: %+v", again)
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want one cached lookup", requests)
	}
}

func TestPeerDBTransportAndBodyFailures(t *testing.T) {
	t.Parallel()

	transportErr := &enrich.PeerDB{
		BaseURL: "https://peeringdb.invalid/api",
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial refused")
		})},
	}
	if _, err := transportErr.IXNames(context.Background(), 64500); err == nil {
		t.Fatal("a transport failure should surface")
	}

	bodyErr := &enrich.PeerDB{
		BaseURL: "https://peeringdb.invalid/api",
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     make(http.Header),
				Body:       errBody{},
				Request:    r,
			}, nil
		})},
	}
	if _, err := bodyErr.IXNames(context.Background(), 64500); err == nil {
		t.Fatal("a body read failure should surface")
	}
}

func TestPeerDBRejectsAnUnbuildableRequest(t *testing.T) {
	t.Parallel()

	db := &enrich.PeerDB{BaseURL: "://bad", Client: &http.Client{}}
	if _, err := db.IXNames(context.Background(), 64500); err == nil {
		t.Fatal("an invalid base URL should fail before the request is sent")
	}
}

type errBody struct{}

func (errBody) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (errBody) Close() error             { return nil }
