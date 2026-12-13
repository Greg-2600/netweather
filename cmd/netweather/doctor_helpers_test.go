package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/doctor"
	"github.com/Greg-2600/netweather/internal/probe"
	"github.com/Greg-2600/netweather/internal/store"
	"golang.org/x/net/dns/dnsmessage"
)

func TestCountFailed(t *testing.T) {
	t.Parallel()

	got := countFailed([]doctor.Result{
		{Status: doctor.OK},
		{Status: doctor.FAIL},
		{Status: doctor.WARN},
		{Status: doctor.FAIL},
	})
	if got != 2 {
		t.Fatalf("countFailed() = %d, want 2", got)
	}
	if got := countFailed(nil); got != 0 {
		t.Fatalf("countFailed(nil) = %d, want 0", got)
	}
}

func TestWriteDoctorReportJSONFailureUsesTheErrorEnvelope(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	err := writeDoctorReport(&out, []doctor.Result{{
		Name: "data dir", Status: doctor.FAIL, Fatal: true, Detail: "not writable",
	}}, true)
	if err == nil || err.Error() != "doctor: 1 fatal check(s) failed" {
		t.Fatalf("fatal report error = %v", err)
	}

	var env struct {
		Data  []any `json:"data"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("doctor --json output is not an envelope: %v: %q", err, out.String())
	}
	if env.Error == nil {
		t.Fatalf("fatal check wrote a data envelope: %q", out.String())
	}
	if env.Error.Code != "unavailable" {
		t.Fatalf("error code = %q, want unavailable", env.Error.Code)
	}
	if env.Error.Message != "doctor: 1 fatal check(s) failed" {
		t.Fatalf("error message = %q", env.Error.Message)
	}
	if env.Data != nil {
		t.Fatalf("fatal check also wrote data: %q", out.String())
	}
}

func TestWriteDoctorReportJSONSuccessUsesTheDataEnvelope(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := writeDoctorReport(&out, []doctor.Result{{
		Name: "tls", Status: doctor.OK, Detail: "certificate accepted",
	}}, true); err != nil {
		t.Fatalf("successful report: %v", err)
	}

	var env struct {
		Data []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"data"`
		Error any `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("doctor --json output is not an envelope: %v: %q", err, out.String())
	}
	if env.Error != nil {
		t.Fatalf("success wrote an error envelope: %q", out.String())
	}
	if len(env.Data) != 1 || env.Data[0].Name != "tls" || env.Data[0].Status != "ok" {
		t.Fatalf("data = %+v, want the tls ok row", env.Data)
	}
}

func TestWriteDoctorReportJSONWarningIsNotAFailure(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := writeDoctorReport(&out, []doctor.Result{{
		Name: "icmp (optional)", Status: doctor.WARN, Detail: "socket denied",
	}}, true); err != nil {
		t.Fatalf("warning report: %v", err)
	}

	var env struct {
		Data []struct {
			Status string `json:"status"`
		} `json:"data"`
		Error any `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("doctor --json output is not an envelope: %v: %q", err, out.String())
	}
	if env.Error != nil {
		t.Fatalf("a warning wrote an error envelope: %q", out.String())
	}
	if len(env.Data) != 1 || env.Data[0].Status != "warn" {
		t.Fatalf("data = %+v, want one warn row", env.Data)
	}
}

func TestWriteDoctorReportHumanFailureStillPrintsTheTable(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	err := writeDoctorReport(&out, []doctor.Result{{
		Name: "data dir", Status: doctor.FAIL, Fatal: true, Detail: "not writable",
	}}, false)
	if err == nil {
		t.Fatal("a fatal check did not fail the report")
	}
	for _, want := range []string{"CHECK", "data dir", "fail", "not writable"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("human report missing %q:\n%s", want, out.String())
		}
	}
}

