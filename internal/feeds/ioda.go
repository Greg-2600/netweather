package feeds

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// IODA is the Georgia Tech Internet Outage Detection and Analysis feed. It is
// the first corroboration source because it already answers "is something large
// happening in this country?"; reimplementing it would be the wrong project.
type IODA struct {
	// Endpoint is the events URL. It is injectable so tests do not need IODA.
	Endpoint string
	// SummaryEndpoint is the ranked country-summary URL used by FetchLevels.
	// It is injectable so the level feed can be tested without IODA.
	SummaryEndpoint string
	Client          *http.Client
	// Lookback bounds the query window; the API returns recent events anyway,
	// but a short explicit window keeps the slow response small.
	Lookback time.Duration
	// LevelLimit caps how many ranked countries FetchLevels stores per poll.
	LevelLimit int
	Now        func() time.Time
	// MaxBytes caps the response before parsing.
	MaxBytes int64
}

// DefaultIODAEndpoint is the public v2 outages endpoint.
const DefaultIODAEndpoint = "https://api.ioda.inetintel.cc.gatech.edu/v2/outages/events"

// IODA lookback bounds keep an events or summary query short enough to answer
// quickly. The compiled default uses the widest window, and operators can set a
// shorter one when they want faster answers.
const (
	MinIODALookback     = time.Hour
	MaxIODALookback     = 24 * time.Hour
	DefaultIODALookback = 24 * time.Hour
)

// NewIODA returns a client with the production defaults. A nil client is a
// configuration error at call time, not a panic here.
func NewIODA(client *http.Client) *IODA {
	return &IODA{
		Endpoint:        DefaultIODAEndpoint,
		SummaryEndpoint: DefaultIODASummaryEndpoint,
		Client:          client,
		Lookback:        DefaultIODALookback,
		LevelLimit:      DefaultIODALevelLimit,
		Now:             time.Now,
		MaxBytes:        4 << 20,
	}
}

// Fetch polls the endpoint and maps its events into the neutral shape.
//
// The parser is deliberately tolerant: IODA's payload has added fields over
// time, and a monitor that breaks when an upstream adds a key is not useful.
// Unknown fields are kept in the capped raw payload instead of being dropped.
func (i *IODA) Fetch(ctx context.Context) ([]Event, error) {
	if i.Client == nil {
		return nil, fmt.Errorf("feeds: ioda client is not configured")
	}
	endpoint := i.Endpoint
	if endpoint == "" {
		endpoint = DefaultIODAEndpoint
	}

	now := i.now()
	lookback := i.Lookback
	if lookback <= 0 {
		lookback = DefaultIODALookback
	}

	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("feeds: ioda endpoint: %w", err)
	}
	q := u.Query()
	q.Set("from", strconv.FormatInt(now.Add(-lookback).Unix(), 10))
	q.Set("until", strconv.FormatInt(now.Unix(), 10))
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("feeds: ioda request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "netweather (+https://github.com/Greg-2600/netweather)")

	resp, err := i.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("feeds: ioda: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("feeds: ioda returned %s", resp.Status)
	}

	maxBytes := i.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 4 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("feeds: ioda body: %w", err)
	}

	return parseIODA(body, now)
}

// parseIODA reads the event envelope and maps every well-formed row. It is a
// separate function so the benchmark can measure the parser without an HTTP
// round trip.
func parseIODA(body []byte, observed time.Time) ([]Event, error) {
	var envelope struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("feeds: ioda payload: %w", err)
	}

	out := make([]Event, 0, len(envelope.Data))
	for _, raw := range envelope.Data {
		event, ok := parseIODAEvent(raw, observed)
		if !ok {
			continue
		}
		out = append(out, event)
	}
	return out, nil
}

func (i *IODA) now() time.Time {
	if i.Now == nil {
		return time.Now()
	}
	return i.Now()
}

// iodaEventFields is the event shape with each interesting value left raw for
// the helpers below. Decoding straight into typed fields (instead of a
// map[string]any) avoids materialising every event twice: once as an interface
// tree and again as the re-encoded payload.
type iodaEventFields struct {
	ID          json.RawMessage `json:"id"`
	EventID     json.RawMessage `json:"event_id"`
	Start       json.RawMessage `json:"start"`
	StartedAt   json.RawMessage `json:"started_at"`
	Time        json.RawMessage `json:"time"`
	Score       json.RawMessage `json:"score"`
	Severity    json.RawMessage `json:"severity"`
	End         json.RawMessage `json:"end"`
	EndedAt     json.RawMessage `json:"ended_at"`
	Entity      json.RawMessage `json:"entity"`
	Country     json.RawMessage `json:"country"`
	CountryCode json.RawMessage `json:"country_code"`
	ASN         json.RawMessage `json:"asn"`
}

