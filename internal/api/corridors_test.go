package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/store"
)

// corridorListReader records the optional current-series filter the handler
// passes through, so tests can assert both the store call and the response.
type corridorListReader struct {
	fakeCorridors
	calls         int
	gotCurrentArg bool
	gotCurrent    map[string]string
}

func (r *corridorListReader) CorridorStatus(ctx context.Context, current ...map[string]string) ([]store.CorridorStatus, error) {
	r.calls++
	if len(current) > 0 {
		r.gotCurrentArg = true
		r.gotCurrent = current[0]
	}
	return r.fakeCorridors.CorridorStatus(ctx, current...)
}

func doCorridorRequest(t *testing.T, h http.Handler, method, target, requestID string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, target, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	if requestID != "" {
		req.Header.Set("X-Request-Id", requestID)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCorridorsEmptyStoreReturnsEmptyList(t *testing.T) {
	t.Parallel()

	reader := &corridorListReader{}
	rec := doCorridorRequest(t, newCorridorsHandler(t, reader), http.MethodGet,
		"/api/v1/corridors", "corridors-empty-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}
	if strings.Contains(rec.Body.String(), `"data":null`) {
		t.Fatalf("empty corridor list rendered as null: %s", rec.Body)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if string(env.Data) != "[]" || env.Meta.Count != 0 {
		t.Fatalf("data = %s, meta.count = %d; want [] and 0", env.Data, env.Meta.Count)
	}
	if env.Meta.RequestID != "corridors-empty-1" {
		t.Fatalf("meta.request_id = %q", env.Meta.RequestID)
	}
	if reader.calls != 1 {
		t.Fatalf("CorridorStatus calls = %d, want 1", reader.calls)
	}
	if reader.gotCurrentArg {
		t.Fatalf("without a plan reader, current series were passed: %+v", reader.gotCurrent)
	}

	// With a configured plan reader, an empty store still yields an empty list
	// and the handler hands the resolved series map to the store.
	withPlans := &corridorListReader{}
	rec = doCorridorRequest(t, newCorridorsHandler(t, withPlans, fakeCorridorPlans{}), http.MethodGet,
		"/api/v1/corridors", "corridors-empty-2")
	if rec.Code != http.StatusOK {
		t.Fatalf("status with plans = %d, body=%s", rec.Code, rec.Body)
	}
	var planned dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &planned); err != nil {
		t.Fatal(err)
	}
	if string(planned.Data) != "[]" || planned.Meta.Count != 0 {
		t.Fatalf("data with plans = %s, meta.count = %d; want [] and 0",
			planned.Data, planned.Meta.Count)
	}
	if !withPlans.gotCurrentArg || len(withPlans.gotCurrent) != 0 {
		t.Fatalf("current series = %+v (passed=%v), want an empty non-nil-looking map argument",
			withPlans.gotCurrent, withPlans.gotCurrentArg)
	}
}

func TestCorridorsUnknownCorridorAndPlanOnlyEntry(t *testing.T) {
	t.Parallel()

	series := "tor:US|us-nyc.example:443,uk-lon.example:443"
	reader := &corridorListReader{fakeCorridors: fakeCorridors{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"}},
			{Corridor: store.Corridor{ID: "ghost-store", From: "A", To: "B"}},
		},
	}}
	plans := fakeCorridorPlans{
		"nyc-lon": {
			Endpoints: []string{"us-nyc.example:443", "uk-lon.example:443"},
			Vantage:   "tor:US",
			Series:    series,
		},
		"ghost-plan": {
			Endpoints: []string{"a.example:443", "b.example:443"},
			Vantage:   "tor:US",
			Series:    "tor:US|a.example:443,b.example:443",
		},
	}

	rec := doCorridorRequest(t, newCorridorsHandler(t, reader, plans), http.MethodGet,
		"/api/v1/corridors", "corridors-unknown-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}

	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		ID      string `json:"id"`
		Vantage string `json:"vantage"`
		Near    string `json:"near"`
		Far     string `json:"far"`
		Latest  any    `json:"latest"`
		Open    any    `json:"open_event"`
	}
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || env.Meta.Count != 2 {
		t.Fatalf("items = %+v, meta.count = %d; want only the two stored corridors",
			items, env.Meta.Count)
	}
	if items[0].ID != "nyc-lon" || items[0].Vantage != "tor:US" ||
		items[0].Near != "us-nyc.example:443" || items[0].Far != "uk-lon.example:443" {
		t.Fatalf("known corridor = %+v", items[0])
	}
	// A stored corridor with no resolved plan must not panic or assume another
	// corridor's endpoints; it falls back to direct and empty anchors.
	if items[1].ID != "ghost-store" || items[1].Vantage != "direct" ||
		items[1].Near != "" || items[1].Far != "" ||
		items[1].Latest != nil || items[1].Open != nil {
		t.Fatalf("unknown-plan corridor = %+v", items[1])
	}
	for _, item := range items {
		if item.ID == "ghost-plan" {
			t.Fatalf("plan-only corridor leaked into the list: %+v", item)
		}
	}
	if !reader.gotCurrentArg || len(reader.gotCurrent) != 2 ||
		reader.gotCurrent["nyc-lon"] != series ||
		reader.gotCurrent["ghost-plan"] != "tor:US|a.example:443,b.example:443" {
		t.Fatalf("current series passed to store = %+v (passed=%v)",
			reader.gotCurrent, reader.gotCurrentArg)
	}

	// With no plans at all, the same unknown corridor still defaults to direct.
	noPlans := &corridorListReader{fakeCorridors: fakeCorridors{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "ghost-store", From: "A", To: "B"}},
		},
	}}
	rec = doCorridorRequest(t, newCorridorsHandler(t, noPlans), http.MethodGet,
		"/api/v1/corridors", "corridors-unknown-2")
	if rec.Code != http.StatusOK {
		t.Fatalf("status without plans = %d, body=%s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	items = nil
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Vantage != "direct" || items[0].Near != "" || items[0].Far != "" {
		t.Fatalf("unknown corridor without plans = %+v", items)
	}
	if noPlans.gotCurrentArg {
		t.Fatalf("without a plan reader, current series were passed: %+v", noPlans.gotCurrent)
	}
}

func TestCorridorsMalformedQueryParametersAreIgnored(t *testing.T) {
	t.Parallel()

	reader := &corridorListReader{fakeCorridors: fakeCorridors{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"}},
		},
	}}
	h := newCorridorsHandler(t, reader)

	bare := doCorridorRequest(t, h, http.MethodGet,
		"/api/v1/corridors", "corridors-query-1")
	if bare.Code != http.StatusOK {
		t.Fatalf("bare status = %d, body=%s", bare.Code, bare.Body)
	}
	for _, target := range []string{
		"/api/v1/corridors?limit=not-a-number",
		"/api/v1/corridors?limit=-1&limit=0",
		"/api/v1/corridors?unknown=1&unknown=2",
		"/api/v1/corridors?from=yesterday&to=nope",
		"/api/v1/corridors?id=ghost",
		"/api/v1/corridors?%zz=broken-escape",
	} {
		rec := doCorridorRequest(t, h, http.MethodGet, target, "corridors-query-1")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body = %s", target, rec.Code, rec.Body)
		}
		if rec.Body.String() != bare.Body.String() {
			t.Fatalf("%s changed the list:\n got %s\nwant %s", target, rec.Body, bare.Body)
		}
	}
	if reader.calls != 7 {
		t.Fatalf("CorridorStatus calls = %d, want one per request", reader.calls)
	}
}

