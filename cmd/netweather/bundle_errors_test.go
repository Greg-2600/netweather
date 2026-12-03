package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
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
