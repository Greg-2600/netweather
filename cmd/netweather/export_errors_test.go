package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

type failingExportWriter struct {
	err error
}

func (w failingExportWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestExportCommandRejectsMalformedArguments(t *testing.T) {
	t.Setenv("NETWEATHER_DATA", t.TempDir())

	cases := map[string][]string{
		"unknown flag": {"--does-not-exist"},
		"bad from":     {"--from", "not-a-time"},
		"bad to":       {"--to", "not-a-time"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if err := exportCommand(args, nil); err == nil {
				t.Fatalf("export %v was accepted", args)
			}
		})
	}
}

func TestExportCommandUsesTheDefaultDataDirectory(t *testing.T) {
	t.Setenv("NETWEATHER_DATA", "")
	t.Chdir(t.TempDir())

	now := time.Now().UTC()
	err := exportCommand([]string{
		"--from", now.Add(-time.Hour).Format(time.RFC3339),
		"--to", now.Add(time.Hour).Format(time.RFC3339),
	}, io.Discard)
	if err != nil {
		t.Fatalf("export against the default data directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join("data", "netweather.db")); err != nil {
		t.Fatalf("default data directory was not created: %v", err)
	}
}

func TestExportCommandReportsStoreOpenFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "data")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_DATA", blocker)

	now := time.Now().UTC()
	err := exportCommand([]string{
		"--from", now.Add(-time.Hour).Format(time.RFC3339),
		"--to", now.Add(time.Hour).Format(time.RFC3339),
	}, io.Discard)
	if err == nil {
		t.Fatal("export accepted a data path that is a regular file")
	}
}

func TestExportCSVReportsWriteErrors(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	t.Setenv("NETWEATHER_DATA", dataDir)

	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	seedForExport(t, dataDir, base)

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dataDir, "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	err = exportCSV(ctx, st, base.Add(-time.Minute), base.Add(time.Minute),
		failingExportWriter{err: errors.New("disk full")})
	if err == nil || !strings.Contains(err.Error(), "export: write") {
		t.Fatalf("error = %v, want a write failure", err)
	}
}

func TestExportCommandRejectsUnknownFormats(t *testing.T) {
	t.Setenv("NETWEATHER_DATA", t.TempDir())

	cases := map[string]string{
		"xml":           "xml",
		"uppercase":     "CSV",
		"empty":         "",
		"near miss":     "csv2",
		"json variants": "json",
	}
	for name, format := range cases {
		t.Run(name, func(t *testing.T) {
			err := exportCommand([]string{"--format", format}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "unknown format") {
				t.Fatalf("export --format %q error = %v, want an unknown format rejection", format, err)
			}
		})
	}
}

func TestExportCommandRejectsEmptyAndReversedRanges(t *testing.T) {
	t.Setenv("NETWEATHER_DATA", t.TempDir())

	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	cases := map[string][2]string{
		"equal timestamps": {base.Format(time.RFC3339), base.Format(time.RFC3339)},
		"reversed range":   {base.Add(time.Minute).Format(time.RFC3339), base.Format(time.RFC3339)},
	}
	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			err := exportCommand([]string{"--from", r[0], "--to", r[1]}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "--from must be before --to") {
				t.Fatalf("export %v error = %v, want a range rejection", r, err)
			}
		})
	}
}

func TestExportJSONLReportsWriteErrors(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	t.Setenv("NETWEATHER_DATA", dataDir)

	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	seedForExport(t, dataDir, base)

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dataDir, "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if err := exportJSONL(ctx, st, base.Add(-time.Minute), base.Add(time.Minute),
		failingExportWriter{err: errors.New("disk full")}); err == nil {
		t.Fatal("exportJSONL to a failing writer was accepted")
	}
}

func TestExportCSVEmptyDatasetEmitsOnlyHeader(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	t.Setenv("NETWEATHER_DATA", dataDir)

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dataDir, "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	var out strings.Builder
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	if err := exportCSV(ctx, st, base.Add(-time.Minute), base.Add(time.Minute), &out); err != nil {
		t.Fatalf("export of an empty dataset: %v", err)
	}
	if got := strings.TrimRight(out.String(), "\r\n"); got != "target_id,host,vantage,ts,state,stage,error_class,http_status,latency_ms,confidence,detail" {
		t.Fatalf("empty CSV export = %q, want the header row only", out.String())
	}
}

func TestExportJSONLEmptyDatasetEmitsNothing(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	t.Setenv("NETWEATHER_DATA", dataDir)

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dataDir, "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	var out strings.Builder
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	if err := exportJSONL(ctx, st, base.Add(-time.Minute), base.Add(time.Minute), &out); err != nil {
		t.Fatalf("export of an empty dataset: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("empty JSONL export = %q, want no output", out.String())
	}
}

func TestExportCommandEmptyDatasetSucceedsForBothFormats(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	t.Setenv("NETWEATHER_DATA", dataDir)

	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	args := []string{
		"--from", base.Add(-time.Minute).Format(time.RFC3339),
		"--to", base.Add(time.Minute).Format(time.RFC3339),
	}

	var csvOut strings.Builder
	if err := exportCommand(append(append([]string{}, args...), "--format", "csv"), &csvOut); err != nil {
		t.Fatalf("csv export of an empty dataset: %v", err)
	}
	if !strings.HasPrefix(csvOut.String(), "target_id,host,") {
		t.Fatalf("csv export of an empty dataset = %q, want a header row", csvOut.String())
	}

	var jsonlOut strings.Builder
	if err := exportCommand(append(append([]string{}, args...), "--format", "jsonl"), &jsonlOut); err != nil {
		t.Fatalf("jsonl export of an empty dataset: %v", err)
	}
	if jsonlOut.Len() != 0 {
		t.Fatalf("jsonl export of an empty dataset = %q, want no output", jsonlOut.String())
	}
}

func TestExportCSVReportsQueryErrors(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	t.Setenv("NETWEATHER_DATA", dataDir)

	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	seedForExport(t, dataDir, base)

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dataDir, "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	if err := exportCSV(ctx, st, base.Add(-time.Minute), base.Add(time.Minute), io.Discard); err == nil {
		t.Fatal("export from a closed store was accepted")
	}
}
