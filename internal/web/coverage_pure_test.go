package web //nolint:testpackage // white-box tests pin the pure formatting and layout helpers

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	"github.com/Greg-2600/netweather/internal/logging"
	"github.com/Greg-2600/netweather/internal/store"
)

func TestTileAreaAndSectorAreaFallbacks(t *testing.T) {
	if got := tileArea(&mapTile{Weight: 7}); got != 7 {
		t.Fatalf("tileArea(weighted) = %v, want 7", got)
	}
	if got := tileArea(&mapTile{}); got != 1 {
		t.Fatalf("tileArea(empty) = %v, want 1", got)
	}
	if got := sectorArea(&mapSector{Area: 12}); got != 12 {
		t.Fatalf("sectorArea(area) = %v, want 12", got)
	}
	if got := sectorArea(&mapSector{Count: 4}); got != 4 {
		t.Fatalf("sectorArea(count) = %v, want 4", got)
	}
	if got := sectorArea(&mapSector{}); got != 1 {
		t.Fatalf("sectorArea(empty) = %v, want 1", got)
	}
}

func TestWorstRatioSectorHandlesBothOrientations(t *testing.T) {
	row := []sqSector{{area: 1}, {area: 2}}
	if got := worstRatioSector(row, 3, 10, 5); got <= 0 {
		t.Fatalf("wide ratio = %v, want positive", got)
	}
	if got := worstRatioSector(row, 3, 5, 10); got <= 0 {
		t.Fatalf("tall ratio = %v, want positive", got)
	}
}

func TestSquarifySectorsHandlesEmptyAndSingleRows(t *testing.T) {
	squarifySectors(nil, 0, 0, 10, 10)

	one := []sqSector{{sector: &mapSector{}, area: 1}}
	squarifySectors(one, 2, 3, 10, 20)
	if one[0].sector.X != 2 || one[0].sector.Y != 3 || one[0].sector.W != 10 || one[0].sector.H != 20 {
		t.Fatalf("single sector = %+v", one[0].sector)
	}
}

func TestTileSignalCoversEveryClassFamily(t *testing.T) {
	cases := map[string]string{
		"":                      "no probe result",
		"dns_timeout":           "timed out",
		"dns_refused":           "actively refused",
		"dns_servfail":          "SERVFAIL",
		"dns_nodata":            "no address or delegation",
		"dns_nxdomain":          "NXDOMAIN",
		"dns_error":             "malformed",
		"dns_format":            "malformed",
		"dns_other":             "failed with dns_other",
		"http_timeout":          "timed out",
		"http_reset":            "reset",
		"http_request":          "rejected",
		"tls_handshake":         "handshake did not complete",
		"tls_reset_after_hello": "reset right after",
		"tls_issuer_unexpected": "outside the learned set",
		"tls_other":             "failed with tls_other",
		"tcp_timeout":           "timed out",
		"tcp_other":             "failed with tcp_other",
		"icmp_unreachable":      "unreachable",
		"icmp_timeout":          "timed out",
		"icmp_loss_partial":     "some ICMP echoes",
		"doh_nxdomain":          "does not exist",
		"challenge_page":        "challenge page",
		"semantic_ok":           "expected content",
		"reachability only":     "reported reachability only",
		"reachability_only":     "no content to verify",
		"no assessable content": "reported no assessable content",
		"mystery":               "reported mystery",
	}
	for class, want := range cases {
		t.Run(class, func(t *testing.T) {
			if got := tileSignal(board.Target{ErrorClass: class}); !strings.Contains(got, want) {
				t.Fatalf("tileSignal(%q) = %q, want it to contain %q", class, got, want)
			}
		})
	}
	if got := tileSignal(board.Target{ErrorClass: "forbidden (403)"}); got != "the probe reported forbidden (403)" {
		t.Fatalf("tileSignal(parenthesised) = %q", got)
	}
}

