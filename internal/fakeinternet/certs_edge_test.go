package fakeinternet_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/fakeinternet"
)

// The certificate generator in certs.go is the root of trust every other
// fake-internet test stands on. These tests pin its behaviour directly:
// the CA's fields, leaf generation for single and multiple hosts, empty and
// unusual host inputs, the deliberate tlsMode defects (expired, mismatch,
// untrusted), the validity windows and key usage bits, and that every valid
// leaf chains to the fake CA. A fixed clock makes every window assertion
// exact; ECDSA key generation stays random, so only structural properties
// are compared. Everything runs offline: no listeners, no sockets.

// testNow is a fixed clock so the asserted validity windows are independent
// of when the suite runs.
var testNow = time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC)

// certKit is one fake CA plus the helpers the certificate tests share. The
// authority type itself is unexported, so the kit keeps its parsed pieces
// and a closure that issues leaves against it.
type certKit struct {
	ca   *x509.Certificate
	pool *x509.CertPool
	// issueTLS returns the raw tls.Certificate for host with the requested
	// deliberate defect mode ("", "expired", "mismatch", "untrusted").
	issueTLS func(host, mode string) (tls.Certificate, error)
	// issue returns the parsed leaf DER for host.
	issue func(host, mode string) (*x509.Certificate, error)
}

func newCertKit(t *testing.T) certKit {
	t.Helper()

	auth, err := fakeinternet.NewTestAuthority(testNow)
	if err != nil {
		t.Fatalf("new authority: %v", err)
	}
	kit := certKit{
		ca:   fakeinternet.CACert(auth),
		pool: fakeinternet.RootPoolOf(auth),
	}
	kit.issueTLS = func(host, mode string) (tls.Certificate, error) {
		return fakeinternet.IssueLeaf(auth, host, mode, testNow)
	}
	kit.issue = func(host, mode string) (*x509.Certificate, error) {
		cert, err := kit.issueTLS(host, mode)
		if err != nil {
			return nil, err
		}
		return parseLeafDER(cert.Certificate)
	}
	return kit
}

// parseLeafDER parses the DER bytes a tls.Certificate carries. A leaf chain
// is exactly one certificate; anything else is a bug in the issuer.
func parseLeafDER(der [][]byte) (*x509.Certificate, error) {
	if len(der) != 1 {
		return nil, errors.New("expected exactly one certificate in the chain")
	}
	return x509.ParseCertificate(der[0])
}

