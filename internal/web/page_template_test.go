package web //nolint:testpackage // the failure injection replaces the unexported server template

import (
	"bytes"
	"context"
	"encoding/json"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/store"
)

type templateFailureCoverage struct{}

func (templateFailureCoverage) Coverage(context.Context, string, time.Time) (store.Coverage, error) {
	return store.Coverage{}, nil
}

type templateFailureIncidents struct{}

func (templateFailureIncidents) Incidents(context.Context, bool, int) ([]store.Incident, error) {
	return nil, nil
}

func (templateFailureIncidents) IncidentByID(context.Context, string) (store.Incident, []store.Attribution, []string, error) {
	return store.Incident{ID: "i1"}, nil, nil, nil
}

func failingPageTemplate(t *testing.T, name string) *template.Template {
	t.Helper()
	tmpl, err := loadTemplates()
	if err != nil {
		t.Fatalf("load templates: %v", err)
	}
	if _, err := tmpl.New(name).Parse(`<div data-partial="yes">partial {{.NoSuchTemplateField}}</div>`); err != nil {
		t.Fatalf("replace %s: %v", name, err)
	}
	return tmpl
}

func TestPageTemplateFailureReturnsBuffered500AndLogs(t *testing.T) {
	t.Parallel()

	mem := board.NewMemory(board.Target{
		ID: "1", Name: "One", Host: "one.test", Sector: "test", State: board.StateUp,
	})
	tests := []struct {
		template string
	}{
		{"board.html"},
		{"map.html"},
		{"target.html"},
		{"incidents.html"},
		{"incident.html"},
		{"coverage.html"},
		{"world.html"},
		{"hubs.html"},
		{"corridors.html"},
		{"ihi.html"},
		{"diagnostics.html"},
		{"feeds.html"},
		{"atlas.html"},
	}
	for _, tc := range tests {
		t.Run(tc.template, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			s := &server{
				deps: Deps{
					Logger:    logger,
					Source:    mem,
					Vantage:   "local",
					Version:   "test",
					Coverage:  templateFailureCoverage{},
					Incidents: templateFailureIncidents{},
				},
				auth: newAuthenticator(""),
				tmpl: failingPageTemplate(t, tc.template),
				now:  time.Now,
			}

			var handler http.HandlerFunc
			path := "/"
			switch tc.template {
			case "board.html":
				handler, path = s.handleBoard, "/board"
			case "map.html":
				handler, path = s.handleMap, "/map"
			case "target.html":
				handler, path = s.handleTarget, "/targets/1"
			case "incidents.html":
				handler, path = s.handleIncidents, "/incidents"
			case "incident.html":
				handler, path = s.handleIncident, "/incidents/i1"
			case "coverage.html":
				handler, path = s.handleCoverage, "/coverage"
			case "world.html":
				handler, path = s.handleWorld, "/world"
			case "hubs.html":
				handler, path = s.handleHubs, "/hubs"
			case "corridors.html":
				handler, path = s.handleCorridors, "/corridors"
			case "ihi.html":
				handler, path = s.handleIHI, "/ihi"
			case "diagnostics.html":
				handler, path = s.handleDiagnostics, "/diagnostics"
			case "feeds.html":
				handler, path = s.handleFeeds, "/feeds"
			case "atlas.html":
				handler, path = s.handleAtlas, "/atlas"
			}
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			withRequestID(handler).ServeHTTP(rec, req)

			resp := rec.Result()
			defer func() { _ = resp.Body.Close() }()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			page := string(raw)
			if resp.StatusCode != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body=%q", resp.StatusCode, page)
			}
			if strings.Contains(page, `data-partial="yes"`) {
				t.Fatalf("response leaked partial template output: %q", page)
			}
			if !strings.Contains(page, `data-testid="error-page"`) {
				t.Fatalf("response did not use the generic 500 page: %q", page)
			}
			headerID := resp.Header.Get("X-Request-ID")
			found := false
			for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
				var entry map[string]any
				if err := json.Unmarshal([]byte(line), &entry); err != nil {
					t.Fatalf("decode log line %q: %v", line, err)
				}
				if entry["event"] != "template_failed" || entry["template"] != tc.template {
					continue
				}
				if entry["request_id"] != headerID || headerID == "" {
					t.Fatalf("template_failed request_id = %v, want %q", entry["request_id"], headerID)
				}
				found = true
			}
			if !found {
				t.Fatalf("missing template_failed log for %s; logs=%s", tc.template, logs.String())
			}
		})
	}
}

func TestLoginAndTraceTemplateFailureUseGeneric500(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		template string
		invoke   func(*server, http.ResponseWriter, *http.Request)
	}{
		{
			name:     "login",
			template: "login.html",
			invoke: func(s *server, w http.ResponseWriter, r *http.Request) {
				s.renderLogin(w, r, http.StatusOK, loginView{})
			},
		},
		{
			name:     "trace",
			template: "trace.html",
			invoke: func(s *server, w http.ResponseWriter, r *http.Request) {
				s.renderTrace(w, r, tracePageView{ID: "1"})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			s := &server{
				deps: Deps{
					Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
					Source: board.NewMemory(),
				},
				auth: newAuthenticator(""),
				tmpl: failingPageTemplate(t, tc.template),
				now:  time.Now,
			}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			withRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tc.invoke(s, w, r)
			})).ServeHTTP(rec, req)

			resp := rec.Result()
			defer func() { _ = resp.Body.Close() }()
			page, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body=%q", resp.StatusCode, page)
			}
			if strings.Contains(string(page), "partial") || !strings.Contains(string(page), `data-testid="error-page"`) {
				t.Fatalf("unexpected failure page: %q", page)
			}
			if !strings.Contains(logs.String(), `"event":"template_failed"`) ||
				!strings.Contains(logs.String(), `"template":"`+tc.template+`"`) {
				t.Fatalf("missing template_failed log for %s: %s", tc.template, logs.String())
			}
		})
	}
}

func TestErrorTemplateFailureFallsBackToPlain500(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	s := &server{
		deps: Deps{
			Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
			Source: board.NewMemory(),
		},
		auth: newAuthenticator(""),
		tmpl: failingPageTemplate(t, "error.html"),
		now:  time.Now,
	}
	req := httptest.NewRequest(http.MethodGet, "/board", nil)
	rec := httptest.NewRecorder()
	withRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.renderError(w, r, http.StatusServiceUnavailable, "unavailable")
	})).ServeHTTP(rec, req)

	resp := rec.Result()
	defer func() { _ = resp.Body.Close() }()
	page, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if strings.Contains(string(page), "partial") || strings.Contains(string(page), `data-testid="error-page"`) {
		t.Fatalf("unexpected fallback body: %q", page)
	}
	if !strings.Contains(logs.String(), `"event":"template_failed"`) ||
		!strings.Contains(logs.String(), `"template":"error.html"`) {
		t.Fatalf("missing error.html template_failed log: %s", logs.String())
	}
}