func TestTileEntityFallsBackToGenericDescriptions(t *testing.T) {
	cases := []struct {
		target board.Target
		want   string
	}{
		{board.Target{Class: "country", Name: "Nepal ccTLD"}, "its namespace"},
		{board.Target{Class: "reference", Probe: "dns"}, "Reference anchor"},
		{board.Target{Class: "network", Host: "example.net"}, "Network reachability anchor"},
		{board.Target{Class: "service", Sector: "banking", Host: "example.com"}, "Public banking service"},
		{board.Target{Class: "unknown", Host: "example.org"}, "Probe target"},
	}
	for _, tc := range cases {
		if got := tileEntity(tc.target); !strings.Contains(got, tc.want) {
			t.Fatalf("tileEntity(%+v) = %q, want it to contain %q", tc.target, got, tc.want)
		}
	}
}

func TestTileWhyCoversRemainingStates(t *testing.T) {
	cases := []struct {
		state board.State
		want  string
	}{
		{board.StateDegraded, "Marked DEGRADED"},
		{board.StateUnmeasurable, "Marked UNMEASURABLE"},
		{board.StateUpReachability, "Marked UP"},
		{board.State("mystery"), "State mystery"},
	}
	for _, tc := range cases {
		if got := tileWhy(board.Target{State: tc.state, ErrorClass: "semantic_ok"}); !strings.Contains(got, tc.want) {
			t.Fatalf("tileWhy(%q) = %q, want it to contain %q", tc.state, got, tc.want)
		}
	}
}

func TestFormatCountryScoreScalesMagnitude(t *testing.T) {
	cases := map[float64]string{
		0:             "0",
		999:           "999",
		1500:          "1.5K",
		1_500_000:     "1.5M",
		15_000_000:    "15.0M",
		1_500_000_000: "1.5B",
	}
	for value, want := range cases {
		if got := formatCountryScore(value); got != want {
			t.Fatalf("formatCountryScore(%v) = %q, want %q", value, got, want)
		}
	}
}

func TestWorstStateFromClassRoundTrips(t *testing.T) {
	states := []board.State{
		board.StateDown, board.StateDegraded, board.StateBlocked,
		board.StateUnknown, board.StateConfigError, board.StateUnmeasurable,
		board.StateUpReachability, board.StateUp,
	}
	for _, st := range states {
		if got := worstStateFromClass(st.CSSClass()); got != st {
			t.Fatalf("worstStateFromClass(%q) = %q, want %q", st.CSSClass(), got, st)
		}
	}
	if got := worstStateFromClass("state-not-real"); got != board.StateUnknown {
		t.Fatalf("worstStateFromClass(unknown) = %q", got)
	}
}

func TestParseHubNameRejectsMalformedNames(t *testing.T) {
	city, state, site, ok := parseHubName("Dallas, TX hub — Site One")
	if !ok || city != "Dallas" || state != "TX" || site != "Site One" {
		t.Fatalf("parseHubName(valid) = %q %q %q %v", city, state, site, ok)
	}
	bad := []string{
		"",
		"Dallas",
		"Dallas, tx hub — Site",
		"Dallas, TX site — Site",
		"Dallas, TX hub — ",
		", TX hub — Site",
	}
	for _, name := range bad {
		if _, _, _, ok := parseHubName(name); ok {
			t.Fatalf("parseHubName(%q) accepted a malformed name", name)
		}
	}
}

func TestCorridorEndpointAndProjectionHelpers(t *testing.T) {
	cases := map[string]string{
		"example.com:443": "example.com",
		"example.com":     "example.com",
		"a:b:443":         "a:b",
		":443":            ":443",
	}
	for in, want := range cases {
		if got := corridorEndpointHost(in); got != want {
			t.Fatalf("corridorEndpointHost(%q) = %q, want %q", in, got, want)
		}
	}
	point, ok := corridorProjectionPoint("nyc")
	if !ok || point[0] <= 0 || point[1] <= 0 {
		t.Fatalf("corridorProjectionPoint(nyc) = %v %v", point, ok)
	}
	if _, ok := corridorProjectionPoint("NOPE"); ok {
		t.Fatal("corridorProjectionPoint(unknown) was accepted")
	}
}

