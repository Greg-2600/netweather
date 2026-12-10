package api //nolint:testpackage // white-box tests cover middleware and helper branches

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

func TestRequestIDFromWithoutAContextValue(t *testing.T) {
	t.Parallel()

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := requestIDFrom(r); got != "" {
		t.Fatalf("requestIDFrom = %q, want an empty id", got)
	}
}

func TestWithRecoverTurnsAPanicIntoA500(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := withRecover(logger, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var env ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if env.Error.Code != CodeInternal {
		t.Fatalf("error code = %q, want %q", env.Error.Code, CodeInternal)
	}
}

func TestNewBucketDefaultsBurstAndClock(t *testing.T) {
	t.Parallel()

	b := newBucket(1, 0, nil)
	if b.burst != 1 || b.tokens != 1 {
		t.Fatalf("burst = %v, tokens = %v, want a one-token burst", b.burst, b.tokens)
	}
	if b.now == nil {
		t.Fatal("a nil clock was not replaced")
	}
	if !b.allow() {
		t.Fatal("the default burst should allow the first request")
	}
}

func TestErrTextFallsBackWithoutAnError(t *testing.T) {
	t.Parallel()

	if got := errText(nil); got != "no detail" {
		t.Fatalf("errText(nil) = %q, want %q", got, "no detail")
	}
	if got := errText(errors.New("connection refused")); got != "connection refused" {
		t.Fatalf("errText(err) = %q", got)
	}
}

func TestSameTargetSetComparesIDs(t *testing.T) {
	t.Parallel()

	up := sseStates{"a": {State: "up"}, "b": {State: "down"}}
	if !sameTargetSet(up, sseStates{"b": {State: "down"}, "a": {State: "up"}}) {
		t.Fatal("the same ids in a different order compared unequal")
	}
	if sameTargetSet(up, sseStates{"a": {State: "up"}}) {
		t.Fatal("a shorter set compared equal")
	}
	if sameTargetSet(up, sseStates{"a": {State: "up"}, "c": {State: "down"}}) {
		t.Fatal("a different id compared equal")
	}
}

func TestIdempotencyStoreDropsExpiredEntriesAtCapacity(t *testing.T) {
	t.Parallel()

	store := newIdempotencyStore()
	store.cap = 2
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }

	store.put("old-1", idempotencyEntry{status: http.StatusOK})
	store.put("old-2", idempotencyEntry{status: http.StatusOK})

	now = now.Add(idempotencyTTL + time.Second)
	store.put("new", idempotencyEntry{status: http.StatusCreated})

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.entries) != 1 {
		t.Fatalf("entries = %d, want the expired pair replaced by one", len(store.entries))
	}
	if _, ok := store.entries["new"]; !ok {
		t.Fatalf("entries = %v, want the newest entry kept", store.entries)
	}
}

func TestCaptureWriterTruncatesAWriteThatCrossesTheCap(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	w := &captureWriter{ResponseWriter: rec}

	room := maxIdempotentBody - 2
	if _, err := w.Write([]byte(strings.Repeat("a", room))); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("bbbbb")); err != nil {
		t.Fatal(err)
	}

	if !w.capped {
		t.Fatal("a write past the remaining room did not cap the capture")
	}
	if w.body.Len() != maxIdempotentBody {
		t.Fatalf("captured %d bytes, want %d", w.body.Len(), maxIdempotentBody)
	}
	if rec.Body.Len() != room+5 {
		t.Fatalf("client received %d bytes, want %d", rec.Body.Len(), room+5)
	}
}

func TestIdempotencyReplaySkipsContentLength(t *testing.T) {
	t.Parallel()

	store := newIdempotencyStore()
	store.put("POST /x replay", idempotencyEntry{
		status: http.StatusOK,
		header: http.Header{
			"Content-Length": {"999"},
			"X-Test":         {"yes"},
		},
		body: []byte("ok"),
	})

	called := false
	h := withIdempotency(store, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	req.Header.Set("Idempotency-Key", "replay")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if called {
		t.Fatal("a replay reached the handler")
	}
	if got := rec.Header().Get("X-Test"); got != "yes" {
		t.Fatalf("X-Test = %q, want the stored header", got)
	}
	if got := rec.Header().Get("Content-Length"); got == "999" {
		t.Fatal("the stored Content-Length was replayed")
	}
	if rec.Body.String() != "ok" {
		t.Fatalf("body = %q, want ok", rec.Body.String())
	}
}

func TestIdempotencyCachesAHandlerThatWritesNothing(t *testing.T) {
	t.Parallel()

	store := newIdempotencyStore()
	calls := 0
	h := withIdempotency(store, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls++
	}))

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		req.Header.Set("Idempotency-Key", "empty")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want the implicit 200", rec.Code)
		}
		if i == 1 && rec.Header().Get("Idempotent-Replayed") != "true" {
			t.Fatal("the empty response was not replayed")
		}
	}
	if calls != 1 {
		t.Fatalf("handler ran %d times, want one cached response", calls)
	}
}

type coverageMaintenance struct{}

func (coverageMaintenance) CreateMaintenanceWindow(context.Context, string, string, time.Time, time.Time) (int64, error) {
	return 1, nil
}

func (coverageMaintenance) CompleteMaintenanceWindow(context.Context, int64, time.Time) error {
	return nil
}

func (coverageMaintenance) MaintenanceWindows(context.Context, int) ([]store.MaintenanceWindow, error) {
	return nil, nil
}

func TestMaintenanceHandlersCoverMissingServiceAndBadInput(t *testing.T) {
	t.Parallel()

	bare := &server{}
	rec := httptest.NewRecorder()
	bare.handleMaintenanceList(rec, httptest.NewRequest(http.MethodGet, "/api/v1/maintenance?limit=nope", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired list = %d, want 503", rec.Code)
	}

	rec = httptest.NewRecorder()
	bare.handleMaintenanceCreate(rec, httptest.NewRequest(http.MethodPost, "/api/v1/maintenance", strings.NewReader(`{}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired create = %d, want 503", rec.Code)
	}

	rec = httptest.NewRecorder()
	bare.handleMaintenanceComplete(rec, httptest.NewRequest(http.MethodPost, "/api/v1/maintenance/1/complete", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired complete = %d, want 503", rec.Code)
	}

	withService := &server{deps: Deps{Maintenance: coverageMaintenance{}}}
	rec = httptest.NewRecorder()
	withService.handleMaintenanceList(rec, httptest.NewRequest(http.MethodGet, "/api/v1/maintenance?limit=nope", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit = %d, want 400", rec.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/maintenance", strings.NewReader(strings.Repeat("x", maxActionBody+1)))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	withService.handleMaintenanceCreate(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized create = %d, want 413", rec.Code)
	}

	rec = httptest.NewRecorder()
	withService.handleMaintenanceComplete(rec, httptest.NewRequest(http.MethodPost, "/api/v1/maintenance/not-a-number/complete", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("invalid complete id = %d, want 404", rec.Code)
	}
}
