package fakeinternet

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// HandleSOCKS exposes Internet.handleSOCKS to tests with a scripted conn.
func HandleSOCKS(i *Internet, conn net.Conn) { i.handleSOCKS(conn) }

// ServeDNS runs Internet.serveDNS against conn so tests can drive the reply
// write failure path.
func ServeDNS(i *Internet, conn net.PacketConn) {
	i.dnsConn = conn
	i.serveDNS()
}

// Test-only access to the fake internet's unexported pure helpers. The linter
// requires the tests themselves to live in package fakeinternet_test.

// ResponseFor exposes Scenario.responseFor to tests.
func ResponseFor(s Scenario, path string) Response { return s.responseFor(path) }

// TrimDot exposes trimDot to tests.
func TrimDot(name string) string { return trimDot(name) }

// AnswerDNS exposes Internet.answerDNS to tests.
func AnswerDNS(i *Internet, query []byte) []byte { return i.answerDNS(query) }

// PackMessage exposes packMessage to tests.
func PackMessage(msg dnsmessage.Message) []byte { return packMessage(msg) }

// MapAddress exposes Internet.mapAddress to tests.
func MapAddress(i *Internet, host string, port int) (string, error) { return i.mapAddress(host, port) }

// NewTestInternet builds an Internet with just the fields the pure helpers
// need, without starting listeners.
func NewTestInternet(byHost map[string]Scenario, httpsLn net.Listener) *Internet {
	return &Internet{byHost: byHost, httpsLn: httpsLn}
}

// NewTestAuthority builds the package CA without starting any listener, so
// certificate tests run without a network.
func NewTestAuthority(now time.Time) (*authority, error) { return newAuthority(now) }

// CACert exposes authority.cert to tests.
func CACert(a *authority) *x509.Certificate { return a.cert }

// RootPoolOf exposes authority.rootPool to tests.
func RootPoolOf(a *authority) *x509.CertPool { return a.rootPool() }

// IssueLeaf exposes authority.leaf to tests: it issues a certificate for
// host with the requested deliberate defect mode, without a listener.
func IssueLeaf(a *authority, host, mode string, now time.Time) (tls.Certificate, error) {
	return a.leaf(host, tlsMode(mode), now)
}