// verifyChain runs the real verifier against the kit's pool. An empty
// dnsName skips hostname matching, which is the point of the chain tests.
func (k certKit) verifyChain(leaf *x509.Certificate, dnsName string) ([][]*x509.Certificate, error) {
	return leaf.Verify(x509.VerifyOptions{
		Roots:       k.pool,
		CurrentTime: testNow,
		DNSName:     dnsName,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
}

// assertSerialShape checks a serial number is non-negative and fits the
// 128-bit bound randomSerial enforces.
func assertSerialShape(t *testing.T, serial *big.Int) {
	t.Helper()

	if serial == nil || serial.Sign() < 0 {
		t.Fatalf("serial = %v, want a non-negative number", serial)
	}
	if serial.BitLen() > 128 {
		t.Fatalf("serial %v is wider than 128 bits", serial)
	}
}

func TestNewAuthorityFields(t *testing.T) {
	t.Parallel()

	ca := newCertKit(t).ca

	if !ca.IsCA {
		t.Error("IsCA = false, want true")
	}
	if !ca.BasicConstraintsValid {
		t.Error("BasicConstraintsValid = false, want true")
	}
	if got, want := ca.KeyUsage, x509.KeyUsageCertSign|x509.KeyUsageDigitalSignature; got != want {
		t.Errorf("KeyUsage = %v, want %v", got, want)
	}
	if len(ca.ExtKeyUsage) != 0 {
		t.Errorf("ExtKeyUsage = %v, want none on a CA", ca.ExtKeyUsage)
	}
	if len(ca.DNSNames) != 0 {
		t.Errorf("DNSNames = %v, want none on a CA", ca.DNSNames)
	}
	if got, want := ca.Subject.CommonName, "netweather fake internet CA"; got != want {
		t.Errorf("Subject.CommonName = %q, want %q", got, want)
	}
	if got, want := ca.NotBefore, testNow.Add(-time.Hour); !got.Equal(want) {
		t.Errorf("NotBefore = %v, want %v", got, want)
	}
	if got, want := ca.NotAfter, testNow.Add(365*24*time.Hour); !got.Equal(want) {
		t.Errorf("NotAfter = %v, want %v", got, want)
	}
	if err := ca.CheckSignatureFrom(ca); err != nil {
		t.Errorf("CA is not self-signed: %v", err)
	}
	assertSerialShape(t, ca.SerialNumber)

	pub, ok := ca.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		t.Fatalf("CA public key = %T, want *ecdsa.PublicKey", ca.PublicKey)
	}
	if got := pub.Curve.Params().Name; got != "P-256" {
		t.Errorf("CA curve = %q, want P-256", got)
	}
}

func TestAuthorityRootPoolTrustsIssuedLeaves(t *testing.T) {
	t.Parallel()

	kit := newCertKit(t)

	leaf, err := kit.issue("ok.test", "")
	if err != nil {
		t.Fatalf("issue leaf: %v", err)
	}

	chains, err := kit.verifyChain(leaf, "ok.test")
	if err != nil {
		t.Fatalf("leaf did not verify against its own CA pool: %v", err)
	}
	if len(chains) != 1 || len(chains[0]) != 2 {
		t.Fatalf("got %d chains, want one chain of leaf+CA", len(chains))
	}
	if !chains[0][1].Equal(kit.ca) {
		t.Error("the chain does not end at the kit's CA")
	}

	// A pool without the CA rejects the same leaf: the pool is exactly the
	// trust boundary the rest of the harness relies on.
	_, err = leaf.Verify(x509.VerifyOptions{
		Roots:       x509.NewCertPool(),
		CurrentTime: testNow,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	var unknown x509.UnknownAuthorityError
	if !errors.As(err, &unknown) {
		t.Fatalf("leaf against an empty pool = %v, want an unknown-authority error", err)
	}
}

func TestLeafSingleHostFields(t *testing.T) {
	t.Parallel()

	kit := newCertKit(t)

	cert, err := kit.issueTLS("ok.test", "")
	if err != nil {
		t.Fatalf("issue leaf: %v", err)
	}
	leaf, err := parseLeafDER(cert.Certificate)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}

	if got, want := leaf.DNSNames, []string{"ok.test"}; !reflect.DeepEqual(got, want) {
		t.Errorf("DNSNames = %q, want %q", got, want)
	}
	if got, want := leaf.Subject.CommonName, "ok.test"; got != want {
		t.Errorf("Subject.CommonName = %q, want %q", got, want)
	}
	if leaf.IsCA {
		t.Error("IsCA = true, want a leaf")
	}
	if got, want := leaf.KeyUsage, x509.KeyUsageDigitalSignature|x509.KeyUsageKeyEncipherment; got != want {
		t.Errorf("KeyUsage = %v, want %v", got, want)
	}
	if got, want := leaf.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}; !reflect.DeepEqual(got, want) {
		t.Errorf("ExtKeyUsage = %v, want %v", got, want)
	}
	if got, want := leaf.NotBefore, testNow.Add(-time.Hour); !got.Equal(want) {
		t.Errorf("NotBefore = %v, want %v", got, want)
	}
	if got, want := leaf.NotAfter, testNow.Add(24*time.Hour); !got.Equal(want) {
		t.Errorf("NotAfter = %v, want %v", got, want)
	}
	assertSerialShape(t, leaf.SerialNumber)

	// The leaf chains to the fake CA by issuer name and by verification.
	if !bytes.Equal(leaf.RawIssuer, kit.ca.RawSubject) {
		t.Error("the leaf issuer does not name the fake CA")
	}
	if _, err := kit.verifyChain(leaf, "ok.test"); err != nil {
		t.Fatalf("leaf does not verify against its own CA pool: %v", err)
	}

	// The private key in the tls.Certificate is the key the cert commits to.
	priv, ok := cert.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		t.Fatalf("PrivateKey = %T, want *ecdsa.PrivateKey", cert.PrivateKey)
	}
	pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		t.Fatalf("leaf public key = %T, want *ecdsa.PublicKey", leaf.PublicKey)
	}
	privDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatalf("marshal certificate public key: %v", err)
	}
	if !bytes.Equal(privDER, pubDER) {
		t.Error("PrivateKey does not match the certificate's public key")
	}
}

