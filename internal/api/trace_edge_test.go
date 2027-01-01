package api_test

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/tracebudget"
)

// These tests pin the wire and failure contracts of POST
// /api/v1/targets/{id}/trace (internal/api/trace.go). Everything runs against
// httptest and the in-memory fakes in api_test.go: no socket is opened, no
// packet is sent, and the fake tracer answers from a canned result.

const traceEdgePath = "/api/v1/targets/t1/trace"

// traceEdgeHopJSON mirrors the wire shape of one hop entry.
type traceEdgeHopJSON struct {
	TTL     int    `json:"ttl"`
	Addr    string `json:"addr"`
	RTTMS   int64  `json:"rtt_ms"`
	Timeout bool   `json:"timeout"`
}

// newTraceHandlerDeps builds a handler from a caller-assembled Deps so tests
// can gate TraceEnabled or inject a trace budget without changing the shared
// newTraceHandler used by the happy-path tests in api_test.go.
func newTraceHandlerDeps(t *testing.T, deps api.Deps) http.Handler {
	t.Helper()

	if deps.Logger == nil {
		deps.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	deps.Vantage = "local"
	deps.Version = "test"
	deps.Commit = "deadbeef"
	deps.StartedAt = time.Now()
	h, err := api.New(api.Config{Listen: "127.0.0.1:2600", Token: testToken}, deps)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	return h
}

// doTraceEdge posts to h with a bearer token and an optional caller request id.
func doTraceEdge(t *testing.T, h http.Handler, path, token, requestID string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if requestID != "" {
		req.Header.Set("X-Request-Id", requestID)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// sortedJSONKeys returns the object's keys in sorted order so a shape test can
// compare them without depending on map iteration order.
func sortedJSONKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()

	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not a JSON object: %v (%s)", err, raw)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func traceEdgeOKTracer() *fakeTracer {
	return &fakeTracer{result: probe.TraceResult{
		Destination: netip.MustParseAddr("203.0.113.10"),
		Reached:     true,
		Hops: []probe.TraceHop{
			{TTL: 1, Addr: netip.MustParseAddr("10.0.0.1"), RTT: 4 * time.Millisecond},
			{TTL: 2, Addr: netip.MustParseAddr("203.0.113.10"), RTT: 11 * time.Millisecond},
		},
	}}
}

func traceEdgeOKResolver() *fakeResolver {
	return &fakeResolver{addrs: []netip.Addr{netip.MustParseAddr("203.0.113.10")}}
}

// TestTraceEdgeEmptyWalkIsAnEmptyArray pins the empty-result contract: a walk
// that collected no hops answers 200 with "hops": [], never null, and the
// envelope still carries the caller's request id (NETWORKING.md §8: an empty
// walk is a result, not a failure).
func TestTraceEdgeEmptyWalkIsAnEmptyArray(t *testing.T) {
	t.Parallel()

	tracer := &fakeTracer{result: probe.TraceResult{
		Destination: netip.MustParseAddr("203.0.113.10"),
	}}
	h := newTraceHandler(t, traceTargets(), tracer, traceEdgeOKResolver())

	rec := doTraceEdge(t, h, traceEdgePath, testToken, "trace-edge-empty-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}
	if got := rec.Header().Get("X-Request-Id"); got != "trace-edge-empty-1" {
		t.Fatalf("X-Request-Id = %q, want the caller's id", got)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Meta.RequestID != "trace-edge-empty-1" {
		t.Fatalf("meta.request_id = %q, want the caller's id", env.Meta.RequestID)
	}

	var got struct {
		Target      string          `json:"target"`
		Host        string          `json:"host"`
		Destination string          `json:"destination"`
		Reached     bool            `json:"reached"`
		Hops        json.RawMessage `json:"hops"`
		Note        string          `json:"note"`
	}
	if err := json.Unmarshal(env.Data, &got); err != nil {
		t.Fatal(err)
	}
	if string(got.Hops) != "[]" {
		t.Fatalf("hops = %s, want an empty array rather than null", got.Hops)
	}
	if got.Target != "Chase" || got.Host != "chase.com" || got.Reached {
		t.Fatalf("response = %+v", got)
	}
	if got.Destination != "203.0.113.10" {
		t.Fatalf("destination = %q", got.Destination)
	}
	// A walk that collected nothing also stopped after the first hop, so the
	// container-artifact caveat is present even with zero hops.
	if !strings.Contains(got.Note, "NAT/conntrack artifact") {
		t.Fatalf("note = %q, want the stopped-walk caveat", got.Note)
	}
	if tracer.calls != 1 {
		t.Fatalf("tracer ran %d times, want 1", tracer.calls)
	}
}

// TestTraceEdgeHopObjectShape pins the per-hop wire shape: an answered hop
// carries ttl, addr, rtt_ms and timeout=false; a silent hop carries only ttl
// and timeout=true, with addr and rtt_ms omitted rather than zeroed. The data
// object has no keys beyond the documented ones.
func TestTraceEdgeHopObjectShape(t *testing.T) {
	t.Parallel()

	tracer := &fakeTracer{result: probe.TraceResult{
		Destination: netip.MustParseAddr("203.0.113.10"),
		Reached:     true,
		Hops: []probe.TraceHop{
			{TTL: 1, Addr: netip.MustParseAddr("10.0.0.1"), RTT: 4 * time.Millisecond},
			{TTL: 2}, // silent: rate-limited TTL-exceeded, not proof of a filter
			{TTL: 3, Addr: netip.MustParseAddr("203.0.113.10"), RTT: 11 * time.Millisecond},
		},
	}}
	h := newTraceHandler(t, traceTargets(), tracer, traceEdgeOKResolver())

	rec := doTraceEdge(t, h, traceEdgePath, testToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}

	var data map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	wantTop := []string{"destination", "hops", "host", "note", "reached", "target"}
	if got := sortedJSONKeys(t, env.Data); !slices.Equal(got, wantTop) {
		t.Fatalf("data keys = %v, want %v", got, wantTop)
	}

	var hops []json.RawMessage
	if err := json.Unmarshal(data["hops"], &hops); err != nil {
		t.Fatal(err)
	}
	if len(hops) != 3 {
		t.Fatalf("hops = %d, want 3: %s", len(hops), data["hops"])
	}
	if got, want := sortedJSONKeys(t, hops[0]), []string{"addr", "rtt_ms", "timeout", "ttl"}; !slices.Equal(got, want) {
		t.Fatalf("answered hop keys = %v, want %v", got, want)
	}
	if got, want := sortedJSONKeys(t, hops[1]), []string{"timeout", "ttl"}; !slices.Equal(got, want) {
		t.Fatalf("silent hop keys = %v, want %v (addr and rtt_ms must be omitted)", got, want)
	}
	if got, want := sortedJSONKeys(t, hops[2]), []string{"addr", "rtt_ms", "timeout", "ttl"}; !slices.Equal(got, want) {
		t.Fatalf("answered hop keys = %v, want %v", got, want)
	}

	// A fresh value per hop: JSON decoding leaves omitted keys untouched, so
	// reuse would hide the very omission this test pins.
	for i, want := range []traceEdgeHopJSON{
		{TTL: 1, Addr: "10.0.0.1", RTTMS: 4},
		{TTL: 2, Timeout: true},
		{TTL: 3, Addr: "203.0.113.10", RTTMS: 11},
	} {
		var hop traceEdgeHopJSON
		if err := json.Unmarshal(hops[i], &hop); err != nil {
			t.Fatal(err)
		}
		if hop != want {
			t.Fatalf("hop %d = %+v, want %+v", i+1, hop, want)
		}
	}

	var top struct {
		Target      string `json:"target"`
		Host        string `json:"host"`
		Destination string `json:"destination"`
		Reached     bool   `json:"reached"`
		Note        string `json:"note"`
	}
	if err := json.Unmarshal(env.Data, &top); err != nil {
		t.Fatal(err)
	}
	if top.Target != "Chase" || top.Host != "chase.com" || top.Destination != "203.0.113.10" || !top.Reached {
		t.Fatalf("response = %+v", top)
	}
	if !strings.Contains(top.Note, "hop 1 is a private address") {
		t.Fatalf("note = %q, want the gateway caveat", top.Note)
	}
}

// TestTraceEdgeGatewayNoteFollowsFirstHop pins when the container/NAT caveat
// is added: only when hop 1 answered from a private, loopback, or link-local
// address (NETWORKING.md §8). A public or silent first hop adds nothing, and a
// reached walk never carries the stopped-walk caveat.
func TestTraceEdgeGatewayNoteFollowsFirstHop(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		firstHop probe.TraceHop
		wantNote bool
	}{
		{"private 10/8", probe.TraceHop{TTL: 1, Addr: netip.MustParseAddr("10.0.0.1")}, true},
		{"private 172.16/12", probe.TraceHop{TTL: 1, Addr: netip.MustParseAddr("172.16.5.1")}, true},
		{"private 192.168/16", probe.TraceHop{TTL: 1, Addr: netip.MustParseAddr("192.168.1.1")}, true},
		{"loopback", probe.TraceHop{TTL: 1, Addr: netip.MustParseAddr("127.0.0.1")}, true},
		{"link-local", probe.TraceHop{TTL: 1, Addr: netip.MustParseAddr("169.254.10.1")}, true},
		{"public first hop", probe.TraceHop{TTL: 1, Addr: netip.MustParseAddr("203.0.113.1")}, false},
		{"public first hop, wide path", probe.TraceHop{TTL: 1, Addr: netip.MustParseAddr("8.8.8.8")}, false},
		{"silent first hop", probe.TraceHop{TTL: 1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tracer := &fakeTracer{result: probe.TraceResult{
				Destination: netip.MustParseAddr("203.0.113.10"),
				Reached:     true,
				Hops: []probe.TraceHop{
					tc.firstHop,
					{TTL: 2, Addr: netip.MustParseAddr("203.0.113.10"), RTT: 9 * time.Millisecond},
				},
			}}
			h := newTraceHandler(t, traceTargets(), tracer, traceEdgeOKResolver())

			rec := doTraceEdge(t, h, traceEdgePath, testToken, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
			var got struct {
				Note string `json:"note"`
			}
			var env dataEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(env.Data, &got); err != nil {
				t.Fatal(err)
			}
			if tc.wantNote {
				if !strings.Contains(got.Note, "hop 1 is a private address") {
					t.Fatalf("note = %q, want the gateway caveat", got.Note)
				}
				if strings.Contains(got.Note, "NAT/conntrack artifact") {
					t.Fatalf("note = %q, a reached walk must not carry the stopped-walk caveat", got.Note)
				}
				return
			}
			if got.Note != "" {
				t.Fatalf("note = %q, want none for this first hop", got.Note)
			}
		})
	}
}

// TestTraceEdgeStoppedWalkNoteConditions pins the second caveat: an unreached
// walk that stopped after at most one hop explains the container artifact.
// Longer unreached walks get no note, and a private first hop combines with the
// stopped-walk caveat using "; ".
func TestTraceEdgeStoppedWalkNoteConditions(t *testing.T) {
	t.Parallel()

	private := netip.MustParseAddr("10.0.0.1")
	public1 := netip.MustParseAddr("203.0.113.1")
	public2 := netip.MustParseAddr("203.0.113.2")

	for _, tc := range []struct {
		name        string
		hops        []probe.TraceHop
		wantGateway bool
		wantStopped bool
	}{
		{"one public hop", []probe.TraceHop{{TTL: 1, Addr: public1}}, false, true},
		{"no hops", nil, false, true},
		{"two public hops", []probe.TraceHop{{TTL: 1, Addr: public1}, {TTL: 2, Addr: public2}}, false, false},
		{"private then public", []probe.TraceHop{{TTL: 1, Addr: private}, {TTL: 2, Addr: public2}}, true, false},
		{"private only", []probe.TraceHop{{TTL: 1, Addr: private}}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tracer := &fakeTracer{result: probe.TraceResult{
				Destination: netip.MustParseAddr("203.0.113.10"),
				Reached:     false,
				Hops:        tc.hops,
			}}
			h := newTraceHandler(t, traceTargets(), tracer, traceEdgeOKResolver())

			rec := doTraceEdge(t, h, traceEdgePath, testToken, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
			var env dataEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			var got struct {
				Note string `json:"note"`
			}
			if err := json.Unmarshal(env.Data, &got); err != nil {
				t.Fatal(err)
			}
			hasGateway := strings.Contains(got.Note, "hop 1 is a private address")
			hasStopped := strings.Contains(got.Note, "NAT/conntrack artifact")
			if hasGateway != tc.wantGateway {
				t.Errorf("gateway caveat present = %v (note %q), want %v", hasGateway, got.Note, tc.wantGateway)
			}
			if hasStopped != tc.wantStopped {
				t.Errorf("stopped-walk caveat present = %v (note %q), want %v", hasStopped, got.Note, tc.wantStopped)
			}
			if tc.wantGateway && tc.wantStopped &&
				!strings.Contains(got.Note, "wide-area hop; the walk stopped after the first hop") {
				t.Errorf("note = %q, want the two caveats joined with \"; \"", got.Note)
			}
		})
	}
}

// TestTraceEdgeUpstreamErrorsAreSanitized pins the failure contract for the
// dependencies a trace needs. A broken store or resolver answers a generic 503
// without echoing internal error text; a trace capability failure surfaces its
// visible reason (DESIGN.md §5.5) but still travels in the stable error
// envelope, never a data envelope.
func TestTraceEdgeUpstreamErrorsAreSanitized(t *testing.T) {
	t.Parallel()

	const dbSecret = "SELECT * FROM targets WHERE id = 't1' at /var/lib/netweather/state.db"

	for _, tc := range []struct {
		name      string
		targets   *fakeTargets
		resolver  *fakeResolver
		tracer    *fakeTracer
		wantMsg   string
		notInBody []string
		wantCalls int
	}{
		{
			name:      "target lookup failure",
			targets:   &fakeTargets{err: errors.New(dbSecret)},
			resolver:  traceEdgeOKResolver(),
			tracer:    traceEdgeOKTracer(),
			wantMsg:   "target unavailable",
			notInBody: []string{"SELECT", "state.db"},
		},
		{
			name:      "resolver failure",
			targets:   traceTargets(),
			resolver:  &fakeResolver{err: errors.New("lookup chase.com: no such host")},
			tracer:    traceEdgeOKTracer(),
			wantMsg:   "target does not resolve right now",
			notInBody: []string{"no such host"},
		},
		{
			name:      "resolver returns nothing",
			targets:   traceTargets(),
			resolver:  &fakeResolver{},
			tracer:    traceEdgeOKTracer(),
			wantMsg:   "target does not resolve right now",
			notInBody: []string{"chase.com"},
		},
		{
			name:      "capability unavailable",
			targets:   traceTargets(),
			resolver:  traceEdgeOKResolver(),
			tracer:    &fakeTracer{result: probe.TraceResult{ErrorClass: "trace_unavailable", Err: errors.New("CAP_NET_RAW is required")}},
			wantMsg:   "traceroute is unavailable: CAP_NET_RAW is required",
			wantCalls: 1,
		},
		{
			name:      "error without a class is still a failure",
			targets:   traceTargets(),
			resolver:  traceEdgeOKResolver(),
			tracer:    &fakeTracer{result: probe.TraceResult{Err: errors.New("icmp socket refused")}},
			wantMsg:   "traceroute is unavailable: icmp socket refused",
			wantCalls: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newTraceHandler(t, tc.targets, tc.tracer, tc.resolver)
			rec := doTraceEdge(t, h, traceEdgePath, testToken, "trace-edge-err-1")

			assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)

			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if env.Error.Message != tc.wantMsg {
				t.Fatalf("message = %q, want %q", env.Error.Message, tc.wantMsg)
			}
			if env.Error.RequestID != "trace-edge-err-1" {
				t.Fatalf("error.request_id = %q, want the caller's id", env.Error.RequestID)
			}
			// The failure envelope carries no payload and nothing but the
			// error object.
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatal(err)
			}
			if _, ok := raw["data"]; ok {
				t.Errorf("error envelope carried a data key: %s", rec.Body)
			}
			if keys := sortedJSONKeys(t, rec.Body.Bytes()); !slices.Equal(keys, []string{"error"}) {
				t.Errorf("envelope keys = %v, want [error]", keys)
			}
			for _, secret := range tc.notInBody {
				if strings.Contains(rec.Body.String(), secret) {
					t.Errorf("error body leaked %q: %s", secret, rec.Body)
				}
			}
			if tc.tracer.calls != tc.wantCalls {
				t.Fatalf("tracer ran %d times, want %d", tc.tracer.calls, tc.wantCalls)
			}
		})
	}
}

// TestTraceEdgeCapabilityClassesAreBadArguments pins the one upstream failure
// that is the caller's to fix: trace_unsupported and trace_config answer 400
// with the reason verbatim, never a 5xx and never a data envelope.
func TestTraceEdgeCapabilityClassesAreBadArguments(t *testing.T) {
	t.Parallel()

	for _, class := range []string{"trace_unsupported", "trace_config"} {
		t.Run(class, func(t *testing.T) {
			t.Parallel()

			reason := "raw socket is blocked by the container profile"
			tracer := &fakeTracer{result: probe.TraceResult{
				ErrorClass: class,
				Err:        errors.New(reason),
			}}
			h := newTraceHandler(t, traceTargets(), tracer, traceEdgeOKResolver())

			rec := doTraceEdge(t, h, traceEdgePath, testToken, "")
			assertJSONError(t, rec, http.StatusBadRequest, api.CodeInvalidArgument)

			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if env.Error.Message != reason {
				t.Fatalf("message = %q, want %q", env.Error.Message, reason)
			}
			if tracer.calls != 1 {
				t.Fatalf("tracer ran %d times, want 1: the class decision is the tracer's", tracer.calls)
			}
		})
	}
}

// TestTraceEdgeGatingOrder pins the order of the capability checks: the opt-in
// switch first, then the configured dependencies. A refused request never
// reaches the tracer, so it spends no budget.
func TestTraceEdgeGatingOrder(t *testing.T) {
	t.Parallel()

	tracer := traceEdgeOKTracer()
	resolver := traceEdgeOKResolver()
	targets := traceTargets()

	// Disabled even though everything else is configured: the opt-in message
	// names the switch and the capability.
	disabled := newTraceHandlerDeps(t, api.Deps{
		TraceEnabled: false,
		Targets:      targets,
		Tracer:       tracer,
		Resolver:     resolver,
	})
	rec := doTraceEdge(t, disabled, traceEdgePath, testToken, "")
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	if !strings.Contains(rec.Body.String(), "NETWEATHER_TRACE_ENABLED") {
		t.Fatalf("body = %s, want the opt-in hint", rec.Body)
	}

	// Enabled but missing each dependency: a visible "not configured" reason.
	for name, deps := range map[string]api.Deps{
		"no tracer":   {TraceEnabled: true, Targets: targets, Resolver: resolver},
		"no resolver": {TraceEnabled: true, Targets: targets, Tracer: tracer},
		"no targets":  {TraceEnabled: true, Tracer: tracer, Resolver: resolver},
	} {
		rec := doTraceEdge(t, newTraceHandlerDeps(t, deps), traceEdgePath, testToken, "")
		assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
		if !strings.Contains(rec.Body.String(), "not configured") {
			t.Errorf("%s: body = %s, want the not-configured reason", name, rec.Body)
		}
	}

	if tracer.calls != 0 {
		t.Fatalf("tracer ran %d times on refused requests, want 0", tracer.calls)
	}
}

// TestTraceEdgeMethodGateAdvertisesPOST pins that every non-POST method on the
// trace path is refused with Allow: POST, and that path variants which do not
// end in /trace fall through to the read-only gate instead.
func TestTraceEdgeMethodGateAdvertisesPOST(t *testing.T) {
	t.Parallel()

	tracer := traceEdgeOKTracer()
	h := newTraceHandler(t, traceTargets(), tracer, traceEdgeOKResolver())

	for _, method := range []string{
		http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead,
	} {
		rec := do(h, method, traceEdgePath, testToken)
		assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
		if got := rec.Header().Get("Allow"); got != "POST" {
			t.Errorf("%s: Allow = %q, want POST", method, got)
		}
	}

	// Paths that merely start with the trace subtree are read-gated.
	for _, path := range []string{"/api/v1/targets/t1/trace/", "/api/v1/targets/t1/trace/extra"} {
		rec := do(h, http.MethodPost, path, testToken)
		assertJSONError(t, rec, http.StatusMethodNotAllowed, api.CodeMethodNotAllowed)
		if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
			t.Errorf("%s: Allow = %q, want GET, HEAD", path, got)
		}
	}

	if tracer.calls != 0 {
		t.Fatalf("tracer ran %d times on refused requests, want 0", tracer.calls)
	}
}

