package logging_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Greg-2600/netweather/internal/logging"
)

// TestRotatingFileKeepsLoggingWhenRotationFails pins the fallback promised by
// Write: a failed rotation must not close the only file descriptor and turn
// every later log line into an error. The failure is made deterministic by
// occupying the single backup slot with a non-empty directory, which os.Remove
// cannot delete.
func TestRotatingFileKeepsLoggingWhenRotationFails(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "stuck.log")
	backup := path + ".1"
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	rf, err := logging.NewRotatingFile(path, 1, 1)
	if err != nil {
		t.Fatalf("NewRotatingFile: %v", err)
	}

	// The first write crosses the 1 MB limit and forces a rotation, which must
	// fail because the backup slot is a non-empty directory.
	chunk := bytes.Repeat([]byte("x"), (1<<20)+1)
	if _, err := rf.Write(chunk); err != nil {
		t.Fatalf("write that triggers a failed rotation: %v", err)
	}
	if _, err := rf.Write([]byte("still logging\n")); err != nil {
		t.Fatalf("write after a failed rotation: %v", err)
	}
	if err := rf.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("still logging")) {
		t.Fatal("the log line after the failed rotation was not written to the active file")
	}
}
