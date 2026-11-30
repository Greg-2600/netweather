package webhook_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
	"github.com/Greg-2600/netweather/internal/webhook"
)

type fakeSubStore struct {
	subs    []store.Subscription
	seen    map[string]bool
	listErr error
	markErr error
}

func (f *fakeSubStore) Subscriptions(context.Context, bool, int) ([]store.Subscription, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.subs, nil
}

func (f *fakeSubStore) MarkSubscriptionEvent(_ context.Context, id int64, event string) (bool, error) {
	if f.markErr != nil {
		return false, f.markErr
	}
	if f.seen == nil {
		f.seen = make(map[string]bool)
	}
	key := event + ":" + strconv.FormatInt(id, 10)
	if f.seen[key] {
		return false, nil
	}
	f.seen[key] = true
	return true, nil
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestDispatcherDeliversOncePerEvent(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	st := &fakeSubStore{subs: []store.Subscription{{ID: 1, Token: "tok-1", URL: srv.URL}}}
	d := webhook.NewDispatcher(st, testLogger())
	inc := store.Incident{ID: "inc-1", Scope: "sector", ScopeValue: "airline"}

	d.Notify(t.Context(), "incident_opened", inc)
	d.Notify(t.Context(), "incident_opened", inc)

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("deliveries = %d, want 1 (duplicate suppressed)", len(bodies))
	}
	var got struct {
		Event            string         `json:"event"`
		Incident         store.Incident `json:"incident"`
		UnsubscribeToken string         `json:"unsubscribe_token"`
	}
	if err := json.Unmarshal(bodies[0], &got); err != nil {
		t.Fatal(err)
	}
	if got.Event != "incident_opened" || got.Incident.ID != "inc-1" || got.UnsubscribeToken != "tok-1" {
		t.Fatalf("payload = %+v", got)
	}
}

func TestDispatcherSkipsOnStoreErrors(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	// A list failure means no delivery, but it must not panic.
	listFail := &fakeSubStore{listErr: errors.New("db down")}
	webhook.NewDispatcher(listFail, testLogger()).Notify(t.Context(), "incident_opened", store.Incident{ID: "inc-1"})

	// A dedupe failure skips that subscriber rather than delivering twice.
	markFail := &fakeSubStore{
		subs:    []store.Subscription{{ID: 1, Token: "tok", URL: srv.URL}},
		markErr: errors.New("write failed"),
	}
	webhook.NewDispatcher(markFail, testLogger()).Notify(t.Context(), "incident_opened", store.Incident{ID: "inc-1"})
}

func TestDispatcherToleratesDeliveryFailure(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	st := &fakeSubStore{subs: []store.Subscription{{ID: 1, Token: "tok", URL: url}}}
	d := webhook.NewDispatcher(st, testLogger())
	d.Notify(t.Context(), "incident_closed", store.Incident{ID: "inc-1"})
}

func TestNewDispatcherNilStore(t *testing.T) {
	t.Parallel()

	if d := webhook.NewDispatcher(nil, nil); d != nil {
		t.Fatal("nil store should disable the dispatcher")
	}
}

type wrapperSink struct {
	opened bool
}

func (s *wrapperSink) HasOpenIncident(context.Context, string, string) (bool, error) {
	return false, nil
}

func (s *wrapperSink) OpenIncident(context.Context, store.Incident, []string, []store.Attribution) error {
	s.opened = true
	return nil
}

func TestWrapSinkSubscriptionsNotifies(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		count++
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	st := &fakeSubStore{subs: []store.Subscription{{ID: 1, Token: "tok", URL: srv.URL}}}
	sink := &wrapperSink{}
	wrapped := webhook.WrapSinkSubscriptions(sink, webhook.NewDispatcher(st, testLogger()))
	if err := wrapped.OpenIncident(t.Context(), store.Incident{ID: "inc-1"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !sink.opened {
		t.Fatal("underlying sink not called")
	}
	mu.Lock()
	defer mu.Unlock()
	if count != 1 {
		t.Fatalf("deliveries = %d, want 1", count)
	}
}

type wrapperReconciler struct {
	open   []store.Incident
	closed string
}

func (r *wrapperReconciler) OpenIncidents(context.Context) ([]store.Incident, error) {
	return r.open, nil
}

func (r *wrapperReconciler) CloseIncident(_ context.Context, id, _ string, _ time.Time) error {
	r.closed = id
	return nil
}

func TestWrapReconcilerSubscriptionsNotifies(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		count++
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	st := &fakeSubStore{subs: []store.Subscription{{ID: 1, Token: "tok", URL: srv.URL}}}
	rec := &wrapperReconciler{open: []store.Incident{{ID: "inc-1"}}}
	wrapped := webhook.WrapReconcilerSubscriptions(rec, webhook.NewDispatcher(st, testLogger()))
	if err := wrapped.CloseIncident(t.Context(), "inc-1", "cleared", time.Now()); err != nil {
		t.Fatal(err)
	}
	if rec.closed != "inc-1" {
		t.Fatalf("underlying close = %q", rec.closed)
	}
	mu.Lock()
	defer mu.Unlock()
	if count != 1 {
		t.Fatalf("deliveries = %d, want 1", count)
	}
}

func TestWrappersWithNilDispatcher(t *testing.T) {
	t.Parallel()

	sink := &wrapperSink{}
	if got := webhook.WrapSinkSubscriptions(sink, nil); got != sink {
		t.Fatal("nil dispatcher should return the original sink")
	}
	rec := &wrapperReconciler{}
	if got := webhook.WrapReconcilerSubscriptions(rec, nil); got != rec {
		t.Fatal("nil dispatcher should return the original reconciler")
	}
}
