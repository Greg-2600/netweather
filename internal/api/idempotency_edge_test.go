package api //nolint:testpackage // white-box tests inject the store's clock

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func idempotencyStoreSize(s *idempotencyStore) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func TestWithIdempotencyKeyEdgeCases(t *testing.T) {
	t.Parallel()

	const (
		firstBody  = "result-1"
		secondBody = "result-2"
	)

	type request struct {
		method string
		path   string
		key    string
		// hasKey distinguishes an absent header from a present empty one.
		hasKey bool
	}

	type response struct {
		status   int
		body     string
		replayed bool
	}

	tests := []struct {
		name       string
		requests   []request
		want       []response
		wantCalls  int
		wantStored int
	}{
		{
			name: "repeated key replays first response",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: "abc", hasKey: true},
				{method: http.MethodPost, path: "/items", key: "abc", hasKey: true},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
				{status: http.StatusCreated, body: firstBody, replayed: true},
			},
			wantCalls:  1,
			wantStored: 1,
		},
		{
			name: "different keys execute independently",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: "first", hasKey: true},
				{method: http.MethodPost, path: "/items", key: "second", hasKey: true},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
				{status: http.StatusCreated, body: secondBody},
			},
			wantCalls:  2,
			wantStored: 2,
		},
		{
			name: "missing key is not stored",
			requests: []request{
				{method: http.MethodPost, path: "/items"},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
			},
			wantCalls: 1,
		},
		{
			name: "empty header is treated as missing",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: "", hasKey: true},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
			},
			wantCalls: 1,
		},
		{
			name: "whitespace-only key is treated as missing",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: " \t ", hasKey: true},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
			},
			wantCalls: 1,
		},
		{
			name: "key at length limit is accepted and replayed",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: strings.Repeat("k", 128), hasKey: true},
				{method: http.MethodPost, path: "/items", key: strings.Repeat("k", 128), hasKey: true},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
				{status: http.StatusCreated, body: firstBody, replayed: true},
			},
			wantCalls:  1,
			wantStored: 1,
		},
		{
			name: "oversized key is rejected before handler",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: strings.Repeat("k", 129), hasKey: true},
			},
			want: []response{
				{status: http.StatusBadRequest},
			},
			wantCalls: 0,
		},
		{
			name: "surrounding whitespace is trimmed before scoping",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: "  abc  ", hasKey: true},
				{method: http.MethodPost, path: "/items", key: "abc", hasKey: true},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
				{status: http.StatusCreated, body: firstBody, replayed: true},
			},
			wantCalls:  1,
			wantStored: 1,
		},
		{
			name: "same key on different paths is scoped separately",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: "abc", hasKey: true},
				{method: http.MethodPost, path: "/other", key: "abc", hasKey: true},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
				{status: http.StatusCreated, body: secondBody},
			},
			wantCalls:  2,
			wantStored: 2,
		},
		{
			name: "same key on different methods is scoped separately",
			requests: []request{
				{method: http.MethodPost, path: "/items", key: "abc", hasKey: true},
				{method: http.MethodPut, path: "/items", key: "abc", hasKey: true},
			},
			want: []response{
				{status: http.StatusCreated, body: firstBody},
				{status: http.StatusCreated, body: secondBody},
			},
			wantCalls:  2,
			wantStored: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			store := newIdempotencyStore()
			store.now = func() time.Time {
				return time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			}
			var calls atomic.Int32
			h := withIdempotency(store, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				n := calls.Add(1)
				w.Header().Set("X-Result", "created")
				w.WriteHeader(http.StatusCreated)
				_, _ = fmt.Fprintf(w, "result-%d", n)
			}))

			for i, reqSpec := range tc.requests {
				req := httptest.NewRequest(reqSpec.method, reqSpec.path, nil)
				if reqSpec.hasKey {
					req.Header.Set("Idempotency-Key", reqSpec.key)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)

				want := tc.want[i]
				if rec.Code != want.status {
					t.Fatalf("request %d status = %d, want %d", i, rec.Code, want.status)
				}
				replayed := rec.Header().Get("Idempotent-Replayed") == "true"
				if replayed != want.replayed {
					t.Fatalf("request %d replayed = %v, want %v", i, replayed, want.replayed)
				}
				if want.body != "" {
					if got := rec.Body.String(); got != want.body {
						t.Fatalf("request %d body = %q, want %q", i, got, want.body)
					}
					if got := rec.Header().Get("X-Result"); got != "created" {
						t.Fatalf("request %d X-Result = %q, want created", i, got)
					}
				}
			}

			if got := int(calls.Load()); got != tc.wantCalls {
				t.Fatalf("handler calls = %d, want %d", got, tc.wantCalls)
			}
			if got := idempotencyStoreSize(store); got != tc.wantStored {
				t.Fatalf("stored entries = %d, want %d", got, tc.wantStored)
			}
		})
	}
}

