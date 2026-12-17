package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordingFeedStatusReader struct {
	states      []store.FeedState
	statesErr   error
	stateCalls  int
	eventCalls  int
	eventErr    error
	eventResult []store.ExternalEvent
}

func (r *recordingFeedStatusReader) FeedStates(context.Context) ([]store.FeedState, error) {
	r.stateCalls++
	if r.statesErr != nil {
		return nil, r.statesErr
	}
	return r.states, nil
}

func (r *recordingFeedStatusReader) ExternalEvents(context.Context, int) ([]store.ExternalEvent, error) {
	r.eventCalls++
	if r.eventErr != nil {
		return nil, r.eventErr
	}
	return r.eventResult, nil
}

func TestFeedStatusReturnsPageRows(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	freshAt := now.Add(-time.Minute)
	staleAt := now.Add(-2 * time.Hour)
	nextPoll := now.Add(5 * time.Minute)
	reader := &recordingFeedStatusReader{
		states: []store.FeedState{
			{
				Feed: "status-page", LastOKAt: staleAt, LastErr: "upstream 503",
				ConsecutiveFailures: 3, NextPollAt: nextPoll,
			},
			{
				Feed: "radar", LastOKAt: freshAt, LastErr: "timeout",
				ConsecutiveFailures: 1,
			},
			{Feed: "ioda", LastOKAt: freshAt},
			{Feed: "atlas"},
		},
		eventErr: errors.New("the status endpoint must not read events"),
	}
	h := newFeedsHandler(t, reader)

	rec := do(h, http.MethodGet, "/api/v1/feeds/status", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}
	if reader.stateCalls != 1 || reader.eventCalls != 0 {
		t.Fatalf("calls state=%d events=%d, want one state read and no event read",
			reader.stateCalls, reader.eventCalls)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Feed                string `json:"feed"`
		LastOKAt            string `json:"last_ok_at"`
		NextPollAt          string `json:"next_poll_at"`
		ConsecutiveFailures int    `json:"consecutive_failures"`
		Status              string `json:"status"`
		LastError           string `json:"last_error"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || env.Meta.Count != 4 {
		t.Fatalf("items = %+v, meta.count = %d; want 4 rows", items, env.Meta.Count)
	}
	if got, want := []string{items[0].Feed, items[1].Feed, items[2].Feed, items[3].Feed},
		[]string{"status-page", "radar", "ioda", "atlas"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("order = %q, want %q", got, want)
	}
	if got := items[0]; got.LastOKAt != staleAt.Format(time.RFC3339) ||
		got.NextPollAt != nextPoll.Format(time.RFC3339) ||
		got.ConsecutiveFailures != 3 || got.Status != "stale" ||
		got.LastError != "upstream 503" {
		t.Fatalf("stale row = %+v", got)
	}
	if got := items[1]; got.LastOKAt != freshAt.Format(time.RFC3339) ||
		got.NextPollAt != "" || got.ConsecutiveFailures != 1 ||
		got.Status != "error" || got.LastError != "timeout" {
		t.Fatalf("error row = %+v", got)
	}
	if got := items[2]; got.LastOKAt != freshAt.Format(time.RFC3339) ||
		got.NextPollAt != "" || got.ConsecutiveFailures != 0 ||
		got.Status != "ok" || got.LastError != "" {
		t.Fatalf("ok row = %+v", got)
	}
	if got := items[3]; got.LastOKAt != "" || got.NextPollAt != "" ||
		got.ConsecutiveFailures != 0 || got.Status != "stale" || got.LastError != "" {
		t.Fatalf("never-ok row = %+v", got)
	}
}

func TestFeedStatusEmptyIsEmptyList(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		reader api.FeedReader
	}{
		{name: "no states", reader: &recordingFeedStatusReader{}},
		{name: "no provider", reader: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := do(newFeedsHandler(t, tc.reader), http.MethodGet, "/api/v1/feeds/status", testToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
			var env dataEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if string(env.Data) != "[]" || env.Meta.Count != 0 {
				t.Fatalf("data = %s, meta.count = %d; want [] and 0", env.Data, env.Meta.Count)
			}
			if strings.Contains(rec.Body.String(), "ioda") || strings.Contains(rec.Body.String(), "stale") {
				t.Fatalf("empty list was padded with invented rows: %s", rec.Body)
			}
		})
	}
}

func TestFeedStatusFailureIsUnavailable(t *testing.T) {
	t.Parallel()

	const secret = "store: SELECT failed on /secret/netweather.db"
	reader := &recordingFeedStatusReader{statesErr: errors.New(secret)}
	rec := do(newFeedsHandler(t, reader), http.MethodGet, "/api/v1/feeds/status", testToken)
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "feeds unavailable") {
		t.Fatalf("body = %s, want feeds unavailable message", rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "SELECT") {
		t.Fatalf("state failure leaked the internal error: %s", rec.Body)
	}
	if reader.eventCalls != 0 {
		t.Fatalf("state failure still read events: %d calls", reader.eventCalls)
	}
}

func TestFeedStatusMethodAndAuth(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	reader := &recordingFeedStatusReader{states: []store.FeedState{
		{Feed: "ioda", LastOKAt: now},
	}}
	h := newFeedsHandler(t, reader)

	rec := do(h, http.MethodPost, "/api/v1/feeds/status", testToken)
	assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/feeds/status", "")
	assertJSONError(t, rec, http.StatusUnauthorized, api.CodeUnauthorized)
	rec = do(h, http.MethodHead, "/api/v1/feeds/status", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}
