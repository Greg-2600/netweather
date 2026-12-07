package feeds //nolint:testpackage // white-box tests cover injectable seams and unexported branches

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/netx"
	"golang.org/x/net/websocket"
)

type branchFetcher struct {
	events []Event
	err    error
}

func (f *branchFetcher) Fetch(context.Context) ([]Event, error) {
	return f.events, f.err
}

type readErrorBody struct{}

func (readErrorBody) Read([]byte) (int, error) { return 0, errors.New("body read failed") }
func (readErrorBody) Close() error             { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func bodyReadErrorClient() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     make(http.Header),
			Body:       readErrorBody{},
			Request:    r,
		}, nil
	})}
}

func TestNowFallsBackToWallClock(t *testing.T) {
	t.Parallel()

	if (&RSSStatus{}).now().IsZero() {
		t.Error("RSSStatus now() returned the zero time")
	}
	if (&GCPStatus{}).now().IsZero() {
		t.Error("GCPStatus now() returned the zero time")
	}
}

func TestFetchersSurfaceBodyReadErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cases := []struct {
		name string
		run  func() error
	}{
		{"atlas", func() error {
			_, err := (&Atlas{Client: bodyReadErrorClient(), Measurements: []int{1}, Endpoint: "http://example.com"}).Fetch(ctx)
			return err
		}},
		{"rislive", func() error {
			_, err := (&RISLive{Client: bodyReadErrorClient(), ASNs: []int{1}, Endpoint: "http://example.com"}).Fetch(ctx)
			return err
		}},
		{"ioda", func() error {
			_, err := (&IODA{Client: bodyReadErrorClient(), Endpoint: "http://example.com"}).Fetch(ctx)
			return err
		}},
		{"ioda levels", func() error {
			_, err := (&IODA{Client: bodyReadErrorClient(), SummaryEndpoint: "http://example.com"}).FetchLevels(ctx)
			return err
		}},
		{"gcp", func() error {
			_, err := (&GCPStatus{Client: bodyReadErrorClient(), URL: "http://example.com"}).Fetch(ctx)
			return err
		}},
		{"radar", func() error {
			_, err := (&Radar{Client: bodyReadErrorClient(), Token: "token", BaseURL: "http://example.com"}).Fetch(ctx)
			return err
		}},
		{"statuspage", func() error {
			_, err := (&Statuspage{Client: bodyReadErrorClient(), URLs: []string{"http://example.com"}}).Fetch(ctx)
			return err
		}},
		{"aws", func() error {
			_, err := (&RSSStatus{Client: bodyReadErrorClient(), URL: "http://example.com"}).Fetch(ctx)
			return err
		}},
	}
	for _, tc := range cases {
		if err := tc.run(); err == nil || !strings.Contains(err.Error(), "body") {
			t.Errorf("%s: error = %v, want a body read failure", tc.name, err)
		}
	}
}

func TestFetchersApplyMaxBytesDefaults(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
		run  func(base string) error
	}{
		{"atlas", `[]`, func(base string) error {
			_, err := (&Atlas{Client: http.DefaultClient, Measurements: []int{1}, Endpoint: base}).Fetch(context.Background())
			return err
		}},
		{"rislive", `{}`, func(base string) error {
			_, err := (&RISLive{Client: http.DefaultClient, ASNs: []int{1}, Endpoint: base}).Fetch(context.Background())
			return err
		}},
		{"ioda", `{}`, func(base string) error {
			_, err := (&IODA{Client: http.DefaultClient, Endpoint: base}).Fetch(context.Background())
			return err
		}},
		{"ioda levels", `{}`, func(base string) error {
			_, err := (&IODA{Client: http.DefaultClient, SummaryEndpoint: base}).FetchLevels(context.Background())
			return err
		}},
		{"gcp", `[]`, func(base string) error {
			_, err := (&GCPStatus{Client: http.DefaultClient, URL: base}).Fetch(context.Background())
			return err
		}},
		{"statuspage", `{}`, func(base string) error {
			_, err := (&Statuspage{Client: http.DefaultClient, URLs: []string{base}}).Fetch(context.Background())
			return err
		}},
		{"radar", `{}`, func(base string) error {
			_, err := (&Radar{Client: http.DefaultClient, Token: "token", BaseURL: base}).Fetch(context.Background())
			return err
		}},
		{"aws", `<rss version="2.0"><channel></channel></rss>`, func(base string) error {
			_, err := (&RSSStatus{Client: http.DefaultClient, URL: base}).Fetch(context.Background())
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			if err := tc.run(srv.URL); err != nil {
				t.Errorf("Fetch with a zero MaxBytes: %v", err)
			}
		})
	}
}