// TestTraceEdgePathAndQueryVariants pins how the router and the handler treat
// near-miss paths: the mux collapses duplicate slashes with a redirect, a
// target literally named "trace" is an ordinary id, encoded segments cannot
// escape the subtree, and query parameters are ignored.
func TestTraceEdgePathAndQueryVariants(t *testing.T) {
	t.Parallel()

	tracer := traceEdgeOKTracer()
	h := newTraceHandler(t, traceTargets(), tracer, traceEdgeOKResolver())

	// Duplicate slash: the router redirects to the cleaned path rather than
	// letting the handler see an empty id.
	rec := do(h, http.MethodPost, "/api/v1/targets//trace", testToken)
	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want 307 (body %q)", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Location"); got != "/api/v1/targets/trace" {
		t.Fatalf("Location = %q, want /api/v1/targets/trace", got)
	}

	// The cleaned target: "trace" is just an id, and there is no such target.
	rec = do(h, http.MethodPost, "/api/v1/targets/trace", testToken)
	assertJSONError(t, rec, http.StatusNotFound, api.CodeNotFound)

	// Encoded traversal stays inside the subtree: the handler sees the decoded
	// path and refuses the id, it does not escape to another route.
	rec = do(h, http.MethodPost, "/api/v1/targets/%2E%2E/trace", testToken)
	assertJSONError(t, rec, http.StatusNotFound, api.CodeNotFound)

	// Query parameters are not part of the action.
	rec = do(h, http.MethodPost, traceEdgePath+"?debug=1&hops=999", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if tracer.calls != 1 {
		t.Fatalf("tracer ran %d times, want 1", tracer.calls)
	}
}

