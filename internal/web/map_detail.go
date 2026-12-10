package web

import (
	"fmt"
	"strings"

	"github.com/Greg-2600/netweather/internal/board"
)

// tileEntity answers "what is this box?" in one sentence. The map shrinks tiles
// until most cannot carry a name, so the hover card has to supply the context
// that a bare ticker (or a colour-only cell) cannot.
func tileEntity(t board.Target) string {
	name := strings.TrimSpace(t.Name)
	host := strings.TrimSpace(t.Host)
	words := strings.Fields(name)

	if len(words) >= 3 && strings.EqualFold(words[0], "root") && strings.EqualFold(words[1], "server") {
		return "DNS root server — one of the authoritative root nameservers, queried for the com zone to test global DNS reachability."
	}

	probe := strings.ToUpper(strings.TrimSpace(t.Probe))
	if probe == "" {
		probe = "PROBE"
	}

	switch t.Class {
	case "country":
		tld := strings.ToLower(strings.TrimSpace(t.Country))
		country := strings.TrimSuffix(name, " ccTLD")
		if i := strings.Index(country, " ("); i > 0 {
			country = strings.TrimSpace(country[:i])
		}
		if tld != "" {
			return fmt.Sprintf("Country-code top-level domain .%s — authoritative DNS for %s.", tld, orDefault(country, "its namespace"))
		}
		return "Country-code top-level domain — authoritative DNS for its namespace."
	case "reference":
		if t.Probe == "doh" {
			return "Reference DNS-over-HTTPS resolver — a control endpoint used to compare answers from a second transport."
		}
		return "Reference anchor — a stable " + probe + " endpoint used as a control for the fleet."
	case "network":
		return "Network reachability anchor — " + probe + " probe of " + orDefault(host, "the configured host") + "."
	case "service":
		return "Public " + humanizeSector(t.Sector) + " service — " + probe + " probe of " + orDefault(host, "its public endpoint") + "."
	}
	return "Probe target — " + probe + " of " + orDefault(host, "the configured host") + "."
}

// tileWhy answers "why is it marked this colour?" in plain English. The state
// says what the classifier decided; the error class says what the probe saw.
// Hover cards show both so a red box is not a mystery.
func tileWhy(t board.Target) string {
	detail := tileSignal(t)
	switch t.State {
	case board.StateDown:
		return "Marked DOWN because " + detail + ". The failure is reproducible and attributed to the target, so it counts as an outage."
	case board.StateBlocked:
		if isBotChallenge(t.Detail) || isBotChallenge(t.ErrorClass) {
			return "Marked as a bot challenge because " + detail + ". The host answers, but this vantage received a bot check; this is not an outage."
		}
		return "Marked BLOCKED because " + detail + ". The host answers, but access is filtered or challenged; this is not an outage."
	case board.StateDegraded:
		return "Marked DEGRADED because " + detail + ". The target answers, but not well enough to be called healthy."
	case board.StateConfigError:
		return "Marked CONFIG ERROR because " + detail + ". The probe path or certificate setup at the target needs fixing."
	case board.StateUnknown:
		return "Marked NO DATA because " + detail + ". There is not enough evidence yet to call this target healthy or down."
	case board.StateUnmeasurable:
		return "Marked UNMEASURABLE because " + detail + ". The vantage cannot see the target, so no verdict is recorded."
	case board.StateUp, board.StateUpReachability:
		return "Marked UP because " + detail + ". The latest probes passed from the active vantages."
	default:
		return "State " + string(t.State) + ": " + detail + "."
	}
}