func TestPollerCoversTruncationSuccessFailureAndDefaults(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	sink := &recordingSink{}
	p := &Poller{Feed: "ioda", Source: &branchFetcher{err: errors.New(strings.Repeat("e", 250))}, Sink: sink, Now: coverageNow}
	if _, err := p.Poll(ctx); err == nil {
		t.Fatal("a fetch failure must surface")
	}
	if len(sink.failures) != 1 || len(sink.failures[0]) != 200 {
		t.Fatalf("failure detail = %q, want it truncated to 200 bytes", sink.failures)
	}

	sink = &recordingSink{successErr: errors.New("health not recorded")}
	p = &Poller{Feed: "ioda", Source: &branchFetcher{}, Sink: sink, Now: coverageNow}
	if _, err := p.Poll(ctx); err == nil || !strings.Contains(err.Error(), "health not recorded") {
		t.Fatalf("error = %v, want the success-record failure", err)
	}

	sink = &recordingSink{}
	p = &Poller{Feed: "ioda", Source: &branchFetcher{}, Sink: sink, Now: coverageNow}
	if _, err := p.Poll(ctx); err != nil {
		t.Fatalf("a zero Every should use the default interval: %v", err)
	}
}

func TestLoopLogsFailureAndStops(t *testing.T) {
	t.Parallel()

	sink := &recordingSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Loop(ctx, &Poller{
			Feed: "ioda", Source: &branchFetcher{err: errors.New("feed down")},
			Sink: sink, Every: time.Millisecond, Now: coverageNow,
		}, nil)
		close(done)
	}()

	waitForCondition(t, 2*time.Second, func() bool { return sink.failureCount() > 0 })
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Loop did not stop after cancel")
	}
}

func TestLevelPollerCoversErrorAndDefaultPaths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	sink := &recordingSink{}
	p := &LevelPoller{Feed: "ioda-level", Source: &loopFetcher{err: errors.New(strings.Repeat("l", 250))}, Sink: sink, Now: coverageNow}
	if _, err := p.Poll(ctx); err == nil {
		t.Fatal("a level fetch failure must surface")
	}
	if len(sink.failures) != 1 || len(sink.failures[0]) != 200 {
		t.Fatalf("failure detail = %q, want it truncated to 200 bytes", sink.failures)
	}

	sink = &recordingSink{failureErr: errors.New("cannot record")}
	p = &LevelPoller{Feed: "ioda-level", Source: &loopFetcher{err: errors.New("upstream down")}, Sink: sink, Now: coverageNow}
	if _, err := p.Poll(ctx); err == nil || !strings.Contains(err.Error(), "not recorded") {
		t.Fatalf("error = %v, want the failure-record error", err)
	}

	for _, tc := range []struct {
		name string
		sink *recordingSink
		want string
	}{
		{"upsert", &recordingSink{upsertErr: errors.New("disk full")}, "disk full"},
		{"success", &recordingSink{successErr: errors.New("health not recorded")}, "health not recorded"},
	} {
		p := &LevelPoller{Feed: "ioda-level", Source: &loopFetcher{}, Sink: tc.sink, Now: coverageNow}
		if _, err := p.Poll(ctx); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
	}

	sink = &recordingSink{}
	p = &LevelPoller{Feed: "ioda-level", Source: &loopFetcher{}, Sink: sink, Now: coverageNow}
	if _, err := p.Poll(ctx); err != nil {
		t.Fatalf("a zero Every should use the default interval: %v", err)
	}
}

