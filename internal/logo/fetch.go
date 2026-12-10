// Package logo fetches and caches target favicons. A target is asked for one
// file from its own origin, through the same guarded dial path and identifying
// User-Agent as a probe, and the image is then served by this instance so a
// visitor's browser never contacts the target.
package logo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/netx"
	"github.com/Greg-2600/netweather/internal/probe"
)

const (
	// MaxBytes caps the favicon body. Anything larger is refused rather than
	// read and discarded.
	MaxBytes int64 = 64 << 10
	// Timeout bounds one favicon exchange end to end.
	Timeout = 5 * time.Second
	// MaxRedirects is the documented budget. Only same-origin hops are allowed.
	MaxRedirects = 2

	// StatusOK is the only successful cache status. The others are small,
	// stable failure kinds recorded so a retry can be explained.
	StatusOK       = "ok"
	StatusNoIcon   = "no_icon"
	StatusTooLarge = "too_large"
	StatusBadType  = "bad_type"
	StatusBlocked  = "blocked"
	StatusTimeout  = "timeout"
	StatusRedirect = "redirect"
	StatusError    = "error"
)

// Target is the small input the fetcher needs: a host and port to build the
// target's own origin. No path, query, or second host is supplied.
type Target struct {
	ID   string
	Host string
	Port int
}

// Result is one favicon fetch attempt. Status is never empty.
type Result struct {
	Status      string
	ContentType string
	Bytes       []byte
	Err         error
}

// OK reports whether the attempt produced a verified image.
func (r Result) OK() bool { return r.Status == StatusOK && len(r.Bytes) > 0 }

// IconFetcher fetches one target's favicon. HTTPFetcher is the production
// implementation; tests inject a recorder.
type IconFetcher interface {
	Fetch(ctx context.Context, target Target) Result
}

// HTTPFetcher performs the single GET. Transport, UserAgent, MaxBytes, and
// Timeout are injectable so tests can use httptest and a short deadline.
type HTTPFetcher struct {
	Transport http.RoundTripper
	UserAgent string
	MaxBytes  int64
	Timeout   time.Duration
}

// NewHTTPFetcher builds the production fetcher over the same netx dialer the
// probes use. Proxy is disabled by probe.Transport, and redirects are checked
// by this package before the dialer sees them.
func NewHTTPFetcher(dialer *netx.Dialer, userAgent string) *HTTPFetcher {
	return NewHTTPFetcherWithTransport(probe.Transport(dialer), userAgent)
}

// NewHTTPFetcherWithTransport builds a fetcher over an arbitrary transport.
func NewHTTPFetcherWithTransport(transport http.RoundTripper, userAgent string) *HTTPFetcher {
	return &HTTPFetcher{
		Transport: transport,
		UserAgent: userAgent,
		MaxBytes:  MaxBytes,
		Timeout:   Timeout,
	}
}

var errRedirect = errors.New("logo: redirect is not same origin or exceeds the limit")

// Fetch performs exactly one logical GET. Redirects are limited to the same
// scheme, host, and effective port, so a target cannot send the monitor to a
// second host or a private address through a 3xx.
func (f *HTTPFetcher) Fetch(ctx context.Context, target Target) Result {
	rawURL := FaviconURL(target.Host, target.Port)
	origin, err := url.Parse(rawURL)
	if err != nil {
		return Result{Status: StatusError, Err: err}
	}

	timeout := f.Timeout
	if timeout <= 0 {
		timeout = Timeout
	}
	limit := f.MaxBytes
	if limit <= 0 {
		limit = MaxBytes
	}
	ua := f.UserAgent
	if ua == "" {
		ua = probe.DefaultUserAgent
	}

	client := &http.Client{
		Transport: f.Transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > MaxRedirects {
				return errRedirect
			}
			if !sameOrigin(req.URL, origin) {
				return errRedirect
			}
			return nil
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Result{Status: StatusError, Err: err}
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "image/x-icon, image/png, image/gif, image/jpeg, image/webp")

	resp, err := client.Do(req)
	if err != nil {
		return Result{Status: classifyError(err), Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return Result{Status: StatusNoIcon, Err: fmt.Errorf("status %d", resp.StatusCode)}
	}
	if resp.ContentLength > limit {
		return Result{Status: StatusTooLarge}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Result{Status: classifyError(err), Err: err}
	}
	if int64(len(body)) > limit {
		return Result{Status: StatusTooLarge}
	}

	contentType, ok := verifiedContentType(resp.Header.Get("Content-Type"), body)
	if !ok {
		return Result{Status: StatusBadType}
	}
	return Result{Status: StatusOK, ContentType: contentType, Bytes: body}
}

// FaviconURL builds https://<host>/favicon.ico, using the same scheme and
// default-port rule as the HTTP probe. The authority is always the target's own
// host; there is no fallback path or second host.
func FaviconURL(host string, port int) string {
	scheme := "https"
	if port == 80 {
		scheme = "http"
	}
	return scheme + "://" + urlAuthority(host, port, scheme) + "/favicon.ico"
}

func urlAuthority(host string, port int, scheme string) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if (scheme == "https" && port == 443) || (scheme == "http" && port == 80) {
		if strings.Contains(host, ":") {
			return "[" + host + "]"
		}
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

func classifyError(err error) string {
	if errors.Is(err, errRedirect) {
		return StatusRedirect
	}
	if errors.Is(err, netx.ErrBlocked) || errors.Is(err, netx.ErrBlockedPort) {
		return StatusBlocked
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return StatusTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return StatusTimeout
	}
	return StatusError
}

var allowedTypes = map[string]bool{
	"image/x-icon":             true,
	"image/vnd.microsoft.icon": true,
	"image/png":                true,
	"image/gif":                true,
	"image/jpeg":               true,
	"image/webp":               true,
}

var canonicalTypes = map[string]string{
	"ico":  "image/x-icon",
	"png":  "image/png",
	"gif":  "image/gif",
	"jpeg": "image/jpeg",
	"webp": "image/webp",
}

func verifiedContentType(header string, body []byte) (string, bool) {
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return "", false
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if !allowedTypes[mediaType] {
		return "", false
	}
	canonical, ok := canonicalTypes[sniffImage(body)]
	if !ok {
		return "", false
	}
	return canonical, true
}

func sniffImage(body []byte) string {
	switch {
	case len(body) >= 4 && bytes.Equal(body[:4], []byte{0x00, 0x00, 0x01, 0x00}):
		return "ico"
	case len(body) >= 8 && bytes.Equal(body[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return "png"
	case len(body) >= 6 && (string(body[:6]) == "GIF87a" || string(body[:6]) == "GIF89a"):
		return "gif"
	case len(body) >= 3 && bytes.Equal(body[:3], []byte{0xff, 0xd8, 0xff}):
		return "jpeg"
	case len(body) >= 12 && string(body[:4]) == "RIFF" && string(body[8:12]) == "WEBP":
		return "webp"
	default:
		return ""
	}
}
