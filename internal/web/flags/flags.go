// Package flags owns the bundled SVG country flags.
//
// The artwork is flag-icons 7.6.0 (MIT). The licence text sits beside the
// files in LICENSE-flag-icons.txt and the credit is in THIRD_PARTY_NOTICES.md.
//
// The us-xx files are the 50 US state flags and the District of Columbia flag
// from Wikimedia Commons, mostly public domain and optimized with SVGO. Their
// per-file sources and licences are in THIRD_PARTY_NOTICES.md.
package flags

import (
	"embed"
	"io/fs"
	"sort"
	"strings"
)

//go:embed *.svg
var files embed.FS

// available is the set of file stems this build embeds. The HTTP route and the
// template helper both validate against it, so an unknown code is rejected
// before any path is built.
var available = buildAvailable(files)

// buildAvailable indexes the top-level .svg files under fsys by stem. It is a
// function so the filtering and read-error branches can be exercised with a
// test filesystem instead of a build-time panic in the embedded assets.
func buildAvailable(fsys fs.FS) map[string]struct{} {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		panic("flags: read embedded assets: " + err.Error())
	}
	codes := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".svg") {
			continue
		}
		codes[strings.TrimSuffix(name, ".svg")] = struct{}{}
	}
	return codes
}

// Code normalises raw and returns the embedded flag code, or "" when the build
// has no flag for it. It checks the embedded file list rather than a hand
// maintained country list, so the two cannot drift.
func Code(raw string) string {
	code := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := available[code]; ok {
		return code
	}
	return ""
}

// Read returns the SVG for code. The boolean is false for a code with no
// embedded flag; code is expected to be the output of Code.
func Read(code string) ([]byte, bool) {
	if _, ok := available[code]; !ok {
		return nil, false
	}
	data, err := files.ReadFile(code + ".svg")
	if err != nil {
		return nil, false
	}
	return data, true
}

// Codes returns every embedded flag code in sorted order. It is for tests and
// for the country data guardrail, not for request handling.
func Codes() []string {
	codes := make([]string, 0, len(available))
	for code := range available {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}