func TestLeafMultipleHostsShareOneCA(t *testing.T) {
	t.Parallel()

	kit := newCertKit(t)

	hosts := []string{"alpha.test", "beta.test", "gamma.test", "delta.test"}
	seen := make(map[string]string, len(hosts))
	for _, host := range hosts {
		leaf, err := kit.issue(host, "")
		if err != nil {
			t.Fatalf("issue leaf for %s: %v", host, err)
		}
		if got, want := leaf.DNSNames, []string{host}; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: DNSNames = %q, want %q", host, got, want)
		}
		if !bytes.Equal(leaf.RawIssuer, kit.ca.RawSubject) {
			t.Fatalf("%s: the leaf issuer does not name the shared CA", host)
		}
		if _, err := kit.verifyChain(leaf, host); err != nil {
			t.Fatalf("%s: leaf does not verify against the shared CA: %v", host, err)
		}
		serial := leaf.SerialNumber.String()
		if prev, dup := seen[serial]; dup {
			t.Fatalf("duplicate serial %s for %s and %s", serial, prev, host)
		}
		seen[serial] = host
	}
}

func TestLeafModes(t *testing.T) {
	t.Parallel()

	const host = "mode.test"
	kit := newCertKit(t)

	tests := []struct {
		name       string
		mode       string
		wantSAN    string
		wantBefore time.Duration
		wantAfter  time.Duration
		// verifyWith is the DNS name the verifier checks; wantVerify is
		// "ok", "expired", "hostname", or "unknown".
		verifyWith string
		wantVerify string
	}{
		// The empty mode is the valid leaf; "valid" is the yaml spelling
		// and lands on the same default arm of the mode switch.
		{name: "empty mode", mode: "", wantSAN: host, wantBefore: -time.Hour, wantAfter: 24 * time.Hour, verifyWith: host, wantVerify: "ok"},
		{name: "valid mode", mode: "valid", wantSAN: host, wantBefore: -time.Hour, wantAfter: 24 * time.Hour, verifyWith: host, wantVerify: "ok"},
		{name: "expired", mode: "expired", wantSAN: host, wantBefore: -48 * time.Hour, wantAfter: -24 * time.Hour, verifyWith: host, wantVerify: "expired"},
		{name: "mismatch", mode: "mismatch", wantSAN: "not-" + host, wantBefore: -time.Hour, wantAfter: 24 * time.Hour, verifyWith: host, wantVerify: "hostname"},
		{name: "mismatch verifies under its own SAN", mode: "mismatch", wantSAN: "not-" + host, wantBefore: -time.Hour, wantAfter: 24 * time.Hour, verifyWith: "not-" + host, wantVerify: "ok"},
		{name: "untrusted", mode: "untrusted", wantSAN: host, wantBefore: -time.Hour, wantAfter: 24 * time.Hour, verifyWith: host, wantVerify: "unknown"},
		// LoadScenarios rejects unknown modes upstream, but the issuer
		// itself treats anything unrecognised as a valid leaf.
		{name: "unknown mode is valid", mode: "sideways", wantSAN: host, wantBefore: -time.Hour, wantAfter: 24 * time.Hour, verifyWith: host, wantVerify: "ok"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cert, err := kit.issueTLS(host, tc.mode)
			if err != nil {
				t.Fatalf("issue leaf in mode %q: %v", tc.mode, err)
			}
			parsed, err := parseLeafDER(cert.Certificate)
			if err != nil {
				t.Fatalf("parse leaf: %v", err)
			}

			if got, want := parsed.DNSNames, []string{tc.wantSAN}; !reflect.DeepEqual(got, want) {
				t.Fatalf("DNSNames = %q, want %q", got, want)
			}
			if got, want := parsed.NotBefore, testNow.Add(tc.wantBefore); !got.Equal(want) {
				t.Fatalf("NotBefore = %v, want %v", got, want)
			}
			if got, want := parsed.NotAfter, testNow.Add(tc.wantAfter); !got.Equal(want) {
				t.Fatalf("NotAfter = %v, want %v", got, want)
			}
			// Every mode is signed by a CA that names itself the fake CA;
			// the defect is in the signer or the window, never the issuer
			// name.
			if !bytes.Equal(parsed.RawIssuer, kit.ca.RawSubject) {
				t.Fatal("the leaf issuer does not name the fake CA")
			}

			_, err = kit.verifyChain(parsed, tc.verifyWith)
			switch tc.wantVerify {
			case "ok":
				if err != nil {
					t.Fatalf("verification failed: %v", err)
				}
			case "expired":
				var invalid x509.CertificateInvalidError
				if !errors.As(err, &invalid) || invalid.Reason != x509.Expired {
					t.Fatalf("verification = %v, want an expired-certificate error", err)
				}
			case "hostname":
				var hostname x509.HostnameError
				if !errors.As(err, &hostname) {
					t.Fatalf("verification = %v, want a hostname mismatch", err)
				}
			case "unknown":
				var unknown x509.UnknownAuthorityError
				if !errors.As(err, &unknown) {
					t.Fatalf("verification = %v, want an unknown-authority error", err)
				}
			default:
				t.Fatalf("unhandled wantVerify %q", tc.wantVerify)
			}
		})
	}
}

