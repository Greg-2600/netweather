//nolint:testpackage // white-box test pins the unexported TLS timeout classifier.
package probe

import "testing"

// tlsNetTimeout is a net.Error whose Timeout method is true but is not a
// context deadline, so it reaches the second timeout branch in classifyTLSError.
type tlsNetTimeout struct{}

func (tlsNetTimeout) Error() string   { return "i/o timeout" }
func (tlsNetTimeout) Timeout() bool   { return true }
func (tlsNetTimeout) Temporary() bool { return true }

func TestClassifyTLSErrorNamesANetTimeout(t *testing.T) {
	t.Parallel()

	if got := classifyTLSError(tlsNetTimeout{}); got != "tls_timeout" {
		t.Fatalf("class = %q, want tls_timeout", got)
	}
}
