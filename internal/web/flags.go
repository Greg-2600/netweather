package web

import (
	"net/http"
	"strings"

	"github.com/Greg-2600/netweather/internal/board"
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

// stateFlag returns the embedded code for a two-letter US state or DC code, or
// "" when the build has no artwork for it. The files use the us-xx stem so a
// malformed or non-US code cannot accidentally select a country flag.
func stateFlag(state string) string {
	state = strings.ToUpper(strings.TrimSpace(state))
	if len(state) != 2 {
		return ""
	}
	for _, r := range state {
		if r < 'A' || r > 'Z' {
			return ""
		}
	}
	return flagCode("us-" + strings.ToLower(state))
}

// displayFlag returns the flag code for a target's own identity. US hub
// targets carry their state in the "City, ST hub — site" name and often have
// no learned country, so they show the state flag. Everything else keeps the
// existing country flag lookup. An empty result means no artwork is embedded.
func displayFlag(t board.Target) string {
	if t.Sector == "us/hub" {
		if _, state, _, ok := parseHubName(t.Name); ok {
			if code := stateFlag(state); code != "" {
				return code
			}
		}
	}
	return flagCode(t.Country)
}

// displayCode is the text that accompanies displayFlag. A US hub target shows
// its state code (CA) rather than "unknown"; other targets keep their country
// code as text so a missing flag still loses nothing.
func displayCode(t board.Target) string {
	if t.Sector == "us/hub" {
		if _, state, _, ok := parseHubName(t.Name); ok && stateFlag(state) != "" {
			return state
		}
	}
	return strings.ToUpper(strings.TrimSpace(t.Country))
}

// flagURL is the template-facing path for a code already validated by
// flagCode. Keeping it in one place means the markup and the route cannot
// disagree about the suffix.
func flagURL(code string) string {
	return "/flag/" + code + ".svg"
}
