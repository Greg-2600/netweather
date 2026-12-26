package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type bundleRoundTripFunc func(*http.Request) (*http.Response, error)

func (f bundleRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type bundleReadError struct{}

func (bundleReadError) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func bundleTestResponse(req *http.Request, status int, body io.Reader) *http.Response {
	if body == nil {
		body = strings.NewReader("")
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     make(http.Header),
		Body:       io.NopCloser(body),
		Request:    req,
	}
}

func bundleTestClient(fn func(*http.Request) (*http.Response, error)) *debugClient {
	return &debugClient{
		base:  "http://bundle.invalid",
		token: "token",
		http:  &http.Client{Transport: bundleRoundTripFunc(fn)},
	}
}

func TestBundleFilesRecordsFailedReads(t *testing.T) {
	client := bundleTestClient(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/v1/meta":
			return nil, errors.New("meta unavailable")
		case "/api/v1/selfcheck":
			return bundleTestResponse(req, http.StatusInternalServerError, strings.NewReader("broken")), nil
		case "/api/v1/logs":
			return bundleTestResponse(req, http.StatusOK, bundleReadError{}), nil
		default:
			return nil, errors.New("targets unavailable")
		}
	})

	files, err := bundleFiles(context.Background(), client)
	if err != nil {
		t.Fatalf("bundleFiles: %v", err)
	}

	byName := make(map[string]string, len(files))
	for _, f := range files {
		byName[f.Name] = string(f.Body)
	}
	for _, name := range []string{"meta.json", "selfcheck.json", "ring.jsonl", "probes.jsonl"} {
		if !strings.Contains(byName[name], "error") {
			t.Errorf("%s does not record the failed read: %q", name, byName[name])
		}
	}
}

func TestCollectProblemProbesRejectsMalformedTargets(t *testing.T) {
	client := bundleTestClient(func(req *http.Request) (*http.Response, error) {
		return bundleTestResponse(req, http.StatusOK, strings.NewReader("not-json")), nil
	})

	_, err := collectProblemProbes(context.Background(), client)
	if err == nil || !strings.Contains(err.Error(), "targets down") {
		t.Fatalf("error = %v, want a targets-down parse error", err)
	}
}

func TestCollectProblemProbesRecordsPerTargetErrors(t *testing.T) {
	client := bundleTestClient(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/api/v1/targets" && req.URL.Query().Get("state") == "down":
			return bundleTestResponse(req, http.StatusOK, strings.NewReader(
				`{"data":[{"id":"1","host":"down.example"},{"id":"2","host":"two.example"}]}`)), nil
		case req.URL.Path == "/api/v1/targets":
			return bundleTestResponse(req, http.StatusOK, strings.NewReader(`{"data":[]}`)), nil
		case strings.HasPrefix(req.URL.Path, "/api/v1/targets/1/probes"):
			return bundleTestResponse(req, http.StatusInternalServerError, strings.NewReader("broken")), nil
		case strings.HasPrefix(req.URL.Path, "/api/v1/targets/2/probes"):
			return bundleTestResponse(req, http.StatusOK, strings.NewReader(
				`{"data":[{"ts":"2026-11-17T12:00:00Z"},{"state":"down"}]}`)), nil
		default:
			return bundleTestResponse(req, http.StatusNotFound, nil), nil
		}
	})

	body, err := collectProblemProbes(context.Background(), client)
	if err != nil {
		t.Fatalf("collectProblemProbes: %v", err)
	}
	text := string(body)
	if !strings.Contains(text, `"target":"down.example","error"`) {
		t.Fatalf("per-target read error missing: %q", text)
	}
	if !strings.Contains(text, `"target":"two.example"`) || !strings.Contains(text, `"state":"down"`) {
		t.Fatalf("probe rows missing: %q", text)
	}
}

func TestDebugBundleRejectsUnknownFlag(t *testing.T) {
	if err := debugBundle([]string{"--does-not-exist"}, io.Discard); err == nil {
		t.Fatal("an unknown debug bundle flag was accepted")
	}
}

func TestDebugBundleReportsWriteFailure(t *testing.T) {
	srv := bundleServer(t)
	t.Setenv("NETWEATHER_API_URL", srv.URL)
	t.Setenv("NETWEATHER_UI_TOKEN", "bundle-token")
	t.Setenv("NETWEATHER_CONFIG", "")

	if err := debugBundle([]string{"-o", t.TempDir()}, io.Discard); err == nil {
		t.Fatal("a bundle output path that is a directory was accepted")
	}
}

// openBundleEntries unpacks a tar.gz bundle and reports the first read error.
// Unlike readBundle it never calls t.Fatal, so tests can assert that a
// truncated or corrupt archive fails loudly instead of passing quietly as a
// complete bundle.
func openBundleEntries(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()

	out := make(map[string]string)
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		out[header.Name] = string(body)
	}
}

