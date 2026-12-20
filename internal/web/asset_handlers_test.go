package web //nolint:testpackage // the tests drive the unexported asset handlers directly

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

type failingAssetSource struct {
	err error
}

func (s failingAssetSource) Snapshot(context.Context) ([]board.Target, error) {
	return nil, s.err
}

func (s failingAssetSource) LookupTarget(context.Context, string) (board.Target, bool, error) {
	return board.Target{}, false, s.err
}

type errorAssetLogos struct {
	err error
}

func (l errorAssetLogos) CachedLogo(context.Context, string) (string, []byte, bool, error) {
	return "", nil, false, l.err
}

type cachedAssetLogos struct {
	contentType string
	data        []byte
}

func (l cachedAssetLogos) CachedLogo(context.Context, string) (string, []byte, bool, error) {
	return l.contentType, l.data, true, nil
}

func assetHandlerTestServer(source board.Source, logger *slog.Logger) *server {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &server{deps: Deps{Source: source, Logger: logger}}
}

func assetTestTarget() board.Target {
	return board.Target{ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp}
}

func TestAssetHandlersAllowGetAndHeadAndRefusePost(t *testing.T) {
	t.Parallel()

	s := assetHandlerTestServer(board.NewMemory(assetTestTarget()), nil)
	handlers := []struct {
		name  string
		path  string
		serve func(http.ResponseWriter, *http.Request)
	}{
		{name: "icon", path: "/icon/1.svg", serve: s.handleIcon},
		{name: "logo", path: "/logo/1", serve: s.handleLogo},
		{name: "flag", path: "/flag/de.svg", serve: handleFlag},
	}
	methods := []struct {
		method     string
		wantStatus int
		wantAllow  string
	}{
		{method: http.MethodGet, wantStatus: http.StatusOK},
		{method: http.MethodHead, wantStatus: http.StatusOK},
		{method: http.MethodPost, wantStatus: http.StatusMethodNotAllowed, wantAllow: "GET, HEAD"},
	}
	for _, h := range handlers {
		for _, m := range methods {
			t.Run(h.name+"/"+m.method, func(t *testing.T) {
				t.Parallel()

				rec := httptest.NewRecorder()
				h.serve(rec, httptest.NewRequest(m.method, h.path, nil))

				if rec.Code != m.wantStatus {
					t.Fatalf("status = %d, want %d; body=%q", rec.Code, m.wantStatus, rec.Body.String())
				}
				if got := rec.Header().Get("Allow"); got != m.wantAllow {
					t.Errorf("Allow = %q, want %q", got, m.wantAllow)
				}
				if m.wantStatus == http.StatusMethodNotAllowed && !strings.Contains(rec.Body.String(), "method not allowed") {
					t.Errorf("body = %q, want a method-not-allowed message", rec.Body.String())
				}
			})
		}
	}
}