func TestFlagCodeUsesOnlyEmbeddedAssets(t *testing.T) {
	if got := flagCode("US"); got != "us" {
		t.Fatalf("flagCode(US) = %q, want the lower-case embedded code", got)
	}
	if flagCode(" us ") != flagCode("US") {
		t.Fatal("flagCode is not case and space insensitive")
	}
	if got := flagCode("EU"); got != "eu" {
		t.Fatalf("flagCode(EU) = %q, want the embedded EU code", got)
	}
	for _, code := range []string{"", "USA", "U1", "1S", "  ", "zz"} {
		if got := flagCode(code); got != "" {
			t.Fatalf("flagCode(%q) = %q, want empty", code, got)
		}
	}
	if got := flagURL("de"); got != "/flag/de.svg" {
		t.Fatalf("flagURL(de) = %q", got)
	}
}

func TestCorridorLineSegmentsSplitsAtAntimeridian(t *testing.T) {
	direct := corridorLineSegments([2]float64{10, 20}, [2]float64{40, 30})
	if len(direct) != 1 {
		t.Fatalf("direct segments = %d, want 1", len(direct))
	}
	east := corridorLineSegments([2]float64{10, 20}, [2]float64{90, 30})
	if len(east) != 2 || east[0].X2 != "0.00" || east[1].X1 != "1000.00" {
		t.Fatalf("eastward wrap = %+v", east)
	}
	west := corridorLineSegments([2]float64{90, 20}, [2]float64{10, 30})
	if len(west) != 2 || west[0].X2 != "1000.00" || west[1].X1 != "0.00" {
		t.Fatalf("westward wrap = %+v", west)
	}
}

func TestScopeLabelsAndSelectors(t *testing.T) {
	if got := scopeLabel(store.Anomaly{}); got != "the fleet" {
		t.Fatalf("scopeLabel(empty) = %q", got)
	}
	if got := scopeLabel(store.Anomaly{Scope: "country", ScopeValue: "US"}); got != "country US" {
		t.Fatalf("scopeLabel(country) = %q", got)
	}
	all := logging.Scope{Target: "t", Vantage: "v", Component: "c", ErrorClass: "e"}
	if got := scopeSelector(all); got != "target=t, vantage=v, component=c, error_class=e" {
		t.Fatalf("scopeSelector(all) = %q", got)
	}
	if got := scopeSelector(logging.Scope{}); got != "" {
		t.Fatalf("scopeSelector(empty) = %q", got)
	}
}

func TestBadgeForPrefersErrorClass(t *testing.T) {
	cases := []struct {
		target     board.Target
		badge      string
		badgeTitle string
	}{
		{board.Target{ErrorClass: "dns_timeout"}, "DNS", "dns_timeout"},
		{board.Target{ErrorClass: "tcp_reset"}, "TCP", "tcp_reset"},
		{board.Target{ErrorClass: "tls_handshake"}, "TLS", "tls_handshake"},
		{board.Target{ErrorClass: "http_timeout"}, "HTTP", "http_timeout"},
		{board.Target{ErrorClass: "other"}, "ERR", "other"},
		{board.Target{HTTPStatus: 503}, "503", "HTTP 503"},
		{board.Target{Stage: "tls"}, "TLS", "stage tls"},
		{board.Target{}, "", ""},
	}
	for _, tc := range cases {
		badge, title := badgeFor(tc.target)
		if badge != tc.badge || title != tc.badgeTitle {
			t.Fatalf("badgeFor(%+v) = %q %q, want %q %q", tc.target, badge, title, tc.badge, tc.badgeTitle)
		}
	}
}

func TestBadgeForQuarantinesNeverUpDownTargets(t *testing.T) {
	target := board.Target{State: board.StateDown, Stage: "http", ErrorClass: "http_timeout"}
	badge, title := badgeFor(target)
	if badge != "NEVER UP" || !strings.Contains(title, "excluded from the DOWN total") {
		t.Fatalf("badgeFor(never up) = %q %q", badge, title)
	}

	target.LastUp = time.Now().UTC()
	badge, title = badgeFor(target)
	if badge != "HTTP" || title != "http_timeout" {
		t.Fatalf("badgeFor(recovered) = %q %q, want the stage badge", badge, title)
	}
}

