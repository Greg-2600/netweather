package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

type fakeSubscriptions struct {
	rows         []store.Subscription
	createErr    error
	listErr      error
	disableErr   error
	disabledName string
}

func (f *fakeSubscriptions) CreateSubscription(_ context.Context, token, url string, at time.Time) (int64, error) {
	if f.createErr != nil {
		return 0, f.createErr
	}
	f.rows = append(f.rows, store.Subscription{ID: int64(len(f.rows) + 1), Token: token, URL: url, CreatedAt: at})
	return int64(len(f.rows)), nil
}

func (f *fakeSubscriptions) Subscriptions(_ context.Context, activeOnly bool, _ int) ([]store.Subscription, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if !activeOnly {
		return f.rows, nil
	}
	out := make([]store.Subscription, 0, len(f.rows))
	for _, row := range f.rows {
		if row.DisabledAt.IsZero() {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeSubscriptions) DisableSubscription(_ context.Context, token string, at time.Time) error {
	if f.disableErr != nil {
		return f.disableErr
	}
	for i := range f.rows {
		if f.rows[i].Token == token {
			f.disabledName = token
			if f.rows[i].DisabledAt.IsZero() {
				f.rows[i].DisabledAt = at
			}
			return nil
		}
	}
	return sql.ErrNoRows
}

func newSubscriptionHandler(t *testing.T, subs api.Subscriptions) http.Handler {
	t.Helper()

	h, err := api.New(
		api.Config{Listen: "127.0.0.1:2600", Token: testToken},
		api.Deps{
			Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
			Subscriptions: subs,
			Version:       "test",
			Commit:        "deadbeef",
			StartedAt:     time.Now(),
		},
	)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	return h
}

type subscriptionItemTest struct {
	ID         int64  `json:"id"`
	Token      string `json:"token"`
	URL        string `json:"url"`
	CreatedAt  string `json:"created_at"`
	State      string `json:"state"`
	DisabledAt string `json:"disabled_at"`
}

func TestSubscriptionAPICreateAndList(t *testing.T) {
	t.Parallel()

	fake := &fakeSubscriptions{}
	h := newSubscriptionHandler(t, fake)
	rec := maintenanceRequest(t, h, http.MethodPost, "/api/v1/subscriptions", `{"url":"https://example.com/hook"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var created subscriptionItemTest
	if err := json.Unmarshal(env.Data, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != 1 || created.URL != "https://example.com/hook" || created.State != "active" ||
		len(created.Token) != 64 || created.CreatedAt == "" {
		t.Fatalf("created = %+v", created)
	}

	rec = do(h, http.MethodGet, "/api/v1/subscriptions", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, body=%s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var listed []subscriptionItemTest
	if err := json.Unmarshal(env.Data, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Token != created.Token || listed[0].State != "active" {
		t.Fatalf("listed = %+v", listed)
	}
}

func TestSubscriptionAPIRejectsBadInput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
	}{
		{"empty", `{"url":""}`},
		{"scheme", `{"url":"ftp://example.com/hook"}`},
		{"relative", `{"url":"/hook"}`},
		{"userinfo", `{"url":"https://user:pass@example.com/hook"}`},
		{"fragment", `{"url":"https://example.com/hook#frag"}`},
		{"malformed", `{"url":`},
		{"unknown field", `{"url":"https://example.com","extra":1}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeSubscriptions{}
			rec := maintenanceRequest(t, newSubscriptionHandler(t, fake), http.MethodPost, "/api/v1/subscriptions", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
			if len(fake.rows) != 0 {
				t.Fatalf("bad input created a row: %+v", fake.rows)
			}
		})
	}

	h := newSubscriptionHandler(t, &fakeSubscriptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subscriptions", strings.NewReader(`{"url":"https://example.com"}`))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("non-json content type = %d, want 415", rec.Code)
	}
}

func TestSubscriptionAPIUnsubscribe(t *testing.T) {
	t.Parallel()

	fake := &fakeSubscriptions{}
	h := newSubscriptionHandler(t, fake)
	rec := maintenanceRequest(t, h, http.MethodPost, "/api/v1/subscriptions", `{"url":"https://example.com/hook"}`)
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var created subscriptionItemTest
	if err := json.Unmarshal(env.Data, &created); err != nil {
		t.Fatal(err)
	}

	path := "/api/v1/subscriptions/" + created.Token + "/unsubscribe"
	rec = maintenanceRequest(t, h, http.MethodPost, path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unsubscribe status = %d, body=%s", rec.Code, rec.Body)
	}
	if fake.disabledName != created.Token {
		t.Fatalf("disabled token = %q, want %q", fake.disabledName, created.Token)
	}

	rec = do(h, http.MethodGet, "/api/v1/subscriptions", testToken)
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var listed []subscriptionItemTest
	if err := json.Unmarshal(env.Data, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].State != "unsubscribed" || listed[0].DisabledAt == "" {
		t.Fatalf("listed after unsubscribe = %+v", listed)
	}

	if rec := maintenanceRequest(t, h, http.MethodPost, "/api/v1/subscriptions/missing/unsubscribe", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown unsubscribe = %d, want 404", rec.Code)
	}
	if rec := maintenanceRequest(t, h, http.MethodPost, "/api/v1/subscriptions/abc", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path = %d, want 404", rec.Code)
	}
	if rec := do(h, http.MethodGet, path, testToken); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET unsubscribe = %d, want 405", rec.Code)
	}
}

func TestSubscriptionAPIFailurePaths(t *testing.T) {
	t.Parallel()

	fake := &fakeSubscriptions{}
	h := newSubscriptionHandler(t, fake)
	if rec := maintenanceRequest(t, h, http.MethodPut, "/api/v1/subscriptions", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT collection = %d, want 405", rec.Code)
	}

	fake.listErr = errors.New("db down")
	if rec := do(h, http.MethodGet, "/api/v1/subscriptions", testToken); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("list failure = %d, want 503", rec.Code)
	}
	fake.createErr = errors.New("db down")
	if rec := maintenanceRequest(t, h, http.MethodPost, "/api/v1/subscriptions", `{"url":"https://example.com"}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("create failure = %d, want 503", rec.Code)
	}
	fake.disableErr = errors.New("db down")
	if rec := maintenanceRequest(t, h, http.MethodPost, "/api/v1/subscriptions/tok/unsubscribe", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disable failure = %d, want 503", rec.Code)
	}
}

func TestSubscriptionAPINotConfigured(t *testing.T) {
	t.Parallel()

	h := newSubscriptionHandler(t, nil)
	if rec := do(h, http.MethodGet, "/api/v1/subscriptions", testToken); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("list not configured = %d, want 503", rec.Code)
	}
	if rec := maintenanceRequest(t, h, http.MethodPost, "/api/v1/subscriptions", `{"url":"https://example.com"}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("create not configured = %d, want 503", rec.Code)
	}
	if rec := maintenanceRequest(t, h, http.MethodPost, "/api/v1/subscriptions/tok/unsubscribe", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unsubscribe not configured = %d, want 503", rec.Code)
	}
}

func TestSubscriptionCapabilityIsRuntimeTruth(t *testing.T) {
	t.Parallel()

	bare := metaCapabilities(t, api.Deps{})
	if hasCapability(bare, "subscriptions") {
		t.Fatalf("bare instance advertises subscriptions: %v", bare)
	}
	wired := metaCapabilities(t, api.Deps{Subscriptions: &fakeSubscriptions{}})
	if !hasCapability(wired, "subscriptions") {
		t.Fatalf("wired subscriptions not advertised: %v", wired)
	}
}
