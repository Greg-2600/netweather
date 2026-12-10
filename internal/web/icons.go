package web

import (
	"context"
	"fmt"
	"hash/fnv"
	"html"
	"net/http"
	"strings"

	"github.com/Greg-2600/netweather/internal/board"
)

// handleIcon serves a generated square icon for one target.
//
// It is the neutral fallback. A target with a cached, verified favicon uses
// /logo/{id} instead; the generated icon carries the site's initial and a
// stable colour derived from its host, so a target without a usable logo still
// reads as a distinct mark. The favicon fetch itself is server side and never
// happens because a browser asked for this page.
func (s *server) handleIcon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Source == nil {
		http.Error(w, "board unavailable", http.StatusServiceUnavailable)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/icon/")
	id := strings.TrimSuffix(rest, ".svg")
	if id == "" || strings.Contains(id, "/") || !strings.HasSuffix(rest, ".svg") {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	target, found, err := s.lookupTarget(r.Context(), id)
	if err != nil {
		s.deps.Logger.Warn("icon target lookup failed", "event", "icon_failed", "component", "http", "error", err)
		http.Error(w, "board unavailable", http.StatusServiceUnavailable)
		return
	}
	if !found {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	serveTargetIcon(w, target)
}

// lookupTarget reads one target by id. A Source that implements board.Lookup
// answers with a point read; older or test sources fall back to a full
// snapshot. Both paths validate against the live board, so a deleted target
// still becomes a 404 instead of a stale asset.
func (s *server) lookupTarget(ctx context.Context, id string) (board.Target, bool, error) {
	if lookup, ok := s.deps.Source.(board.Lookup); ok {
		return lookup.LookupTarget(ctx, id)
	}
	targets, err := s.deps.Source.Snapshot(ctx)
	if err != nil {
		return board.Target{}, false, err
	}
	for _, t := range targets {
		if t.ID == id {
			return t, true, nil
		}
	}
	return board.Target{}, false, nil
}

// serveTargetIcon writes the generated mark for one target. The icon is stable
// for a target's lifetime, so caching keeps the board from re-fetching a screen
// of them on every navigation.
func serveTargetIcon(w http.ResponseWriter, t board.Target) {
	icon := renderIcon(t.Name, t.Host)
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(icon))
}

// renderIcon builds the SVG. The hue is stable per host and the initial comes
// from the display name, so two targets behind the same CDN still differ.
func renderIcon(name, host string) string {
	initial := "?"
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		runes := []rune(trimmed)
		initial = strings.ToUpper(string(runes[0]))
	} else if host != "" {
		initial = strings.ToUpper(string([]rune(host)[0]))
	}

	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(host)))
	hue := int(h.Sum32() % 360)

	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" role="img" aria-label="%s">
  <rect width="64" height="64" rx="14" fill="hsl(%d 55%% 42%%)"/>
  <text x="32" y="43" text-anchor="middle" font-family="system-ui, -apple-system, Segoe UI, sans-serif" font-size="32" font-weight="600" fill="#ffffff">%s</text>
</svg>
`, html.EscapeString(name), hue, html.EscapeString(initial))
}

// iconURL is the template-facing path. Keeping it in one place means the tile
// and the route cannot disagree about the suffix.
func iconURL(id string) string {
	return "/icon/" + id + ".svg"
}

// logoURL is the cached favicon path. The route serves the generated icon when
// no successful image is stored.
func logoURL(id string) string {
	return "/logo/" + id
}
