package web //nolint:testpackage // the tests pin the unexported icon renderer and route guard directly

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/board"
)

// TestRenderIconKnownAndUnknownNames pins the initial-selection chain: a
// known display name contributes its first rune (upper-cased, rune-safe), an
// unknown or blank name falls back to the host's first rune, and a target
// with neither renders the "?" placeholder.
func TestRenderIconKnownAndUnknownNames(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		iconName   string
		host       string
		wantLabel  string
		wantSymbol string
	}{
		{
			name:     "known name",
			iconName: "Example Air", host: "example.com",
			wantLabel: `aria-label="Example Air"`, wantSymbol: ">E</text>",
		},
		{
			name:     "known lower-case name is upper-cased",
			iconName: "chase", host: "chase.com",
			wantSymbol: ">C</text>",
		},
		{
			name:     "known accented name",
			iconName: "ñandú", host: "example.com",
			wantSymbol: ">Ñ</text>",
		},
		{
			name:     "multi-byte name keeps the first rune, not the first byte",
			iconName: "日本", host: "example.com",
			wantSymbol: ">日</text>",
		},
		{
			name:     "multi-byte host keeps the first rune",
			iconName: "", host: "日本.com",
			wantSymbol: ">日</text>",
		},
		{
			name:     "unknown name falls back to the host",
			iconName: "", host: "example.com",
			wantLabel: `aria-label=""`, wantSymbol: ">E</text>",
		},
		{
			name:     "blank name is unknown",
			iconName: "   ", host: "example.com",
			wantSymbol: ">E</text>",
		},
		{
			name:     "both unknown render the placeholder",
			iconName: "", host: "",
			wantSymbol: ">?</text>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := renderIcon(tc.iconName, tc.host)
			if tc.wantLabel != "" && !strings.Contains(got, tc.wantLabel) {
				t.Errorf("renderIcon(%q, %q) missing %s:\n%s", tc.iconName, tc.host, tc.wantLabel, got)
			}
			if !strings.Contains(got, tc.wantSymbol) {
				t.Errorf("renderIcon(%q, %q) missing %s:\n%s", tc.iconName, tc.host, tc.wantSymbol, got)
			}
		})
	}
}

// TestRenderIconEscapesUntrustedName pins that the display name can never
// break out of the SVG attribute or text node: every HTML metacharacter is
// escaped in both the aria-label and the rendered initial.
func TestRenderIconEscapesUntrustedName(t *testing.T) {
	t.Parallel()

	got := renderIcon(`<script>alert("x")</script>`, "example.com")
	for _, banned := range []string{"<script", `alert("x")`} {
		if strings.Contains(got, banned) {
			t.Errorf("icon contains unescaped %q:\n%s", banned, got)
		}
	}
	for _, want := range []string{"&lt;script&gt;", "&#34;x&#34;"} {
		if !strings.Contains(got, want) {
			t.Errorf("icon missing escaped %q:\n%s", want, got)
		}
	}

	got = renderIcon(`Tom & "Jerry's"`, "example.com")
	if !strings.Contains(got, `aria-label="Tom &amp; &#34;Jerry&#39;s&#34;"`) {
		t.Errorf("aria-label is not fully escaped:\n%s", got)
	}

	// The initial is escaped too: a name starting with & renders &amp;.
	got = renderIcon("&echo", "example.com")
	if !strings.Contains(got, ">&amp;</text>") {
		t.Errorf("initial is not escaped:\n%s", got)
	}
}

var iconHueRE = regexp.MustCompile(`hsl\((\d+) 55% 42%\)`)

// TestRenderIconOutputIsStable pins determinism: the same input always
// renders the same bytes, the hue depends only on the lower-cased host, and
// the hue stays inside the 0-359 degree wheel.
func TestRenderIconOutputIsStable(t *testing.T) {
	t.Parallel()

	const golden = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" role="img" aria-label="Chase">
  <rect width="64" height="64" rx="14" fill="hsl(58 55% 42%)"/>
  <text x="32" y="43" text-anchor="middle" font-family="system-ui, -apple-system, Segoe UI, sans-serif" font-size="32" font-weight="600" fill="#ffffff">C</text>
</svg>
`
	first := renderIcon("Chase", "chase.com")
	if second := renderIcon("Chase", "chase.com"); first != second {
		t.Errorf("same input rendered different output:\n%q\n%q", first, second)
	}
	if upper := renderIcon("Chase", "CHASE.COM"); upper != first {
		t.Errorf("host case changed the icon:\n%q\n%q", first, upper)
	}
	if first != golden {
		t.Errorf("icon output drifted from the golden render:\ngot:  %q\nwant: %q", first, golden)
	}

	for _, host := range []string{"chase.com", "example.com", "", "日本.com"} {
		hue := iconHue(t, renderIcon("Tile", host))
		if hue < 0 || hue > 359 {
			t.Errorf("renderIcon host %q hue = %d, want 0-359", host, hue)
		}
	}

	// Distinct hosts still pick distinct colours, so two targets behind the
	// same CDN prefix read as different marks.
	if iconHue(t, renderIcon("A", "chase.com")) == iconHue(t, renderIcon("A", "example.com")) {
		t.Error("distinct hosts rendered the same hue")
	}
}

func iconHue(t *testing.T, icon string) int {
	t.Helper()

	m := iconHueRE.FindStringSubmatch(icon)
	if m == nil {
		t.Fatalf("icon has no hsl fill:\n%s", icon)
	}
	hue, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("hue %q is not a number: %v", m[1], err)
	}
	return hue
}

// TestHandleIconKnownAndUnknownNames pins the route guard at the handler
// level: a known target id serves its generated mark, and every unknown or
// malformed icon name is a 404.
func TestHandleIconKnownAndUnknownNames(t *testing.T) {
	t.Parallel()

	s := testIconServer(board.NewMemory(board.Target{
		ID: "1", Name: "Chase", Host: "chase.com", State: board.StateUp,
	}))

	rec := httptest.NewRecorder()
	s.handleIcon(rec, httptest.NewRequest(http.MethodGet, "/icon/1.svg", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("known id: status = %d, want 200; body=%q", rec.Code, rec.Body.String())
	}
	if got, want := rec.Body.String(), renderIcon("Chase", "chase.com"); got != want {
		t.Errorf("known id: body = %q, want the generated mark %q", got, want)
	}

	for _, path := range []string{"/icon/nope.svg", "/icon/.svg", "/icon/1.png", "/icon/a/b.svg"} {
		rec := httptest.NewRecorder()
		s.handleIcon(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
		}
	}
}
