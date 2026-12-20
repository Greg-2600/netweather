//nolint:testpackage // median's empty guard is unreachable through the public API.
package corridor

import "testing"

func TestMedianOfNoValuesIsZero(t *testing.T) {
	t.Parallel()

	if got := median(nil); got != 0 {
		t.Fatalf("median(nil) = %v, want 0", got)
	}
}

func TestStddevOfFewerThanTwoValuesIsZero(t *testing.T) {
	t.Parallel()

	for _, values := range [][]float64{nil, {5}} {
		if got := stddev(values, 5); got != 0 {
			t.Fatalf("stddev(%v) = %v, want 0", values, got)
		}
	}
}
