package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// atomFeedLimit is the newest slice of the public incident timeline. The
// incidents page asks the same reader for a larger page; a feed reader should
// not have to take the whole log.
const atomFeedLimit = 50

// atomXMLNS is the Atom 1.0 namespace. The tag URIs below use 2026 as the
// namespace date, not an incident's date, so an id stays put when the incident
// is updated.
const (
	atomXMLNS  = "http://www.w3.org/2005/Atom"
	atomFeedID = "tag:netweather,2026:incidents"
)

// incidentPageCSP is the policy the incident HTML handlers write. The feed
// uses it too, so a feed response carries the same policy as those pages.
const incidentPageCSP = "default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// handleIncidentFeed serves the public incident timeline as Atom 1.0. It is
// read only and mounted behind the same session gate as the incidents list.
func (s *server) handleIncidentFeed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	payload, err := s.buildIncidentFeed(r)
	if err != nil {
		if errors.Is(err, errIncidentLogNotConfigured) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		s.deps.Logger.Error("incident feed failed",
			"event", "incident_feed_failed", "component", "http", "error", err)
		http.Error(w, "incident log unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Header().Set("Content-Security-Policy", incidentPageCSP)
	// Titles and summaries are escaped by encoding/xml before this write.
	_, _ = w.Write(payload) //nolint:gosec // G705: encoding/xml escapes incident text; this is not an HTML document.
}

// buildIncidentFeed reads the same incident log as the list page and renders
// only the fields that page and the incident detail page already show. Target
// addresses, probe detail, vantage data, and the annotation note stay out.
func (s *server) buildIncidentFeed(r *http.Request) ([]byte, error) {
	if s.deps.Incidents == nil {
		return nil, errIncidentLogNotConfigured
	}
	rows, err := s.deps.Incidents.Incidents(r.Context(), false, atomFeedLimit)
	if err != nil {
		return nil, err
	}
	if len(rows) > atomFeedLimit {
		rows = rows[:atomFeedLimit]
	}

	entries := make([]atomEntry, 0, len(rows))
	var feedUpdated time.Time
	for _, inc := range rows {
		if !feedIncidentID(inc.ID) {
			continue
		}
		_, _, targets, err := s.deps.Incidents.IncidentByID(r.Context(), inc.ID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			targets = nil
		}
		updated := incidentFeedUpdated(inc)
		if updated.After(feedUpdated) {
			feedUpdated = updated
		}
		entries = append(entries, atomEntry{
			ID:        incidentAtomID(inc.ID),
			Title:     incidentFeedTitle(inc),
			Updated:   formatAtomTime(updated),
			Published: formatAtomTime(inc.OpenedAt),
			Link: atomLink{
				Rel:  "alternate",
				Type: "text/html",
				Href: s.externalURL(r, "/incidents/"+url.PathEscape(inc.ID)),
			},
			Summary: atomText{
				Type: "text",
				Text: incidentFeedSummary(inc, s.incidentComponentNames(r.Context(), targets)),
			},
		})
	}
	if len(entries) == 0 {
		feedUpdated = s.now().UTC()
	}

	doc := atomFeed{
		XMLNS:   atomXMLNS,
		Title:   "netweather incidents",
		ID:      atomFeedID,
		Updated: formatAtomTime(feedUpdated),
		Links: []atomLink{
			{Rel: "self", Type: "application/atom+xml", Href: s.externalURL(r, "/incidents.atom")},
			{Rel: "alternate", Type: "text/html", Href: s.externalURL(r, "/incidents")},
		},
		Author:  atomAuthor{Name: "netweather"},
		Entries: entries,
	}
	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	// bytes.Buffer grows itself. Adding the header and body lengths for a
	// make capacity is the overflow CodeQL rejects, and the document is small.
	var out bytes.Buffer
	_, _ = out.WriteString(xml.Header)
	_, _ = out.Write(body)
	if len(body) == 0 || body[len(body)-1] != '\n' {
		_ = out.WriteByte('\n')
	}
	return out.Bytes(), nil
}

// feedIncidentID reports an id the incident detail route can serve. An empty
// id or one containing a slash is the route's 404, so the feed does not emit
// a link to it.
func feedIncidentID(id string) bool {
	return id != "" && !strings.Contains(id, "/")
}

func incidentAtomID(id string) string {
	return "tag:netweather,2026:incident:" + url.PathEscape(id)
}

func incidentFeedTitle(inc store.Incident) string {
	if strings.TrimSpace(inc.Headline) == "" {
		return inc.ID
	}
	return inc.Headline
}

// incidentFeedUpdated is the latest milestone the incident page draws on its
// timeline: opened, closed, and the time an annotation was recorded. The
// annotation text is not part of the feed.
func incidentFeedUpdated(inc store.Incident) time.Time {
	updated := inc.OpenedAt
	if !inc.ClosedAt.IsZero() && inc.ClosedAt.After(updated) {
		updated = inc.ClosedAt
	}
	if !inc.AnnotatedAt.IsZero() && inc.AnnotatedAt.After(updated) {
		updated = inc.AnnotatedAt
	}
	return updated.UTC()
}

func formatAtomTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// incidentFeedSummary is the plain-text state and affected components. Names
// are the display names the incident page shows. A missing name falls back to
// the target id, which is what that page shows when it cannot label the row.
// The host and other address fields on the target are left out.
func incidentFeedSummary(inc store.Incident, components []string) string {
	var b strings.Builder
	if inc.ClosedAt.IsZero() {
		b.WriteString("open")
	} else {
		b.WriteString("closed")
		if reason := strings.TrimSpace(inc.ClosedReason); reason != "" {
			b.WriteString(" (")
			b.WriteString(reason)
			b.WriteString(")")
		}
	}
	if scope := incidentScopeText(inc); scope != "" {
		b.WriteString(". ")
		b.WriteString(scope)
	}
	b.WriteString(". Affected: ")
	if len(components) == 0 {
		b.WriteString("none recorded")
	} else {
		b.WriteString(strings.Join(components, ", "))
	}
	b.WriteByte('.')
	return b.String()
}

func incidentScopeText(inc store.Incident) string {
	scope := strings.TrimSpace(inc.Scope)
	value := strings.TrimSpace(inc.ScopeValue)
	switch {
	case scope == "" && value == "":
		return ""
	case scope == "":
		return value
	case value == "":
		return scope
	default:
		return scope + "=" + value
	}
}

func (s *server) incidentComponentNames(ctx context.Context, ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		names = append(names, s.incidentComponentName(ctx, id))
	}
	return names
}

