package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The task runner's entry point and its error branches are process wiring, but
// they are still the only place that decides which tool runs with which flags.
// Both tests below use the fake toolchain from tasks_test.go: every child that
// would be "go" or "docker" is a copy of this test binary, so nothing reaches
// the host toolchain, the network, or the repository.
func TestMainDispatchesEveryTaskOffline(t *testing.T) {
	logPath := installFakeTools(t)
	t.Setenv("TMPDIR", t.TempDir())

	work := t.TempDir()
	for _, name := range []string{"Dockerfile", "Dockerfile.tor"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte("FROM scratch\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(work)

	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })

	for _, taskName := range []string{
		"fmt", "vet", "lint", "lint-all", "test", "cover", "ui", "ui-all",
		"e2e", "compose", "mutate", "build", "repro", "snapshot", "verify",
		"help", "-h", "--help",
	} {
		os.Args = []string{"devtool", taskName}
		main() // A failing task would exit the test process, failing the test.
	}

	calls := readFakeCalls(t, logPath)
	for _, want := range []string{
		"vet ./...",
		"tool golangci-lint run",
		"tool gofumpt -w .",
		"-tags=uitest",
		"-tags=e2e",
		"-tags=compose",
		"gremlins@v0.6.0",
		"-covermode=atomic",
	} {
		if !fakeCommand(calls, "go", want) {
			t.Errorf("main did not dispatch a command containing %q: %+v", want, calls)
		}
	}
	// build, repro (twice), snapshot (five targets) and verify's build step.
	if got := countFakeCommand(calls, "go", "build"); got != 9 {
		t.Errorf("build commands = %d, want 9: %+v", got, calls)
	}
}

