package dnsdiv_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/dnsdiv"
)

func baseline(addrs ...string) dnsdiv.Baseline {
	set := make(map[string]struct{}, len(addrs))
	for _, addr := range addrs {
		set[addr] = struct{}{}
	}
	return dnsdiv.Baseline{Addresses: set, Samples: len(addrs), LastSeen: time.Now()}
}

func answer(resolver string, failure string, addrs ...string) dnsdiv.Answer {
	return dnsdiv.Answer{
		Resolver: resolver, Failure: failure, Addresses: addrs,
		At: time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
	}
}

func TestCompareUsesTheResolversOwnHistory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		answer dnsdiv.Answer
		base   dnsdiv.Baseline
		want   dnsdiv.Strength
	}{
		{"learning is not a signal", answer("a", "", "192.0.2.1"), dnsdiv.Baseline{}, dnsdiv.None},
		{"known address is normal", answer("a", "", "192.0.2.1"), baseline("192.0.2.1"), dnsdiv.None},
		{"new address is weak", answer("a", "", "192.0.2.9"), baseline("192.0.2.1"), dnsdiv.Weak},
		{"nxdomain after answering is strong", answer("a", "nxdomain"), baseline("192.0.2.1"), dnsdiv.Strong},
		{"nxdomain with no history is quiet", answer("a", "nxdomain"), dnsdiv.Baseline{}, dnsdiv.None},
		{"nodata after answering is medium", answer("a", "nodata"), baseline("192.0.2.1"), dnsdiv.Medium},
		{"servfail after answering is medium", answer("a", "servfail"), baseline("192.0.2.1"), dnsdiv.Medium},
		{"refused after answering is medium", answer("a", "refused"), baseline("192.0.2.1"), dnsdiv.Medium},
		{"timeout is path health, not divergence", answer("a", "timeout"), baseline("192.0.2.1"), dnsdiv.None},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := dnsdiv.Compare(tc.answer, tc.base)
			if got.Strength != tc.want {
				t.Fatalf("strength = %v, want %v (%s)", got.Strength, tc.want, got.Reason)
			}
			if got.Resolver != tc.answer.Resolver {
				t.Fatalf("resolver = %q", got.Resolver)
			}
			if tc.want != dnsdiv.None && got.Reason == "" {
				t.Fatal("a signal had no reason")
			}
		})
	}
}

func TestEvaluateLadder(t *testing.T) {
	t.Parallel()

	good := baseline("192.0.2.1")

	tests := []struct {
		name         string
		answers      []dnsdiv.Answer
		baselines    map[string]dnsdiv.Baseline
		wantKind     string
		wantConf     string
		wantContains string
	}{
		{
			name:    "no divergence",
			answers: []dnsdiv.Answer{answer("a", "", "192.0.2.1"), answer("b", "", "192.0.2.1")},
			baselines: map[string]dnsdiv.Baseline{
				"a": good, "b": good,
			},
		},
		{
			name:    "one nxdomain is an advisory",
			answers: []dnsdiv.Answer{answer("a", "nxdomain"), answer("b", "", "192.0.2.1")},
			baselines: map[string]dnsdiv.Baseline{
				"a": good, "b": good,
			},
			wantKind: "DNS_ANOMALY", wantConf: "medium", wantContains: "a:",
		},
		{
			name:    "two nxdomains are tampering",
			answers: []dnsdiv.Answer{answer("a", "nxdomain"), answer("b", "nxdomain")},
			baselines: map[string]dnsdiv.Baseline{
				"a": good, "b": good,
			},
			wantKind: "TAMPER", wantConf: "high",
		},
		{
			name:    "strong plus medium on one target is tampering",
			answers: []dnsdiv.Answer{answer("a", "nxdomain"), answer("b", "servfail")},
			baselines: map[string]dnsdiv.Baseline{
				"a": good, "b": good,
			},
			wantKind: "TAMPER", wantConf: "medium",
		},
		{
			name:    "medium alone is not a verdict",
			answers: []dnsdiv.Answer{answer("a", "servfail"), answer("b", "", "192.0.2.1")},
			baselines: map[string]dnsdiv.Baseline{
				"a": good, "b": good,
			},
		},
		{
			name: "a lone deviation among three resolvers is strong",
			answers: []dnsdiv.Answer{
				answer("a", "servfail"),
				answer("b", "", "192.0.2.1"),
				answer("c", "", "192.0.2.1"),
			},
			baselines: map[string]dnsdiv.Baseline{
				"a": good, "b": good, "c": good,
			},
			wantKind: "DNS_ANOMALY", wantConf: "medium", wantContains: "only resolver that deviates",
		},
		{
			name: "no baseline means no verdict",
			answers: []dnsdiv.Answer{
				answer("a", "nxdomain"), answer("b", "nxdomain"),
			},
			baselines: map[string]dnsdiv.Baseline{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := dnsdiv.Evaluate(tc.answers, tc.baselines)
			if got.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q (%s)", got.Kind, tc.wantKind, got.Detail)
			}
			if tc.wantKind != "" && got.Confidence != tc.wantConf {
				t.Fatalf("confidence = %q, want %q", got.Confidence, tc.wantConf)
			}
			if tc.wantContains != "" && !strings.Contains(got.Detail, tc.wantContains) {
				t.Fatalf("detail = %q, want it to mention %q", got.Detail, tc.wantContains)
			}
			if tc.wantKind == "" && got.Detail != "" {
				t.Fatalf("an empty verdict carried detail %q", got.Detail)
			}
		})
	}
}