// tileSignal turns the raw classifier class into a clause that reads well after
// "because". Classes with spaces or parentheses are already human sentences.
func tileSignal(t board.Target) string {
	class := strings.TrimSpace(t.ErrorClass)
	if class == "" {
		class = strings.TrimSpace(t.Detail)
	}
	if class == "" {
		if t.HTTPStatus != 0 {
			return fmt.Sprintf("the server returned HTTP %d", t.HTTPStatus)
		}
		return "no probe result has been recorded for this interval"
	}
	if strings.ContainsAny(class, " (") {
		return "the probe reported " + class
	}

	switch {
	case class == "dns_timeout":
		return "the DNS query timed out — the server did not answer within the probe window"
	case class == "dns_refused":
		return "the DNS server actively refused the query"
	case class == "dns_servfail":
		return "the DNS server returned SERVFAIL — it could not answer for the queried name"
	case class == "dns_nodata":
		return "the DNS server answered successfully but returned no address or delegation records"
	case class == "dns_nxdomain":
		return "the DNS server reported NXDOMAIN — the queried name does not exist"
	case class == "dns_error", class == "dns_format":
		return "the DNS response was malformed or unusable"
	case strings.HasPrefix(class, "dns_"):
		return "the DNS probe failed with " + class
	case class == "http_timeout":
		return "the HTTPS request timed out before a complete response arrived"
	case class == "http_reset":
		return "the connection was reset before the response arrived"
	case class == "http_request":
		return "the probe request was rejected — check the target's probe configuration"
	case class == "tls_handshake":
		return "the TLS handshake did not complete"
	case class == "tls_reset_after_hello":
		return "TLS was reset right after the client hello — consistent with filtering"
	case class == "tls_issuer_unexpected":
		return "the certificate issuer was outside the learned set"
	case strings.HasPrefix(class, "tls_"):
		return "the TLS check failed with " + class
	case class == "tcp_timeout":
		return "the TCP connection timed out"
	case strings.HasPrefix(class, "tcp_"):
		return "the TCP probe failed with " + class
	case class == "icmp_unreachable":
		return "the host reported the destination as unreachable"
	case class == "icmp_timeout":
		return "the ICMP echo timed out"
	case class == "icmp_loss_partial":
		return "some ICMP echoes were lost"
	case class == "doh_nxdomain":
		return "the DNS-over-HTTPS resolver reported that the name does not exist"
	case strings.HasPrefix(class, "challenge"):
		return "a bot-protection challenge page was returned"
	case class == "semantic_ok":
		return "the expected content was found in the response"
	case class == "reachability only", class == "reachability_only":
		return "the endpoint answered, but has no content to verify"
	case class == "no assessable content":
		return "the endpoint answered with a script shell rather than content"
	}
	return "the probe reported " + class
}

// tileStateLabelFor is the hover and map label. A challenge stays blocked in
// the store and is named as a bot challenge on the tile.
func tileStateLabelFor(t board.Target) string {
	if t.State == board.StateBlocked && (isBotChallenge(t.Detail) || isBotChallenge(t.ErrorClass)) {
		return "BOT CHALLENGE"
	}
	return tileStateLabel(t.State)
}

func tileStateLabel(st board.State) string {
	switch st {
	case board.StateUp, board.StateUpReachability:
		return "UP"
	case board.StateDown:
		return "DOWN"
	case board.StateBlocked:
		return "BLOCKED"
	case board.StateDegraded:
		return "DEGRADED"
	case board.StateConfigError:
		return "CONFIG ERROR"
	case board.StateUnmeasurable:
		return "UNMEASURABLE"
	default:
		return "NO DATA"
	}
}