func TestDevtoolErrorBranchesOffline(t *testing.T) {
	installFakeTools(t)
	fakePath := os.Getenv("PATH")
	fakeTmp := os.Getenv("TMPDIR")

	t.Run("runGo without a toolchain", func(t *testing.T) {
		t.Setenv("PATH", "")
		if err := runGo("version"); err == nil {
			t.Fatal("runGo without go on PATH should fail")
		}
	})

	t.Run("taskUIBrowsers without a toolchain", func(t *testing.T) {
		t.Setenv("PATH", "")
		if err := taskUIBrowsers(); err == nil {
			t.Fatal("taskUIBrowsers without go on PATH should fail")
		}
	})

	t.Run("taskLintAll lint failure", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("NETWEATHER_FAKE_FAIL_MATCH", "golangci-lint")
		if err := taskLintAll(); err == nil {
			t.Fatal("taskLintAll should surface a golangci-lint failure")
		}
	})

	t.Run("goEnv command failure", func(t *testing.T) {
		t.Setenv("NETWEATHER_FAKE_FAIL_MATCH", "env")
		if got := goEnv("GOROOT"); got != "" {
			t.Fatalf("goEnv after a failed query = %q, want empty", got)
		}
	})

	t.Run("taskFmt check command failures", func(t *testing.T) {
		t.Setenv("NETWEATHER_FAKE_FAIL_MATCH", "gofumpt")
		if err := taskFmt([]string{"-check"}); err == nil || !strings.Contains(err.Error(), "gofumpt:") {
			t.Fatalf("taskFmt -check with a failing gofumpt = %v", err)
		}
		t.Setenv("NETWEATHER_FAKE_FAIL_MATCH", "gci")
		if err := taskFmt([]string{"--check"}); err == nil || !strings.Contains(err.Error(), "gci:") {
			t.Fatalf("taskFmt --check with a failing gci = %v", err)
		}
	})

	t.Run("taskTest list failure", func(t *testing.T) {
		t.Setenv("NETWEATHER_FAKE_ENV_CGO_ENABLED", "1")
		t.Setenv("NETWEATHER_FAKE_FAIL_MATCH", "list")
		if err := taskTest(); err == nil || !strings.Contains(err.Error(), "list packages:") {
			t.Fatalf("taskTest with a failing go list = %v", err)
		}
	})

	t.Run("taskCover summary write failure", func(t *testing.T) {
		t.Setenv("GITHUB_STEP_SUMMARY", filepath.Join(t.TempDir(), "missing", "summary.md"))
		if err := taskCover(); err == nil || !strings.Contains(err.Error(), "open job summary") {
			t.Fatalf("taskCover with an unwritable summary = %v", err)
		}
	})

	t.Run("taskCover stale profile removal failure", func(t *testing.T) {
		notADir := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", notADir)
		if err := taskCover(); err == nil || !strings.Contains(err.Error(), "remove stale coverage profile") {
			t.Fatalf("taskCover with an unremovable profile = %v", err)
		}
	})

	t.Run("taskCover sorts packages and skips zero-statement entries", func(t *testing.T) {
		t.Setenv("TMPDIR", fakeTmp)
		t.Setenv("GITHUB_STEP_SUMMARY", "")
		t.Setenv("NETWEATHER_FAKE_PROFILE", strings.Join([]string{
			"mode: atomic",
			modulePath + "/internal/zeta/a.go:1.1,2.2 10 10",
			modulePath + "/internal/alpha/a.go:1.1,2.2 10 10",
			modulePath + "/internal/zero/a.go:1.1,2.2 0 0",
		}, "\n"))

		out, err := captureStdout(t, taskCover)
		if err != nil {
			t.Fatalf("taskCover: %v", err)
		}
		alpha := strings.Index(out, "/internal/alpha ")
		zeta := strings.Index(out, "/internal/zeta ")
		if alpha < 0 || zeta < 0 || alpha > zeta {
			t.Fatalf("coverage table is not sorted by package:\n%s", out)
		}
		if strings.Contains(out, "/internal/zero ") {
			t.Fatalf("zero-statement package should be skipped:\n%s", out)
		}
	})

	t.Run("taskBuild mkdir failure", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := os.WriteFile(distDir, []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := taskBuild(); err == nil {
			t.Fatal("taskBuild should fail when dist cannot be created")
		}
	})

	t.Run("taskRepro temp dir failure", func(t *testing.T) {
		notADir := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", notADir)
		if err := taskRepro(); err == nil {
			t.Fatal("taskRepro should fail when its temp dir cannot be created")
		}
	})

	t.Run("taskRepro digest failure", func(t *testing.T) {
		t.Setenv("TMPDIR", fakeTmp)
		t.Setenv("NETWEATHER_FAKE_NO_OUTPUT", "1")
		if err := taskRepro(); err == nil {
			t.Fatal("taskRepro should fail when a build artifact is missing")
		}
	})

	t.Run("taskSnapshot mkdir failure", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("NETWEATHER_FAKE_NO_OUTPUT", "")
		if err := os.WriteFile(distDir, []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := taskSnapshot(); err == nil {
			t.Fatal("taskSnapshot should fail when dist cannot be created")
		}
	})

	t.Run("taskSnapshot digest failure", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("NETWEATHER_FAKE_NO_OUTPUT", "1")
		if err := taskSnapshot(); err == nil {
			t.Fatal("taskSnapshot should fail when a cross-build artifact is missing")
		}
	})

	t.Run("taskSnapshot checksum write failure", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("NETWEATHER_FAKE_NO_OUTPUT", "")
		if err := os.MkdirAll(filepath.Join(distDir, "SHA256SUMS"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := taskSnapshot(); err == nil {
			t.Fatal("taskSnapshot should fail when SHA256SUMS cannot be written")
		}
	})

	t.Run("fileSHA256 unreadable stream", func(t *testing.T) {
		// Opening a directory succeeds on Unix; reading it does not. On Windows
		// the open fails instead, and either error is the behaviour under test.
		if _, err := fileSHA256(t.TempDir()); err == nil {
			t.Fatal("fileSHA256 of a directory should fail")
		}
	})

	// The fake toolchain is still what the rest of the package expects.
	t.Setenv("PATH", fakePath)
}

// captureStdout redirects the package's stdout for one call. A file rather than
// a pipe keeps the call from blocking on a full buffer, and the fake toolchain
// writes into the same file because command() copies os.Stdout at exec time.
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()

	f, err := os.CreateTemp(t.TempDir(), "stdout-*.txt")
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = f
	defer func() {
		os.Stdout = original
		_ = f.Close()
	}()

	runErr := fn()
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), runErr
}