// TestTraceEdgeBudgetWindowResets pins the injected budget's window: with a
// two-run limit the third request is a 429 with a retry hint, and once the
// window passes the same instance traces again.
func TestTraceEdgeBudgetWindowResets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	budget := tracebudget.New(2, time.Hour)
	budget.SetClock(func() time.Time { return now })

	tracer := traceEdgeOKTracer()
	h := newTraceHandlerDeps(t, api.Deps{
		TraceEnabled: true,
		Targets:      traceTargets(),
		Tracer:       tracer,
		Resolver:     traceEdgeOKResolver(),
		TraceBudget:  budget,
	})

	for i := 1; i <= 2; i++ {
		rec := doTraceEdge(t, h, traceEdgePath, testToken, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("run %d: status = %d, body=%s", i, rec.Code, rec.Body)
		}
	}

	rec := doTraceEdge(t, h, traceEdgePath, testToken, "")
	assertJSONError(t, rec, http.StatusTooManyRequests, api.CodeRateLimited)
	retry, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || retry <= 0 {
		t.Fatalf("Retry-After = %q, want a positive number of seconds", rec.Header().Get("Retry-After"))
	}
	if tracer.calls != 2 {
		t.Fatalf("tracer ran %d times, want 2", tracer.calls)
	}

	now = now.Add(time.Hour + time.Second)
	rec = doTraceEdge(t, h, traceEdgePath, testToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("run after the window: status = %d, body=%s", rec.Code, rec.Body)
	}
	if tracer.calls != 3 {
		t.Fatalf("tracer ran %d times, want 3", tracer.calls)
	}
}