func TestTileWeightCapsAndClampsNegativeDuration(t *testing.T) {
	if tileWeight(board.StateDown, -time.Hour) != tileWeight(board.StateDown, 0) {
		t.Fatal("negative duration was not treated as zero")
	}
	if got := tileWeight(board.StateDown, 100*time.Hour); got != 64 {
		t.Fatalf("down cap = %d, want 64", got)
	}
	if got := tileWeight(board.StateBlocked, 100*time.Hour); got != 18 {
		t.Fatalf("blocked cap = %d, want 18", got)
	}
	if got := tileWeight(board.StateDegraded, 100*time.Hour); got != 21 {
		t.Fatalf("degraded cap = %d, want 21", got)
	}
}

func TestHealthColorClampsAndEmptyTotals(t *testing.T) {
	if got := healthColor(1, 0); got != "#6b7280" {
		t.Fatalf("healthColor(empty) = %q", got)
	}
	if healthColor(2, 1) != healthColor(1, 1) {
		t.Fatal("healthColor did not clamp high scores")
	}
	if healthColor(-2, 1) != healthColor(-1, 1) {
		t.Fatal("healthColor did not clamp low scores")
	}
	if tileStateColor(board.StateUnknown) != "#b1b125" {
		t.Fatal("tileStateColor(unknown) changed")
	}
	if tileStateColor(board.StateUnmeasurable) != "#6b7280" {
		t.Fatal("tileStateColor(unmeasurable) changed")
	}
}

func TestSparkAndBarHelpers(t *testing.T) {
	if rollupSpark(nil) != "" || rollupSpark([]store.Rollup{{N: 1}}) != "" {
		t.Fatal("rollupSpark drew a shape from fewer than two buckets")
	}
	spark := rollupSpark([]store.Rollup{{N: 0}, {N: 2, Up: 1}})
	if len([]rune(spark)) != 2 {
		t.Fatalf("rollupSpark length = %d, want 2", len([]rune(spark)))
	}
	long := make([]store.Rollup, 30)
	for i := range long {
		long[i] = store.Rollup{N: 1, Up: 1}
	}
	if got := len([]rune(rollupSpark(long))); got != 24 {
		t.Fatalf("rollupSpark(long) length = %d, want 24", got)
	}

	if sparkFromBuckets(nil) != "" || sparkFromBuckets([]float64{1}) != "" {
		t.Fatal("sparkFromBuckets drew a shape from fewer than two buckets")
	}
	if got := sparkFromBuckets([]float64{1, 1}); got != strings.Repeat("▅", 2) {
		t.Fatalf("sparkFromBuckets(flat) = %q", got)
	}
	if got := sparkFromBuckets([]float64{1, 2, 3}); got != "▁▅█" {
		t.Fatalf("sparkFromBuckets(ramp) = %q", got)
	}

	if got := lossBarOf(-5); got != "▱▱▱▱▱" {
		t.Fatalf("lossBarOf(negative) = %q", got)
	}
	if got := lossBarOf(200); got != "▰▰▰▰▰" {
		t.Fatalf("lossBarOf(over) = %q", got)
	}
	if got := lossBarOf(50); strings.Count(got, "▰") != 3 {
		t.Fatalf("lossBarOf(50) = %q", got)
	}
}

func TestDownsampleAveragesIntoColumns(t *testing.T) {
	values := []float64{1, 2, 3, 4}
	if got := downsample(values, 4); len(got) != 4 || got[0] != 1 {
		t.Fatalf("downsample(no-op) = %v", got)
	}
	got := downsample(values, 2)
	if len(got) != 2 || got[0] != 1.5 || got[1] != 3.5 {
		t.Fatalf("downsample = %v, want [1.5 3.5]", got)
	}
}

