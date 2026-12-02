package web

import (
	"net/http"
	"strings"

	"github.com/Greg-2600/netweather/internal/board"
)

// handleLogo serves a cached target favicon from this instance. It validates
// the id against the live board the same way /icon/{id}.svg does, then returns
// the stored bytes with the verified type. A target without a usable image is
// answered with the generated icon, so this route always returns a mark.
func (s *server) handleLogo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.Source == nil {
		http.Error(w, "board unavailable", http.StatusServiceUnavailable)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/logo/")
	if rest == "" || rest == "." || rest == ".." ||
		strings.ContainsAny(rest, "/\\\r\n\x00") {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	targets, err := s.deps.Source.Snapshot(r.Context())
	if err != nil {
		s.deps.Logger.Warn("logo snapshot failed", "event", "logo_failed", "component", "http", "error", err)
		http.Error(w, "board unavailable", http.StatusServiceUnavailable)
		return
	}

	var target board.Target
	found := false
	for _, t := range targets {
		if t.ID == rest {
			target = t
			found = true
			break
		}
	}
	if !found {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	if s.deps.Logos != nil {
		contentType, data, ok, err := s.deps.Logos.CachedLogo(r.Context(), rest)
		if err != nil {
			s.deps.Logger.Warn("logo read failed", "event", "logo_failed", "component", "http", "target_id", rest, "error", err)
		} else if ok {
			w.Header().Set("Content-Type", contentType)
			w.Header().Set("Cache-Control", "private, max-age=86400")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'none'")
			_, _ = w.Write(data) //nolint:gosec // cached image bytes verified by magic number at fetch time, served with a fixed image Content-Type and nosniff, not an HTML context.
			return
		}
	}

	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	serveTargetIcon(w, target)
}

// rejectUnsafeLogoPath runs before the mux so a traversal attempt is a 404
// rather than the mux's cleaned-path redirect to another route. The handler
// repeats the id check because a future route registration must not weaken it.
func rejectUnsafeLogoPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/logo/") {
			id := strings.TrimPrefix(r.URL.Path, "/logo/")
			if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\\r\n\x00") {
				http.NotFound(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