// TestTraceEdgeResolvesOnlyTheFirstAddress pins that a multi-answer target is
// traced to its first resolved address, and that the resolver sees the target
// host exactly once.
func TestTraceEdgeResolvesOnlyTheFirstAddress(t *testing.T) {
	t.Parallel()

	tracer := &fakeTracer{result: probe.TraceResult{
		Destination: netip.MustParseAddr("203.0.113.7"),
		Reached:     true,
		Hops: []probe.TraceHop{
			{TTL: 1, Addr: netip.MustParseAddr("203.0.113.7"), RTT: 3 * time.Millisecond},
		},
	}}
	resolver := &fakeResolver{addrs: []netip.Addr{
		netip.MustParseAddr("203.0.113.7"),
		netip.MustParseAddr("203.0.113.8"),
		netip.MustParseAddr("203.0.113.9"),
	}}

	h := newTraceHandler(t, traceTargets(), tracer, resolver)
	rec := doTraceEdge(t, h, traceEdgePath, testToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if tracer.got != netip.MustParseAddr("203.0.113.7") {
		t.Fatalf("traced %v, want the first resolved address", tracer.got)
	}
	if len(resolver.hosts) != 1 || resolver.hosts[0] != "chase.com" {
		t.Fatalf("resolved hosts = %v, want [chase.com] exactly once", resolver.hosts)
	}
}
