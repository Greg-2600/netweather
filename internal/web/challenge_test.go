package web //nolint:testpackage // white-box tests pin the challenge label and provider mapping

import (
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

func TestChallengeProviderNamesKnownWalls(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		detail string
		want   string
	}{
		{name: "AWS WAF header", detail: "challenge: header:x-amzn-waf-action", want: "AWS WAF"},
		{name: "AWS WAF body", detail: "challenge: body:awswafintegration", want: "AWS WAF"},
		{name: "Cloudflare header", detail: "challenge: header:cf-mitigated", want: "Cloudflare"},
		{name: "Cloudflare redirect", detail: "challenge: redirect:/__cf_chl", want: "Cloudflare"},
		{name: "Akamai reference", detail: "challenge: body:akamai-reference", want: "Akamai"},
		{name: "DataDome", detail: "challenge: header:x-datadome", want: "DataDome"},
		{name: "Imperva", detail: "challenge: header:x-iinfo", want: "Imperva"},
		{name: "PerimeterX", detail: "challenge: header:x-px", want: "PerimeterX"},
		{name: "Sucuri", detail: "challenge: header:x-sucuri-block", want: "Sucuri"},
		{name: "Kasada", detail: "challenge: header:x-kpsdk", want: "Kasada"},
		{name: "Vercel", detail: "challenge: header:x-vercel-mitigated", want: "Vercel"},
		{name: "Radware", detail: "challenge: body:radware bot manager captcha", want: "Radware"},
		{name: "unknown signature", detail: "challenge: body:please verify you are a human", want: ""},
		{name: "not a challenge", detail: "forbidden (403)", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := challengeProvider(board.Target{State: board.StateBlocked, Detail: tc.detail})
			if got != tc.want {
				t.Fatalf("challengeProvider(%q) = %q, want %q", tc.detail, got, tc.want)
			}
		})
	}
}

func TestStateTitleNamesTheProviderAndStaysQuietOtherwise(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 12, 1, 23, 12, 32, 0, time.UTC)
	challenge := board.Target{
		State:  board.StateBlocked,
		Detail: "challenge: header:x-amzn-waf-action",
		Since:  since,
	}
	got := stateTitle(challenge)
	for _, want := range []string{
		"Bot challenge (AWS WAF)", "since 2026-12-01 23:12 UTC",
		"x-amzn-waf-action", "not an outage",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stateTitle() = %q, missing %q", got, want)
		}
	}

	quiet := []struct {
		name   string
		target board.Target
	}{
		{name: "plain blocked", target: board.Target{State: board.StateBlocked, Detail: "forbidden (403)"}},
		{name: "challenge detail on a non-blocked state", target: board.Target{State: board.StateUp, Detail: "challenge: header:x-amzn-waf-action"}},
	}
	for _, tc := range quiet {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := stateTitle(tc.target); got != "" {
				t.Fatalf("stateTitle(%+v) = %q, want empty", tc.target, got)
			}
		})
	}

	// A challenge found only on the error class still names the wall.
	if got := stateTitle(board.Target{State: board.StateBlocked, ErrorClass: "challenge: header:cf-mitigated"}); !strings.Contains(got, "Bot challenge (Cloudflare)") {
		t.Fatalf("error-class challenge title = %q, want Cloudflare", got)
	}
}