func TestCorridorsResponseShapeOmitsEmptyOptionalFields(t *testing.T) {
	t.Parallel()

	cet := time.FixedZone("CET", 2*60*60)
	started := time.Date(2026, 12, 13, 12, 0, 0, 0, cet)
	fullLatest := store.CorridorSample{
		CorridorID: "nyc-lon", TS: started, RTTMS: 112.5, Loss: 2.5, OK: true,
		Vantage: "tor:DE", Series: "tor:DE|us-nyc.example:443,uk-lon.example:443",
		NearMS: 25, FarMS: 87.5,
	}
	fullOpen := store.CorridorEvent{
		ID: "ce-1", CorridorID: "nyc-lon", Kind: "rtt_step",
		StartedAt: started, Detail: "rtt 112ms against 82ms",
		Trace: "1 192.0.2.1 4ms\n",
	}
	planLatest := store.CorridorSample{
		CorridorID: "lon-sin", TS: started, Loss: 100, OK: false,
	}
	bareOpen := store.CorridorEvent{
		ID: "ce-2", CorridorID: "sfo-syd", Kind: "loss_step", StartedAt: started,
	}
	reader := &corridorListReader{fakeCorridors: fakeCorridors{
		statuses: []store.CorridorStatus{
			{Corridor: store.Corridor{ID: "nyc-lon", From: "NYC", To: "LON"}, Latest: &fullLatest, Open: &fullOpen},
			{Corridor: store.Corridor{ID: "lon-sin", From: "LON", To: "SIN"}, Latest: &planLatest},
			{Corridor: store.Corridor{ID: "sfo-syd", From: "SFO", To: "SYD"}, Open: &bareOpen},
		},
	}}
	plans := fakeCorridorPlans{
		"nyc-lon": {
			Endpoints: []string{"us-nyc.example:443", "uk-lon.example:443"},
			Vantage:   "tor:US",
			Series:    "tor:US|us-nyc.example:443,uk-lon.example:443",
		},
		"lon-sin": {
			Endpoints: []string{"uk-lon.example:443", "sg-sin.example:443"},
			Vantage:   "tor:FR",
			Series:    "tor:FR|uk-lon.example:443,sg-sin.example:443",
		},
	}

	rec := doCorridorRequest(t, newCorridorsHandler(t, reader, plans), http.MethodGet,
		"/api/v1/corridors", "corridors-shape-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	var env dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Meta.Count != 3 {
		t.Fatalf("meta.count = %d, want 3", env.Meta.Count)
	}

	var rawItems []map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &rawItems); err != nil {
		t.Fatal(err)
	}
	if len(rawItems) != 3 {
		t.Fatalf("items = %d, want 3", len(rawItems))
	}

	type latestWire struct {
		TS     string  `json:"ts"`
		RTTMS  float64 `json:"rtt_ms"`
		Loss   float64 `json:"loss"`
		OK     bool    `json:"ok"`
		Series string  `json:"series"`
	}
	type openWire struct {
		Kind      string `json:"kind"`
		StartedAt string `json:"started_at"`
		Detail    string `json:"detail"`
		Trace     string `json:"trace"`
	}
	type itemWire struct {
		ID        string      `json:"id"`
		From      string      `json:"from"`
		To        string      `json:"to"`
		Vantage   string      `json:"vantage"`
		Near      string      `json:"near"`
		Far       string      `json:"far"`
		NearMS    float64     `json:"near_ms"`
		FarMS     float64     `json:"far_ms"`
		Latest    *latestWire `json:"latest"`
		OpenEvent *openWire   `json:"open_event"`
	}
	var items []itemWire
	if err := json.Unmarshal(env.Data, &items); err != nil {
		t.Fatal(err)
	}

	full := items[0]
	if full.ID != "nyc-lon" || full.From != "NYC" || full.To != "LON" ||
		full.Vantage != "tor:DE" ||
		full.Near != "us-nyc.example:443" || full.Far != "uk-lon.example:443" ||
		full.NearMS != 25 || full.FarMS != 87.5 {
		t.Fatalf("full item = %+v", full)
	}
	if full.Latest == nil ||
		full.Latest.TS != "2026-12-13T10:00:00Z" ||
		full.Latest.RTTMS != 112.5 || full.Latest.Loss != 2.5 ||
		!full.Latest.OK || full.Latest.Series != "tor:DE|us-nyc.example:443,uk-lon.example:443" {
		t.Fatalf("full latest = %+v", full.Latest)
	}
	if full.OpenEvent == nil ||
		full.OpenEvent.Kind != "rtt_step" ||
		full.OpenEvent.StartedAt != "2026-12-13T10:00:00Z" ||
		full.OpenEvent.Detail != "rtt 112ms against 82ms" ||
		full.OpenEvent.Trace != "1 192.0.2.1 4ms\n" {
		t.Fatalf("full open_event = %+v", full.OpenEvent)
	}

	// A sample with empty vantage keeps the plan's vantage; empty RTT/series are
	// omitted rather than serialized as zero/empty.
	planOnly := items[1]
	if planOnly.Vantage != "tor:FR" || planOnly.Near != "uk-lon.example:443" ||
		planOnly.Far != "sg-sin.example:443" || planOnly.Latest == nil {
		t.Fatalf("plan-vantage item = %+v", planOnly)
	}
	if planOnly.Latest.TS != "2026-12-13T10:00:00Z" ||
		planOnly.Latest.RTTMS != 0 || planOnly.Latest.Loss != 100 ||
		planOnly.Latest.OK || planOnly.Latest.Series != "" {
		t.Fatalf("plan-vantage latest = %+v", planOnly.Latest)
	}
	var planLatestRaw map[string]json.RawMessage
	if err := json.Unmarshal(rawItems[1]["latest"], &planLatestRaw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"ts", "loss", "ok"} {
		if _, ok := planLatestRaw[key]; !ok {
			t.Errorf("latest missing %q: %s", key, rawItems[1]["latest"])
		}
	}
	for _, key := range []string{"rtt_ms", "series"} {
		if _, ok := planLatestRaw[key]; ok {
			t.Errorf("empty %q was not omitted: %s", key, rawItems[1]["latest"])
		}
	}

	// Without a plan the corridor defaults to direct and empty anchors; a
	// corridor with no sample omits latest entirely, and an event with no
	// detail/trace omits those fields.
	minimal := items[2]
	if minimal.ID != "sfo-syd" || minimal.Vantage != "direct" ||
		minimal.Near != "" || minimal.Far != "" ||
		minimal.NearMS != 0 || minimal.FarMS != 0 || minimal.Latest != nil {
		t.Fatalf("minimal item = %+v", minimal)
	}
	if _, ok := rawItems[2]["latest"]; ok {
		t.Fatalf("latest was present for a corridor with no sample: %s", rawItems[2]["latest"])
	}
	if minimal.OpenEvent == nil || minimal.OpenEvent.Kind != "loss_step" ||
		minimal.OpenEvent.StartedAt != "2026-12-13T10:00:00Z" ||
		minimal.OpenEvent.Detail != "" || minimal.OpenEvent.Trace != "" {
		t.Fatalf("minimal open_event = %+v", minimal.OpenEvent)
	}
	var bareOpenRaw map[string]json.RawMessage
	if err := json.Unmarshal(rawItems[2]["open_event"], &bareOpenRaw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"kind", "started_at"} {
		if _, ok := bareOpenRaw[key]; !ok {
			t.Errorf("open_event missing %q: %s", key, rawItems[2]["open_event"])
		}
	}
	for _, key := range []string{"detail", "trace"} {
		if _, ok := bareOpenRaw[key]; ok {
			t.Errorf("empty %q was not omitted: %s", key, rawItems[2]["open_event"])
		}
	}
}

func TestCorridorsStoreFailureIsUnavailable(t *testing.T) {
	t.Parallel()

	const secret = "store: SELECT failed on /secret/netweather.db"
	reader := &corridorListReader{fakeCorridors: fakeCorridors{
		err: errors.New(secret),
	}}
	rec := doCorridorRequest(t, newCorridorsHandler(t, reader), http.MethodGet,
		"/api/v1/corridors", "corridors-error-1")
	assertJSONError(t, rec, http.StatusServiceUnavailable, api.CodeUnavailable)
	body := rec.Body.String()
	if strings.Contains(body, secret) || strings.Contains(body, "SELECT") {
		t.Fatalf("store failure leaked the internal error: %s", rec.Body)
	}
	if reader.calls != 1 {
		t.Fatalf("CorridorStatus calls = %d, want 1", reader.calls)
	}
}