func TestRadarShortLookbackUsesOneDay(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("dateRange"); got != "1d" {
			t.Errorf("dateRange = %q, want 1d for a sub-day lookback", got)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	radar := NewRadar(srv.Client(), "token")
	radar.BaseURL = srv.URL
	radar.Lookback = time.Hour
	radar.Now = coverageNow
	if _, err := radar.Fetch(context.Background()); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
}

func TestRadarServerErrorAndCountryNameCleared(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	radar := NewRadar(srv.Client(), "token")
	radar.BaseURL = srv.URL
	if _, err := radar.Fetch(context.Background()); err == nil || !strings.Contains(err.Error(), "returned") {
		t.Fatalf("error = %v, want the non-200 response", err)
	}

	event, ok := parseRadarEvent(map[string]any{
		"start_time": "2026-11-17T10:00:00Z",
		"location":   "United States",
	}, "hijack", coverageNow())
	if !ok {
		t.Fatal("a row with a start time was rejected")
	}
	if event.Country != "" {
		t.Errorf("Country = %q, want a country name longer than an ISO code dropped", event.Country)
	}
}

func TestFetchHelpersRejectUnbuildableRequests(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	base := &url.URL{Scheme: "http", Host: "exa mple.com"}

	if _, err := (&Atlas{Client: http.DefaultClient}).fetchMeasurement(ctx, base, 1, coverageNow(), coverageNow(), 100); err == nil {
		t.Error("atlas accepted an unbuildable request URL")
	}
	if _, err := (&RISLive{Client: http.DefaultClient}).fetchASN(ctx, base, 1, coverageNow(), coverageNow(), 100); err == nil {
		t.Error("ris-live accepted an unbuildable request URL")
	}
	if _, err := (&Radar{Client: http.DefaultClient, Token: "token"}).fetchQuery(ctx, "%", "hijack", 1, coverageNow()); err == nil {
		t.Error("radar accepted an unparseable endpoint")
	}
	if _, err := (&Statuspage{Client: http.DefaultClient}).fetchPage(ctx, "http://example.com/\x7f", "host", coverageNow()); err == nil {
		t.Error("statuspage accepted an unbuildable request URL")
	}
}

func TestParseFallbacks(t *testing.T) {
	t.Parallel()

	event, ok := parseRSSItem("aws_status", "Service issue", "details", "Tue, 17 Nov 2026 10:00:00 GMT", "", "", coverageNow())
	if !ok {
		t.Fatal("a well-formed RSS item was rejected")
	}
	if !strings.HasPrefix(event.ExternalID, "aws_status:") || !strings.Contains(event.ExternalID, "service issue") {
		t.Errorf("synthetic id = %q, want kind, timestamp, and title", event.ExternalID)
	}

	iodaEvent, ok := parseIODAEvent(map[string]any{
		"id": "flat-asn", "start": float64(1763000000), "asn": "64500",
	}, coverageNow())
	if !ok {
		t.Fatal("a flattened IODA event was rejected")
	}
	if iodaEvent.ASN != 64500 {
		t.Errorf("ASN = %d, want the flattened asn field", iodaEvent.ASN)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"updates":[{"timestamp":0,"type":"A","attrs":{"as_path":[1],"target_prefix":"192.0.2.0/24"}}]}}`))
	}))
	defer srv.Close()

	ris := NewRISLive(srv.Client(), []int{1})
	ris.Endpoint = srv.URL
	ris.Now = coverageNow
	events, err := ris.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(events) != 1 || !events[0].StartedAt.Equal(coverageNow()) {
		t.Fatalf("events = %+v, want a zero timestamp to fall back to now", events)
	}
}

func TestIODALevelClampsNegativeScores(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
		  {"scores":{"overall":-5},"event_cnt":2,"entity":{"code":"ir","type":"country"}},
		  {"scores":{"overall":10},"event_cnt":3,"entity":{"code":"us","type":"country"}}
		]}`))
	}))
	defer srv.Close()

	ioda := NewIODA(srv.Client())
	ioda.SummaryEndpoint = srv.URL
	ioda.Now = coverageNow
	levels, err := ioda.FetchLevels(context.Background())
	if err != nil {
		t.Fatalf("FetchLevels: %v", err)
	}
	if len(levels) != 2 {
		t.Fatalf("levels = %+v, want both countries", levels)
	}
	if levels[0].Country != "IR" || levels[0].Score != 0 || levels[0].Level != 0 {
		t.Errorf("negative score = %+v, want it clamped to zero", levels[0])
	}
}

func TestRISLiveWSStreamLoopBranches(t *testing.T) {
	t.Parallel()

	t.Run("cancelled before start with the default logger", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		StreamLoop(ctx, &RISLiveWS{Sink: &recordingSink{}, ASNs: []int{1}}, nil)
	})

	t.Run("long dial errors are truncated", func(t *testing.T) {
		t.Parallel()
		sink := &recordingSink{}
		called := make(chan struct{})
		stream := &RISLiveWS{
			ASNs: []int{1}, Sink: sink,
			ReconnectBase: time.Hour, ReconnectMax: time.Hour,
			Dial: func(context.Context, string) (WSConn, error) {
				close(called)
				return nil, errors.New(strings.Repeat("d", 250))
			},
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			StreamLoop(ctx, stream, coverageLogger())
			close(done)
		}()

		<-called
		waitForCondition(t, 2*time.Second, func() bool { return sink.failureCount() > 0 })
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("StreamLoop did not stop after cancel")
		}
		if len(sink.failures[0]) != 200 {
			t.Errorf("failure detail length = %d, want 200", len(sink.failures[0]))
		}
	})

	t.Run("failure recording errors are logged", func(t *testing.T) {
		t.Parallel()
		sink := &recordingSink{failureErr: errors.New("cannot record")}
		called := make(chan struct{})
		stream := &RISLiveWS{
			ASNs: []int{1}, Sink: sink,
			ReconnectBase: time.Hour, ReconnectMax: time.Hour,
			Dial: func(context.Context, string) (WSConn, error) {
				close(called)
				return nil, errors.New("dial refused")
			},
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			StreamLoop(ctx, stream, coverageLogger())
			close(done)
		}()

		<-called
		waitForCondition(t, 2*time.Second, func() bool { return sink.failureAttempts() > 0 })
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("StreamLoop did not stop after cancel")
		}
	})

	t.Run("ticker flush errors surface", func(t *testing.T) {
		t.Parallel()
		conn := newScriptConn(risFrame("tick"))
		stream := &RISLiveWS{
			ASNs: []int{15169}, Sink: &recordingSink{upsertErr: errors.New("disk full")},
			MaxBatch: 100, FlushEvery: 10 * time.Millisecond,
			Dial: func(context.Context, string) (WSConn, error) { return conn, nil },
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := stream.runOnce(ctx, coverageLogger()); err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("error = %v, want the flush failure", err)
		}
	})

	t.Run("open uses the production dialer when none is injected", func(t *testing.T) {
		t.Parallel()
		stream := &RISLiveWS{URL: "ws://127.0.0.1:443/stream"}
		if _, err := stream.open(context.Background()); err == nil {
			t.Fatal("open should refuse a loopback destination")
		}
	})
}