func TestWithIdempotencyExpiryBoundaries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		advance    time.Duration
		wantReplay bool
		wantCalls  int
	}{
		{
			name:       "just before expiry replays",
			advance:    idempotencyTTL - time.Nanosecond,
			wantReplay: true,
			wantCalls:  1,
		},
		{
			name:       "exactly at expiry executes again",
			advance:    idempotencyTTL,
			wantReplay: false,
			wantCalls:  2,
		},
		{
			name:       "after expiry executes again",
			advance:    idempotencyTTL + time.Second,
			wantReplay: false,
			wantCalls:  2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			store := newIdempotencyStore()
			store.now = func() time.Time { return now }
			var calls atomic.Int32
			h := withIdempotency(store, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				n := calls.Add(1)
				w.WriteHeader(http.StatusCreated)
				_, _ = fmt.Fprintf(w, "result-%d", n)
			}))

			first := httptest.NewRequest(http.MethodPost, "/items", nil)
			first.Header.Set("Idempotency-Key", "expiry-key")
			firstRec := httptest.NewRecorder()
			h.ServeHTTP(firstRec, first)
			if firstRec.Code != http.StatusCreated || firstRec.Body.String() != "result-1" {
				t.Fatalf("first response = %d %q", firstRec.Code, firstRec.Body.String())
			}

			now = now.Add(tc.advance)
			second := httptest.NewRequest(http.MethodPost, "/items", nil)
			second.Header.Set("Idempotency-Key", "expiry-key")
			secondRec := httptest.NewRecorder()
			h.ServeHTTP(secondRec, second)

			replayed := secondRec.Header().Get("Idempotent-Replayed") == "true"
			if replayed != tc.wantReplay {
				t.Fatalf("replayed = %v, want %v", replayed, tc.wantReplay)
			}
			if got := int(calls.Load()); got != tc.wantCalls {
				t.Fatalf("handler calls = %d, want %d", got, tc.wantCalls)
			}
			if tc.wantReplay {
				if got := secondRec.Body.String(); got != "result-1" {
					t.Fatalf("replayed body = %q, want result-1", got)
				}
			} else if got := secondRec.Body.String(); got != "result-2" {
				t.Fatalf("fresh body = %q, want result-2", got)
			}
		})
	}
}

func TestIdempotencyStoreEvictsExpiredEntriesBeforeLiveOnes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	store := newIdempotencyStore()
	store.now = func() time.Time { return now }
	store.cap = 2

	store.put("old-1", idempotencyEntry{status: http.StatusOK})
	store.put("old-2", idempotencyEntry{status: http.StatusOK})

	now = now.Add(idempotencyTTL)
	store.put("fresh", idempotencyEntry{status: http.StatusCreated})

	if got := idempotencyStoreSize(store); got != 1 {
		t.Fatalf("stored entries = %d, want 1", got)
	}
	if _, ok := store.get("old-1"); ok {
		t.Fatal("expired entry old-1 survived capacity eviction")
	}
	if _, ok := store.get("old-2"); ok {
		t.Fatal("expired entry old-2 survived capacity eviction")
	}
	if entry, ok := store.get("fresh"); !ok || entry.status != http.StatusCreated {
		t.Fatalf("fresh entry = %+v, ok = %v", entry, ok)
	}
}