func TestEvaluateIsDeterministicAndNamesResolvers(t *testing.T) {
	t.Parallel()

	good := baseline("192.0.2.1")
	answers := []dnsdiv.Answer{answer("z", "nxdomain"), answer("a", "nxdomain")}
	baselines := map[string]dnsdiv.Baseline{"z": good, "a": good}

	first := dnsdiv.Evaluate(answers, baselines)
	second := dnsdiv.Evaluate(answers, baselines)
	if first.Detail != second.Detail {
		t.Fatalf("detail is not deterministic: %q vs %q", first.Detail, second.Detail)
	}
	if !strings.Contains(first.Detail, "a:") || !strings.Contains(first.Detail, "z:") {
		t.Fatalf("detail = %q, want every deviating resolver named", first.Detail)
	}
	if got := first.Resolvers(); got != "a,z" {
		t.Fatalf("resolvers = %q, want a stable sorted list", got)
	}
}

func TestEdgeCasesAndBoundaryValues(t *testing.T) {
	t.Parallel()

	t.Run("empty answers and baselines", func(t *testing.T) {
		t.Parallel()
		verdict := dnsdiv.Evaluate(nil, nil)
		if verdict.Kind != "" {
			t.Fatalf("Evaluate(nil, nil) kind = %q, want empty", verdict.Kind)
		}
		if verdict.Resolvers() != "" {
			t.Fatalf("Resolvers() = %q, want empty", verdict.Resolvers())
		}
	})

	t.Run("empty registrable suffix", func(t *testing.T) {
		t.Parallel()
		if got := dnsdiv.RegistrableSuffix(""); got != "" {
			t.Fatalf("RegistrableSuffix(\"\") = %q, want \"\"", got)
		}
		if got := dnsdiv.RegistrableSuffix("   "); got != "" {
			t.Fatalf("RegistrableSuffix(\"   \") = %q, want \"\"", got)
		}
		if got := dnsdiv.RegistrableSuffix("."); got != "" {
			t.Fatalf("RegistrableSuffix(\".\") = %q, want \"\"", got)
		}
	})

	t.Run("malformed and edge failure modes", func(t *testing.T) {
		t.Parallel()
		b := baseline("192.0.2.1")
		// Unknown/malformed failure string should not trigger divergence signals
		ans := answer("a", "unknown_failure_type", "192.0.2.1")
		sig := dnsdiv.Compare(ans, b)
		if sig.Strength != dnsdiv.None {
			t.Fatalf("unexpected strength %v for unknown failure", sig.Strength)
		}

		// Empty failure string with empty addresses and unlearned baseline
		ansEmpty := dnsdiv.Answer{Resolver: "a", Failure: "", Addresses: nil}
		sigEmpty := dnsdiv.Compare(ansEmpty, dnsdiv.Baseline{})
		if sigEmpty.Strength != dnsdiv.None {
			t.Fatalf("unexpected strength %v for empty answered baseline", sigEmpty.Strength)
		}
	})

	t.Run("delegation edge cases", func(t *testing.T) {
		t.Parallel()
		b := baseline("192.0.2.1")
		b.Delegations = map[string]struct{}{"ns1.example.com": {}}

		// Answer with empty delegations but matching address when baseline has delegations
		ans := dnsdiv.Answer{
			Resolver:    "a",
			Addresses:   []string{"192.0.2.1"},
			Delegations: nil,
		}
		sig := dnsdiv.Compare(ans, b)
		// Should treat missing/empty delegations in answer as no delegation change (or quiet)
		if sig.Strength != dnsdiv.None {
			t.Fatalf("strength = %v, want None when answer has no delegations", sig.Strength)
		}
	})

	t.Run("evaluate with mixed strengths and threshold boundaries", func(t *testing.T) {
		t.Parallel()
		good := baseline("192.0.2.1")
		// 3 answers: one servfail (medium strength), two clean. Among 3 resolvers, one deviating medium gets upgraded to strong if deviating==1 and clean>=2. Wait, let's check dnsdiv.go:
		// if signals[i].Strength == Medium { signals[i].Strength = Strong; signals[i].Reason += " (the only resolver that deviates)" }
		ans := []dnsdiv.Answer{
			answer("a", "servfail"),
			answer("b", "", "192.0.2.1"),
			answer("c", "", "192.0.2.1"),
		}
		baselines := map[string]dnsdiv.Baseline{
			"a": good, "b": good, "c": good,
		}
		v := dnsdiv.Evaluate(ans, baselines)
		// servfail gives Medium. With 3 resolvers, 1 deviating, clean=2, medium becomes strong, so strong=1 -> DNS_ANOMALY.
		if v.Kind != "DNS_ANOMALY" {
			t.Fatalf("kind = %q, want DNS_ANOMALY", v.Kind)
		}
		if !strings.Contains(v.Detail, "only resolver that deviates") {
			t.Fatalf("detail = %q, want mention of 'only resolver that deviates'", v.Detail)
		}
	})
}