// iodaEntity is the nested affected entity: {type: "country", code: "IR"}.
type iodaEntity struct {
	Type json.RawMessage `json:"type"`
	Code json.RawMessage `json:"code"`
	Name json.RawMessage `json:"name"`
}

// parseIODAEvent extracts the stable fields and keeps the event's original JSON
// as its payload. An event with no id or no start is skipped: it cannot be
// deduplicated or placed on a timeline, and guessing would be worse than
// dropping it.
func parseIODAEvent(raw []byte, observed time.Time) (Event, bool) {
	var fields iodaEventFields
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Event{}, false
	}

	id := iodaString(fields.ID, fields.EventID)
	if id == "" {
		return Event{}, false
	}

	start, ok := iodaTime(fields.Start, fields.StartedAt, fields.Time)
	if !ok {
		return Event{}, false
	}

	event := Event{
		ExternalID: id,
		Kind:       "outage",
		Severity:   iodaFloat(fields.Score, fields.Severity),
		StartedAt:  start,
		ObservedAt: observed.UTC(),
	}
	if end, ok := iodaTime(fields.End, fields.EndedAt); ok {
		event.EndedAt = end
	}

	var entity iodaEntity
	if len(fields.Entity) > 0 {
		_ = json.Unmarshal(fields.Entity, &entity)
	}
	code := iodaString(entity.Code, entity.Name)
	switch strings.ToLower(iodaString(entity.Type)) {
	case "country":
		event.Country = strings.ToUpper(code)
	case "asn":
		if n, err := strconv.Atoi(code); err == nil {
			event.ASN = n
		}
	}
	// Some payloads flatten it instead.
	if event.Country == "" {
		event.Country = strings.ToUpper(iodaString(fields.Country, fields.CountryCode))
	}
	if event.ASN == 0 {
		if n, err := strconv.Atoi(iodaString(fields.ASN)); err == nil {
			event.ASN = n
		}
	}

	event.Payload = capPayload(string(raw), 8<<10)
	return event, true
}

// iodaString mirrors stringField for raw values: a non-empty string, or a
// number rendered exactly as IODA's older numeric ids and codes print.
func iodaString(values ...json.RawMessage) string {
	for _, raw := range values {
		if len(raw) == 0 {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			if s != "" {
				return s
			}
			continue
		}
		var v float64
		if err := json.Unmarshal(raw, &v); err == nil {
			return strconv.FormatInt(int64(v), 10)
		}
	}
	return ""
}

// iodaFloat mirrors the old map-based float helper: only JSON numbers count,
// and an absent or non-numeric value means zero.
func iodaFloat(values ...json.RawMessage) float64 {
	for _, raw := range values {
		var v float64
		if err := json.Unmarshal(raw, &v); err == nil {
			return v
		}
	}
	return 0
}

// iodaTime mirrors timeField: RFC 3339 strings, or unix seconds and
// milliseconds. A key that is present but unparseable moves on to the next
// alias, just as the map-based helper did.
func iodaTime(values ...json.RawMessage) (time.Time, bool) {
	for _, raw := range values {
		if len(raw) == 0 {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil && s != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return parsed.UTC(), true
			}
		}
		var v float64
		if err := json.Unmarshal(raw, &v); err == nil && v > 0 {
			n := int64(v)
			if n > 1e12 {
				return time.UnixMilli(n).UTC(), true
			}
			return time.Unix(n, 0).UTC(), true
		}
	}
	return time.Time{}, false
}

func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case float64:
			return strconv.FormatInt(int64(v), 10)
		}
	}
	return ""
}

// timeField accepts unix seconds or milliseconds; IODA has used both across
// versions and a monitor should not care.
func timeField(m map[string]any, keys ...string) (time.Time, bool) {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			// Radar returns RFC 3339 timestamps; IODA has used numbers.
			if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return parsed.UTC(), true
			}
		}

		v, ok := m[k].(float64)
		if !ok || v <= 0 {
			continue
		}
		n := int64(v)
		if n > 1e12 {
			return time.UnixMilli(n).UTC(), true
		}
		return time.Unix(n, 0).UTC(), true
	}
	return time.Time{}, false
}

func capPayload(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
