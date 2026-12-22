package calendar_test

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Greg-2600/netweather/internal/calendar"
)

func TestParse(t *testing.T) {
	t.Parallel()

	entries, err := calendar.Parse([]byte(`
dates:
  - date: 2026-12-25
    regions: [us, DE]
  - date: 2026-01-01
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	// Sorted by date, whichever order the file used.
	if entries[0].Date != "2026-01-01" || entries[1].Date != "2026-12-25" {
		t.Fatalf("dates = %v, %v", entries[0].Date, entries[1].Date)
	}
	if len(entries[1].Regions) != 2 ||
		entries[1].Regions[0] != "DE" || entries[1].Regions[1] != "US" {
		t.Fatalf("regions = %v, want sorted upper-case codes", entries[1].Regions)
	}

	// A day with no regions applies to every scope; a regional day narrows to
	// that country's baseline.
	if scopes := entries[0].Scopes(); len(scopes) != 1 || scopes[0] != [2]string{"", ""} {
		t.Fatalf("global scopes = %v", scopes)
	}
	scopes := entries[1].Scopes()
	if len(scopes) != 2 || scopes[0] != [2]string{"country", "DE"} || scopes[1] != [2]string{"country", "US"} {
		t.Fatalf("regional scopes = %v", scopes)
	}
}

func TestParseRejects(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
	}{
		{"not a date", "dates:\n  - date: Christmas\n"},
		{"empty input", ""},
		{"blank input", "   \n  \t "},
		{"invalid date format slash", "dates:\n  - date: 2026/12/25\n"},
		{"invalid date format short year", "dates:\n  - date: 26-12-25\n"},
		{"invalid month boundary", "dates:\n  - date: 2026-13-01\n"},
		{"invalid day boundary", "dates:\n  - date: 2026-02-30\n"},
		{"region too short", "dates:\n  - date: 2026-12-25\n    regions: [U]\n"},
		{"region too long", "dates:\n  - date: 2026-12-25\n    regions: [USA]\n"},
		{"date with a time", "dates:\n  - date: 2026-12-25T00:00:00Z\n"},
		{"duplicate date", "dates:\n  - date: 2026-12-25\n  - date: 2026-12-25\n"},
		{"region not two letters", "dates:\n  - date: 2026-12-25\n    regions: [USA]\n"},
		{"unknown field", "dates:\n  - date: 2026-12-25\n    region: US\n"},
		{"unknown top-level field", "holidays:\n  - date: 2026-12-25\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := calendar.Parse([]byte(tc.body)); err == nil {
				t.Fatalf("%s was accepted", tc.name)
			}
		})
	}
}

func TestLoadAbsentIsNotAnError(t *testing.T) {
	t.Parallel()

	entries, err := calendar.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if entries != nil {
		t.Fatalf("entries = %+v, want nil", entries)
	}
}

func TestLoadReadsAFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "calendar.yaml")
	if err := os.WriteFile(path, []byte("dates:\n  - date: 2026-12-25\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := calendar.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Date != "2026-12-25" {
		t.Fatalf("entries = %+v", entries)
	}
}

func oversizedCalendar() []byte {
	const padding = "# padding\n"
	const oversized = 2 << 20
	body := []byte("dates:\n  - date: 2026-12-25\n")
	return append(body, bytes.Repeat([]byte(padding), oversized/len(padding)+1)...)
}

func TestLoadRejectsOversizedFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "calendar.yaml")
	raw := oversizedCalendar()
	if len(raw) <= 1<<20 {
		t.Fatalf("test input is %d bytes, want more than 1 MiB", len(raw))
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := calendar.Load(path); err == nil {
		t.Fatal("oversized calendar was accepted")
	}
}

func TestParseRejectsOversizedInput(t *testing.T) {
	t.Parallel()

	if _, err := calendar.Parse(oversizedCalendar()); err == nil {
		t.Fatal("oversized calendar input was accepted")
	}
}

// TestParseDedupesRegions keeps a file that repeats a region in mixed case
// equivalent to one that lists it once; the region is a country code, not a
// case-sensitive label.
func TestParseDedupesRegions(t *testing.T) {
	t.Parallel()

	entries, err := calendar.Parse([]byte(`
dates:
  - date: 2026-12-25
    regions: [us, US, de]
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	regions := entries[0].Regions
	if len(regions) != 2 || regions[0] != "DE" || regions[1] != "US" {
		t.Fatalf("regions = %v, want one sorted copy of each code", regions)
	}
}

func TestLoadReportsStatErrors(t *testing.T) {
	t.Parallel()

	// A path below a regular file cannot be stat-ed and is not the absent-file
	// case, so it must be surfaced rather than treated as "no calendar".
	file := filepath.Join(t.TempDir(), "calendar.yaml")
	if err := os.WriteFile(file, []byte("dates: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := calendar.Load(filepath.Join(file, "child")); err == nil {
		t.Fatal("a path below a regular file was accepted")
	}
}

func TestLoadReportsOpenErrors(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix sockets")
	}
	// A Unix socket stats cleanly and is small, but open(2) refuses it without
	// blocking. That exercises the error path after the size check.
	dir := t.TempDir()
	path := filepath.Join(dir, "calendar.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Skipf("Unix sockets are unavailable here: %v", err)
	}
	defer func() { _ = ln.Close() }()

	if _, err := calendar.Load(path); err == nil {
		t.Fatal("a Unix socket was accepted as a calendar")
	}
}

func TestLoadReportsReadErrors(t *testing.T) {
	t.Parallel()

	// A directory passes Stat and Open, then fails when it is read.
	if _, err := calendar.Load(t.TempDir()); err == nil {
		t.Fatal("a directory was accepted as a calendar")
	}
}

func TestLoadRejectsFileLargerThanStatReported(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("Windows has no /dev/zero")
	}
	// /dev/zero reports a size of zero (passing the Stat check) but reads
	// without end. The bounded read must stop and reject it, mirroring a file
	// that grew after Stat.
	info, err := os.Stat("/dev/zero")
	if err != nil || info.Size() > calendar.MaxFileBytes {
		t.Skip("/dev/zero is unavailable or reports a large size")
	}
	if _, err := calendar.Load("/dev/zero"); err == nil {
		t.Fatal("a stream larger than the limit was accepted")
	}
}