// TestBundleMissingArchivePaths covers output paths whose parent directory
// does not exist: the write must fail and leave no partial file or directory
// behind, so an operator cannot mistake a failed bundle for a real one.
func TestBundleMissingArchivePaths(t *testing.T) {
	t.Run("writeTarGz into a missing directory", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "no-such-dir", "bundle.tar.gz")
		err := writeTarGz(missing, []bundleFile{{Name: "a.txt", Body: []byte("x")}})
		if err == nil {
			t.Fatal("a bundle into a missing directory was accepted")
		}
		if _, statErr := os.Stat(missing); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("a partial bundle was left behind: %v", statErr)
		}
		if _, statErr := os.Stat(filepath.Dir(missing)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("the missing archive directory was created: %v", statErr)
		}
	})

	t.Run("debug bundle -o into a missing directory", func(t *testing.T) {
		srv := bundleServer(t)
		t.Setenv("NETWEATHER_API_URL", srv.URL)
		t.Setenv("NETWEATHER_UI_TOKEN", "bundle-token")
		t.Setenv("NETWEATHER_CONFIG", "")

		missing := filepath.Join(t.TempDir(), "no-such-dir", "bundle.tar.gz")
		if err := debugBundle([]string{"-o", missing}, io.Discard); err == nil {
			t.Fatal("debug bundle into a missing directory was accepted")
		}
		if _, statErr := os.Stat(missing); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("a partial bundle was left behind: %v", statErr)
		}
	})
}

// TestBundleUnreadablePaths covers paths that exist but cannot be read or
// written as expected: a config path that is a directory, and an output path
// under a regular file. Neither may abort the bundle silently or crash it.
func TestBundleUnreadablePaths(t *testing.T) {
	t.Run("redacted config path is a directory", func(t *testing.T) {
		// A directory exists at the config path but cannot be read as a
		// file; the redaction block states the gap instead of carrying
		// nothing.
		t.Setenv("NETWEATHER_CONFIG", t.TempDir())
		if got := string(redactedConfig()); !strings.Contains(got, "config unavailable") {
			t.Fatalf("unreadable config = %q", got)
		}
	})

	t.Run("debug bundle tolerates an unreadable config", func(t *testing.T) {
		srv := bundleServer(t)
		t.Setenv("NETWEATHER_API_URL", srv.URL)
		t.Setenv("NETWEATHER_UI_TOKEN", "bundle-token")
		t.Setenv("NETWEATHER_CONFIG", t.TempDir())

		output := filepath.Join(t.TempDir(), "bundle.tar.gz")
		if err := debugBundle([]string{"-o", output}, io.Discard); err != nil {
			t.Fatalf("debugBundle with an unreadable config: %v", err)
		}
		files := readBundle(t, output)
		if !strings.Contains(files["config.redacted.yaml"], "config unavailable") {
			t.Fatalf("config.redacted.yaml = %q", files["config.redacted.yaml"])
		}
	})

	t.Run("output path under a regular file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "blocker")
		if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeTarGz(filepath.Join(blocker, "bundle.tar.gz"), nil); err == nil {
			t.Fatal("a bundle output path under a regular file was accepted")
		}
	})
}

// TestBundleTruncatedInputs covers API bodies that are cut off mid-record:
// the bundle must record the stated gap and keep collecting, never abort or
// drop the remaining files.
func TestBundleTruncatedInputs(t *testing.T) {
	t.Run("truncated logs envelope", func(t *testing.T) {
		client := bundleTestClient(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/v1/logs" {
				return bundleTestResponse(req, http.StatusOK, strings.NewReader(
					`{"data":[{"ts":"2026-12-25T00:00:00Z","message":"cut`)), nil
			}
			return bundleTestResponse(req, http.StatusOK, strings.NewReader(`{"data":[]}`)), nil
		})

		files, err := bundleFiles(context.Background(), client)
		if err != nil {
			t.Fatalf("bundleFiles: %v", err)
		}
		byName := make(map[string]string, len(files))
		for _, f := range files {
			byName[f.Name] = string(f.Body)
		}
		if !strings.Contains(byName["ring.jsonl"], "unreadable envelope") {
			t.Errorf("ring.jsonl does not record the truncated body: %q", byName["ring.jsonl"])
		}
		if _, ok := byName["MANIFEST.txt"]; !ok {
			t.Error("a truncated API body aborted the whole bundle")
		}
	})

	t.Run("truncated probes envelope", func(t *testing.T) {
		client := bundleTestClient(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Path == "/api/v1/targets" && req.URL.Query().Get("state") == "down":
				return bundleTestResponse(req, http.StatusOK, strings.NewReader(
					`{"data":[{"id":"1","host":"cut.example"}]}`)), nil
			case strings.HasPrefix(req.URL.Path, "/api/v1/targets/1/probes"):
				return bundleTestResponse(req, http.StatusOK, strings.NewReader(
					`{"data":[{"ts":"2026-12-25T00:00:00Z","state":"down"`)), nil
			default:
				return bundleTestResponse(req, http.StatusOK, strings.NewReader(`{"data":[]}`)), nil
			}
		})

		body, err := collectProblemProbes(context.Background(), client)
		if err != nil {
			t.Fatalf("collectProblemProbes: %v", err)
		}
		text := string(body)
		if !strings.Contains(text, `"target":"cut.example"`) || !strings.Contains(text, "unreadable envelope") {
			t.Fatalf("a truncated probes body was not recorded as a per-target error: %q", text)
		}
	})
}