func TestDiskCheck(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	detail, err := diskCheck(dir)(context.Background())
	if err != nil {
		t.Fatalf("diskCheck: %v", err)
	}
	if !strings.Contains(detail, "64 KiB written and synced") {
		t.Fatalf("detail = %q", detail)
	}
	if _, err := os.Stat(filepath.Join(dir, ".doctor")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("diskCheck left its probe file behind: %v", err)
	}

	if _, err := diskCheck(filepath.Join(dir, "missing"))(context.Background()); err == nil {
		t.Fatal("a missing data directory was accepted")
	}

	file := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(file, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := diskCheck(file)(context.Background()); err == nil {
		t.Fatal("a file was accepted as the data directory")
	}
}

type doctorCloser struct {
	closed bool
}

func (c *doctorCloser) Close() error {
	c.closed = true
	return nil
}

func TestCapabilityCheck(t *testing.T) {
	t.Parallel()

	if _, err := capabilityCheck("raw", nil)(context.Background()); err == nil {
		t.Fatal("a nil opener was accepted")
	}

	if _, err := capabilityCheck("raw", func() (io.Closer, error) {
		return nil, errors.New("socket denied")
	})(context.Background()); err == nil || !strings.Contains(err.Error(), "raw unavailable") {
		t.Fatalf("open failure = %v", err)
	}

	closer := &doctorCloser{}
	detail, err := capabilityCheck("raw", func() (io.Closer, error) {
		return closer, nil
	})(context.Background())
	if err != nil {
		t.Fatalf("capabilityCheck: %v", err)
	}
	if detail != "raw available" {
		t.Fatalf("detail = %q", detail)
	}
	if !closer.closed {
		t.Fatal("capabilityCheck did not close the transport")
	}
}

func TestDNSHealthCheck(t *testing.T) {
	t.Parallel()

	if _, err := dnsCheck(nil)(context.Background()); err == nil {
		t.Fatal("a nil DNS instrument was accepted")
	}

	server := startDoctorDNS(t, dnsmessage.RCodeSuccess, "192.0.2.10")
	dns := &probe.DNS{Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server)
	}}
	detail, err := dnsCheck(dns)(context.Background())
	if err != nil {
		t.Fatalf("dnsCheck: %v", err)
	}
	if !strings.Contains(detail, "192.0.2.10") {
		t.Fatalf("detail = %q", detail)
	}

	nxdomain := startDoctorDNS(t, dnsmessage.RCodeNameError, "")
	dns.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, nxdomain)
	}
	if _, err := dnsCheck(dns)(context.Background()); err == nil || !strings.Contains(err.Error(), "dns_nxdomain") {
		t.Fatalf("NXDOMAIN error = %v", err)
	}
}

func startDoctorDNS(t *testing.T, rcode dnsmessage.RCode, answer string) string {
	t.Helper()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })

	go func() {
		buf := make([]byte, 512)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var query dnsmessage.Message
			if err := query.Unpack(buf[:n]); err != nil {
				continue
			}
			response := dnsmessage.Message{
				Header: dnsmessage.Header{
					ID:                 query.ID,
					Response:           true,
					Authoritative:      true,
					RecursionDesired:   query.RecursionDesired,
					RecursionAvailable: true,
					RCode:              rcode,
				},
				Questions: query.Questions,
			}
			if answer != "" && rcode == dnsmessage.RCodeSuccess {
				var ip [4]byte
				copy(ip[:], net.ParseIP(answer).To4())
				response.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{
						Name: query.Questions[0].Name, Type: dnsmessage.TypeA,
						Class: dnsmessage.ClassINET, TTL: 60,
					},
					Body: &dnsmessage.AResource{A: ip},
				}}
			}
			packed, err := response.Pack()
			if err != nil {
				continue
			}
			_, _ = pc.WriteTo(packed, addr)
		}
	}()

	return pc.LocalAddr().String()
}

func TestTCPHealthCheck(t *testing.T) {
	t.Parallel()

	if _, err := tcpCheck(nil)(context.Background()); err == nil {
		t.Fatal("a nil TCP instrument was accepted")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	tcp := &probe.TCP{Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
	}}
	if _, err := tcpCheck(tcp)(context.Background()); err != nil {
		t.Fatalf("tcpCheck: %v", err)
	}

	tcp.Dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("refused")
	}
	if _, err := tcpCheck(tcp)(context.Background()); err == nil {
		t.Fatal("a refused connection was accepted")
	}
}