func TestCoverageRowBuildersHandleEmptyAndBandEdges(t *testing.T) {
	trend := toTrendRows([]store.CoveragePoint{
		{Bucket: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Total: 0},
		{Bucket: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), Total: 4, Measurable: 2},
	})
	if trend[0].Coverage != "0%" || trend[0].Measured != "0/0" {
		t.Fatalf("empty trend row = %+v", trend[0])
	}
	if trend[1].Coverage != "50%" || trend[1].Measured != "2/4" || len([]rune(trend[1].Bar)) != 8 {
		t.Fatalf("trend row = %+v", trend[1])
	}

	rows := toCoverageRows([]store.CoverageBucket{
		{Kind: "sector", Total: 0},
		{Kind: "sector", Value: "banking", Total: 10, Measurable: 5},
		{Kind: "sector", Value: "cloud", Total: 10, Measurable: 8},
	})
	if rows[0].Coverage != "-" || rows[0].Value != "(none)" {
		t.Fatalf("empty coverage row = %+v", rows[0])
	}
	if rows[1].Coverage != "50%" || !rows[1].Low || rows[1].Small {
		t.Fatalf("low coverage row = %+v", rows[1])
	}
	if rows[2].Low || !rows[2].Small {
		t.Fatalf("small coverage row = %+v", rows[2])
	}
}

func TestCorroborationRowsPlaceEvents(t *testing.T) {
	start := time.Date(2026, 11, 1, 12, 30, 0, 0, time.UTC)
	rows := toCorroborationRows([]store.ExternalEvent{
		{Feed: "statuspage", Kind: "incident", Severity: 1.25, Country: "US", StartedAt: start},
		{Feed: "ris-live", Kind: "hijack", Severity: 2, ASN: 64512, StartedAt: start},
		{Feed: "other", Kind: "notice", Severity: 0, StartedAt: start, EndedAt: start.Add(time.Hour)},
	})
	if rows[0].Evidence != "provider-reported" || rows[0].Place != "US" || rows[0].Severity != "1.25" || rows[0].EndedAt != "" {
		t.Fatalf("country row = %+v", rows[0])
	}
	if rows[1].Evidence != "IP-routing corroboration" || rows[1].Place != "AS64512" {
		t.Fatalf("asn row = %+v", rows[1])
	}
	if rows[2].Evidence != "external corroboration" || rows[2].Place != "-" || rows[2].EndedAt == "" {
		t.Fatalf("unplaced row = %+v", rows[2])
	}
}

func TestCloneShowAndWorstRank(t *testing.T) {
	in := map[string]int{"a": 1}
	out := cloneShow(in)
	out["a"] = 2
	out["b"] = 3
	if in["a"] != 1 || len(in) != 1 {
		t.Fatalf("cloneShow mutated the input: %v", in)
	}
	if got := worstRank(groupView{WorstCls: board.StateDown.CSSClass()}); got != 0 {
		t.Fatalf("worstRank(down) = %d", got)
	}
	if got := worstRank(groupView{WorstCls: "state-not-real"}); got != 99 {
		t.Fatalf("worstRank(unknown) = %d", got)
	}
}

func TestTargetEndpointAndStateDuration(t *testing.T) {
	cases := map[board.Target]string{
		{Host: "example.com", Port: 443, Probe: "http"}: "example.com:443 · HTTP",
		{Host: "example.com"}:                           "example.com",
		{Host: "example.com", Port: 443}:                "example.com:443",
		{}:                                              "—",
	}
	for target, want := range cases {
		if got := targetEndpoint(target); got != want {
			t.Fatalf("targetEndpoint(%+v) = %q, want %q", target, got, want)
		}
	}

	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	if got := targetStateDuration(board.Target{}, now); got != 0 {
		t.Fatalf("targetStateDuration(zero) = %v", got)
	}
	if got := targetStateDuration(board.Target{Since: now.Add(time.Hour)}, now); got != 0 {
		t.Fatalf("targetStateDuration(future) = %v", got)
	}
	if got := targetStateDuration(board.Target{Since: now.Add(-10 * time.Minute)}, now); got != 10*time.Minute {
		t.Fatalf("targetStateDuration(past) = %v", got)
	}
}

