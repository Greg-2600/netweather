package web //nolint:testpackage // the tests drive the unexported icon and logo handlers directly

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

type countingLookupSource struct {
	target        board.Target
	snapshotCalls int
	lookupCalls   int
}

func (s *countingLookupSource) Snapshot(context.Context) ([]board.Target, error) {
	s.snapshotCalls++
	return []board.Target{s.target}, nil
}

func (s *countingLookupSource) LookupTarget(context.Context, string) (board.Target, bool, error) {
	s.lookupCalls++
	return s.target, true, nil
}

type countingSnapshotSource struct {
	target        board.Target
	snapshotCalls int
}

func (s *countingSnapshotSource) Snapshot(context.Context) ([]board.Target, error) {
	s.snapshotCalls++
	return []board.Target{s.target}, nil
}

func testIconServer(src board.Source) *server {
	return &server{deps: Deps{
		Source: src,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}
}

func TestIconUsesOneTargetLookup(t *testing.T) {
	t.Parallel()

	src := &countingLookupSource{target: board.Target{
		ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp,
	}}
	rec := httptest.NewRecorder()
	testIconServer(src).handleIcon(rec, httptest.NewRequest(http.MethodGet, "/icon/1.svg", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if src.snapshotCalls != 0 || src.lookupCalls != 1 {
		t.Fatalf("snapshot/lookup calls = %d/%d, want 0/1", src.snapshotCalls, src.lookupCalls)
	}
}

func TestIconAndLogoFallBackToSnapshotForPlainSources(t *testing.T) {
	t.Parallel()

	target := board.Target{ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp}

	iconSrc := &countingSnapshotSource{target: target}
	icon := testIconServer(iconSrc)
	iconRec := httptest.NewRecorder()
	icon.handleIcon(iconRec, httptest.NewRequest(http.MethodGet, "/icon/1.svg", nil))
	if iconRec.Code != http.StatusOK || iconSrc.snapshotCalls != 1 {
		t.Fatalf("icon = status %d, snapshots %d; want 200 and 1", iconRec.Code, iconSrc.snapshotCalls)
	}

	logoSrc := &countingSnapshotSource{target: target}
	logo := testIconServer(logoSrc)
	logoRec := httptest.NewRecorder()
	logo.handleLogo(logoRec, httptest.NewRequest(http.MethodGet, "/logo/1", nil))
	if logoRec.Code != http.StatusOK || logoSrc.snapshotCalls != 1 {
		t.Fatalf("logo = status %d, snapshots %d; want 200 and 1", logoRec.Code, logoSrc.snapshotCalls)
	}
}

func TestLogoUsesOneTargetLookup(t *testing.T) {
	t.Parallel()

	src := &countingLookupSource{target: board.Target{
		ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp,
	}}
	rec := httptest.NewRecorder()
	testIconServer(src).handleLogo(rec, httptest.NewRequest(http.MethodGet, "/logo/1", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if src.snapshotCalls != 0 || src.lookupCalls != 1 {
		t.Fatalf("snapshot/lookup calls = %d/%d, want 0/1", src.snapshotCalls, src.lookupCalls)
	}
}
