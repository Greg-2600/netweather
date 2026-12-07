package web_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/ihi"
	"github.com/Greg-2600/netweather/internal/web"
)

type countingAtlasSource struct {
	inner board.Source
	calls atomic.Int64
}

func (s *countingAtlasSource) Snapshot(ctx context.Context) ([]board.Target, error) {
	s.calls.Add(1)
	return s.inner.Snapshot(ctx)
}

type countingAtlasHealth struct {
	index ihi.Index
	calls atomic.Int64
}

func (h *countingAtlasHealth) Build(context.Context) ihi.Index {
	h.calls.Add(1)
	return h.index
}

// TestAtlasReadsFleetAndHealthOnce pins the shared read path: the board, map,
// world, and hub sections used to take their own snapshot, and the board chip
// and IHI section used to build the index separately. One render must do each
// expensive read once.
func TestAtlasReadsFleetAndHealthOnce(t *testing.T) {
	t.Parallel()

	fleet := atlasFixture()
	source := &countingAtlasSource{inner: fleet}
	health := &countingAtlasHealth{index: ihi.Index{
		Score: 75,
		Parts: []ihi.Part{{Name: "Own health", Score: 75, Weight: 1}},
	}}
	h, err := web.New(web.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Source:    source,
		Watcher:   fleet,
		Health:    health,
		Vantage:   "local",
		Token:     testToken,
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	client, _ := newClient(t)
	login(t, ts, client, testToken)
	// Login lands on the Atlas, which already exercised the read path.
	source.calls.Store(0)
	health.calls.Store(0)

	resp, err := client.Get(ts.URL + "/atlas") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	_ = body(t, resp)

	if got := source.calls.Load(); got != 1 {
		t.Errorf("Atlas read the fleet %d times, want 1", got)
	}
	if got := health.calls.Load(); got != 1 {
		t.Errorf("Atlas built the health index %d times, want 1", got)
	}
}
