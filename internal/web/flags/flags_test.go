package flags_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/web/flags"
)

var (
	scriptRE  = regexp.MustCompile(`(?i)<\s*script\b`)
	imageRE   = regexp.MustCompile(`(?i)<\s*image\b`)
	foreignRE = regexp.MustCompile(`(?i)<\s*foreignObject\b`)
	handlerRE = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
	hrefRE    = regexp.MustCompile(`(?i)(?:xlink:)?href\s*=\s*["']([^"']*)["']`)
	urlRE     = regexp.MustCompile(`(?i)url\(\s*["']?([^"')]*)["']?\s*\)`)
)

// TestEmbeddedFlagsContainNoActiveContent is the guardrail over every bundled
// SVG. The files are third party artwork served from this origin, so they must
// stay inert: no script, no embedded image element, no foreignObject, no event
// handler attribute, and no reference that leaves the file fragment.
func TestEmbeddedFlagsContainNoActiveContent(t *testing.T) {
	t.Parallel()

	codes := flags.Codes()
	if len(codes) < 200 {
		t.Fatalf("embedded flags = %d, want the full bundled set", len(codes))
	}

	patterns := map[string]*regexp.Regexp{
		"script element":     scriptRE,
		"image element":      imageRE,
		"foreignObject":      foreignRE,
		"event handler attr": handlerRE,
	}
	for _, code := range codes {
		data, ok := flags.Read(code)
		if !ok {
			t.Fatalf("embedded code %q has no file", code)
		}
		svg := string(data)
		for name, re := range patterns {
			if re.MatchString(svg) {
				t.Errorf("%s.svg contains a %s", code, name)
			}
		}
		for _, re := range []*regexp.Regexp{hrefRE, urlRE} {
			for _, match := range re.FindAllStringSubmatch(svg, -1) {
				ref := strings.TrimSpace(match[1])
				if !strings.HasPrefix(ref, "#") {
					t.Errorf("%s.svg has an external reference %q", code, ref)
				}
			}
		}
	}
}
