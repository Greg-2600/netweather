package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

type recordingTargetChanges struct {
	changes []store.StateChange
	err     error
	target  string
	vantage string
	limit   int
}

func (f *recordingTargetChanges) StateChanges(_ context.Context, targetID, vantageID string, limit int) ([]store.StateChange, error) {
	f.target = targetID
	f.vantage = vantageID
	f.limit = limit
	if f.err != nil {
		return nil, f.err
	}
	return f.changes, nil
}

func TestTargetChangesReturnsNewestFirstTransitions(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 1, 0, 0, time.UTC)
	reader := &recordingTargetChanges{changes: []store.StateChange{
		{
			TS:     base,
			From:   state.Up,
			To:     state.Down,
			Reason: `certificate expired, "renew" now`,
		},
		{
			TS:     base.Add(-time.Hour).In(time.FixedZone("CET", 2*60*60)),
			From:   state.Down,
			To:     state.UpReachability,
			Reason: "semantic ok\nnext line",
		},
		{
			TS:     base.Add(-2 * time.Hour),
			From:   state.Unknown,
			To:     state.Blocked,
			Reason: "bot challenge",
		},
	}}

	h := targetReadsHandler(t, api.Deps{Probes: &historyProbes{exists: true}, Changes: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/t1/changes", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		ChangedAt string `json:"changed_at"`
		From      string `json:"from"`
		To        string `json:"to"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || env.Meta.Count != 3 {
		t.Fatalf("changes = %+v, meta.count = %d", items, env.Meta.Count)
	}
	want := []struct {
		at, from, to, reason string
	}{
		{"2026-12-15T12:01:00Z", "Up", "Down", `certificate expired, "renew" now`},
		{"2026-12-15T11:01:00Z", "Down", "Up (reachability only)", "semantic ok\nnext line"},
		{"2026-12-15T10:01:00Z", "Unknown", "Blocked", "bot challenge"},
	}
	for i, w := range want {
		got := items[i]
		if got.ChangedAt != w.at || got.From != w.from || got.To != w.to || got.Reason != w.reason {
			t.Errorf("change %d = %+v, want %+v", i, got, w)
		}
	}

	if reader.target != "t1" {
		t.Errorf("target = %q, want t1", reader.target)
	}
	if reader.vantage != "local" {
		t.Errorf("vantage = %q, want local", reader.vantage)
	}
	if reader.limit != 20 {
		t.Errorf("limit = %d, want 20", reader.limit)
	}
}

func TestTargetChangesEmptyIsAnEmptyList(t *testing.T) {
	t.Parallel()

	reader := &recordingTargetChanges{}
	h := targetReadsHandler(t, api.Deps{Probes: &historyProbes{exists: true}, Changes: reader})
	rec := do(h, http.MethodGet, "/api/v1/targets/t1/changes", testToken)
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
}

func TestTargetChangesCapsAtThePageLimit(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	changes := make([]store.StateChange, 25)
	for i := range changes {
		changes[i] = store.StateChange{
			TS:     base.Add(-time.Duration(i) * time.Minute),
			From:   state.Up,
			To:     state.Down,
			Reason: "probe failed",
		}
	}
	h := targetReadsHandler(t, api.Deps{
		Probes:  &historyProbes{exists: true},
		Changes: &recordingTargetChanges{changes: changes},
	})
	rec := do(h, http.MethodGet, "/api/v1/targets/t1/changes", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 20 || env.Meta.Count != 20 {
		t.Fatalf("changes = %d, meta.count = %d; want 20", len(items), env.Meta.Count)
	}
}

func TestTargetChangesUnknownTargetIsNotFound(t *testing.T) {
	t.Parallel()

	h := targetReadsHandler(t, api.Deps{
		Probes:  &historyProbes{exists: false},
		Changes: &recordingTargetChanges{},
	})
	rec := do(h, http.MethodGet, "/api/v1/targets/missing/changes", testToken)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/a/b/changes", testToken)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("extra path segment status = %d, want 404", rec.Code)
	}
}

func TestTargetChangesFailuresAreUnavailable(t *testing.T) {
	t.Parallel()

	unwired := targetReadsHandler(t, api.Deps{Probes: &historyProbes{exists: true}})
	rec := do(unwired, http.MethodGet, "/api/v1/targets/t1/changes", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired changes status = %d, want 503", rec.Code)
	}

	noLookup := targetReadsHandler(t, api.Deps{Changes: &recordingTargetChanges{}})
	rec = do(noLookup, http.MethodGet, "/api/v1/targets/t1/changes", testToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired target lookup status = %d, want 503", rec.Code)
	}

	tests := []struct {
		name    string
		probes  *historyProbes
		changes *recordingTargetChanges
	}{
		{
			name:    "target lookup fails",
			probes:  &historyProbes{exists: true, existsErr: errors.New("db down")},
			changes: &recordingTargetChanges{},
		},
		{
			name:    "changes read fails",
			probes:  &historyProbes{exists: true},
			changes: &recordingTargetChanges{err: errors.New("db down")},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := targetReadsHandler(t, api.Deps{Probes: tc.probes, Changes: tc.changes})
			rec := do(h, http.MethodGet, "/api/v1/targets/t1/changes", testToken)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
			}
		})
	}
}

func TestTargetChangesMethodAndAuth(t *testing.T) {
	t.Parallel()

	h := targetReadsHandler(t, api.Deps{
		Probes:  &historyProbes{exists: true},
		Changes: &recordingTargetChanges{},
	})
	rec := do(h, http.MethodPost, "/api/v1/targets/t1/changes", testToken)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
	rec = do(h, http.MethodGet, "/api/v1/targets/t1/changes", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
}
