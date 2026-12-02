package web

import (
	"net/http"
	"strings"

	flagassets "github.com/Greg-2600/netweather/internal/web/flags"
)

// handleFlag serves one bundled SVG flag. Flags are public static assets like
// /static: they are not derived from this instance's targets or operator data,
// so they do not need the session that protects the board.
//
// The code is looked up in the embedded file list before any path is built, so
// a traversal string or an unknown code is a plain 404 and is never reflected.
func handleFlag(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/flag/")
	if !strings.HasSuffix(rest, ".svg") {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	code := flagassets.Code(strings.TrimSuffix(rest, ".svg"))
	if code == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	data, ok := flagassets.Read(code)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// The image is inert artwork: no script, no network, no navigation. This
	// replaces the page policy for this response only.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	_, _ = w.Write(data) //nolint:gosec // data is an embedded static SVG asset, not user input.
}

// flagCode normalises a country code to the lower-case flag-icons stem used by
// the bundled assets, or "" when the build has no flag for it.
func flagCode(raw string) string {
	return flagassets.Code(raw)
}

// flagURL is the template-facing path for a code already validated by
// flagCode. Keeping it in one place means the markup and the route cannot
// disagree about the suffix.
func flagURL(code string) string {
	return "/flag/" + code + ".svg"
}
