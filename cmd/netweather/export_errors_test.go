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