func TestAssetHandlersSetInertSVGCSP(t *testing.T) {
	t.Parallel()

	const wantCSP = "default-src 'none'"
	target := assetTestTarget()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cachedPNG := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

	cases := []struct {
		name        string
		source      board.Source
		logos       LogoReader
		path        string
		serve       func(*server, http.ResponseWriter, *http.Request)
		wantType    string
		wantSVGBody bool
		wantBody    []byte
	}{
		{
			name:        "direct icon",
			source:      board.NewMemory(target),
			path:        "/icon/1.svg",
			serve:       func(s *server, w http.ResponseWriter, r *http.Request) { s.handleIcon(w, r) },
			wantType:    "image/svg+xml; charset=utf-8",
			wantSVGBody: true,
		},
		{
			name:        "logo fallback",
			source:      board.NewMemory(target),
			path:        "/logo/1",
			serve:       func(s *server, w http.ResponseWriter, r *http.Request) { s.handleLogo(w, r) },
			wantType:    "image/svg+xml; charset=utf-8",
			wantSVGBody: true,
		},
		{
			name:     "cached logo",
			source:   board.NewMemory(target),
			logos:    cachedAssetLogos{contentType: "image/png", data: cachedPNG},
			path:     "/logo/1",
			serve:    func(s *server, w http.ResponseWriter, r *http.Request) { s.handleLogo(w, r) },
			wantType: "image/png",
			wantBody: cachedPNG,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := &server{deps: Deps{Source: tc.source, Logger: logger, Logos: tc.logos}}
			rec := httptest.NewRecorder()
			tc.serve(s, rec, httptest.NewRequest(http.MethodGet, tc.path, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d; body=%q", rec.Code, http.StatusOK, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != tc.wantType {
				t.Errorf("Content-Type = %q, want %q", got, tc.wantType)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != wantCSP {
				t.Errorf("CSP = %q, want %q", got, wantCSP)
			}
			if tc.wantSVGBody && !strings.Contains(rec.Body.String(), "<svg") {
				t.Errorf("body is not the generated SVG:\n%s", rec.Body.String())
			}
			if tc.wantBody != nil && !bytes.Equal(rec.Body.Bytes(), tc.wantBody) {
				t.Errorf("body = %v, want %v", rec.Body.Bytes(), tc.wantBody)
			}
		})
	}
}

func TestIconAndLogoReturn503OnMissingSourceOrLookupFailure(t *testing.T) {
	t.Parallel()

	handlers := []struct {
		name  string
		path  string
		serve func(*server, http.ResponseWriter, *http.Request)
	}{
		{
			name: "icon",
			path: "/icon/1.svg",
			serve: func(s *server, w http.ResponseWriter, r *http.Request) {
				s.handleIcon(w, r)
			},
		},
		{
			name: "logo",
			path: "/logo/1",
			serve: func(s *server, w http.ResponseWriter, r *http.Request) {
				s.handleLogo(w, r)
			},
		},
	}
	sources := []struct {
		name   string
		source board.Source
	}{
		{name: "nil source", source: nil},
		{name: "failing lookup", source: failingAssetSource{err: errors.New("lookup failed")}},
	}
	for _, h := range handlers {
		for _, src := range sources {
			t.Run(h.name+"/"+src.name, func(t *testing.T) {
				t.Parallel()

				s := assetHandlerTestServer(src.source, nil)
				rec := httptest.NewRecorder()
				h.serve(s, rec, httptest.NewRequest(http.MethodGet, h.path, nil))

				if rec.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want %d; body=%q", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
				}
				if !strings.Contains(rec.Body.String(), "board unavailable") {
					t.Errorf("body = %q, want board unavailable", rec.Body.String())
				}
			})
		}
	}
}

func TestLogoReadErrorLogsAndFallsBackToGeneratedIcon(t *testing.T) {
	t.Parallel()

	const readErr = "cache read failed"
	target := assetTestTarget()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	s := &server{deps: Deps{
		Source: board.NewMemory(target),
		Logger: logger,
		Logos:  errorAssetLogos{err: errors.New(readErr)},
	}}

	rec := httptest.NewRecorder()
	s.handleLogo(rec, httptest.NewRequest(http.MethodGet, "/logo/1", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/svg+xml; charset=utf-8" {
		t.Errorf("Content-Type = %q, want the generated SVG type", got)
	}
	if got, want := rec.Body.String(), renderIcon(target.Name, target.Host); got != want {
		t.Errorf("body = %q, want the generated SVG %q", got, want)
	}

	var record map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var got map[string]any
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			continue
		}
		if got["event"] == "logo_failed" {
			record = got
			break
		}
	}
	if record == nil {
		t.Fatalf("no logo_failed log line in:\n%s", logs.String())
	}
	checks := map[string]string{
		"msg":       "logo read failed",
		"level":     "WARN",
		"component": "http",
		"target_id": "1",
		"error":     readErr,
	}
	for key, want := range checks {
		if got, _ := record[key].(string); got != want {
			t.Errorf("log %s = %q, want %q; line=%v", key, got, want, record)
		}
	}
}
