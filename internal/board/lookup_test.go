package board_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

// snapshotOnlySource is a Source without the Lookup capability: it answers
// full snapshots only, so LookupTargetByID must fall back to scanning them.
type snapshotOnlySource struct {
	targets []board.Target
	err     error
	calls   int
}

func (s *snapshotOnlySource) Snapshot(context.Context) ([]board.Target, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.targets, nil
}

// pointLookupSource implements both Source and Lookup. LookupTarget records
// every id it receives so tests can assert the id is forwarded verbatim, and
// the call counter proves the snapshot fallback is skipped.
type pointLookupSource struct {
	byID     map[string]board.Target
	err      error
	received []string
	calls    int
}

func (s *pointLookupSource) LookupTarget(_ context.Context, id string) (board.Target, bool, error) {
	s.received = append(s.received, id)
	if s.err != nil {
		return board.Target{}, false, s.err
	}
	t, ok := s.byID[id]
	return t, ok, nil
}

func (s *pointLookupSource) Snapshot(context.Context) ([]board.Target, error) {
	s.calls++
	return nil, nil
}

func TestLookupTargetByIDNilSource(t *testing.T) {
	t.Parallel()

	got, ok, err := board.LookupTargetByID(context.Background(), nil, "1")
	if err != nil || ok {
		t.Fatalf("LookupTargetByID(nil) = (%+v, %v, %v), want zero target, false, nil", got, ok, err)
	}
	if !reflect.DeepEqual(got, board.Target{}) {
		t.Fatalf("LookupTargetByID(nil) returned %+v, want zero Target", got)
	}
}

func TestLookupTargetByIDSnapshotFallback(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("snapshot failed")
	chase := board.Target{ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp}
	united := board.Target{ID: "2", Name: "United", Host: "united.com", State: board.StateDown}
	cloudflare := board.Target{ID: "3", Name: "Cloudflare", Host: "cloudflare.com", State: board.StateBlocked}
	mixed := board.Target{ID: "ABC", Name: "Mixed case", Host: "mixed.example", State: board.StateUp}
	padded := board.Target{ID: " pad ", Name: "Padded", Host: "padded.example", State: board.StateUp}
	dupFirst := board.Target{ID: "dup", Name: "First", Host: "first.example", State: board.StateUp}
	dupSecond := board.Target{ID: "dup", Name: "Second", Host: "second.example", State: board.StateDown}
	fleet := []board.Target{chase, united, cloudflare}

	cases := []struct {
		name    string
		targets []board.Target
		err     error
		id      string
		want    board.Target
		wantOK  bool
		wantErr error
	}{
		{name: "exact key first entry", targets: fleet, id: "1", want: chase, wantOK: true},
		{name: "exact key last entry", targets: fleet, id: "3", want: cloudflare, wantOK: true},
		{name: "missing key reports not found", targets: fleet, id: "nope"},
		{name: "empty key does not match a target", targets: fleet, id: ""},
		{name: "empty key on empty board", id: ""},
		{name: "any key on empty board", id: "1"},
		{name: "case must match exactly", targets: []board.Target{mixed}, id: "abc"},
		{name: "case differs only in one rune", targets: []board.Target{mixed}, id: "abC"},
		{name: "surrounding whitespace is not trimmed", targets: fleet, id: " 1 "},
		{name: "trailing whitespace is not trimmed", targets: fleet, id: "1 "},
		{name: "stored whitespace matches only exactly", targets: []board.Target{padded}, id: " pad ", want: padded, wantOK: true},
		{name: "duplicate ids return the first match", targets: []board.Target{dupFirst, dupSecond}, id: "dup", want: dupFirst, wantOK: true},
		{name: "only ids match, not names or hosts", targets: []board.Target{dupFirst, dupSecond}, id: "Second"},
		{name: "snapshot error propagates", err: sentinel, id: "1", wantErr: sentinel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := &snapshotOnlySource{targets: tc.targets, err: tc.err}
			got, ok, err := board.LookupTargetByID(context.Background(), src, tc.id)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("LookupTargetByID(%q) error = %v, want %v", tc.id, err, tc.wantErr)
			}
			if ok != tc.wantOK {
				t.Fatalf("LookupTargetByID(%q) ok = %v, want %v", tc.id, ok, tc.wantOK)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("LookupTargetByID(%q) = %+v, want %+v", tc.id, got, tc.want)
			}
			if src.calls != 1 {
				t.Fatalf("Snapshot called %d times, want 1", src.calls)
			}
		})
	}
}

func TestLookupTargetByIDUsesLookupWhenImplemented(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("lookup failed")
	united := board.Target{ID: "2", Name: "United", Host: "united.com", State: board.StateDown}
	mixed := board.Target{ID: "A", Name: "Mixed case", Host: "mixed.example", State: board.StateUp}

	cases := []struct {
		name    string
		byID    map[string]board.Target
		err     error
		id      string
		want    board.Target
		wantOK  bool
		wantErr error
	}{
		{name: "exact key point read", byID: map[string]board.Target{"2": united}, id: "2", want: united, wantOK: true},
		{name: "missing key point read", byID: map[string]board.Target{"2": united}, id: "nope"},
		{name: "empty key point read", byID: map[string]board.Target{"2": united}, id: ""},
		{name: "whitespace is forwarded verbatim", byID: map[string]board.Target{"2": united}, id: " 2 "},
		{name: "case is not folded", byID: map[string]board.Target{"A": mixed}, id: "a"},
		{name: "lookup error propagates", err: sentinel, id: "2", wantErr: sentinel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := &pointLookupSource{byID: tc.byID, err: tc.err}
			got, ok, err := board.LookupTargetByID(context.Background(), src, tc.id)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("LookupTargetByID(%q) error = %v, want %v", tc.id, err, tc.wantErr)
			}
			if ok != tc.wantOK {
				t.Fatalf("LookupTargetByID(%q) ok = %v, want %v", tc.id, ok, tc.wantOK)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("LookupTargetByID(%q) = %+v, want %+v", tc.id, got, tc.want)
			}
			if !reflect.DeepEqual(src.received, []string{tc.id}) {
				t.Fatalf("LookupTarget received %q, want the id verbatim %q", src.received, tc.id)
			}
			if src.calls != 0 {
				t.Fatalf("Snapshot called %d times, want 0 when the source implements Lookup", src.calls)
			}
		})
	}
}