func TestCertificateAndDNSLabels(t *testing.T) {
	if formatCertExpiry(time.Time{}) != "" || formatTimestamp(time.Time{}) != "" {
		t.Fatal("zero timestamps were formatted")
	}
	stamp := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	if got := formatCertExpiry(stamp); got != "2027-01-02" {
		t.Fatalf("formatCertExpiry = %q", got)
	}
	if got := formatTimestamp(stamp); got != "2027-01-02 03:04" {
		t.Fatalf("formatTimestamp = %q", got)
	}
	if got := chainLabel(0, ""); got != "not learned yet" {
		t.Fatalf("chainLabel(empty) = %q", got)
	}
	if got := chainLabel(3, "abcdefghijklmnopqrstuvwxyz"); got != "3 certificate(s), intermediate abcdefghijklmnop…" {
		t.Fatalf("chainLabel(long) = %q", got)
	}
	if got := leafLabel(""); got != "not learned yet" {
		t.Fatalf("leafLabel(empty) = %q", got)
	}
	if got := leafLabel("abcdefghijklmnopqrstuvwxyz"); got != "sha256 abcdefghijklmnop…" {
		t.Fatalf("leafLabel(long) = %q", got)
	}
	if got := dnsLabel("", "", "", ""); got != "none observed" {
		t.Fatalf("dnsLabel(empty) = %q", got)
	}
	if got := dnsLabel("divergent", "high", "detail", "2027-01-02 03:04"); got != "divergent (high) at 2027-01-02 03:04: detail" {
		t.Fatalf("dnsLabel(full) = %q", got)
	}
}

func TestSafeNextRejectsOpenRedirects(t *testing.T) {
	cases := map[string]string{
		"":             "/",
		"relative":     "/",
		"//evil.test":  "/",
		"/\\evil":      "/",
		"/login":       "/",
		"/logout":      "/",
		"http://evil":  "/",
		"/a\r\nb":      "/",
		"/board?x=1":   "/board?x=1",
		"/targets/a/b": "/targets/a/b",
		"/":            "/",
	}
	for raw, want := range cases {
		if got := safeNext(raw); got != want {
			t.Fatalf("safeNext(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestTraceCaveatAndWindowWord(t *testing.T) {
	if got := traceCaveat(nil, false); !strings.Contains(got, "stopped after the first hop") {
		t.Fatalf("traceCaveat(empty) = %q", got)
	}
	private := []traceHopView{{Addr: "192.168.1.1"}}
	if got := traceCaveat(private, true); !strings.Contains(got, "private address") {
		t.Fatalf("traceCaveat(private) = %q", got)
	}
	loopback := []traceHopView{{Addr: "127.0.0.1"}}
	if got := traceCaveat(loopback, false); !strings.Contains(got, "private address") || !strings.Contains(got, "NAT/conntrack") {
		t.Fatalf("traceCaveat(loopback) = %q", got)
	}
	linkLocal := []traceHopView{{Addr: "fe80::1"}}
	if got := traceCaveat(linkLocal, true); !strings.Contains(got, "private address") {
		t.Fatalf("traceCaveat(link-local) = %q", got)
	}
	if got := traceCaveat([]traceHopView{{Timeout: true}}, false); strings.Contains(got, "private address") {
		t.Fatalf("traceCaveat(timeout) = %q", got)
	}
	if got := traceCaveat([]traceHopView{{Addr: "192.168.1.1"}, {Addr: "203.0.113.1"}}, false); strings.Contains(got, "NAT/conntrack") {
		t.Fatalf("traceCaveat(two hops) = %q", got)
	}

	if got := windowWord(time.Hour); got != "hour" {
		t.Fatalf("windowWord(hour) = %q", got)
	}
	if got := windowWord(30 * time.Minute); got != "30m0s" {
		t.Fatalf("windowWord(30m) = %q", got)
	}
}

func TestRenderIconUsesNameThenHostThenQuestionMark(t *testing.T) {
	got := renderIcon("Example Air", "example.com")
	if !strings.Contains(got, `aria-label="Example Air"`) || !strings.Contains(got, ">E</text>") {
		t.Fatalf("renderIcon(name) = %q", got)
	}
	got = renderIcon("", "example.com")
	if !strings.Contains(got, `aria-label=""`) || !strings.Contains(got, ">E</text>") {
		t.Fatalf("renderIcon(host) = %q", got)
	}
	got = renderIcon("", "")
	if !strings.Contains(got, ">?</text>") {
		t.Fatalf("renderIcon(empty) = %q", got)
	}
	got = renderIcon("<b>", "example.com")
	if !strings.Contains(got, "&lt;b&gt;") {
		t.Fatalf("renderIcon(escape) = %q", got)
	}
	if got := iconURL("abc"); got != "/icon/abc.svg" {
		t.Fatalf("iconURL = %q", got)
	}
}

func TestRequestIDsAreRandomHex(t *testing.T) {
	id := newRequestID()
	if len(id) != 16 {
		t.Fatalf("newRequestID length = %d, want 16", len(id))
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Fatalf("newRequestID is not hex: %v", err)
	}
	if newRequestID() == id {
		t.Fatal("newRequestID returned the same value twice")
	}

	token := randomToken()
	if len(token) != 32 {
		t.Fatalf("randomToken length = %d, want 32", len(token))
	}
	if _, err := hex.DecodeString(token); err != nil {
		t.Fatalf("randomToken is not hex: %v", err)
	}
}

func TestVerifyRejectsMalformedAndWronglySignedValues(t *testing.T) {
	key := []byte("secret")
	value := sign(key, "payload")
	payload, ok := verify(key, value)
	if !ok || payload != "payload" {
		t.Fatalf("verify(valid) = %q %v", payload, ok)
	}
	for _, bad := range []string{
		"",
		"missing-dot",
		"a.b",
		"!!!.???",
		sign([]byte("other"), "payload"),
	} {
		if _, ok := verify(key, bad); ok {
			t.Fatalf("verify(%q) accepted an invalid value", bad)
		}
	}
}

func TestSessionFromReadsTheSignedCookie(t *testing.T) {
	a := newAuthenticator("test-token")
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if _, _, ok := a.sessionFrom(req); ok {
		t.Fatal("sessionFrom accepted a request without a cookie")
	}
	now := time.Now()
	value := a.issueSession(now, now)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: value})
	got, claims, ok := a.sessionFrom(req)
	if !ok || got != value || claims.issued.IsZero() {
		t.Fatalf("sessionFrom(valid) = %q %+v %v", got, claims, ok)
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "garbage"})
	if _, _, ok := a.sessionFrom(req); ok {
		t.Fatal("sessionFrom accepted a garbage cookie")
	}
}

