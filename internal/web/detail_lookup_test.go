package web //nolint:testpackage // the tests drive the unexported detail handlers directly

import (
	"context"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

// detailLookupSource counts the full-fleet and point reads a detail surface
// makes, so a regression back to Snapshot fails the test.
type detailLookupSource struct {
	targets   map[string]board.Target
	order     []board.Target
	snapshots int
	lookups   int
	lookupErr error
}

func (s *detailLookupSource) Snapshot(context.Context) ([]board.Target, error) {
	s.snapshots++
	return s.order, nil
}

func (s *detailLookupSource) LookupTarget(_ context.Context, id string) (board.Target, bool, error) {
	s.lookups++
	if s.lookupErr != nil {
		return board.Target{}, false, s.lookupErr
	}
	t, ok := s.targets[id]
	return t, ok, nil
}

func detailServer(src board.Source) *server {
	return &server{
		deps: boardDeps(src),
		auth: newAuthenticator(""),
		tmpl: template.Must(template.New("target.html").Parse("ok")),
		now:  time.Now,
	}
}

func boardDeps(src board.Source) Deps {
	return Deps{
		Source:  src,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Vantage: "local",
	}
}

func TestTargetDetailUsesOneTargetLookup(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	src := &detailLookupSource{
		targets: map[string]board.Target{
			"2": {ID: "2", Name: "United", Host: "united.com", State: board.StateDown, LastUp: now},
		},
		order: []board.Target{{ID: "2", Name: "United", Host: "united.com"}},
	}
	s := detailServer(src)

	rec := httptest.NewRecorder()
	s.handleTarget(rec, httptest.NewRequest(http.MethodGet, "/targets/2", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if src.snapshots != 0 || src.lookups != 1 {
		t.Fatalf("snapshot/lookup calls = %d/%d, want 0/1", src.snapshots, src.lookups)
	}

	rec = httptest.NewRecorder()
	s.handleTarget(rec, httptest.NewRequest(http.MethodGet, "/targets/missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", rec.Code)
	}
	if src.snapshots != 0 || src.lookups != 2 {
		t.Fatalf("missing snapshot/lookup calls = %d/%d, want 0/2", src.snapshots, src.lookups)
	}
}

func TestTargetDetailLookupFailureIsUnavailable(t *testing.T) {
	t.Parallel()

	src := &detailLookupSource{lookupErr: errors.New("db down")}
	s := detailServer(src)

	rec := httptest.NewRecorder()
	s.handleTarget(rec, httptest.NewRequest(http.MethodGet, "/targets/2", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if src.snapshots != 0 {
		t.Fatalf("snapshot calls = %d, want 0 after a lookup failure", src.snapshots)
	}
}

func TestTargetDetailFallsBackToSnapshotForPlainSources(t *testing.T) {
	t.Parallel()

	src := &countingSnapshotSource{target: board.Target{
		ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp,
	}}
	s := detailServer(src)

	rec := httptest.NewRecorder()
	s.handleTarget(rec, httptest.NewRequest(http.MethodGet, "/targets/1", nil))
	if rec.Code != http.StatusOK || src.snapshotCalls != 1 {
		t.Fatalf("status/snapshots = %d/%d, want 200/1", rec.Code, src.snapshotCalls)
	}
}

func TestIncidentTargetsUsePointLookups(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	src := &detailLookupSource{
		targets: map[string]board.Target{
			"1": {ID: "1", Name: "Chase", Host: "chase.com", State: board.StateDown, LastUp: now.Add(-time.Hour)},
		},
	}
	s := detailServer(src)

	rows := s.incidentTargets(context.Background(), []string{"1", "gone"})
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].Label != "Chase (chase.com)" {
		t.Errorf("label = %q", rows[0].Label)
	}
	if !rows[0].LastUp.Known {
		t.Error("a down target with a last-up instant should carry its age")
	}
	if rows[1].Label != "gone" {
		t.Errorf("unknown label = %q, want the raw id", rows[1].Label)
	}
	if src.snapshots != 0 || src.lookups != 2 {
		t.Fatalf("snapshot/lookup calls = %d/%d, want 0/2", src.snapshots, src.lookups)
	}
}

// BenchmarkTargetDetail measures one target detail read over a fleet large
// enough for the per-request read model to show. The snapshot case is the old
// behaviour; the lookup case is the point read the detail page now uses.
func BenchmarkTargetDetail(b *testing.B) {
	const fleet = 1000
	mem := board.NewMemory(iconBenchTargets(fleet)...)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	cases := []struct {
		name string
		src  board.Source
	}{
		{name: "snapshot", src: snapshotOnlySource{inner: mem}},
		{name: "lookup", src: mem},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			s := &server{
				deps: Deps{Source: tc.src, Logger: logger, Vantage: "local"},
				auth: newAuthenticator(""),
				tmpl: template.Must(template.New("target.html").Parse("ok")),
				now:  time.Now,
			}
			req := httptest.NewRequest(http.MethodGet, "/targets/target-0500", nil)

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rec := httptest.NewRecorder()
				s.handleTarget(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("status = %d, want 200", rec.Code)
				}
			}
		})
	}
}
