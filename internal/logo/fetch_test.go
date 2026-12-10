package logo_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/logo"
	"github.com/Greg-2600/netweather/internal/netx"
	"github.com/Greg-2600/netweather/internal/probe"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func response(status int, contentType string, body []byte) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{contentType}},
		Body:          io.NopCloser(strings.NewReader(string(body))),
		ContentLength: int64(len(body)),
	}
}

var (
	pngBytes = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0}
	icoBytes = []byte{0x00, 0x00, 0x01, 0x00, 1, 0, 16, 16}
	gifBytes = []byte("GIF89a....")
	jpegBody = []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0}
	webpBody = []byte("RIFF\x04\x00\x00\x00WEBP")
)

func TestFetchAcceptsVerifiedImages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		contentType string
		body        []byte
		wantType    string
	}{
		{"png", "image/png", pngBytes, "image/png"},
		{"png labelled x-icon", "image/x-icon", pngBytes, "image/png"},
		{"ico x-icon", "image/x-icon", icoBytes, "image/x-icon"},
		{"ico vnd", "image/vnd.microsoft.icon", icoBytes, "image/x-icon"},
		{"gif", "image/gif", gifBytes, "image/gif"},
		{"jpeg", "image/jpeg", jpegBody, "image/jpeg"},
		{"webp", "image/webp", webpBody, "image/webp"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
				return response(http.StatusOK, tc.contentType, tc.body), nil
			}), "netweather/test")
			got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
			if !got.OK() {
				t.Fatalf("result = %+v", got)
			}
			if got.ContentType != tc.wantType {
				t.Fatalf("content type = %q, want %q", got.ContentType, tc.wantType)
			}
			if string(got.Bytes) != string(tc.body) {
				t.Fatalf("bytes changed: %q", got.Bytes)
			}
		})
	}
}

func TestFetchRejectsSVGAndDisguisedHTML(t *testing.T) {
	t.Parallel()

	tests := []struct {
		contentType string
		body        []byte
		want        string
	}{
		{"image/svg+xml", []byte("<svg></svg>"), logo.StatusBadType},
		{"image/png", []byte("<svg></svg>"), logo.StatusBadType},
		{"text/html", []byte("<html>not an image</html>"), logo.StatusBadType},
		{"image/png", []byte("<html>not a png</html>"), logo.StatusBadType},
		{"text/html", pngBytes, logo.StatusBadType},
	}
	for _, tc := range tests {
		fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return response(http.StatusOK, tc.contentType, tc.body), nil
		}), "netweather/test")
		got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
		if got.Status != tc.want || got.OK() {
			t.Fatalf("%s/%q = %+v, want %s", tc.contentType, tc.body, got, tc.want)
		}
	}
}

func TestFetchRejectsOversizeBody(t *testing.T) {
	t.Parallel()

	body := make([]byte, logo.MaxBytes+1)
	copy(body, pngBytes)
	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, "image/png", body), nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if got.Status != logo.StatusTooLarge {
		t.Fatalf("status = %q, want too_large", got.Status)
	}
}

func TestFetchRejectsNon200(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusNoContent, http.StatusNotFound, http.StatusForbidden, http.StatusInternalServerError} {
		fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return response(status, "image/png", pngBytes), nil
		}), "netweather/test")
		got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
		if got.Status != logo.StatusNoIcon {
			t.Fatalf("status %d = %q, want no_icon", status, got.Status)
		}
	}
}

func TestFetchTimesOutWithTheShortTestHook(t *testing.T) {
	t.Parallel()

	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}), "netweather/test")
	fetcher.Timeout = 10 * time.Millisecond
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if got.Status != logo.StatusTimeout {
		t.Fatalf("status = %q, want timeout (%v)", got.Status, got.Err)
	}
}

func TestFetchRejectsCrossHostAndPrivateRedirects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		location string
	}{
		{"www to apex", "https://apex.example/favicon.ico"},
		{"private address", "http://127.0.0.1/favicon.ico"},
		{"other port", "https://example.test:8443/favicon.ico"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					resp := response(http.StatusFound, "text/plain", nil)
					resp.Header.Set("Location", tc.location)
					return resp, nil
				}
				return response(http.StatusOK, "image/png", pngBytes), nil
			}), "netweather/test")
			got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "www.example.test", Port: 443})
			if got.Status != logo.StatusRedirect {
				t.Fatalf("status = %q, want redirect (%v)", got.Status, got.Err)
			}
			if calls != 1 {
				t.Fatalf("followed a disallowed redirect: calls = %d", calls)
			}
		})
	}
}

func TestFetchAllowsAtMostTwoSameOriginRedirects(t *testing.T) {
	t.Parallel()

	calls := 0
	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls <= 2 {
			resp := response(http.StatusFound, "text/plain", nil)
			resp.Header.Set("Location", "https://example.test/favicon.ico")
			return resp, nil
		}
		return response(http.StatusOK, "image/png", pngBytes), nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if !got.OK() || calls != 3 {
		t.Fatalf("same-origin chain = %+v, calls %d", got, calls)
	}

	calls = 0
	fetcher = logo.NewHTTPFetcherWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		resp := response(http.StatusFound, "text/plain", nil)
		resp.Header.Set("Location", "https://example.test/favicon.ico")
		return resp, nil
	}), "netweather/test")
	got = fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if got.Status != logo.StatusRedirect || calls != 3 {
		t.Fatalf("over-limit chain = %+v, calls %d", got, calls)
	}
}

func TestFetchReportsPolicyBlocksAsBlocked(t *testing.T) {
	t.Parallel()

	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, netx.ErrBlocked
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "private.example", Port: 443})
	if got.Status != logo.StatusBlocked {
		t.Fatalf("status = %q, want blocked (%v)", got.Status, got.Err)
	}
}