type plainResponseWriter struct {
	header http.Header
	status int
}

func (w *plainResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *plainResponseWriter) Write(b []byte) (int, error) { return len(b), nil }

func (w *plainResponseWriter) WriteHeader(code int) { w.status = code }

func TestStatusRecorderDefaultsAndUnwrap(t *testing.T) {
	rr := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: rr}
	n, err := rec.Write([]byte("hello"))
	if err != nil || n != 5 || rec.status != http.StatusOK || rec.bytes != 5 {
		t.Fatalf("Write = %d %v status=%d bytes=%d", n, err, rec.status, rec.bytes)
	}
	rec.WriteHeader(http.StatusCreated)
	if rec.status != http.StatusCreated {
		t.Fatalf("WriteHeader status = %d", rec.status)
	}
	if rec.Unwrap() != rr {
		t.Fatal("Unwrap did not return the wrapped writer")
	}
	rec.Flush()

	plain := &plainResponseWriter{}
	rec = &statusRecorder{ResponseWriter: plain}
	rec.Flush()
	rec.WriteHeader(http.StatusNoContent)
	if plain.status != http.StatusNoContent {
		t.Fatalf("plain writer status = %d", plain.status)
	}
}

func TestTargetControlFuncAdaptsTheInterface(t *testing.T) {
	f := TargetControlFunc(func(_ context.Context, id string) (bool, error) {
		return id == "target-1", nil
	})
	if found, err := f.DisableTarget(context.Background(), "target-1"); err != nil || !found {
		t.Fatalf("DisableTarget(known) = %v %v", found, err)
	}
	if found, err := f.DisableTarget(context.Background(), "target-2"); err != nil || found {
		t.Fatalf("DisableTarget(unknown) = %v %v", found, err)
	}
}