// pseudoRandomBody is a deterministic, hard-to-compress payload: a bundle
// built from it truncated in half always fails partway through, whatever the
// gzip encoder does with highly repetitive data.
func pseudoRandomBody(n int) []byte {
	out := make([]byte, n)
	state := uint32(12345)
	for i := range out {
		state = state*1664525 + 1013904223
		out[i] = byte(state >> 24)
	}
	return out
}

// TestBundleCorruptArchive covers the archive on disk after it has been
// written: an intact bundle reads back completely, garbage, truncation and
// bit rot are detected, and a damaged file never passes as a complete bundle.
func TestBundleCorruptArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle.tar.gz")
	big := pseudoRandomBody(64 << 10)
	files := []bundleFile{
		{Name: "a.txt", Body: big},
		{Name: "b.txt", Body: []byte("world")},
	}
	if err := writeTarGz(path, files); err != nil {
		t.Fatalf("writeTarGz: %v", err)
	}

	entries, err := openBundleEntries(path)
	if err != nil {
		t.Fatalf("a written bundle does not read back: %v", err)
	}
	if entries["a.txt"] != string(big) || entries["b.txt"] != "world" {
		t.Fatalf("bundle entries changed in the archive: %q", entries)
	}

	t.Run("garbage where the archive should be", func(t *testing.T) {
		if err := os.WriteFile(path, []byte("this is not a gzip stream"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openBundleEntries(path); err == nil {
			t.Fatal("a non-gzip file was accepted as a bundle")
		}
	})

	t.Run("truncated archive", func(t *testing.T) {
		// writeTarGz opens with O_TRUNC, so this rewrites the intact bundle.
		if err := writeTarGz(path, files); err != nil {
			t.Fatalf("writeTarGz: %v", err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		// Halving the file lands inside the first entry's body, so the
		// archive fails partway through instead of reading as complete.
		if err := os.Truncate(path, info.Size()/2); err != nil {
			t.Fatal(err)
		}
		if entries, err := openBundleEntries(path); err == nil {
			t.Fatalf("a truncated bundle read as complete with %d entries", len(entries))
		}
	})

	t.Run("corrupted archive body", func(t *testing.T) {
		if err := writeTarGz(path, files); err != nil {
			t.Fatalf("writeTarGz: %v", err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// Flip a byte deep inside the compressed stream: the bundle must
		// not pass as the intact original, whether that surfaces as a
		// decode error or as altered content.
		mid := len(raw) / 2
		raw[mid] ^= 0xFF
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		entries, err := openBundleEntries(path)
		if err == nil && entries["a.txt"] == string(big) && entries["b.txt"] == "world" {
			t.Fatal("a corrupted bundle read as the intact original")
		}
	})
}

// TestBundleEmptyManifest covers the degenerate manifest cases: no files at
// all produce an empty manifest and a readable, empty archive, and a single
// entry is listed with its real SHA-256 and size.
func TestBundleEmptyManifest(t *testing.T) {
	if got := manifest(nil); len(got) != 0 {
		t.Fatalf("manifest(nil) = %q", got)
	}
	if got := manifest([]bundleFile{}); len(got) != 0 {
		t.Fatalf("manifest of an empty file list = %q", got)
	}

	body := []byte("hello")
	sum := sha256.Sum256(body)
	want := fmt.Sprintf("%s  a.txt  %d bytes\n", hex.EncodeToString(sum[:]), len(body))
	if got := string(manifest([]bundleFile{{Name: "a.txt", Body: body}})); got != want {
		t.Fatalf("manifest = %q, want %q", got, want)
	}

	// Zero files still produce a readable, empty archive rather than an
	// error or a malformed file.
	path := filepath.Join(t.TempDir(), "empty.tar.gz")
	if err := writeTarGz(path, nil); err != nil {
		t.Fatalf("writeTarGz with no files: %v", err)
	}
	entries, err := openBundleEntries(path)
	if err != nil {
		t.Fatalf("an empty bundle does not read back: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("an empty bundle contains entries: %v", entries)
	}
}
