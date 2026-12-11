package feeds

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Statuspage is the Statuspage family adapter. One client covers every company
// that uses statuspage.io plus the self-hosted status.<company>.com shape, and
// the result is corroboration: "you cannot reach it, the operator says it is
// operational" is the sentence that separates your path from their outage.
type Statuspage struct {
	// URLs are status page bases ("https://status.example.com") or full
	// summary.json URLs. They are operator input, not discovered.
	URLs     []string
	Client   *http.Client
	Now      func() time.Time
	MaxBytes int64
}

// NewStatuspage returns a client for the given pages.
func NewStatuspage(client *http.Client, urls []string) *Statuspage {
	return &Statuspage{
		URLs:     urls,
		Client:   client,
		Now:      time.Now,
		MaxBytes: 2 << 20,
	}
}

// Fetch polls every page and returns one event per incident. An empty incident
// list is a successful poll: "operational" is information, not absence.
func (s *Statuspage) Fetch(ctx context.Context) ([]Event, error) {
	if s.Client == nil {
		return nil, fmt.Errorf("feeds: statuspage client is not configured")
	}
	if len(s.URLs) == 0 {
		return nil, fmt.Errorf("feeds: statuspage needs at least one URL")
	}

	now := s.now()
	var out []Event
	for _, raw := range s.URLs {
		endpoint, host, err := statuspageSummaryURL(raw)
		if err != nil {
			return nil, err
		}
		events, err := s.fetchPage(ctx, endpoint, host, now)
		if err != nil {
			return nil, err
		}
		out = append(out, events...)
	}
	return out, nil
}

// statuspageSummaryURL normalises a configured value into the summary endpoint
// and a stable host label. A bare base gets the documented path appended.
func statuspageSummaryURL(raw string) (endpoint, host string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("feeds: statuspage URL is empty")
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", fmt.Errorf("feeds: statuspage URL %q: %w", trimmed, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", fmt.Errorf("feeds: statuspage URL %q must be http(s)", trimmed)
	}
	if u.Host == "" {
		return "", "", fmt.Errorf("feeds: statuspage URL %q has no host", trimmed)
	}

	if !strings.HasSuffix(u.Path, "/summary.json") {
		u.Path = strings.TrimRight(u.Path, "/") + "/api/v2/summary.json"
	}
	return u.String(), u.Host, nil
}

func (s *Statuspage) fetchPage(ctx context.Context, endpoint, host string, observed time.Time) ([]Event, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("feeds: statuspage request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "netweather (+https://github.com/Greg-2600/netweather)")

	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("feeds: statuspage %s: %w", host, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("feeds: statuspage %s returned %s", host, resp.Status)
	}

	maxBytes := s.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("feeds: statuspage %s body: %w", host, err)
	}

	events, err := parseStatuspageSummary(body, host, observed)
	if err != nil {
		return nil, fmt.Errorf("feeds: statuspage %s payload: %w", host, err)
	}
	return events, nil
}

func parseStatuspageSummary(body []byte, host string, observed time.Time) ([]Event, error) {
	var summary struct {
		Page struct {
			Name string `json:"name"`
		} `json:"page"`
		Incidents []statuspageIncident `json:"incidents"`
	}
	if err := json.Unmarshal(body, &summary); err != nil {
		return nil, err
	}

	events := make([]Event, 0, len(summary.Incidents))
	for _, raw := range summary.Incidents {
		event, ok := parseStatuspageIncident(host, summary.Page.Name, raw, observed)
		if !ok {
			continue
		}
		events = append(events, event)
	}
	return events, nil
}

// statuspageIncident is the subset of summary.json the adapter stores. It is a
// typed shape (rather than map[string]any) so that encoding/json skips the
// long incident_updates history without materialising it: that history is
// deliberately dropped and used to cost tens of allocations per incident.
type statuspageIncident struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Impact     string `json:"impact"`
	CreatedAt  string `json:"created_at"`
	StartedAt  string `json:"started_at"`
	UpdatedAt  string `json:"updated_at"`
	ResolvedAt string `json:"resolved_at"`
	Shortlink  string `json:"shortlink"`
}

func parseStatuspageIncident(host, provider string, raw statuspageIncident, observed time.Time) (Event, bool) {
	id := raw.ID
	name := raw.Name
	start, ok := firstTimeString(raw.CreatedAt, raw.StartedAt, raw.UpdatedAt)
	if id == "" || !ok {
		return Event{}, false
	}

	event := Event{
		ExternalID: host + ":" + id,
		Kind:       "statuspage",
		Severity:   statuspageSeverity(raw),
		StartedAt:  start,
		ObservedAt: observed.UTC(),
	}
	if end, ok := firstTimeString(raw.ResolvedAt); ok {
		event.EndedAt = end
	}

	// Keep the useful human fields and drop the update history, which can be
	// long and is not part of the corroboration signal.
	payload := statuspagePayload{
		Name:     name,
		Status:   raw.Status,
		Impact:   raw.Impact,
		URL:      raw.Shortlink,
		Evidence: "provider-reported",
		Provider: provider,
	}
	if encoded, err := json.Marshal(payload); err == nil {
		event.Payload = capPayload(string(encoded), 8<<10)
	}
	return event, true
}

// statuspagePayload is the stored corroboration subset. Provider is omitted for
// pages that do not name themselves, matching the old map-based encoding.
type statuspagePayload struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Impact   string `json:"impact"`
	URL      string `json:"url"`
	Evidence string `json:"evidence"`
	Provider string `json:"provider,omitempty"`
}

// firstTimeString returns the first value that parses as RFC 3339, mirroring the
// old timeField alias search: a present but unparseable key falls through to the
// next one.
func firstTimeString(values ...string) (time.Time, bool) {
	for _, value := range values {
		if value == "" {
			continue
		}
		if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}

// statuspageSeverity maps Statuspage's impact vocabulary onto one number.
func statuspageSeverity(raw statuspageIncident) float64 {
	switch strings.ToLower(raw.Impact) {
	case "critical":
		return 1.0
	case "major":
		return 0.8
	case "minor":
		return 0.4
	case "maintenance":
		return 0.2
	}
	// No impact field: a resolved incident is less interesting than an active
	// one, but both are corroboration.
	if raw.Status == "resolved" {
		return 0.1
	}
	return 0.3
}

func (s *Statuspage) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}
