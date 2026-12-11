package feeds //nolint:testpackage // white-box tests cover the raw-JSON helpers directly

import (
	"encoding/json"
	"testing"
	"time"
)

// These helpers decide whether an external event reaches the timeline. A wrong
// timestamp drops the event or misplaces it, so every documented shape (RFC
// 3339, unix seconds, unix milliseconds, and alias fall-through) is pinned here
// rather than exercised only through a full fetch.

func TestTimeFieldParsesRFC3339SecondsAndMilliseconds(t *testing.T) {
	t.Parallel()

	seconds := time.Unix(1794900000, 0).UTC()
	millis := time.UnixMilli(1794900000250).UTC()
	rfc := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		raw  map[string]any
		want time.Time
		ok   bool
	}{
		{
			name: "RFC 3339 with an offset is normalised to UTC",
			raw:  map[string]any{"start": "2026-11-17T11:00:00+01:00"},
			want: rfc,
			ok:   true,
		},
		{
			name: "RFC 3339 nanoseconds survive",
			raw:  map[string]any{"start": "2026-11-17T10:00:00.123Z"},
			want: rfc.Add(123 * time.Millisecond),
			ok:   true,
		},
		{
			name: "unix seconds",
			raw:  map[string]any{"start": float64(seconds.Unix())},
			want: seconds,
			ok:   true,
		},
		{
			name: "unix milliseconds",
			raw:  map[string]any{"start": float64(millis.UnixMilli())},
			want: millis.Truncate(time.Millisecond),
			ok:   true,
		},
		{
			name: "an unparseable alias falls through to the next key",
			raw:  map[string]any{"created_at": "not a time", "start": float64(seconds.Unix())},
			want: seconds,
			ok:   true,
		},
		{
			name: "empty strings and non-positive numbers are not timestamps",
			raw:  map[string]any{"created_at": "", "start": float64(0), "end": float64(-1)},
			ok:   false,
		},
		{
			name: "a non-time type is ignored",
			raw:  map[string]any{"start": true},
			ok:   false,
		},
		{
			name: "no keys",
			raw:  map[string]any{},
			ok:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := timeField(tc.raw, "created_at", "start", "end")
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (got %v)", ok, tc.ok, got)
			}
			if tc.ok && !got.Equal(tc.want) {
				t.Fatalf("time = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIODATimeParsesRawAliasesAndSkipsJunk(t *testing.T) {
	t.Parallel()

	seconds := time.Unix(1794900000, 0).UTC()
	millis := time.UnixMilli(1794900000250).UTC()
	rfc := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		raw  []json.RawMessage
		want time.Time
		ok   bool
	}{
		{
			name: "RFC 3339 string",
			raw:  []json.RawMessage{json.RawMessage(`"2026-11-17T10:00:00Z"`)},
			want: rfc,
			ok:   true,
		},
		{
			name: "unix seconds",
			raw:  []json.RawMessage{json.RawMessage(`1794900000`)},
			want: seconds,
			ok:   true,
		},
		{
			name: "unix milliseconds",
			raw:  []json.RawMessage{json.RawMessage(`1794900000250`)},
			want: millis,
			ok:   true,
		},
		{
			name: "a bad first alias falls through",
			raw: []json.RawMessage{
				json.RawMessage(`"not a time"`),
				json.RawMessage(`1794900000`),
			},
			want: seconds,
			ok:   true,
		},
		{
			name: "empty and zero aliases are skipped",
			raw: []json.RawMessage{
				json.RawMessage(`""`),
				json.RawMessage(`0`),
				json.RawMessage(`null`),
			},
			ok: false,
		},
		{
			name: "no aliases",
			ok:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := iodaTime(tc.raw...)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (got %v)", ok, tc.ok, got)
			}
			if tc.ok && !got.Equal(tc.want) {
				t.Fatalf("time = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIODAStringAndFloatOnlyAcceptDocumentedShapes(t *testing.T) {
	t.Parallel()

	if got := iodaString(json.RawMessage(`"abc"`), json.RawMessage(`"ignored"`)); got != "abc" {
		t.Fatalf("string = %q, want the first non-empty string", got)
	}
	if got := iodaString(json.RawMessage(`""`), json.RawMessage(`64500`)); got != "64500" {
		t.Fatalf("numeric id = %q, want 64500", got)
	}
	if got := iodaString(json.RawMessage(`true`), json.RawMessage(`{}`)); got != "" {
		t.Fatalf("unsupported shapes = %q, want empty", got)
	}
	if got := iodaString(); got != "" {
		t.Fatalf("no values = %q, want empty", got)
	}

	if got := iodaFloat(json.RawMessage(`0.87`), json.RawMessage(`1.5`)); got != 0.87 {
		t.Fatalf("float = %v, want the first numeric value", got)
	}
	if got := iodaFloat(json.RawMessage(`"0.87"`), json.RawMessage(`null`)); got != 0 {
		t.Fatalf("non-numeric values = %v, want zero", got)
	}
}

func TestParseIODAEventRejectsUnplaceableRowsAndKeepsBothEntityShapes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	for name, raw := range map[string]string{
		"malformed JSON":   `{`,
		"missing id":       `{"start":1794900000}`,
		"missing start":    `{"id":"evt-1"}`,
		"unparseable star": `{"id":"evt-1","start":"yesterday"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, ok := parseIODAEvent([]byte(raw), now); ok {
				t.Fatalf("%s was accepted", raw)
			}
		})
	}

	nested, ok := parseIODAEvent([]byte(`{
		"id":"evt-nested",
		"start":"2026-11-17T10:00:00Z",
		"end":"not a time",
		"entity":{"type":"ASN","code":"64500"}
	}`), now)
	if !ok {
		t.Fatal("a nested ASN event was rejected")
	}
	if nested.ASN != 64500 || nested.Country != "" {
		t.Fatalf("nested entity = %+v, want ASN 64500 and no country", nested)
	}
	if !nested.EndedAt.IsZero() {
		t.Fatalf("an unparseable end should stay unset, got %v", nested.EndedAt)
	}

	flat, ok := parseIODAEvent([]byte(`{
		"id":1001,
		"start":1794900000,
		"country_code":"ir"
	}`), now)
	if !ok {
		t.Fatal("a flattened country event was rejected")
	}
	if flat.Country != "IR" || flat.ExternalID != "1001" {
		t.Fatalf("flattened event = %+v, want country IR and string id 1001", flat)
	}
}
