package logging //nolint:testpackage // white-box tests exercise the internal multi-sink fan-out

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

// scriptedSink is a slog.Handler whose level, error and mutation are scripted
// by the test, so multiHandler's fan-out can be observed without a real writer.
type scriptedSink struct {
	enabled bool
	err     error
	mutate  func(*slog.Record)

	handled int
	records []slog.Record
	attrs   int
	groups  []string
}

func (s *scriptedSink) Enabled(context.Context, slog.Level) bool { return s.enabled }

func (s *scriptedSink) Handle(_ context.Context, rec slog.Record) error {
	s.handled++
	if s.mutate != nil {
		s.mutate(&rec)
	}
	s.records = append(s.records, rec)
	return s.err
}

func (s *scriptedSink) WithAttrs([]slog.Attr) slog.Handler {
	s.attrs++
	return s
}

func (s *scriptedSink) WithGroup(name string) slog.Handler {
	s.groups = append(s.groups, name)
	return s
}

func record(msg string) slog.Record {
	r := slog.NewRecord(time.Unix(0, 0).UTC(), slog.LevelInfo, msg, 0)
	r.AddAttrs(slog.String("original", "yes"))
	return r
}

func hasAttr(r slog.Record, key, want string) bool {
	found := false
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			found = a.Value.String() == want
			return false
		}
		return true
	})
	return found
}

func TestMultiHandlerEnabledAnySink(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		sinks multiHandler
		want  bool
	}{
		{name: "empty", sinks: nil, want: false},
		{name: "all disabled", sinks: multiHandler{&scriptedSink{}, &scriptedSink{}}, want: false},
		{
			name:  "one enabled",
			sinks: multiHandler{&scriptedSink{}, &scriptedSink{enabled: true}, &scriptedSink{}},
			want:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.sinks.Enabled(context.Background(), slog.LevelInfo); got != tc.want {
				t.Fatalf("Enabled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMultiHandlerHandleFansOutAndIsolatesFailures(t *testing.T) {
	t.Parallel()

	disabled := &scriptedSink{}
	failing := &scriptedSink{enabled: true, err: errors.New("disk full")}
	healthy := &scriptedSink{enabled: true}

	err := multiHandler{disabled, failing, healthy}.Handle(context.Background(), record("one line"))
	if !errors.Is(err, failing.err) {
		t.Fatalf("Handle error = %v, want the failing sink's error", err)
	}
	if disabled.handled != 0 {
		t.Fatalf("disabled sink handled %d records, want 0", disabled.handled)
	}
	if failing.handled != 1 || healthy.handled != 1 {
		t.Fatalf("handled counts = (%d, %d), want (1, 1)", failing.handled, healthy.handled)
	}
	if len(healthy.records) != 1 || healthy.records[0].Message != "one line" {
		t.Fatalf("healthy sink records = %+v, want the one line", healthy.records)
	}
}

func TestMultiHandlerHandlePassesEachSinkItsOwnRecordCopy(t *testing.T) {
	t.Parallel()

	mutating := &scriptedSink{
		enabled: true,
		mutate: func(r *slog.Record) {
			r.AddAttrs(slog.String("mutated", "by the first sink"))
		},
	}
	observing := &scriptedSink{enabled: true}

	if err := (multiHandler{mutating, observing}).Handle(context.Background(), record("copy check")); err != nil {
		t.Fatal(err)
	}
	if !hasAttr(mutating.records[0], "mutated", "by the first sink") {
		t.Fatal("the first sink did not see its own mutation")
	}
	if hasAttr(observing.records[0], "mutated", "by the first sink") {
		t.Fatal("one sink's record mutation leaked into another sink")
	}
	if !hasAttr(observing.records[0], "original", "yes") {
		t.Fatal("the original record attrs were lost")
	}
}

func TestMultiHandlerHandleEmptyIsANoOp(t *testing.T) {
	t.Parallel()

	if err := multiHandler(nil).Handle(context.Background(), record("nobody")); err != nil {
		t.Fatalf("Handle with no sinks = %v, want nil", err)
	}
}

func TestMultiHandlerWithAttrsAndGroupDelegateToEverySink(t *testing.T) {
	t.Parallel()

	first := &scriptedSink{enabled: true}
	second := &scriptedSink{enabled: true}
	m := multiHandler{first, second}

	withAttrs := m.WithAttrs([]slog.Attr{slog.String("vantage", "local")})
	withGroup := withAttrs.WithGroup("probe")

	if _, ok := withAttrs.(multiHandler); !ok {
		t.Fatalf("WithAttrs returned %T, want multiHandler", withAttrs)
	}
	if _, ok := withGroup.(multiHandler); !ok {
		t.Fatalf("WithGroup returned %T, want multiHandler", withGroup)
	}
	for name, sink := range map[string]*scriptedSink{"first": first, "second": second} {
		if sink.attrs != 1 {
			t.Errorf("%s WithAttrs calls = %d, want 1", name, sink.attrs)
		}
		if len(sink.groups) != 1 || sink.groups[0] != "probe" {
			t.Errorf("%s groups = %v, want [probe]", name, sink.groups)
		}
	}
}