func TestFetchBuildsOnlyTheTargetOriginURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		host string
		port int
		want string
	}{
		{"example.com", 443, "https://example.com/favicon.ico"},
		{"example.com", 80, "http://example.com/favicon.ico"},
		{"example.com", 8443, "https://example.com:8443/favicon.ico"},
		{"2001:db8::1", 443, "https://[2001:db8::1]/favicon.ico"},
		{"[2001:db8::1]", 8443, "https://[2001:db8::1]:8443/favicon.ico"},
	}
	for _, tc := range tests {
		if got := logo.FaviconURL(tc.host, tc.port); got != tc.want {
			t.Errorf("FaviconURL(%q, %d) = %q, want %q", tc.host, tc.port, got, tc.want)
		}
	}

	var seen string
	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seen = req.URL.String()
		if req.Header.Get("User-Agent") != "netweather/test" {
			t.Errorf("User-Agent = %q", req.Header.Get("User-Agent"))
		}
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
			t.Errorf("credentials or cookies were sent")
		}
		return response(http.StatusOK, "image/png", pngBytes), nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if !got.OK() {
		t.Fatalf("result = %+v", got)
	}
	if seen != "https://example.test/favicon.ico" {
		t.Fatalf("request URL = %q, want only the target origin", seen)
	}
}

func TestFetchReadFailureIsAnError(t *testing.T) {
	t.Parallel()

	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/png"}},
			Body:       errBody{},
		}, nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if got.OK() || got.Status == "" {
		t.Fatalf("result = %+v", got)
	}
}

type errBody struct{}

func (errBody) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (errBody) Close() error             { return nil }

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestNewHTTPFetcherUsesProductionDefaults(t *testing.T) {
	t.Parallel()

	fetcher := logo.NewHTTPFetcher(netx.New(), "netweather/test")
	if fetcher.Transport == nil {
		t.Fatal("transport is nil")
	}
	if fetcher.UserAgent != "netweather/test" {
		t.Fatalf("user agent = %q", fetcher.UserAgent)
	}
	if fetcher.MaxBytes != logo.MaxBytes || fetcher.Timeout != logo.Timeout {
		t.Fatalf("limits = %d/%v, want %d/%v", fetcher.MaxBytes, fetcher.Timeout, logo.MaxBytes, logo.Timeout)
	}
}

func TestFetchFillsZeroValueLimitsAndUserAgent(t *testing.T) {
	t.Parallel()

	fetcher := &logo.HTTPFetcher{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("User-Agent"); got != probe.DefaultUserAgent {
			t.Errorf("User-Agent = %q, want the probe default", got)
		}
		return response(http.StatusOK, "image/png", pngBytes), nil
	})}
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if !got.OK() {
		t.Fatalf("result = %+v", got)
	}
}

func TestFetchRejectsInvalidTargetBeforeDialing(t *testing.T) {
	t.Parallel()

	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("dialed an invalid target")
		return nil, nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "bad host", Port: 443})
	if got.Status != logo.StatusError || got.Err == nil {
		t.Fatalf("result = %+v, want a URL error", got)
	}
}

func TestFetchRejectsDeclaredOversizeWithoutReading(t *testing.T) {
	t.Parallel()

	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		resp := response(http.StatusOK, "image/png", pngBytes)
		resp.ContentLength = logo.MaxBytes + 1
		return resp, nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if got.Status != logo.StatusTooLarge {
		t.Fatalf("status = %q, want too_large", got.Status)
	}
}

func TestFetchRejectsStreamedOversizeBody(t *testing.T) {
	t.Parallel()

	body := make([]byte, logo.MaxBytes+1)
	copy(body, pngBytes)
	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		resp := response(http.StatusOK, "image/png", body)
		resp.ContentLength = -1
		return resp, nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if got.Status != logo.StatusTooLarge {
		t.Fatalf("status = %q, want too_large", got.Status)
	}
}

func TestFetchClassifiesTransportTimeoutAsTimeout(t *testing.T) {
	t.Parallel()

	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, timeoutErr{}
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if got.Status != logo.StatusTimeout {
		t.Fatalf("status = %q, want timeout (%v)", got.Status, got.Err)
	}
}

func TestFetchRejectsMalformedContentType(t *testing.T) {
	t.Parallel()

	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, "image/png; charset=", pngBytes), nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if got.Status != logo.StatusBadType {
		t.Fatalf("status = %q, want bad_type", got.Status)
	}
}

func TestFetchAllowsDefaultHTTPPortRedirect(t *testing.T) {
	t.Parallel()

	calls := 0
	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			resp := response(http.StatusFound, "text/plain", nil)
			resp.Header.Set("Location", "http://example.test/favicon.ico")
			return resp, nil
		}
		return response(http.StatusOK, "image/png", pngBytes), nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 80})
	if !got.OK() || calls != 2 {
		t.Fatalf("same-origin http redirect = %+v, calls %d", got, calls)
	}
}

func TestFetchTreatsExplicitDefaultPortAsSameOrigin(t *testing.T) {
	t.Parallel()

	calls := 0
	fetcher := logo.NewHTTPFetcherWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			resp := response(http.StatusFound, "text/plain", nil)
			resp.Header.Set("Location", "https://example.test:443/favicon.ico")
			return resp, nil
		}
		return response(http.StatusOK, "image/png", pngBytes), nil
	}), "netweather/test")
	got := fetcher.Fetch(context.Background(), logo.Target{ID: "t", Host: "example.test", Port: 443})
	if !got.OK() || calls != 2 {
		t.Fatalf("explicit default-port redirect = %+v, calls %d", got, calls)
	}
}
