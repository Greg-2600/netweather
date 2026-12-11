package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/config"
)

func TestClassifyRejectsAnInvalidBodyRegex(t *testing.T) {
	t.Parallel()

	_, err := (config.Expect{BodyRegex: "("}).Classify()
	if err == nil || !strings.Contains(err.Error(), "body_regex") {
		t.Fatalf("error = %v, want a body_regex refusal", err)
	}
}

func TestValidateRejectsTooManyCorridors(t *testing.T) {
	t.Parallel()

	f := &config.File{Version: config.CurrentVersion}
	for i := 0; i <= config.MaxCorridors; i++ {
		f.Corridors = append(f.Corridors, config.Corridor{
			ID:        fmt.Sprintf("corridor-%d", i),
			From:      "NYC",
			To:        "LON",
			Endpoints: []string{"a.example:443", "b.example:443"},
		})
	}

	err := f.Validate()
	if err == nil || !strings.Contains(err.Error(), "corridors exceeds") {
		t.Fatalf("error = %v, want the corridor cap", err)
	}
}

func TestValidateRejectsAnUnknownIPFamily(t *testing.T) {
	t.Parallel()

	_, err := config.Load(write(t, `version: 1
targets:
  - name: Example
    host: example.com
    port: 443
    probe: tls
    class: service
    family: 5
`))
	if err == nil || !strings.Contains(err.Error(), "family 5 must be 4 or 6") {
		t.Fatalf("error = %v, want a family refusal", err)
	}
}

func TestHTTPPathRejectsAnInvalidEscape(t *testing.T) {
	t.Parallel()

	_, err := config.Load(write(t, `version: 1
targets:
  - name: Example
    host: example.com
    port: 443
    probe: http
    path: /%zz
    class: service
`))
	if err == nil || !strings.Contains(err.Error(), "not a request path") {
		t.Fatalf("error = %v, want a path refusal", err)
	}
}

func TestDNSQNameLengthIsBounded(t *testing.T) {
	t.Parallel()

	body := fmt.Sprintf(`version: 1
targets:
  - name: Anchor
    host: 198.41.0.4
    port: 53
    probe: dns
    qname: %s
    class: network
    tier: 3
`, strings.Repeat("a", 254))
	if _, err := config.Load(write(t, body)); err == nil || !strings.Contains(err.Error(), "qname") {
		t.Fatalf("error = %v, want a qname refusal", err)
	}
}

func TestCorridorDirectViaIsNormalised(t *testing.T) {
	t.Parallel()

	f, err := config.Load(write(t, `version: 1
targets:
  - name: A
    host: a.example
    port: 443
    probe: tls
    class: service
corridors:
  - id: nyc-lon
    from: NYC
    to: LON
    via: DIRECT
    endpoints: ["a.example:443", "b.example:443"]
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := f.Corridors[0].Via; got != "direct" {
		t.Fatalf("via = %q, want direct", got)
	}
}

func TestCorridorEndpointErrors(t *testing.T) {
	t.Parallel()

	base := `version: 1
targets:
  - name: A
    host: a.example
    port: 443
    probe: tls
    class: service
corridors:
  - id: nyc-lon
    from: NYC
    to: LON
    endpoints: [%s, "b.example:443"]
`
	tests := []struct {
		name  string
		first string
		want  string
	}{
		{"missing port", `"a.example"`, "endpoint 1"},
		{"invalid host", `"bad_host:443"`, "invalid host"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := config.Load(write(t, fmt.Sprintf(base, tc.first)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestSkipVantageValidationCoversEmptyAndLookalikes(t *testing.T) {
	t.Parallel()

	if err := config.ValidateSkipVantages(nil, []string{"local"}); err != nil {
		t.Fatalf("an empty skip list: %v", err)
	}

	body := func(skip string) string {
		return fmt.Sprintf(`version: 1
targets:
  - name: Example
    host: example.com
    port: 443
    probe: tls
    class: service
    skip_vantages: [%s]
`, skip)
	}
	if _, err := config.Load(write(t, body("tor-1a"))); err == nil || !strings.Contains(err.Error(), "skip_vantages") {
		t.Fatalf("error = %v, want the tor-1a skip refused", err)
	}

	corridor := `version: 1
targets:
  - name: A
    host: a.example
    port: 443
    probe: tls
    class: service
corridors:
  - id: nyc-lon
    from: NYC
    to: LON
    via: tor:1A
    endpoints: ["a.example:443", "b.example:443"]
`
	if _, err := config.Load(write(t, corridor)); err == nil || !strings.Contains(err.Error(), "two-letter") {
		t.Fatalf("error = %v, want the tor:1A via refused", err)
	}
}

func TestLoadDirectoryDefaultsVersionAndIgnoresNonTxt(t *testing.T) {
	t.Parallel()

	root := writeDir(t, map[string]string{
		"netweather.yaml": `targets:
  - name: Example
    host: example.com
    port: 443
    probe: tls
    class: service
`,
		"sites/notes.md": "not a sector list\n",
	})
	f, err := config.Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if f.Version != config.CurrentVersion {
		t.Fatalf("version = %d, want %d", f.Version, config.CurrentVersion)
	}
	if len(f.Targets) != 1 || f.Targets[0].Host != "example.com" {
		t.Fatalf("targets = %+v", f.Targets)
	}
}

func TestLoadDirectoryRejectsUnreadableDocuments(t *testing.T) {
	t.Parallel()

	// A directory where a document belongs is an I/O error, not "missing".
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "netweather.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(root); err == nil {
		t.Fatal("a netweather.yaml directory was accepted")
	}

	// A malformed document names the file the operator has to fix.
	bad := writeDir(t, map[string]string{
		"netweather.yaml": "targets: [\n",
	})
	if _, err := config.Load(bad); err == nil || !strings.Contains(err.Error(), "netweather.yaml") {
		t.Fatalf("error = %v, want the bad document named", err)
	}
}

func TestLoadDirectoryRejectsOversizedDocuments(t *testing.T) {
	t.Parallel()

	big := strings.Repeat("x", config.MaxFileBytes+1)
	tests := []struct {
		name  string
		files map[string]string
	}{
		{"netweather.yaml", map[string]string{"netweather.yaml": big}},
		{"override", map[string]string{
			"sites/banking.txt":   "chase.com\n",
			"overrides/huge.yaml": big,
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := config.Load(writeDir(t, tc.files)); err == nil || !strings.Contains(err.Error(), "limit") {
				t.Fatalf("error = %v, want a size refusal", err)
			}
		})
	}
}

func TestLoadDirectoryRejectsAnOverridesFile(t *testing.T) {
	t.Parallel()

	root := writeDir(t, map[string]string{
		"sites/banking.txt": "chase.com\n",
		"overrides":         "not a directory\n",
	})
	if _, err := config.Load(root); err == nil || !strings.Contains(err.Error(), "overrides") {
		t.Fatalf("error = %v, want an overrides refusal", err)
	}
}