func TestMaintenanceWindowMatchIsExactAndActive(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	target := board.Target{
		ID: "2", Host: "united.com", Sector: "financial/banking",
		Class: "service", CDN: "akamai",
	}
	window := store.MaintenanceWindow{
		StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
	}
	if !maintenanceActive(window, now) {
		t.Fatal("a window covering now was inactive")
	}
	if maintenanceActive(window, window.StartsAt.Add(-time.Nanosecond)) {
		t.Fatal("a window was active before it started")
	}
	if !maintenanceActive(window, window.StartsAt) {
		t.Fatal("a window was inactive at its start")
	}
	if maintenanceActive(window, window.EndsAt) {
		t.Fatal("a window stayed active at its end")
	}
	done := window
	done.CompletedAt = now
	if maintenanceActive(done, now) {
		t.Fatal("a completed window stayed active")
	}

	for _, token := range []string{
		"2", "United.com", "financial/banking", "SERVICE", "akamai",
		"id=2", "host=UNITED.COM", "sector=financial/banking", "class=service",
		"cdn=Akamai", " airline , id=2 ",
	} {
		if !maintenanceMatchesTarget(token, target) {
			t.Errorf("token %q did not match", token)
		}
	}
	for _, token := range []string{"", "banking", "united", "foo=airline", "cdn=", "sector=banking", "id=3"} {
		if maintenanceMatchesTarget(token, target) {
			t.Errorf("token %q matched", token)
		}
	}
}

func TestScoreHubCityIgnoresNonOutages(t *testing.T) {
	up := board.Target{ID: "up", State: board.StateUp, Stage: "http", LastUp: time.Now()}
	down := board.Target{ID: "down", State: board.StateDown, Stage: "http", LastUp: time.Now(), ErrorClass: "http_timeout"}
	never := board.Target{ID: "never", State: board.StateDown, Stage: "http"}
	wall := board.Target{ID: "wall", State: board.StateBlocked, Detail: "challenge: header:x-amzn-waf-action", HTTPStatus: 202}
	plain := board.Target{ID: "plain", State: board.StateBlocked, Detail: "forbidden (403)", HTTPStatus: 403}
	blind := board.Target{ID: "blind", State: board.StateBlocked, Measurability: "unmeasurable"}

	tests := []struct {
		name  string
		in    []board.Target
		worst board.State
		label string
		note  string
	}{
		{name: "empty", worst: board.StateUnknown},
		{name: "up only", in: []board.Target{up}, worst: board.StateUp},
		{
			name: "bot wall does not paint a healthy city",
			in:   []board.Target{wall, up}, worst: board.StateUp,
			note: "1 endpoint left out",
		},
		{
			name: "only a bot wall keeps that state and says so",
			in:   []board.Target{wall}, worst: board.StateBlocked, label: "Bot challenge",
			note: "every endpoint is a bot challenge",
		},
		{
			name: "a real down still wins over a wall",
			in:   []board.Target{wall, down}, worst: board.StateDown,
		},
		{
			name: "never-up does not paint a healthy city",
			in:   []board.Target{never, up}, worst: board.StateUp,
			note: "1 endpoint left out",
		},
		{
			name: "only never-up stays down",
			in:   []board.Target{never}, worst: board.StateDown,
			note: "every endpoint is a bot challenge",
		},
		{
			name: "plain blocked still paints the city",
			in:   []board.Target{plain, up}, worst: board.StateBlocked,
		},
		{
			name: "unmeasurable does not paint a healthy city",
			in:   []board.Target{blind, up}, worst: board.StateUp,
			note: "1 endpoint left out",
		},
		{
			name: "two exclusions pluralise the note",
			in:   []board.Target{wall, never, up}, worst: board.StateUp,
			note: "2 endpoints left out",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := scoreHubCity(tc.in)
			if got.Worst != tc.worst || got.Label != tc.label {
				t.Fatalf("score = state %q label %q, want state %q label %q", got.Worst, got.Label, tc.worst, tc.label)
			}
			if tc.note == "" && got.Note != "" {
				t.Fatalf("note = %q, want none", got.Note)
			}
			if tc.note != "" && !strings.Contains(got.Note, tc.note) {
				t.Fatalf("note = %q, want it to contain %q", got.Note, tc.note)
			}
			if tc.label != "" && got.text() != tc.label {
				t.Fatalf("text = %q, want %q", got.text(), tc.label)
			}
		})
	}
}
