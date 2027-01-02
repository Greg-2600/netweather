package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateLimitBurstThenRefill(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 16, 3, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	b := newBucket(1, 3, clock)
	for i := 0; i < 3; i++ {
		if !b.allow() {
			t.Fatalf("request %d denied inside the burst", i+1)
		}
	}
	if b.allow() {
		t.Fatal("request 4 should be denied")
	}

	now = now.Add(500 * time.Millisecond)
	if b.allow() {
		t.Fatal("half a token is not a token")
	}

	now = now.Add(1500 * time.Millisecond)
	if !b.allow() {
		t.Fatal("token did not refill after two seconds")
	}
}

func TestRateLimitNeverExceedsBurst(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 16, 3, 0, 0, 0, time.UTC)
	b := newBucket(10, 2, func() time.Time { return now })

	if !b.allow() {
		t.Fatal("burst not available (first token)")
	}
	if !b.allow() {
		t.Fatal("burst not available (second token)")
	}
	now = now.Add(time.Hour) // long idle must not accumulate beyond burst
	if !b.allow() {
		t.Fatal("refill after idle should give the first burst token")
	}
	if !b.allow() {
		t.Fatal("refill after idle should give the second burst token")
	}
	if b.allow() {
		t.Fatal("bucket exceeded its burst cap")
	}
}

func TestRateLimitRequestAtAndPastBurstLimit(t *testing.T) {
	t.Parallel()

	b := newBucket(1, 2, func() time.Time {
		return time.Date(2026, 11, 16, 3, 0, 0, 0, time.UTC)
	})
	if !b.allow() {
		t.Fatal("request 1 at burst limit was denied")
	}
	if !b.allow() {
		t.Fatal("request 2 at burst limit was denied")
	}
	if b.allow() {
		t.Fatal("request just past burst limit was allowed")
	}
}

func TestRateLimitBucketsAreIsolatedPerClientKey(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 16, 3, 0, 0, 0, time.UTC)
	clientA := newBucket(0, 1, func() time.Time { return now })
	clientB := newBucket(0, 1, func() time.Time { return now })

	if !clientA.allow() {
		t.Fatal("client A's first request was denied")
	}
	if clientA.allow() {
		t.Fatal("client A exceeded its limit")
	}
	if !clientB.allow() {
		t.Fatal("client A's requests affected client B")
	}
}

func TestRateLimitRejectedResponse(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 16, 3, 0, 0, 0, time.UTC)
	b := newBucket(0, 1, func() time.Time { return now })
	nextCalls := 0
	handler := withRateLimit(b, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusNoContent)
	}))

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/", nil))
	if first.Code != http.StatusNoContent {
		t.Fatalf("first status = %d, want %d", first.Code, http.StatusNoContent)
	}

	rejected := httptest.NewRecorder()
	handler.ServeHTTP(rejected, httptest.NewRequest(http.MethodGet, "/", nil))
	if rejected.Code != http.StatusTooManyRequests {
		t.Fatalf("rejected status = %d, want %d", rejected.Code, http.StatusTooManyRequests)
	}
	if got := rejected.Header().Get("Retry-After"); got != "1" {
		t.Errorf("Retry-After = %q, want %q", got, "1")
	}
	if got := rejected.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json; charset=utf-8")
	}
	if nextCalls != 1 {
		t.Errorf("next handler called %d times, want 1", nextCalls)
	}
}
