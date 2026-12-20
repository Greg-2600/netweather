package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

func hubsAPIFixture() *board.Memory {
	return board.NewMemory(
		board.Target{
			ID: "aus-up", Name: "Austin, TX hub — city portal", Host: "aus.example",
			Sector: "us/hub", State: board.StateUp, Stage: "http",
		},
		board.Target{
			ID: "bad", Name: "Malformed hub name", Host: "bad.example",
			Sector: "us/hub", State: board.StateDown, Stage: "http", ErrorClass: "http_timeout",
		},
		board.Target{
			ID: "chi-portal", Name: "Chicago, IL hub — city portal", Host: "chi-portal.example",
			Sector: "us/hub", State: board.StateBlocked, Stage: "http", ErrorClass: "forbidden",
		},
		board.Target{
			ID: "bos-portal", Name: "Boston, MA hub — city portal", Host: "bos-portal.example",
			Sector: "us/hub", State: board.StateBlocked, Stage: "http",
			ErrorClass: "challenge: header:x-amzn-waf-action",
		},
		board.Target{
			ID: "chi-airport", Name: "Chicago, IL hub — ORD airport", Host: "chi-airport.example",
			Sector: "us/hub", State: board.StateUp, Stage: "http",
		},
		board.Target{
			ID: "bos-up", Name: "Boston, MA hub — ferry", Host: "bos-up.example",
			Sector: "us/hub", State: board.StateUp, Stage: "http",
		},
		board.Target{
			ID: "bos-airport", Name: `Boston, MA hub — "airport", inc`,
			Host: `bos, "airport".example`, Sector: "us/hub",
			State: board.StateDown, Stage: "http", ErrorClass: "http_timeout",
			LastUp: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		},
		board.Target{
			ID: "other-sector", Name: "Chase", Host: "chase.example",
			Sector: "financial/banking", State: board.StateDown, Stage: "http",
		},
	)
}

type hubsAPIFailingSource struct{ err error }

func (f hubsAPIFailingSource) Snapshot(context.Context) ([]board.Target, error) {
	return nil, f.err
}

func TestHubsAPIReturnsPlacedEndpointsInOrder(t *testing.T) {
	t.Parallel()

	h := newBoardHandler(t, hubsAPIFixture())
	rec := do(h, http.MethodGet, "/api/v1/hubs", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		City       string `json:"city"`
		State      string `json:"state"`
		Site       string `json:"site"`
		ID         string `json:"id"`
		Host       string `json:"host"`
		StateLabel string `json:"state_label"`
		Stage      string `json:"stage"`
		ErrorClass string `json:"error_class"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 6 || env.Meta.Count != 6 {
		t.Fatalf("items = %d, meta.count = %d; want 6 placed endpoints", len(items), env.Meta.Count)
	}
	wantIDs := []string{
		"bos-airport", "bos-portal", "bos-up",
		"chi-portal", "chi-airport",
		"aus-up",
	}
	for i, want := range wantIDs {
		if items[i].ID != want {
			t.Fatalf("item %d id = %q, want %q (city-worst, endpoint-severity order)",
				i, items[i].ID, want)
		}
	}
	if got := items[0]; got.City != "Boston" || got.State != "MA" ||
		got.Site != `"airport", inc` || got.Host != `bos, "airport".example` ||
		got.StateLabel != "DOWN" || got.Stage != "http" || got.ErrorClass != "http_timeout" {
		t.Fatalf("bos-airport = %+v", got)
	}
	if got := items[1]; got.City != "Boston" || got.StateLabel != "BOT CHALLENGE" ||
		got.ErrorClass != "challenge: header:x-amzn-waf-action" {
		t.Fatalf("bos-portal = %+v", got)
	}
	if got := items[3]; got.City != "Chicago" || got.State != "IL" ||
		got.Site != "city portal" || got.StateLabel != "BLOCKED" || got.ErrorClass != "forbidden" {
		t.Fatalf("chi-portal = %+v", got)
	}
	if got := items[5]; got.City != "Austin" || got.State != "TX" || got.StateLabel != "UP" || got.ErrorClass != "" {
		t.Fatalf("aus-up = %+v", got)
	}
	for _, raw := range []string{"Malformed hub name", "bad.example", "other-sector", "Chase"} {
		if strings.Contains(rec.Body.String(), raw) {
			t.Fatalf("malformed or non-hub target leaked into the API response: %q", raw)
		}
	}
}

func TestHubsAPIEmptyListAndUnwiredSource(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{ID: "bad", Name: "Malformed hub name", Host: "bad.example", Sector: "us/hub", State: board.StateDown},
		board.Target{ID: "other", Name: "Chase", Host: "chase.example", Sector: "financial/banking", State: board.StateUp},
	)
	rec := do(newBoardHandler(t, m), http.MethodGet, "/api/v1/hubs", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if string(env.Data) != "[]" || env.Meta.Count != 0 {
		t.Fatalf("empty data = %s, meta.count = %d; want [] and 0", env.Data, env.Meta.Count)
	}

	rec = do(newHandler(t, testToken, nil), http.MethodGet, "/api/v1/hubs", testToken)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "hubs are not configured") {
		t.Fatalf("unwired source = %d %s, want 503 hubs-not-configured", rec.Code, rec.Body)
	}
}

func TestHubsAPISnapshotFailureIsUnavailable(t *testing.T) {
	t.Parallel()

	secret := "store: SELECT failed on /secret/netweather.db"
	h := newBoardHandler(t, hubsAPIFailingSource{err: errors.New(secret)})
	rec := do(h, http.MethodGet, "/api/v1/hubs", testToken)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "hubs unavailable") {
		t.Fatalf("snapshot failure = %d %s, want 503 hubs unavailable", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("snapshot failure leaked the internal error: %s", rec.Body)
	}
}

func TestHubsAPIMethodAndAuth(t *testing.T) {
	t.Parallel()

	h := newBoardHandler(t, hubsAPIFixture())
	rec := do(h, http.MethodGet, "/api/v1/hubs", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	rec = do(h, http.MethodPost, "/api/v1/hubs", testToken)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q, want 405 GET, HEAD", rec.Code, rec.Header().Get("Allow"))
	}
	rec = do(h, http.MethodHead, "/api/v1/hubs", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD = %d, want 200", rec.Code)
	}
}
