package flags_test

import (
	"bytes"
	"sort"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/web/flags"
)

func TestCodeNormalisesAndValidates(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "lower case", raw: "us", want: "us"},
		{name: "upper case", raw: "US", want: "us"},
		{name: "surrounding whitespace", raw: "  De  ", want: "de"},
		{name: "mixed case subflag", raw: "Gb-Eng", want: "gb-eng"},
		{name: "placeholder", raw: "XX", want: "xx"},
		{name: "empty", raw: "", want: ""},
		{name: "whitespace only", raw: "   ", want: ""},
		{name: "unknown", raw: "zz", want: ""},
		{name: "suffix is not stripped", raw: "us.svg", want: ""},
		{name: "leading slash", raw: "/us", want: ""},
		{name: "traversal", raw: "../us", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := flags.Code(tt.raw)
			if got != tt.want {
				t.Fatalf("Code(%q) = %q, want %q", tt.raw, got, tt.want)
			}
			if got == "" {
				return
			}
			svg, ok := flags.Read(got)
			if !ok || !bytes.Contains(svg, []byte("<svg")) {
				t.Errorf("Read(Code(%q)) = %q, %v; want an embedded SVG", tt.raw, svg, ok)
			}
		})
	}
}

func TestReadRejectsUnknownCodes(t *testing.T) {
	t.Parallel()

	valid, ok := flags.Read("us")
	if !ok || len(valid) == 0 {
		t.Fatalf("Read(\"us\") = %d bytes, %v; want an embedded SVG", len(valid), ok)
	}

	tests := []struct {
		name string
		code string
	}{
		{name: "empty", code: ""},
		{name: "unknown", code: "zz"},
		{name: "upper case", code: "US"},
		{name: "file suffix", code: "us.svg"},
		{name: "path traversal", code: "../../etc/passwd"},
		{name: "absolute path", code: "/us"},
		{name: "dot", code: "."},
		{name: "nul byte", code: "us\x00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			data, ok := flags.Read(tt.code)
			if ok || data != nil {
				t.Errorf("Read(%q) = %q, %v; want nil, false", tt.code, data, ok)
			}
		})
	}
}

func TestCodesAreSortedUniqueAndRoundTrip(t *testing.T) {
	t.Parallel()

	codes := flags.Codes()
	if len(codes) < 200 {
		t.Fatalf("Codes() returned %d codes, want the full bundled set", len(codes))
	}
	if !sort.StringsAreSorted(codes) {
		t.Fatalf("Codes() is not sorted: %v", codes)
	}

	seen := make(map[string]bool, len(codes))
	for _, code := range codes {
		if seen[code] {
			t.Errorf("Codes() contains duplicate %q", code)
		}
		seen[code] = true
		if code == "" || code != strings.ToLower(code) || strings.ContainsAny(code, "/.\\") {
			t.Errorf("Codes() contains invalid stem %q", code)
			continue
		}
		if got := flags.Code(strings.ToUpper(code)); got != code {
			t.Errorf("Code(strings.ToUpper(%q)) = %q, want %q", code, got, code)
		}
		data, ok := flags.Read(code)
		if !ok || !bytes.Contains(data, []byte("<svg")) {
			t.Errorf("Read(%q) = %q, %v; want an embedded SVG", code, data, ok)
		}
	}
	for _, want := range []string{"us", "gb", "xx", "gb-eng"} {
		if !seen[want] {
			t.Errorf("Codes() is missing %q", want)
		}
	}
}