func TestLeafUnusualHosts(t *testing.T) {
	t.Parallel()

	kit := newCertKit(t)

	// Every one of these is encodable as a DNS SAN; the certificate keeps
	// the name exactly as given and still chains to the CA. Hostname
	// matching itself is the verifier's business, pinned in the mode tests.
	hosts := []string{
		"ok.test.",             // trailing dot
		"UPPER.TEST",           // upper case
		"a_underscore.test",    // underscore label
		"host with space.test", // space
		"sub.domain.example.test",
		"192.0.2.1", // an address written as a DNS name
		".leading-dot.test",
		"double..dot.test",
		strings.Repeat("x", 63) + ".test", // the longest legal DNS label
	}

	for _, host := range hosts {
		t.Run(host, func(t *testing.T) {
			t.Parallel()

			leaf, err := kit.issue(host, "")
			if err != nil {
				t.Fatalf("issue leaf for %q: %v", host, err)
			}
			if got, want := leaf.DNSNames, []string{host}; !reflect.DeepEqual(got, want) {
				t.Fatalf("DNSNames = %q, want %q", got, want)
			}
			if got := leaf.Subject.CommonName; got != host {
				t.Fatalf("Subject.CommonName = %q, want %q", got, host)
			}
			if _, err := kit.verifyChain(leaf, ""); err != nil {
				t.Fatalf("leaf for %q does not chain to the CA: %v", host, err)
			}
		})
	}
}

func TestLeafEmptyHost(t *testing.T) {
	t.Parallel()

	kit := newCertKit(t)

	cert, err := kit.issueTLS("", "")
	if err != nil {
		t.Fatalf("issue leaf for the empty host: %v", err)
	}
	leaf, err := parseLeafDER(cert.Certificate)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	if got, want := leaf.DNSNames, []string{""}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DNSNames = %q, want one empty name", got)
	}
	if leaf.Subject.CommonName != "" {
		t.Fatalf("Subject.CommonName = %q, want empty", leaf.Subject.CommonName)
	}
	if _, err := kit.verifyChain(leaf, ""); err != nil {
		t.Fatalf("the empty-host leaf does not chain to the CA: %v", err)
	}
}

func TestLeafNonASCIIHostIsRejected(t *testing.T) {
	t.Parallel()

	kit := newCertKit(t)

	// A DNS SAN must be an IA5String, so a non-ASCII host cannot be encoded
	// at all. The issuer must fail loudly instead of shipping a certificate
	// with a silently mangled name.
	cert, err := kit.issueTLS("höst.test", "")
	if err == nil {
		t.Fatal("a non-ASCII host was accepted")
	}
	if cert.Certificate != nil {
		t.Error("a certificate was returned alongside the error")
	}
	if !strings.Contains(err.Error(), "IA5String") {
		t.Errorf("error = %v, want it to mention the IA5String encoding failure", err)
	}
	if !strings.Contains(err.Error(), "fakeinternet") {
		t.Errorf("error = %v, want the fakeinternet package prefix", err)
	}
}

func TestLeafSerialsAreDistinctAndBounded(t *testing.T) {
	t.Parallel()

	kit := newCertKit(t)

	const draws = 8
	seen := make(map[string]struct{}, draws)
	for i := range draws {
		leaf, err := kit.issue("ok.test", "")
		if err != nil {
			t.Fatalf("issue leaf %d: %v", i, err)
		}
		assertSerialShape(t, leaf.SerialNumber)
		serial := leaf.SerialNumber.String()
		if _, dup := seen[serial]; dup {
			t.Fatalf("draw %d repeated serial %s", i, serial)
		}
		seen[serial] = struct{}{}
	}
}