// plainReasonLabels keeps the Worst-right-now reason short enough for one
// line, while the raw class stays in the row's title. The wording follows
// tileSignal so the list and the hover card tell the same story.
var plainReasonLabels = map[string]string{
	"http_timeout":           "Request timed out",
	"http_reset":             "Connection reset",
	"http_request":           "Invalid probe request",
	"http_error":             "HTTP request failed",
	"tls_cert_expired":       "Certificate expired",
	"tls_cert_not_yet_valid": "Certificate not yet valid",
	"tls_cert_untrusted":     "Certificate not trusted",
	"tls_cert_mismatch":      "Certificate name mismatch",
	"tls_cert_invalid":       "Invalid certificate",
	"tls_handshake":          "TLS handshake failed",
	"tls_protocol":           "TLS version not supported",
	"tls_reset_after_hello":  "TLS connection reset",
	"tls_issuer_unexpected":  "Unexpected certificate issuer",
	"tls_timeout":            "TLS handshake timed out",
	"tls_config":             "TLS setup error",
	"dns_timeout":            "DNS lookup timed out",
	"dns_servfail":           "DNS server error",
	"dns_refused":            "DNS query refused",
	"dns_nxdomain":           "Domain does not exist",
	"dns_nodata":             "No DNS records",
	"dns_format":             "Malformed DNS response",
	"dns_error":              "DNS query failed",
	"dns_config":             "DNS setup error",
	"dns_divergence":         "DNS answer changed",
	"doh_nxdomain":           "Domain does not exist",
	"doh_servfail":           "DNS-over-HTTPS server error",
	"doh_timeout":            "DNS-over-HTTPS timed out",
	"doh_config":             "DNS-over-HTTPS setup error",
	"doh_http":               "DNS-over-HTTPS request failed",
	"doh_error":              "DNS-over-HTTPS error",
	"doh_no_answer":          "No DNS answer",
	"dot_nxdomain":           "Domain does not exist",
	"dot_servfail":           "DNS-over-TLS server error",
	"dot_timeout":            "DNS-over-TLS timed out",
	"dot_config":             "DNS-over-TLS setup error",
	"dot_error":              "DNS-over-TLS error",
	"dot_no_answer":          "No DNS answer",
	"dot_tls":                "DNS-over-TLS handshake failed",
	"tcp_timeout":            "Connection timed out",
	"tcp_refused":            "Connection refused",
	"tcp_reset":              "Connection reset",
	"tcp_unreachable":        "Host unreachable",
	"tcp_error":              "TCP connection failed",
	"policy_blocked":         "Blocked by monitor policy",
	"policy_blocked_port":    "Port blocked by monitor policy",
	"icmp_unreachable":       "Host unreachable",
	"icmp_timeout":           "Ping timed out",
	"icmp_loss_partial":      "Some pings lost",
	"icmp_unavailable":       "Ping unavailable",
	"icmp_config":            "Ping setup error",
	"icmp_unsupported":       "Ping not supported",
	"icmp_cancelled":         "Ping cancelled",
	"ntp_timeout":            "Time check timed out",
	"ntp_unreachable":        "Time server unreachable",
	"ntp_bad_response":       "Bad time server response",
	"ntp_denied":             "Time server refused",
	"ntp_offset":             "Clock offset too large",
	"quic_blocked":           "QUIC blocked",
	"quic_no_response":       "No QUIC response",
	"quic_timeout":           "QUIC check timed out",
	"pmtu_blocked":           "Path MTU blocked",
	"pmtu_error":             "Path MTU check failed",
	"pmtu_unsupported":       "Path MTU check unsupported",
	"trace_cancelled":        "Traceroute cancelled",
	"trace_config":           "Traceroute setup error",
	"trace_send":             "Traceroute send failed",
	"trace_unavailable":      "Traceroute unavailable",
	"trace_unsupported":      "Traceroute not supported",
}

// tilePlainReason is the short, plain reason for the Worst-right-now row. The
// raw class or detail is kept separately as the tooltip. A label that only
// repeats the status is omitted rather than printed twice.
func tilePlainReason(t board.Target) string {
	detail := strings.TrimSpace(t.Detail)
	code := strings.TrimSpace(t.ErrorClass)
	if code == "" {
		code = detail
	}
	if t.State == board.StateBlocked && (isBotChallenge(detail) || isBotChallenge(code)) {
		return "Bot check page returned"
	}
	if code == "" {
		if t.HTTPStatus != 0 {
			return fmt.Sprintf("HTTP %d", t.HTTPStatus)
		}
		return ""
	}
	lower := strings.ToLower(code)
	if label, ok := plainReasonLabels[lower]; ok {
		return label
	}
	if strings.HasPrefix(lower, "challenge") {
		return "Bot check page returned"
	}
	switch lower {
	case "blocked", "down", "degraded", "unknown", "no data", "up",
		"config error", "unmeasurable", "transport":
		return ""
	}
	return strings.ReplaceAll(code, "_", " ")
}

// durationLead names the state in front of the duration so "10d 20h" is not a
// bare number. Blocked includes a bot challenge, which is stored as blocked.
func durationLead(st board.State) string {
	switch st {
	case board.StateDown:
		return "down for"
	case board.StateDegraded:
		return "degraded for"
	case board.StateBlocked:
		return "blocked for"
	default:
		return "for"
	}
}

// durationLabel is the full labelled duration for tests and non-template
// callers. Empty or placeholder durations stay empty instead of reading
// "down for —".
func durationLabel(st board.State, duration string) string {
	duration = strings.TrimSpace(duration)
	if duration == "" || duration == "—" {
		return ""
	}
	return durationLead(st) + " " + duration
}

// mapTip is the plain-text fallback for browsers that ignore the styled hover
// card (and the accessible label on the tile itself).
func mapTip(name, kind, state, detail, duration, why string) string {
	return fmt.Sprintf("%s\n%s\n%s · %s · %s\n%s\nClick to open the target drawer.",
		name, kind, state, detail, duration, why)
}

func humanizeSector(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "/", " / ")
	return orDefault(s, "web")
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
