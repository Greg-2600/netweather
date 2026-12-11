package store_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestBackupCreatesAMissingDestinationDirectory pins the documented backup
// destination shape: an operator may point Backup at a directory tree that does
// not exist yet, and the copy must still be private (SCHEMA.md §14, T45).
func TestBackupCreatesAMissingDestinationDirectory(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	ctx := context.Background()

	root := t.TempDir()
	dest := filepath.Join(root, "backups", "2026", "netweather.db")
	if err := s.Backup(ctx, dest); err != nil {
		t.Fatalf("Backup into a missing directory: %v", err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("the backup does not exist: %v", err)
	}

	if runtime.GOOS != "windows" {
		for _, dir := range []string{
			filepath.Join(root, "backups"),
			filepath.Join(root, "backups", "2026"),
		} {
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("stat %s: %v", dir, err)
			}
			if perm := info.Mode().Perm(); perm != 0o700 {
				t.Errorf("%s mode = %04o, want 0700", dir, perm)
			}
		}
	}
}

// TestBackupRejectsAParentThatIsAFile ensures a misconfigured destination is
// reported before SQLite has to explain it, and that nothing is written.
func TestBackupRejectsAParentThatIsAFile(t *testing.T) {
	t.Parallel()

	s, _ := openTest(t)
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parent, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(parent, "backup.db")
	if err := s.Backup(context.Background(), dest); err == nil {
		t.Fatal("a backup under a regular file was accepted")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("a rejected backup left a file behind")
	}
}