func (s *server) incidentComponentName(ctx context.Context, id string) string {
	if s.deps.Source == nil {
		return id
	}
	target, ok, err := s.lookupTarget(ctx, id)
	if err != nil || !ok {
		return id
	}
	if name := strings.TrimSpace(target.Name); name != "" {
		return name
	}
	return id
}

// externalURL is an absolute URL for an Atom link. The scheme follows the same
// plaintext check as the rest of the UI, including a trusted proxy's
// X-Forwarded-Proto. The host is the request host.
func (s *server) externalURL(r *http.Request, path string) string {
	scheme := "http"
	if !s.insecure(r) {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host + path
}

type atomFeed struct {
	XMLName xml.Name    `xml:"feed"`
	XMLNS   string      `xml:"xmlns,attr"`
	Title   string      `xml:"title"`
	ID      string      `xml:"id"`
	Updated string      `xml:"updated"`
	Links   []atomLink  `xml:"link"`
	Author  atomAuthor  `xml:"author"`
	Entries []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Type string `xml:"type,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomAuthor struct {
	Name string `xml:"name"`
}

type atomEntry struct {
	ID        string   `xml:"id"`
	Title     string   `xml:"title"`
	Updated   string   `xml:"updated"`
	Published string   `xml:"published"`
	Link      atomLink `xml:"link"`
	Summary   atomText `xml:"summary"`
}

type atomText struct {
	Type string `xml:"type,attr,omitempty"`
	Text string `xml:",chardata"`
}
