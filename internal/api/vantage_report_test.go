package api_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/api"
	"github.com/Greg-2600/netweather/internal/state"
	"github.com/Greg-2600/netweather/internal/store"
)

type fakeProbeRecorder struct {
	got []store.Probe
	err error
}

func (f *fakeProbeRecorder) Record(_ context.Context, probes []store.Probe) error {
	f.got = append([]store.Probe(nil), probes...)
	return f.err
}

func newVantageHandler(t *testing.T, rec *fakeProbeRecorder) http.Handler {
	t.Helper()
	h, err := api.New(
		api.Config{Listen: "127.0.0.1:2600", Token: testToken},
		api.Deps{
			Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
			Version:       "test",
			StartedAt:     time.Now(),
			ProbeRecorder: rec,
		},
	)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	return h
}

func TestVantageReportRequiresBearer(t *testing.T) {
	h := newVantageHandler(t, &fakeProbeRecorder{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader([]byte(`{"probes":[]}`)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestVantageReportRejectsEmptyBatch(t *testing.T) {
	h := newVantageHandler(t, &fakeProbeRecorder{})
	body, _ := json.Marshal(map[string]any{"probes": []any{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestVantageReportRecordsTheBatch(t *testing.T) {
	rec := &fakeProbeRecorder{}
	h := newVantageHandler(t, rec)

	probe := store.Probe{
		TargetID:  "t1",
		VantageID: "remote",
		TS:        time.Now(),
		State:     state.Up,
	}
	body, _ := json.Marshal(map[string]any{"probes": []store.Probe{probe}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var env struct {
		Data struct {
			Vantage  string `json:"vantage"`
			Recorded int    `json:"recorded"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.Vantage != "remote" || env.Data.Recorded != 1 {
		t.Fatalf("response = %+v", env.Data)
	}
	if len(rec.got) != 1 || rec.got[0].TargetID != "t1" {
		t.Fatalf("recorder got %+v", rec.got)
	}
}

func TestVantageReportRejectsMismatchedVantage(t *testing.T) {
	rec := &fakeProbeRecorder{}
	h := newVantageHandler(t, rec)

	probe := store.Probe{TargetID: "t1", VantageID: "other", TS: time.Now(), State: state.Up}
	body, _ := json.Marshal(map[string]any{"probes": []store.Probe{probe}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
	if len(rec.got) != 0 {
		t.Fatalf("recorder was called despite mismatch: %+v", rec.got)
	}
}

func TestVantageReportDisabledWithoutRecorder(t *testing.T) {
	h, err := api.New(api.Config{Listen: "127.0.0.1:2600", Token: testToken}, api.Deps{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Version:   "test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"probes": []store.Probe{{TargetID: "t1", VantageID: "remote", TS: time.Now(), State: state.Up}}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body=%s", rr.Code, rr.Body.String())
	}
}

func TestVantageReportMethodNotAllowed(t *testing.T) {
	h := newVantageHandler(t, &fakeProbeRecorder{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/vantages/remote/reports", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rr.Code)
	}
}

func TestVantageReportUnknownSuffix(t *testing.T) {
	h := newVantageHandler(t, &fakeProbeRecorder{})
	body, _ := json.Marshal(map[string]any{"probes": []store.Probe{{TargetID: "t1", VantageID: "remote", TS: time.Now(), State: state.Up}}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/nope", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
}

func TestVantageReportMalformedBody(t *testing.T) {
	h := newVantageHandler(t, &fakeProbeRecorder{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader([]byte("{not json")))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
}

func TestVantageReportMissingTargetID(t *testing.T) {
	h := newVantageHandler(t, &fakeProbeRecorder{})
	probe := store.Probe{VantageID: "remote", TS: time.Now(), State: state.Up}
	body, _ := json.Marshal(map[string]any{"probes": []store.Probe{probe}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
}

func TestVantageReportRecorderError(t *testing.T) {
	rec := &fakeProbeRecorder{err: io.ErrUnexpectedEOF}
	h := newVantageHandler(t, rec)
	probe := store.Probe{TargetID: "t1", VantageID: "remote", TS: time.Now(), State: state.Up}
	body, _ := json.Marshal(map[string]any{"probes": []store.Probe{probe}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rr.Code)
	}
}

func TestVantageReportVerifiesBatchSignature(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE_CLIENT_CA", "")
	const secret = "test-signing-secret"
	t.Setenv("NETWEATHER_VANTAGE_SIGNING_SECRET", secret)

	rec := &fakeProbeRecorder{}
	h := newVantageHandler(t, rec)

	probe := store.Probe{TargetID: "t1", VantageID: "remote", TS: time.Now(), State: state.Up}
	body, _ := json.Marshal(map[string]any{"probes": []store.Probe{probe}})

	sign := func(b []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(b)
		return hex.EncodeToString(mac.Sum(nil))
	}

	cases := []struct {
		name       string
		signature  string
		wantStatus int
	}{
		{"missing signature", "", http.StatusUnauthorized},
		{"wrong signature", "deadbeef", http.StatusUnauthorized},
		{"valid signature", sign(body), http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+testToken)
			req.Header.Set("Content-Type", "application/json")
			if tc.signature != "" {
				req.Header.Set("X-Netweather-Signature", tc.signature)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rr.Code, tc.wantStatus, rr.Body.String())
			}
		})
	}
	if len(rec.got) != 1 || rec.got[0].TargetID != "t1" {
		t.Fatalf("recorder got %+v, want the one signed batch", rec.got)
	}
}

func TestVantageReportRequiresClientCertificateOverTLS(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE_SIGNING_SECRET", "")
	caFile := filepath.Join(t.TempDir(), "client-ca.pem")
	if err := os.WriteFile(caFile, []byte("test CA placeholder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWEATHER_VANTAGE_CLIENT_CA", caFile)

	rec := &fakeProbeRecorder{}
	h := newVantageHandler(t, rec)

	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	body := []byte(`{"probes":[{"TargetID":"t1","VantageID":"remote","State":"up"}]}`)
	newRequest := func() *http.Request {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/vantages/remote/reports", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("Content-Type", "application/json")
		return req
	}

	resp, err := srv.Client().Do(newRequest())
	if err != nil {
		t.Fatalf("request without a client certificate: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without a client certificate = %d, want 401", resp.StatusCode)
	}

	client := srv.Client()
	transport := client.Transport.(*http.Transport).Clone()
	transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	transport.TLSClientConfig.Certificates = []tls.Certificate{srv.TLS.Certificates[0]}
	client.Transport = transport

	resp, err = client.Do(newRequest())
	if err != nil {
		t.Fatalf("request with a client certificate: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status with a client certificate = %d, want 200", resp.StatusCode)
	}
	if len(rec.got) != 1 {
		t.Fatalf("recorder got %+v, want one batch", rec.got)
	}
}

func TestVantageReportStrictBodyAndContentType(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE_SIGNING_SECRET", "")
	t.Setenv("NETWEATHER_VANTAGE_CLIENT_CA", "")

	const valid = `{"probes":[{"TargetID":"t1","VantageID":"remote","State":"up"}]}`

	cases := []struct {
		name         string
		contentType  string
		setType      bool
		body         string
		wantStatus   int
		wantRecorded bool
	}{
		{name: "missing content type", body: valid, wantStatus: http.StatusUnsupportedMediaType},
		{name: "wrong content type", setType: true, contentType: "text/plain", body: valid, wantStatus: http.StatusUnsupportedMediaType},
		{name: "json prefix is not json", setType: true, contentType: "application/jsonfoo", body: valid, wantStatus: http.StatusUnsupportedMediaType},
		{
			name:        "unknown field",
			setType:     true,
			contentType: "application/json",
			body:        `{"probes":[{"TargetID":"t1","VantageID":"remote","State":"up"}],"extra":1}`,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "trailing object",
			setType:     true,
			contentType: "application/json",
			body:        valid + `{"probes":[]}`,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "trailing garbage",
			setType:     true,
			contentType: "application/json",
			body:        valid + "garbage",
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:         "charset parameter",
			setType:      true,
			contentType:  "application/json; charset=utf-8",
			body:         valid,
			wantStatus:   http.StatusOK,
			wantRecorded: true,
		},
		{
			name:         "trailing whitespace",
			setType:      true,
			contentType:  "application/json",
			body:         valid + "\n",
			wantStatus:   http.StatusOK,
			wantRecorded: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &fakeProbeRecorder{}
			h := newVantageHandler(t, rec)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader([]byte(tc.body)))
			req.Header.Set("Authorization", "Bearer "+testToken)
			if tc.setType {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if tc.wantRecorded {
				if rr.Code != tc.wantStatus {
					t.Fatalf("status = %d, want %d; body = %s", rr.Code, tc.wantStatus, rr.Body.String())
				}
				if len(rec.got) != 1 || rec.got[0].TargetID != "t1" || rec.got[0].VantageID != "remote" {
					t.Fatalf("recorder got %+v", rec.got)
				}
				return
			}
			assertJSONError(t, rr, tc.wantStatus, api.CodeInvalidArgument)
			if len(rec.got) != 0 {
				t.Fatalf("recorder was called: %+v", rec.got)
			}
		})
	}
}

func TestVantageReportSignatureStaysOnRawBytes(t *testing.T) {
	t.Setenv("NETWEATHER_VANTAGE_CLIENT_CA", "")
	const secret = "test-signing-secret"
	t.Setenv("NETWEATHER_VANTAGE_SIGNING_SECRET", secret)

	body := []byte(`{"probes":[{"TargetID":"t1","VantageID":"remote","State":"up"}]}{"extra":true}`)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))

	post := func(t *testing.T, contentType, signature string) (*fakeProbeRecorder, *httptest.ResponseRecorder) {
		t.Helper()
		rec := &fakeProbeRecorder{}
		h := newVantageHandler(t, rec)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/vantages/remote/reports", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testToken)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if signature != "" {
			req.Header.Set("X-Netweather-Signature", signature)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rec, rr
	}

	t.Run("missing content type", func(t *testing.T) {
		rec, rr := post(t, "", sig)
		assertJSONError(t, rr, http.StatusUnsupportedMediaType, api.CodeInvalidArgument)
		if len(rec.got) != 0 {
			t.Fatalf("recorder was called: %+v", rec.got)
		}
	})

	t.Run("invalid signature", func(t *testing.T) {
		rec, rr := post(t, "application/json", "deadbeef")
		assertJSONError(t, rr, http.StatusUnauthorized, api.CodeUnauthorized)
		if len(rec.got) != 0 {
			t.Fatalf("recorder was called: %+v", rec.got)
		}
	})

	t.Run("signature covers trailing data", func(t *testing.T) {
		rec, rr := post(t, "application/json", sig)
		assertJSONError(t, rr, http.StatusBadRequest, api.CodeInvalidArgument)
		if len(rec.got) != 0 {
			t.Fatalf("recorder was called: %+v", rec.got)
		}
	})
}
