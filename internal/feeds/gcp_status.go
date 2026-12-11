package feeds

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// GCPStatus reads Google Cloud's incidents JSON. It is a separate adapter from
// Statuspage because the shape is a bare array with different field names and a
// distinct impact vocabulary.
type GCPStatus struct {
	// URL is the incidents endpoint, injectable for tests.
	URL      string
	Client   *http.Client
	Now      func() time.Time
	MaxBytes int64
}

// DefaultGCPStatusURL is the public incidents feed.
const DefaultGCPStatusURL = "https://status.cloud.google.com/incidents.json"

// NewGCPStatus returns a client with the production defaults.
func NewGCPStatus(client *http.Client) *GCPStatus {
	return &GCPStatus{
		URL:      DefaultGCPStatusURL,
		Client:   client,
		Now:      time.Now,
		MaxBytes: 4 << 20,
	}
}

// Fetch reads the incidents array and returns one event per incident.
func (g *GCPStatus) Fetch(ctx context.Context) ([]Event, error) {
	if g.Client == nil {
		return nil, fmt.Errorf("feeds: gcp status client is not configured")
	}

	endpoint := strings.TrimSpace(g.URL)
	if endpoint == "" {
		endpoint = DefaultGCPStatusURL
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("feeds: gcp status request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "netweather (+https://github.com/Greg-2600/netweather)")

	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("feeds: gcp status: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("feeds: gcp status returned %s", resp.Status)
	}

	maxBytes := g.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 4 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("feeds: gcp status body: %w", err)
	}

	events, err := parseGCPStatus(body, g.now())
	if err != nil {
		return nil, fmt.Errorf("feeds: gcp status payload: %w", err)
	}
	return events, nil
}

func parseGCPStatus(body []byte, observed time.Time) ([]Event, error) {
	var incidents []gcpIncident
	if err := json.Unmarshal(body, &incidents); err != nil {
		return nil, err
	}

	out := make([]Event, 0, len(incidents))
	for _, raw := range incidents {
		event, ok := parseGCPIncident(raw, observed)
		if !ok {
			continue
		}
		out = append(out, event)
	}
	return out, nil
}

// gcpIncident is the subset of incidents.json the adapter stores. The feed
// carries very long update histories and location lists; a typed shape lets
// encoding/json skip what is dropped instead of building an interface tree for
// every key.
type gcpIncident struct {
	ID                         string        `json:"id"`
	ServiceName                string        `json:"service_name"`
	ExternalDesc               string        `json:"external_desc"`
	StatusImpact               string        `json:"status_impact"`
	Begin                      string        `json:"begin"`
	Created                    string        `json:"created"`
	Modified                   string        `json:"modified"`
	End                        string        `json:"end"`
	CurrentlyAffectedLocations []gcpLocation `json:"currently_affected_locations"`
}

type gcpLocation struct {
	Title string `json:"title"`
	ID    string `json:"id"`
}

func parseGCPIncident(raw gcpIncident, observed time.Time) (Event, bool) {
	id := raw.ID
	start, ok := firstTimeString(raw.Begin, raw.Created, raw.Modified)
	if id == "" || !ok {
		return Event{}, false
	}

	event := Event{
		ExternalID: "gcp:" + id,
		Kind:       "gcp_status",
		Severity:   gcpSeverity(raw),
		StartedAt:  start,
		ObservedAt: observed.UTC(),
	}
	if end, ok := firstTimeString(raw.End); ok {
		event.EndedAt = end
	}

	payload := gcpPayload{
		ID:           id,
		ServiceName:  raw.ServiceName,
		ExternalDesc: raw.ExternalDesc,
		StatusImpact: raw.StatusImpact,
	}
	if raw.CurrentlyAffectedLocations != nil {
		names := make([]string, 0, len(raw.CurrentlyAffectedLocations))
		for _, loc := range raw.CurrentlyAffectedLocations {
			if loc.Title != "" {
				names = append(names, loc.Title)
			} else if loc.ID != "" {
				names = append(names, loc.ID)
			}
		}
		payload.Locations = &names
	}
	if encoded, err := json.Marshal(payload); err == nil {
		event.Payload = capPayload(string(encoded), 8<<10)
	}
	return event, true
}

// gcpPayload is the stored subset. Locations is a pointer so a payload with no
// location array still omits the key, while a present but empty array encodes
// as [] just as the old map did.
type gcpPayload struct {
	ID           string    `json:"id"`
	ServiceName  string    `json:"service_name"`
	ExternalDesc string    `json:"external_desc"`
	StatusImpact string    `json:"status_impact"`
	Locations    *[]string `json:"locations,omitempty"`
}

// gcpSeverity maps GCP's status_impact vocabulary to one number.
func gcpSeverity(raw gcpIncident) float64 {
	switch strings.ToUpper(raw.StatusImpact) {
	case "SERVICE_OUTAGE", "SERVICE_DISRUPTION":
		return 1.0
	case "SERVICE_DEGRADATION":
		return 0.5
	case "SERVICE_MAINTENANCE", "SERVICE_INFORMATION":
		return 0.2
	}
	return 0.3
}

func (g *GCPStatus) now() time.Time {
	if g.Now == nil {
		return time.Now()
	}
	return g.Now()
}
