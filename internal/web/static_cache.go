package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

// staticAssetETags maps a request path to a weak ETag derived from the
// embedded file's bytes. The embed tree is fixed at build time and small (a
// few hundred KiB), so hashing it once is cheaper than reading a file on every
// request. Static assets are public and do not carry a CSRF token, operator
// data, or a vantage identity, so unlike the application pages they may be
// cached.
var staticAssetETags = buildStaticAssetETags()

func buildStaticAssetETags() map[string]string {
	tags := make(map[string]string)
	err := fs.WalkDir(staticFS, "static", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := staticFS.ReadFile(name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		// A weak tag is correct because the gzip and identity representations
		// are semantically the same asset; Vary: Accept-Encoding already tells
		// caches that the coding varies.
		tags["/"+name] = `W/"` + hex.EncodeToString(sum[:]) + `"`
		return nil
	})
	if err != nil {
		// staticFS is an embedded, build-time constant. A read failure is a
		// broken build, not a request-time condition to hide.
		panic(fmt.Sprintf("web: hash embedded static assets: %v", err))
	}
	return tags
}

// withStaticETag lets a browser revalidate an embedded static asset instead of
// downloading it again. The global security middleware sets no-store for every
// browser response; a static asset is the one public, secret-free surface
// where revalidation is safe and useful. HTML, API responses, feeds, icons,
// and logos are not touched.
func withStaticETag(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tag, ok := staticAssetETags[r.URL.Path]
		if !ok || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
		if etagMatches(r.Header.Get("If-None-Match"), tag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// etagMatches implements the If-None-Match comparison for the weak tags this
// server emits: a comma-separated list, "*", and the W/ prefix all match when
// the opaque value is the same.
func etagMatches(header, tag string) bool {
	header = strings.TrimSpace(header)
	if header == "" {
		return false
	}
	normalise := func(value string) string {
		return strings.TrimPrefix(strings.TrimSpace(value), "W/")
	}
	target := normalise(tag)
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" {
			return true
		}
		if normalise(candidate) == target {
			return true
		}
	}
	return false
}
