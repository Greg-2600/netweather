package flags //nolint:testpackage // white-box test exercises the stale-code guard in Read

import "testing"

func TestReadWithStaleCodeList(t *testing.T) {
	saved := available
	t.Cleanup(func() { available = saved })

	available = map[string]struct{}{"not-embedded": {}}
	data, ok := Read("not-embedded")
	if ok || data != nil {
		t.Fatalf("Read with a stale code = %q, %v; want nil, false", data, ok)
	}
}
