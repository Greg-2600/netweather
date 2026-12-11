//nolint:testpackage // the zero-value fallback client is deliberately unexported.
package probe

import (
	"errors"
	"net/http"
	"testing"
)

// TestDoHFallbackClientIsBoundedAndDoesNotRedirect pins the zero-value path.
// A DoH instrument with no client must not inherit http.DefaultClient's
// missing deadline or its redirect follower.
func TestDoHFallbackClientIsBoundedAndDoesNotRedirect(t *testing.T) {
	t.Parallel()

	client := (&DoH{}).client()
	if client == http.DefaultClient {
		t.Fatal("zero-value DoH fell back to http.DefaultClient, which has no total deadline")
	}
	if client.Timeout != DefaultTimeout {
		t.Fatalf("fallback timeout = %v, want %v", client.Timeout, DefaultTimeout)
	}
	if client.CheckRedirect == nil {
		t.Fatal("fallback client follows redirects")
	}

	req, err := http.NewRequest(http.MethodGet, "https://dns.example/dns-query", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CheckRedirect(req, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("fallback redirect policy = %v, want ErrUseLastResponse", err)
	}
}
