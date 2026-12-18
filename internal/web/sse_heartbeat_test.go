package web_test

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/streamlimit"
	"github.com/Greg-2600/netweather/internal/web"
)

// TestSSEHeartbeatOnlyWithoutWatcher pins the UI stream when no board watcher
// is configured. The handler writes "retry: 3000" and then only ": heartbeat"
// comments, even when the board has state, and it returns when the request is
// cancelled. The interval is injected so the test does not wait out the
// 15-second production default. Watcher, incident, and log streams are covered
// by their existing tests and are not exercised here.
func TestSSEHeartbeatOnlyWithoutWatcher(t *testing.T) {
	t.Parallel()

	ts, streamClient := newWatcherlessServer(t, 20*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resp := openEventStream(t, streamClient, ctx, ts.URL+"/events")
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}

	lines, readDone := readEventLines(resp.Body)

	sawRetry := false
	sawHeartbeat := false
	timeout := time.After(2 * time.Second)
	for !sawHeartbeat {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("stream closed before : heartbeat")
			}
			sawRetry, sawHeartbeat = acceptHeartbeatLine(t, line, sawRetry, sawHeartbeat)
		case <-timeout:
			t.Fatal("timed out waiting for retry: 3000 followed by : heartbeat")
		}
	}

	// Cancelling the request and closing the body drops the connection. The
	// handler must return, which releases the only stream slot.
	cancel()
	_ = resp.Body.Close()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("event stream did not return after the request was cancelled")
	}
	for line := range lines {
		sawRetry, sawHeartbeat = acceptHeartbeatLine(t, line, sawRetry, sawHeartbeat)
	}
	if !sawRetry || !sawHeartbeat {
		t.Fatalf("retry=%v heartbeat=%v", sawRetry, sawHeartbeat)
	}

	waitForEventSlot(t, streamClient, ts.URL+"/events")
}

// TestSSEHeartbeatOnlyDefaultsWhenUnset guards the production cadence. An
// unset interval must still open the stream (a zero duration would panic the
// ticker) and must not emit a heartbeat or a state frame in the moment after
// the preamble. The short-interval test is what observes ": heartbeat".
func TestSSEHeartbeatOnlyDefaultsWhenUnset(t *testing.T) {
	t.Parallel()

	ts, streamClient := newWatcherlessServer(t, 0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resp := openEventStream(t, streamClient, ctx, ts.URL+"/events")
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	lines, readDone := readEventLines(resp.Body)
	sawRetry := false
	timeout := time.After(2 * time.Second)
	for !sawRetry {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("stream closed before retry: 3000")
			}
			if line == ": heartbeat" {
				t.Fatal("unset interval emitted : heartbeat immediately; the default is 15s")
			}
			sawRetry, _ = acceptHeartbeatLine(t, line, sawRetry, false)
		case <-timeout:
			t.Fatal("timed out waiting for retry: 3000")
		}
	}

	cancel()
	_ = resp.Body.Close()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("event stream did not return after the request was cancelled")
	}
	for line := range lines {
		if line == ": heartbeat" {
			t.Fatal("unset interval emitted : heartbeat immediately; the default is 15s")
		}
		sawRetry, _ = acceptHeartbeatLine(t, line, sawRetry, false)
	}

	waitForEventSlot(t, streamClient, ts.URL+"/events")
}

func newWatcherlessServer(t *testing.T, interval time.Duration) (*httptest.Server, *http.Client) {
	t.Helper()

	h, err := web.New(web.Deps{
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:            fixture(),
		HeartbeatInterval: interval,
		StreamLimit:       streamlimit.New(1, 1),
		Token:             testToken,
		Version:           "test",
		StartedAt:         time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	client, _ := newClient(t)
	login(t, ts, client, testToken)
	return ts, &http.Client{Jar: client.Jar}
}

func readEventLines(body io.Reader) (<-chan string, <-chan struct{}) {
	lines := make(chan string, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(lines)
		sc := bufio.NewScanner(body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return lines, done
}

// acceptHeartbeatLine accepts the retry preamble, blank lines, and heartbeat
// comments. Any state, snapshot, incident, log, or data frame fails the test.
func acceptHeartbeatLine(t *testing.T, line string, sawRetry, sawHeartbeat bool) (bool, bool) {
	t.Helper()

	switch line {
	case "":
		return sawRetry, sawHeartbeat
	case "retry: 3000":
		if sawRetry || sawHeartbeat {
			t.Fatalf("retry: 3000 was not the first frame")
		}
		return true, sawHeartbeat
	case ": heartbeat":
		if !sawRetry {
			t.Fatal("got : heartbeat before retry: 3000")
		}
		return sawRetry, true
	default:
		t.Fatalf("unexpected frame %q", line)
		return sawRetry, sawHeartbeat
	}
}

func openEventStream(t *testing.T, client *http.Client, ctx context.Context, rawURL string) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req) //nolint:bodyclose // the caller owns the body
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// waitForEventSlot reports that the cancelled stream returned: the limiter has
// one slot, so a second connection is admitted only after the handler's
// deferred release runs.
func waitForEventSlot(t *testing.T, client *http.Client, rawURL string) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		resp := openEventStream(t, client, ctx, rawURL)
		if resp.StatusCode == http.StatusTooManyRequests {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			cancel()
			if time.Now().After(deadline) {
				t.Fatal("event stream did not release its slot after cancel")
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			cancel()
			t.Fatalf("status after release = %d, want 200", resp.StatusCode)
		}

		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			switch sc.Text() {
			case "":
				continue
			case "retry: 3000":
				cancel()
				_ = resp.Body.Close()
				return
			default:
				cancel()
				_ = resp.Body.Close()
				t.Fatalf("released stream sent %q, want retry: 3000", sc.Text())
			}
		}
		_ = resp.Body.Close()
		cancel()
		if time.Now().After(deadline) {
			t.Fatalf("released stream closed before retry: 3000: %v", sc.Err())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