func TestWithIdempotencyConcurrentTable(t *testing.T) {
	t.Parallel()

	const concurrency = 32

	tests := []struct {
		name      string
		sameKey   bool
		wantCalls func(total int) bool
	}{
		{
			name:    "different keys all execute once",
			sameKey: false,
			wantCalls: func(total int) bool {
				return total == concurrency
			},
		},
		{
			name:    "same key does not corrupt store",
			sameKey: true,
			wantCalls: func(total int) bool {
				return total >= 1 && total <= concurrency
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			store := newIdempotencyStore()
			var calls atomic.Int32
			h := withIdempotency(store, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				n := calls.Add(1)
				w.Header().Set("X-Result", "created")
				w.WriteHeader(http.StatusCreated)
				_, _ = fmt.Fprintf(w, "result-%d", n)
			}))

			type result struct {
				key      string
				status   int
				body     string
				replayed bool
				header   string
			}
			results := make([]result, concurrency)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := 0; i < concurrency; i++ {
				key := fmt.Sprintf("key-%d", i)
				if tc.sameKey {
					key = "shared"
				}
				wg.Add(1)
				go func(index int, key string) {
					defer wg.Done()
					<-start
					req := httptest.NewRequest(http.MethodPost, "/items", nil)
					req.Header.Set("Idempotency-Key", key)
					rec := httptest.NewRecorder()
					h.ServeHTTP(rec, req)
					results[index] = result{
						key:      key,
						status:   rec.Code,
						body:     rec.Body.String(),
						replayed: rec.Header().Get("Idempotent-Replayed") == "true",
						header:   rec.Header().Get("X-Result"),
					}
				}(i, key)
			}
			close(start)
			wg.Wait()

			byKey := make(map[string]string, concurrency)
			for i, res := range results {
				if res.status != http.StatusCreated {
					t.Fatalf("result %d status = %d, want %d", i, res.status, http.StatusCreated)
				}
				if !strings.HasPrefix(res.body, "result-") {
					t.Fatalf("result %d body = %q, want result prefix", i, res.body)
				}
				if res.header != "created" {
					t.Fatalf("result %d X-Result = %q, want created", i, res.header)
				}
				if !tc.sameKey && res.replayed {
					t.Fatalf("result %d with a unique key was replayed", i)
				}
				if _, exists := byKey[res.key]; !exists {
					byKey[res.key] = res.body
				}
			}

			totalCalls := int(calls.Load())
			if !tc.wantCalls(totalCalls) {
				t.Fatalf("handler calls = %d, want predicate to hold", totalCalls)
			}

			wantStored := concurrency
			if tc.sameKey {
				wantStored = 1
			}
			if got := idempotencyStoreSize(store); got != wantStored {
				t.Fatalf("stored entries = %d, want %d", got, wantStored)
			}

			for key, body := range byKey {
				req := httptest.NewRequest(http.MethodPost, "/items", nil)
				req.Header.Set("Idempotency-Key", key)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusCreated {
					t.Fatalf("replay %q status = %d, want %d", key, rec.Code, http.StatusCreated)
				}
				if rec.Header().Get("Idempotent-Replayed") != "true" {
					t.Fatalf("replay %q missing Idempotent-Replayed header", key)
				}
				if tc.sameKey {
					if !strings.HasPrefix(rec.Body.String(), "result-") {
						t.Fatalf("replay %q body = %q, want result prefix", key, rec.Body.String())
					}
				} else if got := rec.Body.String(); got != body {
					t.Fatalf("replay %q body = %q, want %q", key, got, body)
				}
			}
			if got := int(calls.Load()); got != totalCalls {
				t.Fatalf("handler calls after replays = %d, want unchanged %d", got, totalCalls)
			}
		})
	}
}
