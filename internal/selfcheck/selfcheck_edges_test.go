package selfcheck_test

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/selfcheck"
)

// TestResolveCheckSkipsBlankHostsAndReportsEmptyAnswers pins the paths that
// decide when a resolve failure is about the monitor rather than one name.
func TestResolveCheckSkipsBlankHostsAndReportsEmptyAnswers(t *testing.T) {
	t.Parallel()

	resolved := netip.MustParseAddr("203.0.113.10")
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "empty.example":
			return nil, nil
		case "error.example":
			return nil, errors.New("lookup failed")
		default:
			return []netip.Addr{resolved}, nil
		}
	}

	cases := []struct {
		name       string
		hosts      []string
		wantOK     bool
		wantValue  string
		wantDetail []string
	}{
		{
			name:       "blank entries leave no hostnames configured",
			hosts:      []string{"", "  ", "\t"},
			wantValue:  "",
			wantDetail: []string{"no hostnames configured"},
		},
		{
			name:       "an empty answer is not a resolution",
			hosts:      []string{"empty.example"},
			wantValue:  "0/1 names resolved",
			wantDetail: []string{"empty.example: no addresses"},
		},
		{
			name:       "blank entries do not count in the total",
			hosts:      []string{"", "ok.example"},
			wantOK:     true,
			wantValue:  "1/1 names resolved",
			wantDetail: []string{"ok.example: resolved"},
		},
		{
			name:       "one failed name still lets the check pass",
			hosts:      []string{"error.example", "ok.example"},
			wantOK:     true,
			wantValue:  "1/2 names resolved",
			wantDetail: []string{"error.example: lookup failed", "ok.example: resolved"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ok, value, detail, err := selfcheck.ResolveCheck(resolve, tc.hosts).Run(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (value %q detail %q)", ok, tc.wantOK, value, detail)
			}
			if value != tc.wantValue {
				t.Fatalf("value = %q, want %q", value, tc.wantValue)
			}
			for _, want := range tc.wantDetail {
				if !strings.Contains(detail, want) {
					t.Fatalf("detail = %q, want %q", detail, want)
				}
			}
		})
	}
}

// TestVantageChangeRequiresTwoFullTuples covers the case where both
// observations carry the same address, ASN and country: a repeated reading is
// not a move, and a missing part is not evidence either.
func TestVantageChangeRequiresTwoFullTuples(t *testing.T) {
	t.Parallel()

	full := selfcheck.Result{Check: "egress-ip", OK: true, Value: "203.0.113.9,AS7922,US"}

	cases := []struct {
		name     string
		previous selfcheck.Result
		current  selfcheck.Result
	}{
		{"an identical full tuple is not a change", full, full},
		{"a missing current tuple is not a change", full, selfcheck.Result{Check: "egress-ip", OK: true, Value: "203.0.113.9"}},
		{"an empty current value is not a change", full, selfcheck.Result{Check: "egress-ip", OK: true}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if changed, detail := selfcheck.VantageChange(tc.previous, tc.current); changed {
				t.Fatalf("VantageChange reported a move: %s", detail)
			}
		})
	}
}
