//go:build !windows

package selfcheck_test

import (
	"errors"
	"math"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/Greg-2600/netweather/internal/selfcheck"
)

// TestDiskFreeShareMeasuresTheTempVolume pins the happy path of the unix
// implementation: a real directory must produce a share that matches an
// independent statfs of the same directory, with a sane nonzero total and
// free space that never exceeds the total.
func TestDiskFreeShareMeasuresTheTempVolume(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	share, err := selfcheck.DiskFreeShare(dir)
	if err != nil {
		t.Fatalf("DiskFreeShare(%q): %v", dir, err)
	}
	if math.IsNaN(share) || math.IsInf(share, 0) {
		t.Fatalf("DiskFreeShare(%q) = %v, want a finite share", dir, share)
	}
	if share < 0 || share > 1 {
		t.Fatalf("DiskFreeShare(%q) = %v, want a share in [0,1]", dir, share)
	}

	// Recompute the share from raw block counts so the assertion is about the
	// arithmetic, not about how full the machine happens to be.
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatalf("statfs %q: %v", dir, err)
	}
	total := uint64(st.Blocks) * uint64(st.Bsize)
	if total == 0 {
		t.Fatalf("statfs %q reported a zero total", dir)
	}
	available := uint64(st.Bavail) * uint64(st.Bsize)
	if available > total {
		t.Fatalf("statfs %q reported %d available blocks above %d total", dir, available, total)
	}
	if want := float64(available) / float64(total); share != want {
		t.Fatalf("DiskFreeShare(%q) = %v, want %v from an independent statfs", dir, share, want)
	}
}

// TestDiskFreeShareRejectsUnusablePaths pins that a missing or empty path
// fails loudly with a clear error instead of reporting a bogus share.
func TestDiskFreeShareRejectsUnusablePaths(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		dir  func(t *testing.T) string
	}{
		{
			name: "a missing path",
			dir:  func(t *testing.T) string { return filepath.Join(t.TempDir(), "no-such-dir") },
		},
		{
			name: "an empty path",
			dir:  func(t *testing.T) string { return "" },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := tc.dir(t)
			share, err := selfcheck.DiskFreeShare(path)
			if err == nil {
				t.Fatalf("DiskFreeShare(%q) = %v, want an error", path, share)
			}
			if share != 0 {
				t.Fatalf("DiskFreeShare(%q) = %v, want a zero share with an error", path, share)
			}
			if !errors.Is(err, syscall.ENOENT) {
				t.Fatalf("DiskFreeShare(%q) error = %v, want not-exist", path, err)
			}
			if msg := err.Error(); msg == "" {
				t.Fatalf("DiskFreeShare(%q) error had an empty message", path)
			}
		})
	}
}