func TestTLSHealthCheck(t *testing.T) {
	t.Parallel()

	if _, err := tlsCheck(nil)(context.Background()); err == nil {
		t.Fatal("a nil TLS instrument was accepted")
	}

	addr, roots := startDoctorTLS(t)
	instrument := &probe.TLS{
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		Config: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}
	if _, err := tlsCheck(instrument)(context.Background()); err != nil {
		t.Fatalf("tlsCheck: %v", err)
	}

	instrument.Dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("refused")
	}
	if _, err := tlsCheck(instrument)(context.Background()); err == nil {
		t.Fatal("a refused handshake was accepted")
	}
}

func startDoctorTLS(t *testing.T) (string, *x509.CertPool) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "1.1.1.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("1.1.1.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	config := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS12,
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				server := tls.Server(c, config)
				_ = server.Handshake()
				_ = server.Close()
			}(conn)
		}
	}()

	return ln.Addr().String(), roots
}

type doctorRoundTripFunc func(*http.Request) (*http.Response, error)

func (f doctorRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestHTTPHealthCheck(t *testing.T) {
	t.Parallel()

	if _, err := httpCheck(nil)(context.Background()); err == nil {
		t.Fatal("a nil HTTP instrument was accepted")
	}

	httpInstrument := &probe.HTTP{Client: &http.Client{Transport: doctorRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    req,
		}, nil
	})}}
	detail, err := httpCheck(httpInstrument)(context.Background())
	if err != nil {
		t.Fatalf("httpCheck: %v", err)
	}
	if !strings.Contains(detail, "200") {
		t.Fatalf("detail = %q", detail)
	}

	httpInstrument.Client.Transport = doctorRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection reset")
	})
	if _, err := httpCheck(httpInstrument)(context.Background()); err == nil {
		t.Fatal("a transport failure was accepted")
	}
}

func TestNTPHealthCheck(t *testing.T) {
	t.Parallel()

	if _, err := ntpCheck(nil)(context.Background()); err == nil {
		t.Fatal("a nil NTP instrument was accepted")
	}

	server := startDoctorNTP(t, 2, time.Now)
	ntp := &probe.NTP{
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server)
		},
		Timeout: time.Second,
	}
	detail, err := ntpCheck(ntp)(context.Background())
	if err != nil {
		t.Fatalf("ntpCheck: %v", err)
	}
	if !strings.Contains(detail, "stratum 2") {
		t.Fatalf("detail = %q", detail)
	}

	skewed := startDoctorNTP(t, 2, func() time.Time { return time.Now().Add(3 * time.Second) })
	ntp.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, skewed)
	}
	if _, err := ntpCheck(ntp)(context.Background()); err == nil || !strings.Contains(err.Error(), "offset beyond 2s") {
		t.Fatalf("skew error = %v", err)
	}

	ntp.Dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("unreachable")
	}
	if _, err := ntpCheck(ntp)(context.Background()); err == nil {
		t.Fatal("an unreachable NTP server was accepted")
	}
}

func startDoctorNTP(t *testing.T, stratum int, serverTime func() time.Time) string {
	t.Helper()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })

	go func() {
		buf := make([]byte, 48)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 48 {
				continue
			}
			reply := make([]byte, 48)
			reply[0] = 0x24
			reply[1] = byte(stratum)
			copy(reply[24:32], buf[40:48])
			now := serverTime()
			copy(reply[32:40], doctorNTPStamp(now))
			copy(reply[40:48], doctorNTPStamp(now.Add(-time.Millisecond)))
			_, _ = pc.WriteTo(reply, addr)
		}
	}()

	return pc.LocalAddr().String()
}

func doctorNTPStamp(t time.Time) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint32(b[0:4], uint32(t.Unix()+2208988800))
	binary.BigEndian.PutUint32(b[4:8], uint32(uint64(t.Nanosecond())<<32/1e9))
	return b
}

func TestFleetReport(t *testing.T) {
	t.Parallel()

	missing := t.TempDir()
	if got := fleetReport(missing); !strings.Contains(got, "no database yet") {
		t.Fatalf("missing database report = %q", got)
	}

	populated := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(populated, "netweather.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if got := fleetReport(populated); !strings.Contains(got, "fleet: 0 target(s)") {
		t.Fatalf("empty fleet report = %q", got)
	}

	notADatabase := t.TempDir()
	if err := os.Mkdir(filepath.Join(notADatabase, "netweather.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := fleetReport(notADatabase); !strings.Contains(got, "fleet: unavailable") {
		t.Fatalf("unusable database report = %q", got)
	}
}