func TestCompareUsesTheLearnedHostingLabels(t *testing.T) {
	t.Parallel()

	base := baseline("192.0.2.1")
	base.ASNs = map[int]struct{}{13335: {}}
	base.CNAMESuffixes = map[string]struct{}{"cloudflare.net": {}}

	// A new address inside the learned ASN and suffix is CDN edge rotation.
	got := dnsdiv.Compare(dnsdiv.Answer{
		Resolver: "a", Addresses: []string{"192.0.2.9"},
		ASNs: []int{13335}, CNAMESuffixes: []string{"cloudflare.net"},
	}, base)
	if got.Strength != dnsdiv.None {
		t.Fatalf("known hosting = %v (%s), want no signal", got.Strength, got.Reason)
	}

	// A new origin ASN is new hosting or interception: weak, never a verdict.
	got = dnsdiv.Compare(dnsdiv.Answer{
		Resolver: "a", Addresses: []string{"192.0.2.9"},
		ASNs: []int{64500}, CNAMESuffixes: []string{"cloudflare.net"},
	}, base)
	if got.Strength != dnsdiv.Weak || !strings.Contains(got.Reason, "ASN") {
		t.Fatalf("new ASN = %v (%s), want a weak ASN signal", got.Strength, got.Reason)
	}

	// A new suffix under a known ASN is new hosting too.
	got = dnsdiv.Compare(dnsdiv.Answer{
		Resolver: "a", Addresses: []string{"192.0.2.9"},
		ASNs: []int{13335}, CNAMESuffixes: []string{"other.example"},
	}, base)
	if got.Strength != dnsdiv.Weak || !strings.Contains(got.Reason, "suffix") {
		t.Fatalf("new suffix = %v (%s), want a weak suffix signal", got.Strength, got.Reason)
	}

	// No lookup means the labels cannot vouch for the address.
	got = dnsdiv.Compare(dnsdiv.Answer{
		Resolver: "a", Addresses: []string{"192.0.2.9"},
	}, base)
	if got.Strength != dnsdiv.Weak {
		t.Fatalf("unlabelled new address = %v, want weak", got.Strength)
	}
}

func TestRegistrableSuffix(t *testing.T) {
	t.Parallel()

	tests := []struct{ in, want string }{
		{"foo.cloudfront.net.", "cloudfront.net"},
		{"CLOUDFRONT.NET", "cloudfront.net"},
		{"edge.foo.bar.example.com", "example.com"},
		{"localhost", "localhost"},
		{"", ""},
	}
	for _, tc := range tests {
		if got := dnsdiv.RegistrableSuffix(tc.in); got != tc.want {
			t.Errorf("RegistrableSuffix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCompareFlagsADelegationChange(t *testing.T) {
	t.Parallel()

	base := baseline("192.0.2.1")
	base.Delegations = map[string]struct{}{
		"ns1.example.net": {}, "ns2.example.net": {},
	}

	// The same NS set with the same address is quiet.
	got := dnsdiv.Compare(dnsdiv.Answer{
		Resolver: "a", Addresses: []string{"192.0.2.1"},
		Delegations: []string{"ns1.example.net", "ns2.example.net"},
	}, base)
	if got.Strength != dnsdiv.None {
		t.Fatalf("unchanged delegation = %v (%s), want no signal", got.Strength, got.Reason)
	}

	// A different NS set is strong even when the address is unchanged: the
	// name still resolves, but through a different zone.
	got = dnsdiv.Compare(dnsdiv.Answer{
		Resolver: "a", Addresses: []string{"192.0.2.1"},
		Delegations: []string{"ns.evil.example"},
	}, base)
	if got.Strength != dnsdiv.Strong || !strings.Contains(got.Reason, "delegation") {
		t.Fatalf("changed delegation = %v (%s), want a strong delegation signal", got.Strength, got.Reason)
	}

	// With no learned delegation there is nothing to compare.
	fresh := baseline("192.0.2.1")
	got = dnsdiv.Compare(dnsdiv.Answer{
		Resolver: "a", Addresses: []string{"192.0.2.1"},
		Delegations: []string{"ns1.example.net"},
	}, fresh)
	if got.Strength != dnsdiv.None {
		t.Fatalf("unlearned delegation = %v, want no signal", got.Strength)
	}
}