func TestFetchersSurfaceMalformedPayloads(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()

	ctx := context.Background()
	cases := []struct {
		name string
		run  func() error
	}{
		{"atlas", func() error {
			_, err := (&Atlas{Client: srv.Client(), Measurements: []int{1}, Endpoint: srv.URL}).Fetch(ctx)
			return err
		}},
		{"ioda levels", func() error {
			_, err := (&IODA{Client: srv.Client(), SummaryEndpoint: srv.URL}).FetchLevels(ctx)
			return err
		}},
		{"rislive", func() error {
			_, err := (&RISLive{Client: srv.Client(), ASNs: []int{1}, Endpoint: srv.URL}).Fetch(ctx)
			return err
		}},
	}
	for _, tc := range cases {
		if err := tc.run(); err == nil || !strings.Contains(err.Error(), "payload") {
			t.Errorf("%s: error = %v, want a payload error", tc.name, err)
		}
	}
}

type fixedResolver struct{}

func (fixedResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
}

func dialToServer(srv *httptest.Server) *netx.Dialer {
	return &netx.Dialer{
		Policy:   netx.DefaultPolicy(),
		Resolver: fixedResolver{},
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
	}
}

func TestRISLiveWSOpenHandshakePaths(t *testing.T) {
	t.Parallel()

	t.Run("websocket success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(websocket.Server{Handler: func(*websocket.Conn) {}})
		defer srv.Close()

		stream := &RISLiveWS{URL: "ws://example.com/stream", Dialer: dialToServer(srv)}
		conn, err := stream.open(context.Background())
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		_ = conn.Close()
	})

	t.Run("websocket handshake failure", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer srv.Close()

		stream := &RISLiveWS{URL: "ws://example.com/stream", Dialer: dialToServer(srv)}
		if _, err := stream.open(context.Background()); err == nil || !strings.Contains(err.Error(), "handshake") {
			t.Fatalf("error = %v, want a handshake failure", err)
		}
	})

	t.Run("tls handshake failure", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		stream := &RISLiveWS{URL: "wss://example.com/stream", Dialer: dialToServer(srv)}
		if _, err := stream.open(context.Background()); err == nil || !strings.Contains(err.Error(), "tls") {
			t.Fatalf("error = %v, want a TLS handshake failure", err)
		}
	})
}

func TestRISLiveWSOpenHandshakeIsBounded(t *testing.T) {
	t.Parallel()

	// Accept the TCP connection but never answer the WebSocket upgrade. The
	// handshake read in x/net/websocket takes no context, so without a socket
	// deadline open would wait forever.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	dialer := &netx.Dialer{
		Policy:   netx.DefaultPolicy(),
		Resolver: fixedResolver{},
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
		},
	}
	stream := &RISLiveWS{
		URL:              "ws://example.com/stream",
		Dialer:           dialer,
		HandshakeTimeout: 50 * time.Millisecond,
	}

	done := make(chan error, 1)
	go func() {
		_, err := stream.open(context.Background())
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("open accepted a stalled handshake")
		}
		if !strings.Contains(err.Error(), "handshake") {
			t.Fatalf("error = %v, want a handshake timeout", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("open did not return; the handshake has no deadline")
	}

	select {
	case conn := <-accepted:
		_ = conn.Close()
	case <-time.After(time.Second):
	}
}
